# Working plan: Linux-hosted hcsshim for C-ACI

Working plan for the `linux-port` branch. It reflects what the companion UVM boot harness (`uvmtester`, a private repo) has already established and what is left. Internal-only details (host access, internal repositories) are kept out of this file.

## Goal and invariants

Run C-ACI confidential containers on a Linux L1 host, starting from the `KenGordon/hcsshim` fork (this repo, branch `linux-port`) and converging upstream into `microsoft/hcsshim`.

- Reuse the existing C-ACI UVM guest, GCS (`cmd/gcs`, `internal/guest`) and guest-side container implementation as far as possible.
- **CCE policy schema, fragments, semantics, enforcement and trust boundaries do not change** (`pkg/securitypolicy`, `internal/regopolicyinterpreter`). No Linux-only policy dialect. This is checked at every stage, not at the end.
- Linux-specific differences are limited to VM launch, kernel config, drivers/devices, host↔guest transport and attestation plumbing.
- Deferred: ContainerPlat snapshotter/image preparation, VM snapshot/restore, production hardening.
- Target Linux L1 uses **MSHV**. KVM is acceptable only for separate, explicitly opted-in bare-metal development and must never be a fallback on the MSHV path.

## What `uvmtester` already provides

`uvmtester` (branch `main` at `4c5da99`) is a native-API UVM boot harness with independent per-platform backends. Its `AGENTS.md` and `docs/PLAN.md` govern work in that repo.

| Backend | Status | Relevance here |
| --- | --- | --- |
| `windows-hcs/` (Go) | AMD64 kernel-direct non-SNP: 2 boots + negative/timeout/interrupt/listener cases passed on WS2025 26100.34034. Default HCS doc + verbatim `-config` mode; COM1 nonce readiness; separate hvsock listener. | Reference for what HCS does for the LCOW UVM today; source of the HCS→Linux field mapping. |
| `linux-mshv/` (Go) | **Cloud Hypervisor v52 on MSHV** (ADR 0001), Azure Linux 3 L1 kernel `6.18.58.mshv7-1.azl3`, `Standard_DC8as_cc_v6`, standard security. PVH `vmlinux.bin` (`kernel-uvm`) + Alpine initramfs: 2 cold boots, initrd substitution, serial off, boot/readiness timeouts, SIGINT, forced SIGKILL cleanup, listen-only all passed. `strace` shows `/dev/mshv` only. | **Milestone 1 of the original plan is substantially met, but with Cloud Hypervisor rather than OpenVMM.** |
| `macos-vz/` (Swift) | ARM64 boot passed on Apple silicon. | Not on the C-ACI path. |
| `linux-kvm/` | Not implemented. | Optional dev convenience only. |

Not yet done there: ARM64, SNP, hvsocket/vsock, disks, firmware/UEFI/IGVM, the 100-cycle reliability gate, and booting any hcsshim-built guest.

### OpenVMM on MSHV — accepted 2026-12-29 (uvmtester `4f68f72`, merged to `main` as `4c5da99`)

- `uvmtester-mshv -vmm openvmm -openvmm <bin>` (ADR 0003, `docs/phase4b-checklist.md`, `howto/linux-mshv.md`). Cloud Hypervisor remains that tool's default.
- OpenVMM pinned to upstream `ea38b80128a452a59406815d2c9ae8f880e263b8`, CI run `50183106270`, artifact `x64-linux-musl-openvmm` (sha256 `46b7dc65…2c2`; the glibc build needs 2.39, the L1 has 2.38). Get it with `gh run download 50183106270 -R microsoft/openvmm -n x64-linux-musl-openvmm`; CI artifacts expire, so pin and rebuild the same revision if needed.
- Launch: `--hypervisor mshv --single-process --paused`, direct ELF `--kernel` + `--initrd` + `--cmdline`, `--processors`, `--memory`, COM1 to file or `--com1 listen=<socket>`; the harness drives the **stdin REPL** (`resume`, `shutdown -a`, `quit`) and matches pinned REPL events. That is a version-specific CLI contract, **not a stable RPC API** — hcsshim must not build on it (see M4.2).
- Passed on the L1: 2 cold boots, initrd substitution, serial off, bad config/kernel, start/readiness timeouts, SIGINT, SIGSTOP+SIGKILL cleanup, host lock, listen-only; CHV regression still passes. Kernel used: `kernel-uvm` `vmlinux.bin` (`bdcd8a71…f82`) + Alpine initramfs.
- Not covered: VMBus devices, hvsocket, disks, UEFI/IGVM, SNP, workload protocol.

## Test hosts

Use the existing uvmtester Azure L1s; don't provision new ones for this work. Host names and access details are kept locally, outside any repo.

| Host | Use here | Facts checked 2026-12-29 |
| --- | --- | --- |
| Linux L1: Azure Linux 3.0 AMD64, `Standard_DC8as_cc_v6` | All Linux-host / OpenVMM / MSHV runs | kernel `6.18.58.mshv7-1.azl3`; `/dev/mshv` root 0600; `/dev/kvm` absent; 8 vCPU, 30 GiB RAM; `cloud-hypervisor` and `kernel-uvm` present. No Go or C toolchain by default (`hack/linux-port/setup-host.sh` installs one). Stage the OpenVMM binary for each session. |
| Windows host: WS2025 26100.34034 AMD64 | Windows reference runs: the same hcsshim guest under HCS, for comparing behavior and policy decisions (M2.7, M4.4) | Hyper-V enabled; no Go/SDK on host (cross-compile) |

Rules inherited from uvmtester: build and test scripts must not install packages or change host config; put installs in a separate, explicitly run setup step, and only after the owner agrees. Runs that use `/dev/mshv` need sudo. One VM runner at a time per host. Don't commit raw serial, syscall traces or host-sensitive data.

## Deltas from the original plan

1. **OpenVMM first for hcsshim (D1, owner decision 2026-12-29).** Rationale: the OpenVMM and hcsshim teams overlap; OpenVMM implements Hyper-V-style devices hcsshim already relies on (VMBus, hvsocket, VMBus SCSI, etc.), so the guest and hcsshim need fewer changes than with CHV's virtio-only model; it is less mature but easier to influence. Cloud Hypervisor stays as the proven baseline and fallback/comparison, not the target. Do not build a portable VMM abstraction in hcsshim; keep new host code in a narrow OpenVMM-specific package.
2. **Milestone 1 is owned outside this workspace.** The OpenVMM backend and the 100-boot option are being implemented in uvmtester by the owner / another agent. Here we consume that work, not duplicate it.
3. **The real next step is booting the hcsshim-built guest** (`init` + `gcs` initrd) under uvmtester's OpenVMM backend on MSHV and getting the GCS bridge to connect.
4. Upstream-style hcsshim changes start only once a hcsshim guest boots and talks to a host over vsock on Linux.

## Key technical facts that shape the work

- Guest→host connectivity is plain `AF_VSOCK` to `VMADDR_CID_HOST`: GCS dials `prot.LinuxGcsVsockPort` (`internal/guest/transport/vsock.go`, `cmd/gcs/main.go`); `init/init.c` also uses vsock for stdio (`vsockexec`) and entropy seeding, and loads `hv_sock`/`hv_netvsc` etc. On Hyper-V that's hv_sock over VMBus. **If OpenVMM exposes VMBus hvsocket on Linux/MSHV, the existing guest kernel and userspace may work unchanged** — a key thing to verify early. Otherwise (and always for CHV) it's virtio-vsock (CHV hybrid vsock: host Unix socket `<path>_<port>`), needing `vmw_vsock_virtio_transport` in the guest kernel and an `init.c` module list that tolerates absent Hyper-V modules.
- Similarly, hcsshim attaches layers/scratch via VMBus SCSI and may use VPMem/Plan9/vPCI; check which OpenVMM supports on Linux hosts before assuming a virtio-blk redesign.
- Host side, GCS speaks the bridge protocol in `internal/gcs` (Windows-only build today, `//go:build windows`) over an hvsock listener in `internal/uvm`. The Linux host needs a vsock listener and a build of `internal/gcs` without Windows deps.
- Guest artifacts come from `hcsshim` `make all` (`BASE=<rootfs tar>` → `out/initrd.img`, `out/rootfs.tar.gz`); SNP/dm-verity variants from `Makefile.bootfiles`. Kernel must be PVH-bootable (CHV) or whatever OpenVMM requires.
- hcsshim Linux CI already runs `internal/guest/...`, `internal/regopolicyinterpreter/...`, `-tags=rego ./pkg/securitypolicy/...` — these are the policy-invariant regression set.

## Milestones

Each milestone: one bounded branch/PR, offline tests + real-host evidence, two review loops (uvmtester convention). Never claim a host run that didn't happen; mark `not_run`.

### M1 — uvmtester OpenVMM baseline (repo: `uvmtester`; owned by Ken / separate agent)
Tracked here only as a dependency; check its evidence before starting M2.
- [x] M1.1 OpenVMM backend boots a guest on the MSHV L1 (`kernel-uvm` ELF + Alpine initramfs; serial readiness, bounded cleanup, no `/dev/kvm`). Done in uvmtester `4f68f72`.
- [ ] M1.2 100-consecutive-boot option and evidence (OpenVMM; CHV for comparison). Owner is adding this.
- [x] M1.3 Foreign-guest controls for M2. uvmtester `phase4c-foreign-guests` (`60faefe`, not yet merged to `main`) adds serial retention, `-init-args`, regex or vsock readiness, `-hold`, OpenVMM `--hv`, hybrid-vsock ports (entropy/log/bridge), bzImage boot, SCSI raw/VHD disks and an experimental passthrough. **Verified 2026-12-29** with this repo's Azure Linux initrd and kernel 6.6.165.2 using the normal `-e 1 /bin/vsockexec -e 109 /bin/gcs` init arguments: pass; entropy, log and bridge all connected. Still missing for M2.5+: forwarding the bridge port to a host client (the `bridge` mode only drains) and retaining the port-109 log. Both are recorded in uvmtester's `missing-for-hcsshim.md` (items 10, 11). Until then `boot-openvmm.sh` + `gcsprobe` remain the way to exercise the protocol.

What M1 taught us: OpenVMM on Linux/MSHV works through the CLI and REPL with a direct ELF boot. Which VMBus devices (hvsocket, SCSI, VPMem) and boot modes (bzImage, UEFI, IGVM) work on MSHV is still unknown; M2.2 must answer this.

### M2 — Boot the hcsshim guest under uvmtester/OpenVMM on MSHV (non-confidential)
Can start in parallel with M1 (artifact build and inventory need no OpenVMM runner).
- [x] M2.1 Build `out/initrd.img` from this repo (branch `linux-port`). **Done 2026-12-29:** `hack/linux-port/` scripts (commit `ba9da9a`) run from the Mac. `setup-host.sh` installs `gcc binutils glibc-devel glibc-static kernel-headers make git …` via tdnf, plus Go 1.26.8 under `~/hcsshim-linux-port/toolchain` on the Linux L1. `build-initrd.sh` pushes a copy of the checkout, runs `make all` with Alpine 3.25.1 minirootfs as `BASE`, and fetches the outputs to `out/linux-port/<ts>-<commit>/`. First build from `e49b8cd`: `initrd.img` sha256 `798d0b37e4d8…c935` (14 MB), with static `/init`, `/bin/gcs` and `/bin/vsockexec`. Build host and cleanup rules: the VM is disposable, the Mac is the source of truth, nothing is edited remotely; `clean-host.sh [--caches]` removes remote state. Alpine base has no `runc`, which is enough for boot/GCS but not containers.
  - **Base switched to Azure Linux 3.0 (commit `b42dc92`, default `LP_BASE=azl3`).** The base is built from Azure Linux 3.0 RPMs with `tdnf --installroot` on the L1, mirroring the internal C-ACI UVM build's base definition: packages `azurelinux-release tzdata busybox cryptsetup xfsprogs e2fsprogs moby-runc cifs-utils keyutils`, then the `remove-unused-files.sh` and `symlink-busybox.sh` steps. Built with `USR_MERGED_ROOTFS=1 GO_BUILD_TAGS=rego`, as the C-ACI build does. The full from-source Azure Linux build is deliberately not used. First build: 69 packages, `initrd.img` 42 MB, sha256 `f2839f1f…fc4` Package versions come from the live repos (recorded in `base-packages.txt`). `LP_BASE=alpine` is kept for smoke tests.
- [ ] M2.2 (partly answered by M2.4, see below) Inventory OpenVMM on Linux/MSHV against what hcsshim's LCOW path uses today (from `internal/uvm/create_lcow.go` and the HCS document uvmtester's `windows-hcs` builds): boot mode, VMBus, hvsocket, SCSI, VPMem, Plan9/VSMB, vPCI, COM ports, memory/CPU options. Output: a table of supported / missing / needs-different-design.
- [x] M2.3 Choose the guest kernel. **Interim choice: Azure Linux 3.0 `kernel` package** (6.6.165.2-1.azl3 bzImage, staged by `hack/linux-port/fetch-kernel.sh`). It builds in `HYPERV_VSOCKETS/STORAGE/NET/UTILS`, `SERIAL_8250` and `SEV_GUEST`; dm-verity is a module. `kernel-uvm` was rejected: it has `CONFIG_HYPERV=y` but no `HYPERV_VSOCKETS`, storage or net drivers. The C-ACI kernel (built from an internal kernel repository with a C-ACI 6.18 config) has the same Hyper-V drivers and is the target for SNP/M3 (D3).
- [x] M2.4 Boot the hcsshim guest under OpenVMM on MSHV. **Done 2026-12-29** with `hack/linux-port/boot-openvmm.sh` (commit `4cdedd9`); uvmtester lacks the needed features (tracked in uvmtester's `missing-for-hcsshim.md`). Findings:
  - OpenVMM `--hv` on MSHV: Hyper-V enlightenments and VMBus 5.3 work; `hv_storvsc`, `hv_netvsc`, `hv_utils`, `hv_sock` bind. OpenVMM direct-boots the bzImage.
  - Without `--hv` GCS finds no Hyper-V PTP clock and exits. With `--hv` the clock is present; `-disable-time-sync` is then only needed because the base has no `chronyd` (see M2.5a).
  - GCS's bridge dial (vsock port `0x40000000`) reaches OpenVMM's hvsock relay, which connects to Unix socket `<--vmbus-vsock-path>_40000000-facb-11e6-bd58-64006a7986d3`. **The hcsshim guest needs no code change to reach a Linux host.** This answers D2 for now: hvsocket over VMBus works.
  - Open: OpenVMM warns `virt_mshv: dropping sint message … ObjectInUse` during VMBus offers on MSHV.
- [ ] M2.4 follow-up, on standby: **fresh C-ACI kernel build**, for when the Azure Linux package kernel isn't enough (SNP, kernel parity with C-ACI, missing drivers). Follow the internal C-ACI recipe:
  - **Source:** clone the internal kernel repository on the **Mac** (credentials stay local), then push a copy to the L1 like the hcsshim source. Confirm the branch that matches the 6.18 config before use.
  - **Build:** `cp <config> .config && make -j$(nproc)` on the L1. Needs `flex bison bc elfutils-libelf-devel openssl-devel` added to `setup-host.sh`.
  - **Debug changes:** the 6.18 config disables `SERIAL_8250`; enable `SERIAL_8250` and `SERIAL_8250_CONSOLE` for debug builds.
  - **First test:** boot the resulting `vmlinux` (ELF) with **uvmtester** (`-vmm openvmm`, its smoke initramfs), which accepts ELF kernels today, before booting it with the hcsshim initrd.
- [x] M2.5 GCS bridge handshake from the Linux host (`a10dded`). `hack/linux-port/gcsprobe` (uses only `internal/gcs/prot`, now untagged along with `internal/hcs/schema1`) listens on `<vsock-path>_40000000-facb-11e6-bd58-64006a7986d3`. `boot-openvmm.sh` starts it before OpenVMM. GCS connects about 2 s after boot, and NegotiateProtocol v4 returns `RuntimeOsType: Linux`, schema 2.1 and the guest-defined capabilities. The guest requests no host Create or Start. The bridge stays up until the VM quits. Passed in three runs.
- [x] M2.5a Boot progress without serial. `hack/linux-port/startup_2056.sh` (test boot, modeled on `boot/startup_simple.sh` and `boot/startup_v2056.sh`; production `boot/startup.sh` is unchanged) reports `STAGE` lines on vsock port 2056, and gcsprobe records them plus the GCS log on 109 and serves entropy on 1. Verified with `LP_SERIAL=0` (`8250_core.nr_uarts=0`, empty serial log): stages `startup`, `init`; GCS log on 109; bridge PASS. This is the bring-up signal for confidential boots, which have no serial (and serial is awkward on a Windows L1). Finding: with `--hv`, GCS finds the Hyper-V PTP clock; `-disable-time-sync` is only needed because the Azure Linux base has no `chronyd`.
- [ ] M2.6 Record every guest change needed. Prefer kernel/config or OpenVMM changes over guest code changes; any guest change must be upstreamable and Hyper-V-neutral. Feature gaps in OpenVMM become issues/PRs upstream there.
- [ ] M2.7 (comparison, optional) Repeat M2.4 under the CHV backend to quantify how much would differ with a virtio-only VMM.

### M3 — Confidential boot (SNP) on Linux L1/MSHV
Planned in detail in [SNP-PLAN.md](SNP-PLAN.md) (branch `support-snp`). OpenVMM's SNP mode on MSHV is IGVM-only and virtio-only (no VMBus), so the SNP UVM is the virtio guest with a C-ACI kernel plus a virtio/EFI config fragment.
- [ ] M3.1 Inventory SNP support on the L1 (MSHV caps, OpenVMM IGVM loading on MSHV, needed L1 SKU/security type). If OpenVMM cannot do SNP on Linux/MSHV in a reasonable timeframe, revisit D1. → SNP-PLAN S0.
- [ ] M3.2 Boot the C-ACI SNP guest (`Makefile.bootfiles` IGVM/verity variants) and fetch an SNP report in-guest (`internal/tools/snp-report`). Compare measurement with Windows-hosted launch of the same artifacts; document any differences and why.
- [ ] M3.3 Serial policy for confidential mode (may be off); readiness via vsock.

### M4 — Linux host port in hcsshim (this repo)
- [x] M4.1 Make `internal/gcs` (host-side bridge client) and protocol packages build for `linux` without changing wire protocol; move Windows-only pieces behind `windows` build tags. Lint with `GOOS=linux` and `windows`. Done in M5.2.
- [ ] M4.2 Add a Linux VM-launch package for OpenVMM (narrow, VMM-specific; not an HCS emulation layer). Do **not** drive the interactive REPL that uvmtester uses. Use a supported management interface: check OpenVMM's ttrpc/gRPC VM service (what Kata's OpenVMM integration uses), and influence OpenVMM upstream where it's missing. Linux-host build tag naming must not be confused with `lcow` (which means Windows host).
- [ ] M4.3 Linux `uvm`-equivalent: create/start/stop UVM, vsock bridge, add SCSI/virtio-blk layers, send the **unchanged** security policy and fragments to GCS.
- [ ] M4.4 Policy conformance: run identical CCE policy inputs/fragments through Windows-hosted and Linux-hosted guests and compare allow/deny decisions; add as tests.

### M5 — containerd integration (non-confidential first)

Goal: `crictl`/`ctr` on the Linux L1 runs a Linux container inside an hcsshim UVM under OpenVMM/MSHV, driven by **unmodified upstream containerd**. Confidential requirements are ignored for now: no SNP or IGVM, no security policy, and choices here are made on non-confidential grounds only (reuse, guest changes, time to a working pod). Confidential mode is a later, separate step that will revisit them.

**Starting point:**
- hcsshim already depends on `containerd/v2 v2.3.7` (`go.mod`).
- `cmd/containerd-shim-lcow-v2` is a sandbox-API-first shim (sandbox v1 + task v3 over ttrpc).
- Its controllers (`internal/controller/{pod,linuxcontainer,process,device/scsi,...}`) reach the VM and guest through small interfaces. For example, `scsi.VMSCSIOps.AddSCSIDisk(ctx, hcsschema.Attachment, controller, lun)` takes plain schema data.
- Only the backends are Windows-specific: `internal/vm/vmmanager` (HCS), `internal/vm/guestmanager` (`internal/gcs`), HNS networking, Plan9/VSMB/vPCI, and vmmem stats.
- Everything is tagged `windows && lcow` today.

**containerd versions:**
- 2.3.x is the LTS (2.3.0 on 2026-04-30; supported ≥2 years; matches `go.mod`) and is the primary target.
- 2.4.x (2.4.0 on 2026-09-16; non-LTS, may drop deprecated features) is the secondary target.
- Use pinned upstream static release tarballs (sha256 in `common.sh`). No fork. Anything containerd lacks becomes a proxy plugin or an upstream PR.
- Relevant facts:
  - CRI's `sandboxer = "shim"` mode drives the shim's Sandbox API.
  - `proxy_plugins` support `snapshot`, `content` and `diff`.
  - The erofs snapshotter gained dm-verity in 2.3.
  - Kata runtime-rs already passes erofs layers to its guest as block devices.

**Target shape:**

```
crictl / ctr ──CRI/API──> containerd 2.3/2.4 (private instance)
                              │ ttrpc (sandbox v1, task v3)
                              ▼
                containerd-shim-lcow-v2 (linux build)
      shared: pod / linuxcontainer / process / scsi controllers
      new:    vm backend  ── ttrpc vmservice ──> openvmm (per sandbox, MSHV)
      ported: guest backend (internal/gcs) ── hybrid vsock Unix sockets ──> GCS in UVM
      layers: "lcow" proxy snapshotter+differ (tar2ext4 layer.vhd, ext4 scratch)
              → mount type lcow-layer → SCSI hot-add → GCS overlay (unchanged)
```

Sub-milestones. Each has an exit test run on the L1 from the Mac.

- [x] **M5.0 Private containerd on the L1.** Done 2026-12-29.
  - `hack/linux-port/containerd.sh {fetch,start,stop,status,ctr,crictl}` fetches pinned upstream static releases (containerd 2.3.9 and 2.4.4, runc 1.6.1, crictl/critest 1.38.0, CNI plugins 1.10.0; sha256 in `common.sh`) to `~/$LP_REMOTE_DIR/ctrd`. It runs containerd as root with a private config, socket and per-version root and state there. It never uses `/etc/containerd`, `/etc/cni` or a system containerd. `conf.d/*.toml` is imported for later runtime handlers and proxy plugins. NRI is disabled.
  - Verified on the L1 with both 2.3.9 and 2.4.4: `ctr image pull` of busybox and `ctr run` with runc printed from the container. CRI reports `NetworkReady=false` until a CNI config exists (M5.6).
- [x] **M5.1 OpenVMM management API spike.** Done 2026-12-29.
  - `internal/openvmm/vmservice`: Go ttrpc client generated from OpenVMM's `vmservice.proto` at the pinned revision.
  - `boot-openvmm.sh` with `LP_VM_API=vmservice` starts `openvmm --rpc path=…,transport=ttrpc`; `gcsprobe -vmservice` calls `CapabilitiesVM`, `CreateVM` (direct boot, `HVSocketConfig`), `ResumeVM`, `ModifyResource` (SCSI add/remove), `TeardownVM` and `Quit`. No REPL.
  - Verified on MSHV with serial off (`LP_SCSI_TEST=1`): `CreateVM` in about 53 ms; GCS handshake; hot-added an lcow-format `tar2ext4` `layer.vhd` (fixed VHD1, read-only) and a raw ext4 scratch (read-write); the guest saw each with its marker file within 1.5 s and saw each hot-remove; teardown and quit were clean.
  - Guest side: the startup script now streams `/dev/kmsg` on vsock 2058 and reports SCSI disks, rescanning like GCS (Linux does not see a hot-added disk until a rescan).
  - OpenVMM gaps are in `hack/linux-port/openvmm-gaps.md`: SCSI controller only exists if `CreateVM` lists a disk (workaround: placeholder disk removed before resume); a single SCSI controller; the VM service picks the hypervisor itself.
- [x] **M5.2 Portable host bridge (= M4.1).** Done.
  - `internal/gcs`, `internal/cow` and `jobobject.GroupAffinity` build on Linux, Windows and macOS; the wire protocol is unchanged. Windows-only pieces (`windows.Errno` messages, `HvsockIoListen`, `WSAECONNABORTED`) are in `_windows.go` files; `gcs.VsockServiceID` is a portable port-to-GUID mapping (a Windows test checks it matches winio's). The package tests run on Linux and macOS through Unix sockets.
  - `gcsprobe` now uses `gcs.GuestConnection`, with per-process stdio on `<prefix>_<port GUID>` sockets via `IoListen`.
  - `gcsprobe -container-test <oci archive>` (`LP_CONTAINER_TEST`) runs busybox as an LCOW container: tar2ext4 `layer.vhd` and ext4 scratch hot-added over SCSI, `MappedVirtualDisk`, `CombinedLayers`, `CreateContainer`, init process with stdout, and teardown in the shim's order. Init exits 0 about 190 ms after start.
  - Found gap: GCS finds SCSI controllers by the HCS instance GUIDs, and OpenVMM's VM service used a fixed GUID and created the controller only alongside a disk. Fixed with an OpenVMM patch (`openvmm-patches/`, `DevicesConfig.scsi_controllers`), built by `build-openvmm.sh`. To upstream.
- [x] **M5.3 Linux VM backend.** Done.
  - `internal/openvmm` (new, narrow, OpenVMM-specific per D1): `ConfigFromHCS` translates the `hcsschema.ComputeSystem` the builder produces into a `CreateVM` request (D7: kernel direct boot, memory, processors, SCSI controllers by HCS GUID with their attachments, hvsocket). It rejects what would change the VM's meaning if dropped: UEFI, isolation, guest state, VPMem, Plan9, NICs or vPCI in the document, and non-file disks. `VM` launches `openvmm --rpc` (killed if the parent dies) under a short per-VM state dir (`/run/hcsshim/vm/<hash>`, for the 108-byte socket limit), and wraps create, resume, pause, wait, SCSI hot-add/remove, hvsocket listeners, terminate and close. Unit tests cover the translation.
  - `internal/vm/vmmanager` on Linux (`uvm_linux.go`): the `UtilityVM` method set over `internal/openvmm`. `OpenVMMPathEnv` (`HCSSHIM_OPENVMM_PATH`) selects the binary. NICs, vPCI, Plan9, VPMem, CPU group/limits, memory updates, save and properties return `ErrNotImplemented` for now.
  - New `UtilityVM.ListenHvsock(serviceID)`. On Windows it is the same `winio.ListenHvsock` call as before; `guestmanager` (GCS bridge and process stdio) and `controller/vm` (entropy, GCS log) use it instead of winio. `guestmanager`'s LCOW files and `internal/cmd` build on Linux. `internal/cmd` uses FIFOs for path IO off Windows (what containerd gives a Linux shim); the binary log driver is Windows-only for now.
  - Exit met: `gcsprobe -vmmanager` (`LP_VM_API=vmmanager`) boots from an HCS document through `vmmanager` and `guestmanager`, connects GCS about 1 s after Create, and runs the busybox container test; terminate and close are clean.
- [x] **M5.4 Shim on Linux.** Done.
  - `containerd-shim-lcow-v2` builds and runs on Linux (D5 tags). `internal/shim` gained Linux variants of containerd's Unix bootstrap (Unix socket under `/run/containerd/s`, `log` FIFO, subreaper, same-user ttrpc). The manager waits for the serve socket instead of a named event. Windows-only pieces are split into `_windows` files with Linux stubs: HCS stats, vmmem and HCS v1 errors in `controller/vm`; live migration (`MigrationConfig` per OS, `ErrNotImplemented` from `vmmanager` and the migration controller); the HNS network controller (Linux stub: host-network pods only until M5.6); ETW; and the Windows build check (Linux checks `/dev/mshv`).
  - Upstream containerd 2.3 support:
    - CRI decodes runhcs options only for `runtime_type = "io.containerd.runhcs.v1"`, and the sandbox controller ignores `runtime_path`. So `deploy-shim.sh` installs the shim with a `containerd-shim-runhcs-v1` symlink on containerd's PATH. containerd then hands that name the options as a bare `Any` (its v1-shim compatibility path), which the shim now accepts.
    - The `shim` sandboxer passes a CRI `PodSandboxConfig` (not runtime options) and writes no bundle `config.json`. The shim takes the runtime options from its bootstrap and the annotations from the config.
    - The default `podsandbox` sandboxer never calls the Sandbox API. The pause container's task now creates and starts the UVM ("implicit sandbox"), and task `Shutdown` of that sandbox exits the shim. See D8.
  - Fixed on the way (all hosts): ShutdownSandbox after a failed CreateSandbox let the shim leak; it now exits.
  - Linux defaults: GCS time sync is disabled (OpenVMM has no Hyper-V time sync IC, so no `hyperv` PTP clock; GCS would exit). OpenVMM is found beside the shim binary.
  - Exit met for the UVM: `crictl runp` (host network, handler `lcow-sb`) boots the UVM through containerd 2.3.9 and the shim; `stopp`/`rmp` leave no OpenVMM process, state dir or shim socket. With handler `lcow` (`podsandbox`), the pause task boots the UVM and then fails on the overlayfs rootfs, as expected until M5.5; that failure also cleans up fully. Container create/start therefore moves to M5.5's exit, which needs layers in lcow format.
- [x] **M5.5 Layers from containerd ("lcow" snapshotter + differ for Linux hosts).** Done.
  - New nested module `cmd/containerd-lcow-snapshotter`: one daemon serving containerd's snapshots and diff APIs as proxy plugins (`lcow` and `lcow-diff`) on one socket. Ported from containerd v2.3.7's Windows-only `plugins/snapshots/lcow` and `plugins/diff/lcow`. The differ writes `layer.vhd` with `tar2ext4` (whiteouts converted, VHD footer) and reads layer content from containerd over gRPC.
  - Mounts are the existing `lcow-layer` mount, so `layers.ParseLCOWLayers`, the SCSI controller and the guest's overlay path are shared with Windows (D6).
  - Scratch: a sparse fixed VHD, made by `mkfs.ext4` (lazy inode tables, no journal) on the host plus a VHD footer, so no UVM is needed to format it. Its name is host-specific (`layers.LCOWScratchFile`): `sandbox.vhd` on Linux, because OpenVMM chooses the disk format from the file extension and would parse `.vhdx` as VHDX.
  - `deploy-snapshotter.sh` runs the daemon and registers both plugins; `deploy-shim.sh` sets `snapshotter = "lcow"` and passes `io.microsoft.*` pod and container annotations to the shim.
  - The shim rewrites the host-file mounts that CRI adds on Linux hosts: `/dev/shm` becomes a guest tmpfs (as in containerd's default spec on Windows), and `/etc/hosts`, `/etc/hostname` and `/etc/resolv.conf` are dropped because the guest writes them for the pod.
  - Fixed on the way (all hosts): a Create that needed an unimplemented feature returned `Unimplemented`, which containerd takes as a missing v3 task API. It then retried and cleaned up over v2 and leaked the shim and UVM. Create now reports it as `FailedPrecondition`.
  - Exit met: on containerd 2.3.9, `crictl runp` (handler `lcow`, `cri/pod-nonet.json`) runs the pause container from the registry image in the UVM, and `create`/`start`/`logs`/`exec`/`stop`/`rm` of unmodified `busybox:1.37` work. The rootfs is the overlay of SCSI-attached `layer.vhd` and the scratch. `stopp`/`rmp` leave no OpenVMM, shim, state dir, socket or active snapshot.
  - Limits until later milestones:
    - Host-network pods need `io.microsoft.cri.skip-pod-networking: "true"`; GCS needs a network namespace otherwise (M5.6 adds networked pods).
    - Containers needed `supplemental_groups_policy: Strict` until D9 was resolved in M5.7.
    - Host bind mounts failed until M5.8 (no Plan9 in OpenVMM).
  - Later: upstream PR to containerd making the lcow snapshotter/differ build on Linux, then drop the proxy.
- [x] **M5.6 Networking.** Done.
  - CRI sets up the pod's Linux network namespace with CNI as usual (`containerd.sh` writes a bridge + host-local + portmap + firewall config, `lcow0`, 10.99.0.0/24, NAT). The Linux network controller carries each CNI interface into the UVM the Kata way:
    1. It creates a tap in the pod's namespace, opened with `IFF_TAP|IFF_NO_PI|IFF_VNET_HDR`, which OpenVMM's tap backend requires.
    2. tc ingress redirects (u32 + mirred) join the tap and the veth in both directions.
    3. The tap fd goes to OpenVMM through its resource-passing protocol (`SCM_RIGHTS` on the VM service socket).
    4. OpenVMM hot-adds a VMBus netvsp NIC (`ModifyResource` `NICConfig`, tap backend `fd_name`) with the veth's MAC.
    5. GCS configures the veth's addresses, gateway routes and the pod's DNS on that NIC (`LCOWNetworkAdapter`), exactly as for an HNS endpoint on Windows.
  - The guest's `hv_netvsc` path and GCS network handling are unchanged.
  - The shim maps CRI's Linux sandbox spec to the Windows shape:
    - `Windows.Network.NetworkNamespace` names the guest namespace, a UUIDv5 of the netns path.
    - The host netns path is cleared, so the pause container gets a new namespace that GCS moves the NIC into.
    - DNS comes from the resolv.conf CRI generated for the pod.
  - Exit met: a pod (`cri/pod.json`) gets its CNI address in the guest; it pings the bridge gateway, resolves names, reaches the internet over HTTP and HTTPS, and the host reaches it. A 64 MiB download from the host takes 0.16 s. Teardown, including after `kill -9` of the shim, leaves no netns, veth, tap, NAT rule, OpenVMM, state dir or shim socket.
  - Limits:
    - OpenVMM cannot hot-remove a tap-backed VMBus NIC (openvmm-gaps 8); NICs go away with the VM.
    - Host-network pods need `io.microsoft.cri.skip-pod-networking`, as on Windows.
    - On hosts with a systemd-resolved stub, pods need `dns_config` (kubelet's `--resolv-conf`).
    - Hosts whose firewall drops input by default need the CNI `firewall` plugin and an input rule for the bridge, which `containerd.sh` adds.
- [x] **M5.7 Conformance.** Done on containerd 2.3.9 and 2.4.4.
  - `containerd.sh critest` runs cri-tools' critest against a handler.
  - Results: critest 1.38.0, `--runtime-handler=lcow`:

    | Run | Passed | Failed | Skipped |
    |---|---|---|---|
    | runc baseline, 2.3.9 (same host) | 118 | 9 | 42 |
    | lcow, 2.3.9 | 87 | 31 | 51 |
    | lcow, 2.4.4 | 89 | 30 | 50 |
    | lcow, 2.3.9, after M5.8 (Plan9, built kernel) | 90 | 28 | 51 |
    | lcow, 2.4.4, after M5.8 | 92 | 27 | 50 |

  - The 9 AppArmor failures are environmental and runc fails them too: the host cannot load the test profiles. The other lcow failures (22 on 2.3.9, 21 on 2.4.4):
    - Inherent to VM isolation: HostPID, HostIpc, HostNetwork (3); mount propagation (3); a non-recursive read-only host mount, since the guest mounts a read-only 9P share read-only as a whole (1); Image Volume, which CRI mounts on the host (3); portforward (2), because CRI dials inside the host netns while the service runs in the guest.
    - Privileged and the privileged seccomp test (2): CRI on a Linux host lists all the host's devices for a privileged container, and the guest cannot find them. Privileged LCOW containers use the `io.microsoft.virtualmachine.lcow.privileged` annotation instead, which this port leaves as it is.
    - Fixed by M5.8: host-path volumes (2), and "adding capability", which runs `brctl addbr` and needed the bridge built into the guest kernel.
    - Existing LCOW gaps, the same on Windows:
      - No OOM events from the guest, so there is no `OOMKilled` reason.
      - DNS `options` are dropped: `LCOWNetworkAdapter` has no field for them.
      - Supplemental groups Merge/Strict: CRI skips `WithAdditionalGIDs` for LCOW. A named non-root user keeps supplementary group 0, because runc gets no `AdditionalGids`; this is not changed here (policy semantics).
      - On 2.3.9 only, pod sandbox metrics lack `container_threads`; the test passes on 2.4.4.
  - Fixed during M5.7:
    - D9: the base runtime spec, which also removed the need for `supplemental_groups_policy: Strict` in test configs.
    - Container stats: on a Linux host CRI decodes only cgroup metrics, so the shim returns the guest's `cgroup1` Metrics and skips VM stats.
    - TTY exec: containerd on Unix always passes a stderr FIFO, so the shim ignores it when a terminal is used.
  - containerd 2.4 pulls CRI images through the transfer service, which unpacks only for snapshotters in its `unpack_config`. `deploy-snapshotter.sh` adds entries for overlayfs (walking differ) and lcow (`lcow-diff`); without them, sandbox creation fails with "no unpack platforms defined". The snapshotter keeps a root per containerd version (`ctrd/v<version>/lcow`), since snapshot keys are unique only within one containerd's metadata; `containerd.sh start` restarts it on the matching root.
  - The M5.5/M5.6 exit tests pass on both versions (busybox, the networked pod, the named user, teardown with nothing left behind).
  - Not done: a Windows LCOW comparison run (M2.7) needs a Windows host.

- [x] **M5.8 Host bind mounts (Plan9).** Done.
  - OpenVMM has no Plan9 server, but the guest needs none from the VMM: GCS dials vsock port 564 and names the share in the 9P attach, and OpenVMM relays that port to a Unix socket. `internal/plan9server` serves the shares from the shim, so `AddPlan9`/`RemovePlan9` work on Linux hosts with no guest change.
  - A router answers the 9P version handshake and hands each connection, by attach name, to that share's helper.
  - Each helper is the shim re-executed, in a private mount namespace (virtiofsd-style). It mounts the share (read-only, or only `AllowedFiles` for single-file shares) under its name on a read-only tmpfs, `nosuid,nodev`, then chroots into it and serves 9P2000.L (`github.com/hugelgupf/p9`, Apache-2.0). A symlink in the share cannot reach host paths. Helpers exit with the shim (stdin EOF and `Pdeathsig`), and their mounts disappear with their namespaces.
  - Linux attaches once per user on the same connection, so the helper serves the share under its own name rather than the router rewriting attach names.
  - The guest kernel needs 9p built in (no modules in the initrd). With no access to the C-ACI kernel source here, `build-kernel.sh` builds the same Azure Linux kernel version from its public source, with the packaged config plus built-in `NET_9P`, `NET_9P_FD`, `9P_FS` and `BRIDGE`. The C-ACI 6.6 config already builds these in.
  - Exit met: `cri/ctr-hostbind.json` lists a read-only directory, reads a single-file mount, is refused a write to the read-only mount, and writes to a writable mount that the host sees. Teardown, including `kill -9` of the shim, leaves no helper, mount or state. 20 consecutive pods (CNI network plus the three bind mounts) ran and tore down in 258 s, leaving no OpenVMM, helper, shim, state directory, netns, veth or tap.
  - CRI's `/etc/hosts`, `/etc/hostname` and `/etc/resolv.conf` mounts are still dropped, for parity with Windows hosts, where CRI does not add them.

Then confidential (M3/M4.4), as a separate step: SNP/IGVM boot through vmservice, `SecurityPolicy` in the sandbox options, and layer integrity. Re-examine the M5 choices (D6 layer format included) against the CCE policy requirements at that point.

**Risks:**
- vmservice completeness or stability on MSHV at the pinned OpenVMM.
- Hot-remove of SCSI disks.
- Plan9 performance: the shim's 9P server (M5.8) is a pure-Go passthrough. Measured from a container: 256 MiB read in 3.1 s (about 80 MB/s), written in 3.6 s, and 1000 small files created in 3.2 s, with the guest's fixed 64 KiB `msize` (as on Windows). That suits configmaps, secrets and logs, not bulk data; virtio-fs is the fallback.
- Per-process vsock stdio listeners.
- Socket path length.
- Stats without vmmem.
- The lcow-v2 shim is still evolving upstream; rebase often.

### M6 — Upstream convergence
- [ ] Linux CI jobs, small reviewable PRs to `microsoft/hcsshim`, cross-platform policy conformance in CI.

### Deferred
Snapshotter, image-preparation pipeline, VM snapshot/restore, live migration, production hardening.

## Open decisions

| ID | Question | Inputs | Decide by |
| --- | --- | --- | --- |
| D1 | VMM for the hcsshim Linux host | **Decided: OpenVMM first**; CHV as baseline/fallback. Revisit only if M1/M2.2/M3.1 show a blocking gap. | Revisit at M3.1 |
| D2 | hvsocket (VMBus) vs virtio-vsock | **Decided: hvsocket** via OpenVMM `--vmbus-vsock-path` (hybrid vsock to Unix sockets). The guest is unchanged and the bridge handshake works (M2.5). Revisit only if a Cloud Hypervisor backend is needed. | Done |
| D3 | Guest kernel | Interim: Azure Linux 3.0 `kernel` (M2.3). For SNP: the C-ACI kernel; needs IGVM/UEFI path. | M3.2 |
| D4 | Where the Linux host code lives (new `internal/` packages in hcsshim vs separate module) | Upstream maintainer feedback | Before M4 PRs |
| D5 | Shim identity on Linux hosts: same `containerd-shim-lcow-v2` service built for Linux (tag such as `linux && lcow`, despite `lcow` meaning Windows-host today) vs a new tag/binary name | **Provisional (M5.3):** shared LCOW files are tagged `(windows && lcow) || linux`, so on Linux they build without a tag (Linux hosts only run LCOW) and `lcow` keeps meaning the Windows-host flavour. Upstream maintainers to confirm; controllers stay shared either way | Before M5.4 PR |
| D6 | Layer format from containerd on Linux hosts | **Chosen (M5.5): lcow format** (tar2ext4 ext4 `layer.vhd`, ext4 scratch), on non-confidential grounds: the shim's `lcow-layer` mount parsing, the SCSI controller and the guest's layer mount and overlay path are reused unchanged; `tar2ext4` is already in hcsshim; and the guest needs nothing new (ext4 is built into the kernel). The upstream erofs snapshotter (Kata uses it) could avoid writing a snapshotter, but needs guest work: `CONFIG_EROFS_FS` is only a module in the Azure Linux kernel and the initrd ships no modules, plus a new mount type through the shim and GCS. The ported snapshotter worked without guest changes; erofs stays an alternative. Confidential implications are out of scope here. | M5.5 |
| D7 | VM config path | **Proposed:** translate the existing `hcsschema.ComputeSystem` from `builder/vm/lcow` into an OpenVMM vmservice request (one meaning for annotations and options) vs a native OpenVMM builder | M5.3 |
| D8 | Which containerd sandboxer drives the shim on Linux hosts | **Chosen: upstream `podsandbox` (default)** for pods with containers: CRI runs a real pause container (from the pause image, through the snapshotter), as the Windows deployment's own sandboxer and C-ACI do, and its task brings up the UVM. The `shim` sandboxer works for the UVM alone but runs no pause container, so the shim would have to build the guest sandbox container itself. The Windows deployment's sandboxer is not upstream. | M5.4 |
| D9 | CRI reads the image rootfs on the host | containerd's CRI temp-mounts the container rootfs on the host for `WithAdditionalGIDs` (default `Merge` supplemental-groups policy) and `WithUser` (a user named by the image or the pod). On Windows hosts it skips both for LCOW: the spec has a `Windows` section, `WithUser` passes the name in `Username` for the guest to resolve, and additional GIDs are not set. On a Linux host the `lcow-layer` mount fails (`ENODEV`). **Resolved (M5.7), no containerd change:** the handlers set `base_runtime_spec` to containerd's default spec plus `"windows": {}`, so CRI builds LCOW-shaped specs as on Windows. Image volumes still mount on the host and fail (M5.7). | Done |

## References

- OpenVMM: https://github.com/microsoft/openvmm ; Kata OpenVMM: https://github.com/kata-containers/kata-containers

## Immediate next actions

1. (Owner, `uvmtester`) M1.2 100-boot option.
2. M5.0 (private containerd) and M5.1 (OpenVMM vmservice spike) can start in parallel; M5.2 next. Go beyond negotiation: send a ModifySettings or Create container request over the bridge (M4.1 groundwork: make `internal/gcs` build on Linux; `internal/cow` and `windows.Errno` in `bridge.go` are the blockers).
3. Feed missing features into uvmtester's `missing-for-hcsshim.md` as they are found.
