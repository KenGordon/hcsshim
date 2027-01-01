# Plan: SEV-SNP confidential pods on Linux / MSHV / OpenVMM

Branch `support-snp` (from `macos-port`). This replaces the placeholder M3 ("Confidential boot") and the confidential half of M4.4 in [PLAN.md](PLAN.md).

**Goal:** a CRI pod whose UVM is an AMD SEV-SNP guest, launched by the Linux shim through OpenVMM on MSHV. HOST_DATA is the SHA-256 of the pod's CCE policy, and the guest enforces that policy exactly as C-ACI does on Hyper-V.

**Out of scope:**
- Attestation. Verifying reports, the VCEK chain or the launch measurement is the relying party's job. Any report the guest reads from `/dev/sev-guest` is taken as good.
- The one attestation-adjacent check that is in scope is the guest's existing one: GCS compares the report's `HOST_DATA` with the digest of the policy it was given (`amdsevsnp.ValidateHostData`, called from `securitypolicy_options.go`).
- The launch measurement is computed and recorded as a build output, but not checked.

**Invariants (unchanged from PLAN.md):**
- The CCE policy schema, fragments, enforcement points and their order do not change.
- Differences are limited to VM launch, kernel config, devices and transport.

## What we found (2027-01-01)

### OpenVMM already does SNP on MSHV

The pinned commit `ea38b80` contains:
- `virt_mshv` SNP partitions: initial support `1858731e4`, plus later fixes up to `8f863cb32`, which handles extended guest requests.
- vmservice `IsolationConfig.snp.host_data`: 32 bytes, becoming `HOST_DATA` at `SNP_LAUNCH_FINISH`.
- `IgvmBoot`, with the `LinuxDirect` personality.
- A ttrpc test, `vmm_tests/.../ttrpc/snp.rs`. It boots an SNP guest over vmservice with:
  - virtio-vsock;
  - a boot-time virtio-blk;
  - a hot-plugged virtio-blk (`AddPcieDevice` / `RemovePcieDevice` on a hot-plug root port);
  - a COM1 socket.

  The guest checks `dmesg` for `SEV: Status: SEV SEV-ES SEV-SNP`.

### Hard constraints of OpenVMM's SNP mode

From `validate_snp_config` in `openvmm_entry/src/lib.rs` and `ttrpc/mod.rs`:
- **IGVM boot only**, with the `LinuxDirect` personality. UEFI, direct kernel boot and VTL2 are rejected.
- **No VMBus.** There is no hvsocket, VMBus SCSI or netvsc. Only virtio devices on PCIe are allowed, plus serial, PIC, PIT, IOAPIC and power management.

  This rules out the *standard* (VMBus) guest that the non-confidential Linux and macOS ports use. The SNP UVM must be the **virtio guest** (`virtioguest` tag, macOS PLAN D-M8). That is the same device model as Cloud Hypervisor on MSHV/KVM, which is the symmetry the macOS PLAN's host/VMM table predicted.
- No huge pages.
- SMBIOS overrides are not supported with IGVM.

### The IGVM format OpenVMM expects

- OpenVMM's IGVM comes from `igvmfilegen` using a `snp-linux-direct*.toml` manifest (`vm/loader/manifests/`). It contains a small measured `snp_bootshim`, the kernel, the initrd and the command line.
- At launch the shim reads an unmeasured device tree from OpenVMM, builds the ACPI tables, and boots Linux **through the kernel's EFI stub**.
- Kernel requirements:
  - `CONFIG_EFI_STUB` is required.
  - `CONFIG_UNACCEPTED_MEMORY` (Linux 6.5 and later) is only needed for *lazy* memory acceptance. The manifest's `memory_acceptance = "eager"` makes the shim accept all RAM first, which a 6.1 kernel can use at the cost of slower boots for large VMs.
- Default SNP policy is `0x30000`; the debug variant is `0xb0000`. The C-bit is 51. The image measures at least 160 MiB of RAM.

### The C-ACI kernel as built today

The internal C-ACI reproducible build, kernel target: the internal kernel repository's ACI 6.1 branch, built with `cp linux.config .config && make`.
- Linux **6.1.10**.
- Has: `AMD_MEM_ENCRYPT(_ACTIVE_BY_DEFAULT)`, `SEV_GUEST`, `X86_X2APIC`, `SWIOTLB`, `DM_VERITY`, `DM_CRYPT`, `OVERLAY_FS`, `EXT4_FS`, `BRIDGE`, built-in 9P, `VIRTIO_FS`, `PCI`, `PCIEPORTBUS`, and the Hyper-V drivers (`HYPERV_VSOCKETS`, `HYPERV_STORAGE`, `HYPERV_NET`).
- Lacks, for this path:
  - `EFI`/`EFI_STUB`: the C-ACI IGVM uses `igvmfile.py`'s own zero-page boot;
  - `PCI_MSI`, `HOTPLUG_PCI` and `HOTPLUG_PCI_PCIE`;
  - `VIRTIO_PCI`, `VIRTIO_BLK`, `VIRTIO_NET` and `VIRTIO_VSOCKETS`;
  - `UNACCEPTED_MEMORY`, which needs 6.5 or later.
- **Decided:** the 6.1 kernel is used for testing now. The move to the 6.18 ACI kernel (PLAN.md M2.3, D3) happens later. The config fragment carries over, and 6.18 allows lazy memory acceptance.

### Why the C-ACI IGVM can't be reused as is

- The C-ACI image is built by the closed `igvmfile.py` for the Hyper-V loader and wrapped in a VMGS.
- Its kernel only has VMBus drivers, so under OpenVMM SNP it would find no disks and no vsock.
- The launch measurement will therefore differ from the Windows-hosted C-ACI one. That is acceptable: the measurement is the relying party's concern, and this plan only records it (S2).

### What hcsshim already has

- **Guest, in the `virtioguest` tag:**
  - `cmd/gcs/platform_virtio.go`;
  - `internal/guest/storage/scsi/scsi_virtio.go`, with a (controller, LUN) table and a disk-backend seam. Only the `share` backend (VZ) exists; a `blk` backend (virtio-blk found by serial) was planned for Cloud Hypervisor.
  - NIC lookup and time sync have no virtio variants yet (macOS PLAN, V3).
- **Guest SNP:**
  - `pkg/amdsevsnp/report_linux.go` uses the generic `/dev/sev-guest` ioctl, with no hypervisor dependency;
  - `ValidateHostData` runs when the policy is set.
- **Host:**
  - `internal/builder/vm/lcow/confidential.go` already computes the policy digest. Today it base64-encodes it into the HCS `LaunchData` and sets up a VMGS and the verity rootfs.
  - `internal/openvmm/config.go` (`ConfigFromHCS`) rejects isolation and guest state.
  - The vsock plumbing assumes hvsocket paths (`<prefix>_<service GUID>`). OpenVMM virtio-vsock uses `<prefix>_<port>` in decimal.
- **Build:**
  - `Makefile.bootfiles` builds `rootfs-verity.vhd` (ext4 with its hash tree appended) and the `dm-mod.create=` command line. `ROOTFS_DEVICE` is `/dev/sda` today.

## Shape of the solution

```
containerd (CRI) ── shim (Linux) ── internal/openvmm ── openvmm --rpc (MSHV, SNP partition)
                     │  policy → sha256 → IsolationConfig.snp.host_data
                     │  IgvmBoot{uvm-snp.igvm, LinuxDirect}, disable_vmbus
                     │  PCIe: virtio-vsock, virtio-blk rootfs (boot),
                     │        N hot-plug ports for layers/scratch (virtio-blk, serial = slot),
                     │        M hot-plug ports for NICs (virtio-net, tap fd)
                     └─ gcs bridge over virtio-vsock (<prefix>_1073741824)

IGVM (measured): snp_bootshim + bzImage (C-ACI config + virtio/EFI fragment)
                 + SNP initrd + cmdline (dm-verity root on /dev/vda, verity hash)
Rootfs: rootfs-verity.vhd on the boot virtio-blk (integrity via the measured root hash)
Guest: GCS built with `rego virtioguest`, disk backend "blk"
```

## Milestones

Each milestone has an exit test on the Linux L1 (`Standard_DC8as_cc_v6`, an SNP-capable, confidential-child SKU). Scripts are driven from the Mac and the VM stays disposable (same rules as PLAN.md). Don't claim a host run that didn't happen.

### S0: Prove SNP launch on the L1 with OpenVMM's own artifacts

Prove the host works before building anything of ours.
- Check that MSHV creates SNP partitions: `virt_mshv::is_snp_available()`, through a small probe or the CLI error path.
- Run OpenVMM's `linux_direct_x64[snp]` test, or reproduce it by hand:
  - build `igvmfilegen`, `snp_bootshim` and the `snp-linux-direct.toml` image with the `openvmm-deps` SNP kernel and test initrd;
  - boot it with `openvmm --hypervisor mshv --isolation snp --igvm firmware=…,personality=linux-direct`, once with COM1 and once over vmservice.
- Build from the pinned `ea38b80` plus our `openvmm-patches/` (the SCSI-controller patch doesn't apply to SNP, but the same binary must serve both).
- **Exit:** `SEV-SNP` is active in the guest's `dmesg`, and `/dev/sev-guest` exists.
- **If MSHV refuses:** record the L1 facts (SKU, security type, MSHV version) and stop. Revisit D1 against Cloud Hypervisor's `sev_snp` on MSHV, which needs the same virtio guest.

### S1: The SNP guest kernel

- **Source:** the C-ACI kernel recipe. Clone the internal kernel repository on the Mac, because credentials stay local, and push a copy to the L1. This is the M2.4 follow-up in PLAN.md.
  - Use the ACI 6.1 branch that the reproducible build pins (D-S2). 6.18 comes later.
  - Add `flex bison bc elfutils-libelf-devel openssl-devel` to `setup-host.sh`.
- **Config:** `linux.config`, unchanged, plus a checked-in fragment `hack/linux-port/kernel/snp-openvmm.config` applied with `scripts/kconfig/merge_config.sh`. The fragment turns on:
  - `EFI`, `EFI_STUB`;
  - `PCI_MSI`, `HOTPLUG_PCI`, `HOTPLUG_PCI_PCIE`;
  - `VIRTIO_PCI`, `VIRTIO_BLK`, `VIRTIO_NET`, `VIRTIO_VSOCKETS` (Linux uses one guest-to-host vsock transport; with both built in, virtio wins over `hv_sock`, as seen on macOS);
  - optionally `VIRTIO_CONSOLE`;
  - `UNACCEPTED_MEMORY`, where the kernel has it (6.5 and later).
- The Hyper-V drivers stay built in, so the config stays a small delta from C-ACI's; with no VMBus offered they find nothing. Risk: the Hyper-V isolated-VM code, which sees Hyper-V CPUID leaves under SNP, could wait for VMBus at boot (see Risks).
- `build-kernel.sh` gains `LP_KERNEL_FLAVOR=snp`. Its output is a bzImage with an EFI stub.
- **Fallback if the internal source can't be used:** the same fragment on the Azure Linux 3.0 public kernel source that `build-kernel.sh` already builds (6.6, which has `UNACCEPTED_MEMORY`).
- **Exit:** the S0 image rebuilt with this kernel boots with SNP active and `/dev/sev-guest` present.

### S2: The SNP UVM image (IGVM + verity rootfs)

- Build the guest with `GO_BUILD_TAGS="rego virtioguest"` and `USR_MERGED_ROOTFS=1`, with the Azure Linux 3.0 base, as today.
- Build `rootfs-verity.vhd` with `Makefile.bootfiles`, with `ROOTFS_DEVICE=/dev/vda` (the only disk present at boot), and the `dm-mod.create=` command line.
- Add `hack/linux-port/igvm/hcsshim-snp.toml`, an `igvmfilegen` manifest derived from `snp-linux-direct.toml`:
  - the S1 kernel, the SNP initrd, and `init=/startup.sh` plus the verity command line;
  - `memory_acceptance`: `eager` on 6.1, `lazy` where available;
  - policy `0x30000`, with a separate debug image at `0xb0000`;
  - measured RAM large enough for the guest.
- Build `igvmfilegen` and `snp_bootshim` from the pinned OpenVMM.
- The output, `out/uvm-snp.igvm`, is pod-independent. The only per-pod input is HOST_DATA.
- Record the launch digest the IGVM implies, computed by the build, as a reference value. Don't verify it.
- Keep a bring-up variant with the whole rootfs in the measured initrd and no verity disk, like `simple.vmgs`.
- **Exit:** `boot-openvmm.sh LP_SNP=1` boots `uvm-snp.igvm` plus the verity disk over vmservice. The guest reaches `/startup.sh`. GCS connects over virtio-vsock to `gcsprobe`, which needs the S3 vsock naming. `snp-report` in the guest prints a report whose `HOST_DATA` equals what the host passed.

### S3: Host, the virtio transport in `internal/openvmm`

- `ConfigFromHCS` accepts `IsolationType: "SecureNestedPaging"` and emits:
  - `IsolationConfig.snp{host_data}`: the raw 32-byte digest, decoded from `LaunchData`;
  - `IgvmBoot{igvm_path, LinuxDirect}` and `disable_vmbus: true`;
  - a PCIe root complex with a virtio-vsock port, a boot virtio-blk for the verity rootfs, N hot-plug ports for disks and M for NICs (see D-S5);
  - COM1 only in debug builds.

  It keeps rejecting whatever SNP can't honour: VPMem, vPCI, VMBus NICs, and Plan9 if policy needs it off.
- **vsock:** a virtio flavour of `UtilityVM.ListenHvsock` maps a service GUID back to its port and listens on `<prefix>_<decimal port>`. That covers the bridge `0x40000000`, entropy 1, log 109, per-process stdio and Plan9 564. `gcs.VsockServiceID` already has the port-to-GUID mapping; add its inverse.
- **Disks:**
  - `AddSCSIDisk` and `RemoveSCSIDisk` become `AddPcieDevice` / `RemovePcieDevice` of a read-only or writable virtio-blk on a free hot-plug port.
  - The virtio serial encodes the (controller, LUN) slot, so GCS's SCSI requests and the policy's view of them are unchanged.
  - Record a new `openvmm-gaps.md` item if a port's device can't be replaced after removal.
- **NICs:** `AddPcieDevice` of a `VirtioNet` with the existing tap fd (`TapBackend.fd_name`) and the veth's MAC. The tap and tc plumbing (M5.6) is unchanged.
- **Builder** (`builder/vm/lcow/confidential.go`): on non-Windows hosts, use an IGVM file instead of the VMGS (new annotation `io.microsoft.virtualmachine.lcow.igvm-file`, default `uvm-snp.igvm` in the boot files path). Keep the HCS `GuestState` path for Windows only.
- **Unit tests:** the `ConfigFromHCS` translation for SNP, and the vsock GUID-to-port round trip.
- **Exit:** `gcsprobe -vmmanager LP_SNP=1` boots through `vmmanager` and runs the busybox container test in the SNP UVM, with layers as hot-plugged virtio-blk.

### S4: Guest, virtio pieces under `virtioguest`

- **`scsi_virtio_blk.go`:** the `blk` disk backend. It finds `/dev/vdX` by the serial (`/sys/block/vd*/serial`), rescans on hot-plug, and waits for the device to leave on unplug. `-virtio-disks blk` is selected from the IGVM command line.
- **NIC lookup by MAC** (`network.InstanceIDToName`, virtioguest variant; macOS V3): the host puts the veth MAC on the virtio-net device, and the guest matches it.
- **Time sync:** stays disabled; there is no Hyper-V IC.
- **`init.c`:** don't treat absent `hv_*` modules as fatal (they're built in or unneeded).
- **Tests:** `go test` with and without `virtioguest`, as root, as on macOS.
- **Exit:** the S3 exit test passes with `-virtio-disks blk`, and the layer mount goes through `ReadVeritySuperBlock`, then policy, then dm-verity, then mount, exactly as on Hyper-V.

### S5: Shim and CRI end to end, with policy

- A pod with the `io.microsoft.virtualmachine.lcow.securitypolicy` annotation (and the SNP isolation annotation as on Windows):
  1. the builder computes the digest;
  2. `host_data` is set at launch;
  3. GCS receives the same policy and `ValidateHostData` passes;
  4. containers start only as the policy allows.
- The layers come from the lcow snapshotter with dm-verity hash trees, as C-ACI expects (re-examine D6 here: the policy's layer hashes must match what the snapshotter produces).
- **Negative test, the one attestation-adjacent check:** launch with `host_data` for policy A and send policy B. GCS must refuse to set the policy, so the pod fails to start. Nothing else about the report is checked.
- **Exit:**
  - `crictl runp`, `create`, `start`, `exec` and `logs` with an allow-all policy and with a restrictive one (a denied container is refused);
  - the negative HOST_DATA test;
  - teardown leaves no OpenVMM process, shim, state directory or snapshot.

### S6: Conformance and policy parity

- Run the critest subset with an allow-all policy in SNP mode. Compare with the non-confidential Linux run (M5.7); differences must be explained by SNP (no VMBus, no serial, etc.).
- M4.4: feed the same CCE policies and fragments through the Windows-hosted (HCS) and Linux SNP guests, and compare allow/deny decisions. This needs the Windows host; mark it `not_run` until then.
- Record boot time (eager acceptance versus lazy) and the cost of hot-plugging disks.

### S7: Upstream and docs

- **OpenVMM asks and patches:**
  - anything missing from S0–S5 (for example, more hot-plug ports, or a removal race);
  - a long-term **VMBus for SNP guests**, which would let the standard guest run confidential. Ask only if the virtio guest proves costly.
- **hcsshim:** the virtio host transport, the `blk` backend, and the SNP builder path as separate PRs.
- **Docs:** README, ExecutiveSummary, and PLAN.md's M3 marked as done here.

## Decisions

| ID | Question | Options | Proposed |
| --- | --- | --- | --- |
| D-S1 | IGVM generator | (a) OpenVMM `igvmfilegen` + `snp_bootshim` (open source, what OpenVMM tests). (b) C-ACI's `igvmfile.py` (closed, zero-page boot, Hyper-V loader assumptions). | **(a).** (b) would also need OpenVMM to accept a foreign VMSA/boot layout, and its kernel has no virtio. |
| D-S2 | Kernel base | (a) C-ACI 6.1 + `snp-openvmm.config` fragment, eager acceptance. (b) The ACI 6.18 kernel + the same fragment, lazy acceptance. (c) Azure Linux public source (fallback). | **Decided: (a) for testing now**; (b) later. |
| D-S3 | Rootfs integrity | (a) `rootfs-verity.vhd` on the boot virtio-blk, root hash in the measured command line (C-ACI's scheme). (b) Everything in the measured initrd. | **(a)**; (b) only for bring-up. |
| D-S4 | Guest device model | Forced by OpenVMM SNP: **virtio guest** (`virtioguest`). The standard VMBus guest stays for non-confidential. | Forced. |
| D-S5 | Disk hot-plug capacity | Hot-plug PCIe root ports are fixed at CreateVM. (a) A fixed N (e.g. 64) from an annotation. (b) Several root complexes or switches. | **(a)** to start. Measure the cost of idle ports. |
| D-S6 | Hyper-V code in the SNP kernel | (a) Keep `CONFIG_HYPERV=y` (small delta from C-ACI). (b) Turn it off in the fragment. | **(a)** unless S1 shows a VMBus wait at boot. |
| D-M9 link | VMM abstraction (macOS PLAN) | SNP confirms the split between device model (VMBus or virtio) and VMM adaptor. Note for the D-M9 review. | Record only. |

## Risks

- **MSHV on the L1 may not create SNP partitions** (SKU or security type, MSHV version). S0 finds out first.
- **The Hyper-V isolated-VM code in the guest kernel.** Under SNP, OpenVMM exposes the Hyper-V CPUID leaves, including the isolation configuration. A kernel with `CONFIG_HYPERV` may take the isolated-VM path and wait for VMBus. Mitigation: D-S6 (b).
- **Virtio DMA under SNP** needs bounce buffers (`SWIOTLB`, already on). Large-layer I/O may be slower than on Hyper-V; measure in S6.
- **Hot-plug removal and reuse of a port** in SNP mode is only lightly tested upstream (one hot-plug port in the ttrpc test).
- **Eager acceptance on 6.1** makes boot time grow with RAM. This is acceptable for testing. S6 measures it, and the later move to 6.18 (D-S2 (b)) fixes it.
- **Kernel source access:** the internal repository is cloned on the Mac only. The public Azure Linux fallback keeps the work moving.
- **Measurement drift:** any change to the kernel, initrd, command line or bootshim changes the launch digest. The build records it; checking it is the relying party's job.
