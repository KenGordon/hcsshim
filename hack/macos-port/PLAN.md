# Working plan: macOS-hosted hcsshim (Linux containers in Virtualization.framework UVMs)

Plan for the `macos-port` branch, which starts from `linux-port` at `123ab2a`. **Draft for review; no code has been written yet.**

## Goal and invariants

Run Linux containers on an Apple silicon Mac with the same scheme as the Windows (HCS) and Linux (OpenVMM/MSHV) hosts:
- unmodified upstream **containerd** with its CRI plugin, driven by the usual **crictl**/critest;
- **`containerd-shim-lcow-v2`**, written in **Go** and built for macOS;
- one **utility VM (UVM) per pod**, running the hcsshim guest (`/init`, GCS, runc).

The VMM is Apple's **Virtualization.framework (VZ)**, the framework uvmtester's `macos-vz` backend uses. As OpenVMM does on Linux, VZ runs in a **separate helper process**: `vzvmm`, a small Swift program that the shim starts and controls over a ttrpc VM service API. The shim itself stays pure Go with no cgo (D-M1).

- **Linux containers only.** Guests and images are `linux/arm64`; there is no WCOW and no macOS-container support.
- **Reuse before writing.** The shim's controllers, `internal/gcs`, the CRI spec handling (D9: `base_runtime_spec` with `"windows": {}`) and the lcow snapshotter stay as they are where possible. macOS-specific code sits below the same interfaces the Linux port implemented: `vmmanager`, `guestmanager`, the network controller and the mount controllers.
- **The macOS guest may differ.** The kernel and GCS for macOS UVMs may be their own builds where that simplifies the port: a virtio-only kernel config, and GCS with virtio device discovery in place of VMBus. What stays the same is the GCS **bridge protocol** and the host-side contract (resource types and `guestrequest`/`guestresource` messages), so the shim's controllers and `internal/gcs` keep working unchanged. Proposed mechanism: same source tree, with macOS-guest code behind a GCS build tag so the Hyper-V guest binary is untouched (D-M8). The CCE policy schema and semantics still don't change, but parity with the C-ACI guest isn't a goal on macOS.
- **Non-confidential first.** VZ has no SNP/TDX, so attested C-ACI confidential mode can't be offered on macOS today. The guest still runs the same policy enforcement points in the same order as on Hyper-V (see [the disk scheme](#disk-scheme-virtio-fs-files-as-virtual-scsi-disks)), so confidential support can be added later without restructuring. Security policy passes through unchanged (open-door by default).
- **No UVM abstraction refactor here** (see [Subsequent work](#subsequent-work-out-of-scope)). macOS gets a third backend beside HCS and OpenVMM, and duplication is accepted and tracked.
- **Development model:**
  - Everything host-side runs natively on the developer's Mac. The current dev machine is an M2 Max with 64 GB on macOS 27.3, with Go 1.27.5 and Xcode.
  - Guest artefacts are built **locally on the Mac** (D-M7). The Go parts (`gcs`, `gcstools`, hooks) cross-compile natively (`GOOS=linux GOARCH=arm64`). The parts that need a Linux toolchain run in a disposable local Linux container under **Apple's `container`** (native arm64 Linux containers in lightweight VMs on macOS 26+):
    - the static C binaries `init` and `vsockexec`;
    - the guest kernel;
    - the root filesystem.

    Docker and Podman are installed but not used. Sources go in read-only, outputs come back to `out/macos-port/`, and nothing is edited inside the container.

## Alignment with Windows and Linux hosts

| Concern | Windows (HCS, upstream) | Linux (`linux-port`, done) | macOS (this plan) |
|---|---|---|---|
| VMM / API | HCS (`hcsschema`) | OpenVMM process, ttrpc VM service (`vmservice.proto`), on `/dev/mshv` | **`vzvmm` helper process** (Swift, VZ), ttrpc VM service using a subset of the same `vmservice.proto` (D-M1, D-M9) |
| VM config | HCS document from `builder/vm/lcow` | same document translated to OpenVMM (D7) | same document translated to `VZVirtualMachineConfiguration` |
| Guest | C-ACI / LCOW guest | same guest, unchanged | **macOS guest build**: same GCS source with virtio discovery behind a build tag, virtio-only arm64 kernel (D-M8) |
| Guest arch | amd64 (arm64 partial) | amd64 | **arm64** |
| Host↔guest transport | Hyper-V sockets | hybrid vsock (Hyper-V sockets relayed to Unix sockets) | **virtio-vsock** (`VZVirtioSocketDevice`), which `vzvmm` relays to Unix sockets with **OpenVMM's hybrid-vsock conventions** (`<path>_<port>` listeners, `CONNECT <port>` for host-initiated connections). The shim's Linux-host vsock code is reused, with the same ports and bridge protocol (`AF_VSOCK` in the guest) |
| Layers / scratch | SCSI hot-add of `layer.vhd` / `sandbox.vhdx` | SCSI hot-add over VMBus | **files on virtio-fs, as virtual SCSI disks**: hot-add and hot-remove mean adding or removing a hard link in a share, then the guest attaches a loop device. The host SCSI controller, the `MappedVirtualDisk`/`SCSIDevice` messages and the guest's verity and policy path are reused unchanged (D-M2) |
| Pod NIC | HNS endpoint → VMBus NIC | CNI veth → tap → VMBus NIC | **no netns/CNI on darwin** → D-M3 |
| Host bind mounts | Plan9 (HCS) | Plan9 served by the shim | **virtio-fs** (`VZVirtioFileSystemDevice`, share changed at run time by `vzvmm`) |
| Guest device discovery | VMBus instance IDs | VMBus instance IDs | **virtio** in the macOS GCS build: (controller, LUN) → file on the disk share → loop device; NIC by MAC |
| containerd | Windows build | upstream static release | upstream 2.4.x built for darwin (Homebrew has 2.4.4; or a pinned source build) |
| Snapshotter | `windows-lcow` | `lcow` proxy plugin (ext4 `layer.vhd`) | same `lcow` proxy plugin built for darwin, keeping snapshots on the same APFS volume as the VM state so hard links work (D-M5) |
| Guest artefact build | Windows build pipeline | remote Azure Linux L1 | **local**: Go cross-compile plus Apple `container` for C, kernel and rootfs (D-M7) |
| Sandboxer | Windows deployment sandboxer | `podsandbox` (D8) | `podsandbox` |
| Confidential | SNP (C-ACI) | planned (M3) | n/a |

### Host, VMM and guest device model

The device model the VMM presents to the guest decides which guest build is needed. The host operating system does not.

| Host OS | Hypervisor | VMM | Device model presented to the guest | Guest build | How layer and scratch disks arrive | Status |
|---|---|---|---|---|---|---|
| Windows | Hyper-V | HCS | **VMBus** (storvsc SCSI, netvsc, Hyper-V sockets) | Standard LCOW guest | VMBus SCSI hot-add | Production (ContainerPlat / AKS) |
| Windows | Hyper-V (WHP) | OpenVMM | **VMBus** (emulated by OpenVMM) | Standard | VMBus SCSI hot-add | Possible, not pursued |
| Linux | MSHV | OpenVMM | **VMBus** (emulated) | Standard, unchanged | VMBus SCSI hot-add (patched OpenVMM controllers) | **Done:** `linux-port`, M5.0–M5.8 |
| Linux | KVM | OpenVMM | **VMBus** (emulated) | Standard, unchanged | VMBus SCSI hot-add | Likely just works; untested |
| Linux | MSHV or KVM | Cloud Hypervisor | **virtio** (virtio-blk, virtio-net, virtio-fs, vsock) | virtio guest (`virtioguest`, with a `blk` disk backend) | virtio-blk hot-plug, found by serial | Analysed (see [Subsequent work](#subsequent-work-out-of-scope)) |
| Linux | KVM | QEMU / Firecracker / others | **virtio** | virtio guest | virtio-blk hot-plug (QEMU); Firecracker has none | Not considered |
| macOS | Hypervisor.framework | **VZ via `vzvmm`** | **virtio** (no block hot-plug) | **`virtioguest`** (`share` disk backend: virtio-fs and loop) | Files hard-linked into a virtio-fs share, then loop devices (D-M2) | **In progress:** this plan |
| macOS | Hypervisor.framework | OpenVMM (HVF backend, arm64) | **VMBus** (emulated) | Standard, unchanged | VMBus SCSI hot-add | Works: boot, SCSI hot-plug and a container (D-M10, tested) |

- **VMBus guests run unchanged.** HCS, and OpenVMM on any hypervisor, present VMBus, so the standard guest and C-ACI policy semantics carry over as they are.
- **virtio hosts need the non-VMBus guest.** For VZ and Cloud Hypervisor that means the device-discovery seam, NIC lookup by MAC, virtio-fs mounts and time sync. Only the disk backend differs.
- **The verity, policy and dm-crypt path is shared by every row.**
- **Time sync:** the Hyper-V clock works on any VMBus host and `ptp_kvm` works on KVM. Neither exists on VZ.

**Symmetry for the later refactor.** The table has two independent axes:
1. the **host VMM adaptor** (HCS, OpenVMM, `vzvmm`/VZ, Cloud Hypervisor), which handles lifecycle, transport naming, and NIC, disk and share plumbing;
2. the **guest device model** (VMBus, or virtio with a per-VMM disk backend).

Today these are tangled: build tags mix host OS and VMM, and the guest tag is named after one VMM. The refactor (see [Subsequent work](#subsequent-work-out-of-scope)) can split them into an hcsshim-owned VMM interface with one adaptor per VMM, plus a small guest device-model layer. Each VMM would declare which guest model it needs, and any VMM that presents the same model would reuse that guest build. Rows that share a column then share code by construction: OpenVMM on any host with HCS for the guest, and Cloud Hypervisor with VZ for the guest. This plan doesn't do that; it only avoids making the split harder.

## What uvmtester `macos-vz` gives us

`macos-vz/` is a **Swift** CLI that is uvmtester's reference for VZ usage. This plan reuses its knowledge, configs and the harness itself, and its sources are the **starting point for `vzvmm`**, which is also Swift:
- arm64 direct boot with `VZLinuxBootLoader` (kernel, initrd, command line) and a virtio console;
- **raw** disk images on virtio-blk, fixed at boot;
- `VZVirtioSocketDevice` listeners on guest ports: readiness, text streams such as `STAGE` lines on 2056, and `--vsock-forward PORT=/path.sock` to an operator's Unix socket;
- run-and-hold and bounded shutdown (`requestStop` falling back to `stop`);
- signing with the `com.apple.security.virtualization` entitlement.

`--vsock-forward` lets this plan prove the GCS bridge with the existing `gcsprobe` (built for darwin) before any hcsshim VM code exists. This mirrors how M2 used uvmtester on Linux. Gaps found go into uvmtester's `missing-for-hcsshim.md`.

## Key technical facts that shape the work

1. **VZ storage is fixed at boot, but virtio-fs share contents are not.** virtio-blk devices cannot be hot-added or removed, while files inside a shared directory can be added and removed at any time. hcsshim hot-adds every container's layers and scratch to a UVM that is already running, so the port uses **files on virtio-fs** for disks (D-M2, [disk scheme](#disk-scheme-virtio-fs-files-as-virtual-scsi-disks)). The other run-time options are USB mass-storage hot-plug and NBD attachments. They were considered and rejected: neither keeps the host SCSI code or the guest path unchanged, and USB is slow.
2. **The guest finds disks and NICs through VMBus.** Disks are found by SCSI controller GUID under `/sys/bus/vmbus/devices` (`internal/guest/storage/scsi`), NICs by VMBus instance ID (`internal/guest/network.InstanceIDToName`). Neither exists under VZ. Because the macOS guest may be its own build (D-M8), its GCS implements those two lookups differently:
   - disks: (controller, LUN) → a file on the disk share → loop device;
   - NICs: by MAC address.

   None of this has to keep working on Hyper-V.
3. **Kernel arguments assume Hyper-V.** `builder/vm/lcow` adds `initcall_blacklist=virtio_vsock_init` and `pci=off`. VZ's virtio devices are PCI and vsock is virtio, so the macOS UVM gets its own argument set without both. GCS time sync needs the Hyper-V PTP clock, so the macOS GCS build drops time sync, which also matches what the OpenVMM workaround does (`openvmm-gaps.md` item 4). The VM's clock comes from VZ's RTC.
4. **CRI on darwin compiles but has no networking, and pulls only darwin images.** In containerd 2.4.4 (verified in MAC0):
   - `hostNetwork()` returns true for **every** pod on darwin ("No CNI on Darwin yet"). No netns is created and no CNI runs, so every pod reaches the shim as if it were host-network, and CRI reports no pod IP. The shim must own pod networking (D-M3 (a)).
   - CRI image pulls always use the host platform (`platforms.DefaultSpec()`, darwin), in both the transfer-service and the local pull path. `runtime_platforms` maps a handler only to a snapshotter; its platform field is ignored. Linux images are therefore pulled with `ctr --platform linux/arm64` (`containerd.sh pull`), and CRI then uses the local image.
   - The darwin defaults expect an erofs snapshotter and differ (`mkfs.erofs`). The private config sets native/walking until the lcow snapshotter is deployed.
   - Sockets must be owned by the user (`[grpc]`/`[ttrpc]` `uid`/`gid`), or containerd fails to `chown` them.
   - `setupSandboxFiles` is a no-op (GCS already writes hosts, hostname and resolv.conf).

   crictl and critest ship darwin/arm64 binaries.
5. **Prior art on macOS:**
   - `containerd/nerdbox`: a containerd shim that runs containers in libkrun microVMs, with erofs layers and virtio-fs, and containerd outside the VM;
   - Apple's `container`/Containerization: Swift, one VM per container, on VZ;
   - Lima/vfkit: Go on VZ through Code-Hex/vz.

   We borrow ideas (erofs on darwin, virtio-fs, vmnet) but keep hcsshim's shim, GCS and guest so the three hosts stay aligned.
6. **VZ from Go means cgo, so the shim doesn't link VZ.** VZ is an Objective-C/Swift framework, and even `Code-Hex/vz` v4.0.0 (2026-12-06, mostly purego bindings) still needs cgo for an Objective-C bridge. Any binary that calls VZ must also be code-signed with `com.apple.security.virtualization`. With a helper process:
   - the shim stays `CGO_ENABLED=0` Go and needs no signing;
   - only `vzvmm` is signed;
   - a VZ crash or hang takes down the helper, not the shim, which then tears down cleanly, as it does when OpenVMM dies on Linux.

   Code-Hex/vz v4 remains a useful map of which VZ APIs can change a running VM, and when they appeared:
   - shares and network attachments;
   - `vmnet` networks with DHCP reservations and port forwarding (macOS 26+);
   - NBD disk serving;
   - custom virtio devices (macOS 27).

   `vzvmm` calls those APIs directly from Swift.

## Disk scheme: virtio-fs files as virtual SCSI disks

### What the guest does today when a SCSI disk is added

The guest never reacts to a disk appearing by itself. On Windows and on the Linux port, each disk is driven by host messages, and **all guest-side work happens in the `MappedVirtualDisk` modify handler**. The host controller is `internal/controller/device/scsi`; the guest handler is `hcsv2.(*Host).modifyMappedVirtualDisk` in `internal/guest/runtime/hcsv2/uvm.go`, which calls `internal/guest/storage/scsi`.

**Add:**
1. **Host** attaches the disk to the VM at (controller, LUN): HCS, or OpenVMM `AddSCSIDisk`.
2. **Host** sends `MappedVirtualDisk` **Add** (`LCOWMappedVirtualDisk`: Controller, Lun, Partition, MountPath, ReadOnly, Encrypted, BlockDev, Options, EnsureFilesystem, Filesystem).
3. **Guest** `scsi.GetDevicePath(controller, lun, partition)` finds the block device and waits or rescans until it appears.
4. **Guest**, if read-only and a policy is set: `verity.ReadVeritySuperBlock(devPath)` reads the **dm-verity** superblock and root digest from the device. The ext4 check follows.
5. **Guest** runs policy enforcement inside `PolicyEnforcer.WithMetadataRollback`:
   - mount options are checked;
   - **`EnforceDeviceMountPolicy(mountPath, rootDigest)`** for read-only layers, `EnforceRWDeviceMountPolicy` for scratch, `EnforceMountBlockDevicePolicy` for block devices;
   - `hostMounts.AddRO/RWDevice` is called.
6. **Guest** `scsi.Mount`:
   - **dm-verity** target created from the verity info (`createVerityTarget`), or **dm-crypt** for encrypted scratch;
   - `mkfs` if `EnsureFilesystem` is set;
   - mount (`ro,noload` for layers).
7. **Host** sends `CombinedLayers` Add, and the guest mounts the overlay, with its own policy check.

**Remove:**
1. **Host** sends `MappedVirtualDisk` **Remove**.
2. **Guest** runs `EnforceDeviceUnmountPolicy` / `EnforceRWDeviceUnmountPolicy` and `hostMounts` removal.
3. **Guest** `scsi.Unmount` unmounts and removes the verity or crypt devices.
4. **Host** sends `SCSIDevice` **Remove**.
5. **Guest** `scsi.UnplugDevice` deletes the device.
6. **Host** detaches the disk.

**Conclusion: no separate "device added" trigger is needed.** The modify message already runs the full path: wait for the device, read verity, enforce policy, set up dm-verity or dm-crypt, mount. The only Hyper-V-specific step is resolving the device in step 3 (and deleting it in Remove step 5). The macOS guest replaces just those two functions, so verity handling and every policy enforcement point run at exactly the same place in the sequence as on Hyper-V.

### macOS equivalent

**At VM creation**, `vzvmm` gives the UVM two virtio-fs devices with fixed tags, each sharing a per-VM directory under the shim's state directory:
- `hcs-ro`: shared **read-only** (`VZSharedDirectory(readOnly: true)`), for layers;
- `hcs-rw`: read-write, for scratch disks.

The macOS GCS build mounts them at `/run/vz/disks/ro` and `/run/vz/disks/rw` when it starts, before it serves the bridge.

**Hot-add (host):** `uvm_darwin.go` implements `AddSCSIDisk(attachment, controller, lun)` by creating a **hard link** to the snapshot's `layer.vhd` or `sandbox.vhd` named `c<controller>_l<lun>` in `ro/` or `rw/`, chosen by the attachment's read-only flag. Then:
- no VZ call is needed;
- the existing SCSI controller does slot allocation and reference counting, and sends the unchanged `MappedVirtualDisk` / `CombinedLayers` messages;
- hard links rather than clones are required so writes to scratch land in the snapshot's file, which means snapshots and VM state must be on the same APFS volume.

**Hot-add (guest, macOS GCS build):** `getDevicePath(controller, lun, partition)` does the following:
- waits, with the same timeout and retry as the SCSI rescan, for `/run/vz/disks/{ro,rw}/c<controller>_l<lun>` to appear (virtio-fs lookups go to the host, so a new name becomes visible);
- attaches a **loop device**: `LOOP_CONFIGURE` with `LO_FLAGS_READ_ONLY` for `ro`, and `LO_FLAGS_DIRECT_IO` to avoid double caching;
- returns `/dev/loopN`, keeping a (controller, LUN) → loop table so repeated lookups return the same device.

Partitions are rejected; LCOW layers and scratch disks are unpartitioned.

From there the **unchanged** handler runs:
- `ReadVeritySuperBlock(/dev/loopN)` → `EnforceDeviceMountPolicy(..., rootDigest)` → dm-verity on the loop device → mount;
- for scratch: `EnforceRWDeviceMountPolicy` → optional dm-crypt → mount.

The VHD footer at the end of the file doesn't matter: ext4 and verity use sizes from their own superblocks, as they do on Hyper-V.

**Hot-remove:**
- `MappedVirtualDisk` Remove runs unchanged: unmount-policy check, unmount, dm teardown.
- `SCSIDevice` Remove → macOS `UnplugDevice` detaches the loop device (`LOOP_CLR_FD`) and forgets the slot.
- Only then does `RemoveSCSIDisk` on the host unlink the file. The existing message order already guarantees the guest has let go before the host removes the file.

### Confidential later: where the hooks are

On macOS the enforcement and verity points are the existing ones, in the same order. Policy decisions see the same `MountPath` and verity root digest as on Hyper-V. When a confidential platform exists on macOS (none does in VZ today), the extra work fits as follows:
- **Integrity of read-only layers:** already covered by dm-verity on the loop device. Every block read is checked against the root digest, so a host changing the file through virtio-fs is detected, exactly as with a host-controlled SCSI disk. The snapshotter must then produce verity-appended layers (`tar2ext4` with dm-verity, as C-ACI's tooling does).
- **Scratch:** encrypted scratch uses the existing dm-crypt path on the loop device (`Encrypted: true`), the same code as on Hyper-V.
- **Measurement of the attachment itself:** if a policy needs a check when the device first appears, it belongs in macOS `getDevicePath` (after the loop attach, before `ReadVeritySuperBlock`). That is the one new function in this path, and on macOS it plays the part the SCSI rescan plays on Hyper-V.

## Status

Implemented ahead of the milestones below (macOS 27.3.1, M2 Max, Apple `container` 1.8.0):

- **Guest disk scheme (MAC3 guest half).**
  - `internal/guest/storage/scsi`: the VMBus lookups (`GetDevicePath`, `UnplugDevice`, `ActualControllerNumber`) moved unchanged to `scsi_hyperv.go` (`linux && !virtioguest`).
  - `scsi_virtio.go` (`linux && virtioguest`) implements them for any virtio VMM: a (controller, LUN) table, an identity controller mapping, the `AttachCheck` hook, and a disk-backend seam chosen at start-up with the GCS flag `-virtio-disks`.
  - `scsi_virtio_share.go` is the `share` backend used on VZ: file wait → `LOOP_CONFIGURE` (read-only for `ro/`, direct I/O), and `LOOP_CLR_FD` on detach. Cloud Hypervisor would add a `blk` backend (hot-plugged virtio-blk found by serial) next to it.
  - The confidential hook is `scsi.AttachCheck`: it runs after the loop attach and before the caller sees the device, so before `ReadVeritySuperBlock` and policy.
  - `cmd/gcs` calls `platformInit()` before `NewHost`. It is a no-op on Hyper-V. Under `virtioguest` it selects the disk backend and, for `share`, mounts the `hcs-ro`/`hcs-rw` shares.
- **Host half.** `internal/vzdisk` holds the shared names (tags, `c<controller>_l<lun>`, `/run/vz/disks`) and `HostDir.Attach/Detach`: hard links with a same-volume check, slot-in-use detection, and detach only after the guest has unplugged. `uvm_darwin.go` will call it from `AddSCSIDisk`/`RemoveSCSIDisk`.
- **Tests.**
  - Unit tests in `scsi_virtio_test.go` and `vzdisk/host_test.go`.
  - `go test ./internal/guest/storage/... ./internal/guest/runtime/hcsv2/ ./cmd/gcs/ ./internal/vzdisk/` passes with and without `virtioguest`, run as root in an Azure Linux/Debian `container` (a VZ VM). The Hyper-V sysfs lookup tests moved to `scsi_hyperv_test.go`.
  - The real-loop test passes with the backing file on a virtio-fs mount, with direct I/O kept on.
- **End to end.** `hack/macos-port/vzdisk-e2e` runs the real code across the boundary:
  1. On macOS: a `tar2ext4` dm-verity layer and a 64 MiB scratch are hard-linked into `ro/` and `rw/`.
  2. In a VZ VM, booted by `container run -k` with **our locally built kernel**, with the dirs shared over virtio-fs and `ro` read-only:
     - `GetDevicePath` → `/dev/loop0` (ro=1, dio=1);
     - `ReadVeritySuperBlock` returns the host's root hash;
     - `scsi.Mount` creates `dm-verity-scsi-contr0-lun0-p0-<roothash>` on `loop0`, the same name as on Hyper-V, and mounts it;
     - the scratch is formatted (`EnsureFilesystem`), mounted and written;
     - unmount → `UnplugDevice` → no dm or loop devices left.
  3. On macOS: unlink, and the host's `sandbox.vhd` now holds the guest's ext4.

  A second run flips one byte of the layer on the host, through the shared file. The guest's read fails with `EIO` from dm-verity. Transcript: [README.md](README.md#disk-scheme-end-to-end).
- **Local guest build (MAC1).** Everything is built on the Mac; the remote L1 isn't used.
  - `build-guest.sh`: Go cross-compiled natively with tags `rego virtioguest`. Static C `init`/`vsockexec`, the Azure Linux 3.0 aarch64 base (`tdnf --installroot`, same package list as Linux) and `initrd.img`/`rootfs.tar.gz` built in an Azure Linux 3.0 arm64 `container`, using the repository `Makefile` out of tree. About 3 minutes the first time.
  - `build-kernel.sh`: the Azure Linux 6.6.165.2 source, starting from the packaged arm64 config, with the VZ device model, dm-verity, dm-crypt and dm-integrity, and `binfmt_misc` built in. It outputs the uncompressed `Image` that VZ needs. About 5 minutes. It boots under VZ, as the end-to-end test shows.

- **MAC0 (done).**
  - `containerd.sh` builds containerd v2.4.4 for darwin/arm64 from the pinned commit (`go build`, no cgo) and fetches crictl and critest 1.38.0 for darwin/arm64 (sha256-pinned in `common.sh`). It runs containerd as the user under `~/hcsshim-macos-port/ctrd`.
  - `crictl version`/`info` work against it.
  - With a stub runtime handler (`stub-shim.sh`), `crictl runp` reaches the shim for host-network pods, and also for normal pods (fact 4).
  - Linux images are pulled with `containerd.sh pull`.
  - Swift 6.4 (Xcode) and `codesign` are available for `vzvmm`.

- **MAC1 (done).**
  - The kernel options are now a config fragment, `kernel-vz.config`, merged onto the packaged config with `merge_config.sh`. `build-kernel.sh` fails if any of its settings doesn't survive `olddefconfig`, or if any Hyper-V option is left (`# CONFIG_HYPERV is not set` removes VMBus, hv_sock, storvsc, netvsc, the Hyper-V PCI, balloon and utilities).
  - `vzvmm` was started early (Swift package `vzvmm/`, built and ad-hoc signed with the virtualization entitlement by `build-vzvmm.sh`). The GCS mounts the `hcs-ro`/`hcs-rw` shares at startup, which uvmtester can't provide, and `vzvmm` is needed anyway. `vzvmm boot` takes the VM on the command line:
    - kernel, initrd, command line, CPUs, memory;
    - virtio-fs shares, an optional NAT NIC, virtio-rng and the console (hvc0) to a file;
    - hybrid vsock: every guest connection to a declared host port P is relayed to `<prefix>_<service GUID of P>`, OpenVMM's naming, so Linux-port host tools work unchanged. VZ has no wildcard listener, so the ports are declared (by default 1, 109, 2056, 2058 and `0x40000000`–`0x40000400` for the bridge and stdio). Each connection is relayed separately, unlike uvmtester's single-connection forwarder.
  - `boot-vz.sh` appends `startup_2056.sh` to the initrd, starts `gcsprobe` (it builds for darwin unchanged) on the hybrid sockets and boots with `vzvmm`. Result: `STAGE startup`, `STAGE init`, entropy served, the kernel log on 2058 and the GCS log on 109 (`GCS started`, `bridge connected, serving`). Boot to bridge takes under a second.
  - The Go guest binaries are reproducible: `build-guest.sh` now builds with `-trimpath`, and two builds give the same sha256 for `gcs`, `gcstools` and `wait-paths`.
  - Findings:
    - An appended uncompressed cpio must start at a 4-byte-aligned offset, or the kernel rejects the initrd ("invalid magic at start of compressed archive"). `boot-vz.sh` pads; `hack/linux-port/boot-openvmm.sh` has the same latent issue.
    - VZ restarts the VM when the guest resets: with `panic=-1` a guest that panics reboots in place, and the VM is never reported stopped. A reset drops every guest vsock connection, so the VM manager will treat loss of the GCS bridge as VM exit (VZ track V2). Recorded as nice-to-have N10 in [APPLE-ASKS.md](APPLE-ASKS.md).
    - A dispatch signal source never fired in `vzvmm` while the main thread waited; signals are blocked in every thread and taken with `sigwait` instead.

- **MAC2 (done).** `gcsprobe` builds for darwin unchanged, and `boot-vz.sh` shows the NegotiateProtocol v4 handshake with the `virtioguest` GCS over virtio-vsock (relayed by `vzvmm` to gcsprobe's hybrid-vsock sockets), with the same guest capabilities as on Hyper-V. The bridge protocol is unchanged in the macOS GCS build.
- **D-M10 tested: OpenVMM on Hypervisor.framework runs the standard guest on this Mac.**
  - OpenVMM (the Linux port's checkout, with its VM service changes) builds on macOS after `cargo xflowey restore-packages`. A copy ad-hoc signed with `com.apple.security.hypervisor` runs as the user.
  - The **standard guest**: GCS built without `virtioguest`, and a kernel from `kernel-hv.config` (VMBus, hv_sock and storvsc built in, virtio vsock left out). Linux takes only one guest-to-host vsock transport, and with both built in hv_sock loses, so the virtio guest's kernel can't be reused.
  - `hvf-probe.sh` drives it with the Linux port's gcsprobe through OpenVMM's ttrpc VM service, as on Linux:
    - boot, entropy and the v4 bridge over VMBus hv_sock;
    - `-scsi-test`: VMBus SCSI hot-add and hot-remove of a layer VHD and a scratch disk, each seen by the guest in 0.5–1.7 s;
    - `-container-test` with busybox arm64: layers converted, both disks hot-added, `CombinedLayers`, and the container printing `hello from lcow` 140 ms after start; then removal and teardown.
  - Only two changes outside `hack/macos-port`, both in gcsprobe: it finds `mkfs.ext4` on PATH (Homebrew e2fsprogs on macOS) and picks the image for the host architecture instead of amd64.
  - Implications:
    - the D-M2 disk workaround, the Swift helper (D-M1) and the separate guest build (D-M8) would all be unnecessary;
    - the Linux port's `uvm_linux.go`, `internal/openvmm`, shim and snapshotter could be reused almost unchanged;
    - Apple ask A1 (block hot-plug) would no longer be needed.

    Against it: OpenVMM's HVF backend is less mature than VZ (it logs unknown GIC system register accesses, and reset is unsupported). There is no Rosetta, no VZ NAT and no VZ virtio-fs. Networking and bind mounts would need OpenVMM's own devices (Consomme or a user-space network stack; OpenVMM virtio-fs or Plan9). Confidential computing is unavailable either way.

- **MAC3 (done): the shim's VM backend runs on macOS.**
  - **Build tags (D-M4).** The Linux port's three shared patterns gained `|| darwin` (121 files). Host-side `_linux.go` files that are really OpenVMM-generic were renamed with `linux || darwin` tags:
    - in the VM manager and builder: `uvm_openvmm.go`, `migration_openvmm.go`, `grant_openvmm.go`, `osbuild_openvmm.go`, `controller/vm/host_openvmm.go`, `controller/migration/socket_openvmm.go`;
    - Unix generics: `processorinfo_unix.go`, `vmutils/platform_unix.go`, `process/terminal_unix.go`, `linuxcontainer/host_unix.go`, `shim/shim_unix.go` and `util_unix.go`, the shim service's `crimounts`, `network` and `stats`, and `plugin_unix.go`, `manager_unix.go`;
    - small shared splits: `securitypolicy_lcow.go` (the CRI mount lists and `osType`; the guest-only helpers stay Linux-only) and `plan9server/share.go`.

    `cmd/containerd-shim-lcow-v2` builds for darwin, and the Linux and Windows (lcow, wcow) builds are unchanged.
  - **Darwin-specific code:**
    - `openvmm/proc_darwin.go`: macOS has no `Pdeathsig`, so OpenVMM runs under a small `/bin/sh` wrapper holding a lifeline pipe from its parent. When the parent dies, by any means, the watcher kills OpenVMM. OpenVMM's `--rpc` mode does not exit on stdin EOF by itself (tested).
    - State and socket roots: `openvmm.DefaultStateRoot` and `shim.DefaultSocketRoot` are per-OS. On macOS they are `/tmp/hcsshim-<uid>/{vm,s}`: no `/run`, the user runs containerd, and `sun_path` is 104 bytes.
    - `shim_darwin.go`: no subreaper; ttrpc's same-user check uses `LOCAL_PEERCRED` (ttrpc's own needs Linux `SO_PEERCRED`).
    - `host_darwin.go`: the shim checks `kern.hv_support` instead of `/dev/mshv`.
    - `network_darwin.go`: darwin CRI gives no netns, so pods get no NICs yet (MAC6). The shared parts (DNS, `GuestNamespaceID`, migration stubs) moved to `network_openvmm.go`.
    - `plan9server/server_darwin.go`: shares return "not implemented" until MAC7 (the Linux server confines shares with mount namespaces and `chroot`).
    - `amdsevsnp/report_other.go`: a stub.
  - **Exit met.** `hvf-probe.sh -vmmanager -container-test` boots through `vmmanager.Create` (which starts OpenVMM itself) and `guestmanager`. GCS is connected 0.87 s after Create, and the busybox container prints `hello from lcow` 196 ms after start. Then terminate and close. `killtest.sh` SIGKILLs gcsprobe with the guest up: OpenVMM is gone 2 s later.

    After a forced kill only the state directory is left. As on Linux, the shim's `delete` (`terminateVM`) removes it (checked in MAC4).
  - **Tests.** The touched packages pass on macOS (`go test`) and on Linux, as root in a Linux `container`. The exception is `TestTapForInterface`, which needs the tc ingress qdisc that Apple's stock `container` kernel lacks; it fails the same way before this change.

- **MAC4 (done): the shim runs under containerd on macOS.**
  - `deploy-shim.sh` builds the shim into `~/hcsshim-macos-port/shim`, copies and signs `openvmm` beside it, stages the standard guest as `LinuxBootFiles/{kernel,initrd.img}`, writes `base-spec.json` (containerd's `linux/arm64` default plus an empty `windows` section, D9), and writes the `lcow` handler (`podsandbox`, snapshotter `lcow`, `io.microsoft.*` annotations, `SandboxPlatform linux/arm64`). `deploy-snapshotter.sh` runs the lcow snapshotter as the user, with Homebrew `e2fsprogs` on its PATH, and registers it with linux/arm64 unpack entries. The snapshotter builds for darwin unchanged apart from its tags, so this part of MAC5 came early.
  - **Darwin CRI builds the pause container's spec for darwin** whatever the handler. `podsandbox`'s `Platform()` is the darwin default, so the sandbox spec has annotations only: no `linux` section, no process args, no `base_runtime_spec`, and none of the pod's own annotations (no `PodAnnotations` passthrough). Ordinary containers do get the handler's (Linux) base spec. The shim's `prepareCRISpec` now completes such a sandbox spec (`completeSandboxSpec`):
    - containerd's default Linux namespaces plus a cgroup namespace, and its masked and read-only paths;
    - `/pause`, cwd `/`, the default PATH;
    - the CRI default mounts, with a single `/sys/fs/cgroup` mount (the policy list has both cgroup and cgroup2 there, and runc then fails with `EBUSY`);
    - `io.microsoft.cri.skip-pod-networking`, because such a pod has no network namespace (until MAC6).

    It only acts on a sandbox spec without a `linux` section, so Linux and Windows hosts are unaffected. The proper fix is in containerd (MAC9 ask): the sandbox platform and spec should follow the runtime handler's target platform.
  - `kernelDirectBootOnArch()`: the arm64 exclusion from kernel direct boot is a Hyper-V limit, so it now applies on Windows only; OpenVMM always boots the kernel directly.
  - **Fix (Linux port too):** a shim whose implicit-sandbox VM failed to be created ignored containerd's `Shutdown` and stayed running, because the implicit sandbox was only recorded after `CreateVM` succeeded. It is now recorded before.
  - **Exit met.** `cri-smoke.sh 10` runs a pod, starts busybox in it (`hello from lcow` in `crictl logs`, `crictl exec … uname -r`), stops and removes the pod, and checks that no shim, OpenVMM process, VM state directory or shim socket is left: 10 iterations in 37 s. SIGKILLing the shim of a running pod leaves no OpenVMM, and `stopp`/`rmp` then leave nothing. A forced VM-create failure leaves no shim.

- **MAC5 (done): image layers.** The lcow snapshotter (MAC4) unpacks unmodified `linux/arm64` images into `layer.vhd` files on APFS with pure-Go `tar2ext4`. `mcr.microsoft.com/mirror/docker/library/ubuntu:resolute` (39 MB compressed, pulled with `containerd.sh pull <ref> lcow` in 7 s) runs in a pod: `/etc/os-release` reports Ubuntu 26.04.1 LTS, `uname -m` reports `aarch64`, and the root filesystem is writable. The 20 GB `sandbox.vhd` scratch files are sparse (2.5 MB used). Removing the pod and then the image removes their snapshots. Busybox runs the same way (`cri-smoke.sh`).

- **MAC6 (done): pod networking through Consomme (D-M3 (a)).**
  - **VM:** on macOS, `vmmanager.Create` adds a VMBus NIC backed by Consomme, OpenVMM's user-mode NAT, to every VM (`openvmm.ConsommeNIC`; OpenVMM only accepts Consomme NICs at creation). Guest traffic leaves through ordinary sockets of the OpenVMM process: no host device, privilege or netns. Consomme's addressing is the same for every VM (guest 10.0.0.2/24, gateway and DNS 10.0.0.1), since each VM has its own network.
  - **Pod:** the shim names a darwin pod's network after its sandbox (`podNetworkNamespace` → `pod-<id>`), unless it sets `skip-pod-networking`. The darwin network controller adds the Consomme NIC to that guest namespace through the standard `AddNetworkInterface` path, with a default route and the gateway as name server, and removes it at teardown. MAC4's `skip-pod-networking` default is gone.
  - **Containers join the pod's namespaces.** On Linux and Windows hosts, CRI's Linux spec points a container at the pause container's namespaces (`/proc/<sandbox pid>/ns/{net,ipc,uts}`). Darwin CRI's darwin spec names none, so the container had a network namespace of its own. The shim now fills in those paths (`joinSandboxNamespaces`) where they are empty. The sandbox's hostname defaults to the pod name, which darwin CRI also drops.
  - **OpenVMM patches** (`build-openvmm.sh` builds the pinned commit with them):
    - `hack/linux-port/openvmm-patches/0002`: the VM service now offers the Hyper-V timesync IC, as the CLI does. Without it an arm64 guest (no RTC) starts in 1970, and TLS and `apt` fail.
    - `openvmm-patches/0001`: Consomme dropped every ICMP reply on macOS, because macOS returns the IP header of an ICMP datagram socket with `ip_len`/`ip_off` in host byte order. It now restores the header.
  - **Exit met.** In `ubuntu:resolute`: the clock is right, `apt-get update` fetches 30 MB in 1 s, `apt-get install iputils-ping curl` works, `ping -c 3 www.microsoft.com` gets 3/3 replies, and `curl https://www.microsoft.com/` returns 200. `cri-smoke.sh 5` (busybox, plus `nslookup` and `ping`) passes in 23 s and leaves nothing behind.
  - Environment notes: a host DNS proxy (here Global Secure Access) is seen by the guest exactly as by the host, because Consomme resolves through the host's libresolv. That includes its synthetic A records and its NXDOMAIN for AAAA. `crictl`'s default 2 s RPC timeout is too short for stopping a pod (about 3 s); `containerd.sh crictl` passes `--timeout 60s`.
  - Not done: CRI still reports no pod IP (MAC9 containerd ask), and there are no port forwards from the host (Consomme supports them; CRI `portforward` is a MAC8 item).

- **MAC7 (done): host bind mounts over Plan9.**
  - **Server.** The Linux server confines each share in a helper process with a mount namespace and `chroot`, which macOS lacks. On macOS (`plan9server/server_darwin.go`, `rootfs_darwin.go`) each share is served in the shim's process by a 9P2000.L file system built on Go's `os.Root`. `os.Root` keeps every operation inside the shared directory, through symlinks and `..` included, with no privileges or helper. The router and the guest side are unchanged; the router hands each attach to its share over an in-memory pipe. The served tree is a read-only root holding only the share, under its attach name, as on Linux. `AllowedFiles` (single-file mounts) exposes only those entries and fixes the share's top level. Read-only shares refuse every change with `EROFS`.
  - **Host differences handled:** 9P2000.L carries Linux open flags (Linux `O_TRUNC` is macOS `O_CREAT`) and Linux errnos (macOS numbers differ above 34, e.g. `ENOTEMPTY`); both are translated. `StatFS` reports the host file system, so `df` works.
  - **Guest kernel:** `kernel-hv.config` now builds in 9p and its fd transport (they were modules, and the initrd has none).
  - **Shim:** darwin CRI marks bind mounts by type alone (`type: bind`, options `ro`/`rw`), so runc tried to mount a "bind" file system. `prepareCRISpec` adds `rbind,rprivate`, as Linux CRI has (`completeBindMounts`).
  - **Tests:** the Linux server's tests are shared (`server_test.go`, `linux || darwin`) and pass on macOS without root. `TestShareConfinement` adds a relative-symlink escape, the `O_TRUNC` translation and the `ENOTEMPTY` mapping.
  - **Exit met.** `cri/ctr-hostbind.json` lists the read-only directory, reads the single-file mount, writes `written-by-container` to the writable mount (the host sees it), and is refused a write to the read-only mount. Absolute and relative symlinks to a file outside the share are not followed out of it. Teardown, including SIGKILL of the shim, leaves no process, state directory or socket.
  - Note: macOS privacy controls (TCC) still apply to the shim, which runs as the user. Sharing `~/Documents`, `~/Desktop` or removable volumes needs the terminal or containerd to be granted access.

- **MAC8 (done): conformance and walkthrough.**
  - **containerd patches.** Darwin CRI treats the host's platform as the pod's, so it pulled darwin images, built darwin specs and could not decode a Linux runtime's metrics. Four small CRI fixes live in `containerd-patches/`; `containerd.sh fetch` applies them, and they are proposed upstream (MAC9):
    - `0001`: PullImage pulls and unpacks for the runtime handler's `runtime_platforms` platform and snapshotter. A pull that names no handler is for the default runtime, which is the one a sandbox without a handler runs with. `deploy-shim.sh` makes `lcow` the default runtime (runc can't run on darwin) and gives it a `runtime_platforms` entry of `linux/arm64` (critest 1.38 passes no handler when it pulls).
    - `0002`: the `podsandbox` controller's `Platform()` returns the sandbox runtime's `runtime_platforms` platform, so CRI builds Linux specs for the containers (namespace paths, bind options, `/etc/hosts` and the rest) and decodes their Linux metrics (stats failed with "container metrics for platform darwin: not implemented").
    - `0003`: StopContainer returned success while the exit of a container that had just exited was still being recorded (the exit handler deletes the task first), so RemoveContainer failed with "container is still running". The LCOW task delete releases the container's disks in the guest (about 100 ms), which made the window wide. StopContainer now waits up to 10 s for the exit to be recorded.
    - `0004`: on hosts other than Linux and Windows the pause container's spec now has the pause image's process, the pod's hostname and passthrough annotations, and the pod's `resolv.conf` (as Linux CRI adds for Kata).

    With them, the shim's darwin workarounds (`completeSandboxSpec`, `completeBindMounts`, `joinSandboxNamespaces`) only act for an unpatched containerd. `completeSandboxSpec` still adds the Linux section of the pause spec, which CRI builds for darwin.
  - **Shim.** The default sandbox hostname (the pod name) is truncated to 63 characters as kubelet does; critest's pod names are longer, and `sethostname` failed. On darwin the pod's DNS servers, when CRI passes any, replace Consomme's.
  - **critest 1.38 results** (`containerd.sh critest --runtime-handler=lcow`, about 19 minutes): **56 passed, 4 failed, 11 skipped** of 71. Before the containerd patches: 0 passed (every pull fetched darwin images). With `0001` only: 49 passed, 15 failed.

    The darwin critest build compiles only the platform-neutral specs: 71 against the 169 on Linux (security context, AppArmor, SELinux, seccomp and the other Linux-only specs are left out), so the totals don't compare directly with the Linux port's 92/27/50. Failure by failure:

    | Failing spec | Class | Linux port | Why |
    |---|---|---|---|
    | DNS config | Also on Windows and Linux LCOW | fails the same way | Servers and search domains reach the container; `options ndots:8` doesn't, because `LCOWNetworkAdapter` has no field for options. |
    | port mapping with only container port | macOS gap (containerd) | passes | The test dials the pod IP, and darwin CRI reports none. Needs a pod IP for VM runtimes on darwin (MAC9). |
    | port mapping with host port and container port | macOS gap (containerd) | passes | The host port must be forwarded into the VM. Consomme supports port forwards, but darwin CRI passes no port mappings to the runtime. |
    | portforward | Inherent on Linux; macOS gap (containerd) | fails (inherent) | CRI `PortForward` dials inside the host netns on Linux and is not implemented in darwin CRI. A VM runtime would need to own port forwarding. |

    Image-identifier consistency passes once `0003` is in. The Linux port's other failures (host namespaces, mount propagation, privileged, AppArmor, OOMKilled, supplemental groups) are in specs the darwin build of critest leaves out. The 11 skipped are:
    - 5 that critest filters out before the run;
    - the 4 Image Volume specs, which skip themselves because darwin CRI reports image volumes as Unimplemented;
    - 2 others that skip themselves at run time.
  - **containerd on darwin can't hold 5000 containers.** The "list more than 5000 containers" spec passed in one full run. In another, containerd died with Go's `fatal error: thread exhaustion`, and every later spec failed against a dead socket.
    - Go doesn't poll FIFOs on darwin, because kqueue misses the last writer's close (golang/go#24164). Each FIFO read therefore holds an OS thread, and CRI reads every container's stdout and stderr FIFOs: about 2 threads per container. The dump had 9,967 threads blocked in FIFO reads, against Go's 10,000-thread limit.
    - macOS allows 16,384 threads per process (`kern.num_taskthreads`), so raising Go's limit only moves the ceiling.
    - This is a containerd-on-darwin limit for any runtime, not an LCOW one. It goes on the MAC9 containerd list.
    - After the restart, containerd recovered all 40 pods and their 8 running VMs; removing them left nothing behind.
    - One pod from that run would not go away: containerd died between creating a container's task and starting it, and after the restart CRI's kill of that task waited forever. The shim never reported an exit for a created-but-unstarted init process, unlike runc's shim. It now does (`linuxcontainer.KillProcess` stops the container, and `killInternal` publishes the `TaskExit`), and the fix applies on every host. The crash also left the 68 scratch `sandbox.vhd` directories it had in flight. containerd no longer knew them, and the lcow snapshotter has no cleanup hook to remove them, so they were deleted by hand.
  - **Walkthrough.** `demo-ubuntu.sh` runs the Linux port's Ubuntu walkthrough on the Mac through CRI: pull into the lcow snapshotter, pod, container, `apt`, ping, HTTPS, stats, Plan9 bind mounts and teardown. `ExecutiveSummary.md` now leads with OpenVMM-HVF and quotes the transcript.
  - **Exit met.** Every failure is classified above. After the full critest run and the demo, no shim, OpenVMM process, VM state directory, socket or scratch snapshot is left.

- **MAC9 (done): upstream asks.** [UPSTREAM-ASKS.md](UPSTREAM-ASKS.md) lists, with evidence and a rating for each:
  - **containerd:** the four CRI patches ready to propose (MAC8), and three asks without a patch: a pod IP and port mappings for VM runtimes on darwin, container I/O that doesn't hold a thread per FIFO, and a Linux pause spec.
  - **OpenVMM:** the timesync IC, the Consomme ICMP fix and the SCSI-controller patch, and the HVF GICv3 register gap (`openvmm-gaps.md` item 11).
  - **hcsshim:** the `macos-port` branch, with the changes reviewers should see separately.
  - **Apple:** [APPLE-ASKS.md](APPLE-ASKS.md) is re-tiered for the OpenVMM path. A confidential VM mode (A2) is the one ask; block hot-plug (A1) and the rest are VZ-track only.

Not yet done: proposing the patches upstream, and `vzvmm`'s VM service (VZ track V1). The NIC lookup (`network.InstanceIDToName`) and time sync still need `virtioguest` variants (VZ track V3). They are written at virtio level, so Cloud Hypervisor would share them.

## Milestones

Each step has an exit test run on the Mac. Numbering follows the Linux plan's M5 sub-milestones where they correspond.

### MAC0 — Toolchain and private containerd on the Mac
- `hack/macos-port/containerd.sh`, the counterpart of `hack/linux-port/containerd.sh`, runs a pinned containerd 2.4.x for darwin/arm64 as the user. Its config, root, state and socket live under `~/hcsshim-macos-port/ctrd`; it never touches a system containerd. It uses Homebrew 2.4.4 or a source build of the same tag, with sha256 pinned in `common.sh`.
- Pinned crictl and critest 1.38.0 for darwin/arm64.
- Swift 5.9+ (Xcode) for `vzvmm`, and a signing step for it alone: ad-hoc signing with the virtualization entitlement locally, Developer ID later. The shim and snapshotter are plain Go and need no signing.
- Apple's `container` CLI for the guest build (D-M7). Done: `brew install container` (1.8.0, no admin prompt), then `container system start`.
- **Exit:**
  - `crictl info` works;
  - a **host-network** pod with a stub handler reaches the shim. A normal pod also reaches it, because darwin CRI treats every pod as host-network (fact 4);
  - `container run --rm mcr.microsoft.com/azurelinux/base/core:3.0 uname -m` prints `aarch64`.

### MAC1 — macOS guest artefacts (arm64), built locally
- `hack/macos-port/build-guest.sh` runs on the Mac and writes to `out/macos-port/<ts>-<commit>/`:
  - **Go, natively on the Mac:** `GOOS=linux GOARCH=arm64 CGO_ENABLED=0` builds of `gcs` (with the macOS guest tag, D-M8, and `rego`), `gcstools` and the hooks.
  - **In a disposable Apple `container`** from a pinned Azure Linux 3.0 arm64 builder image (gcc, glibc-static, make, cpio, tdnf, kernel build dependencies). The checkout is mounted read-only and an output directory read-write. It builds:
    - static `init` and `vsockexec` (`make bin/init bin/vsockexec`);
    - the Azure Linux arm64 base rootfs (the linux-port's `make-azl3-base.sh` package list, with `runc`);
    - `make all` to assemble `initrd.img` from those pieces.

    The kernel build runs in the container's own filesystem, not on the case-insensitive APFS mount.
  - **The kernel:** a **virtio-only** arm64 config of its own, independent of the C-ACI/Azure Linux one. Built in, because the initrd carries no modules:
    - virtio vsock, blk, net, fs, console, rng and PCI;
    - overlay, ext4, loop, dm-verity and dm-crypt (so the disk path matches Hyper-V);
    - no Hyper-V drivers.

    It starts from the Azure Linux arm64 config, trimmed, and is stored in the repo as a config fragment.
- If something can't be built that way, the fallback is a local VZ build VM. Remote machines are no longer used for the guest.
- Reuse `startup_2056.sh`, which reports `STAGE` lines on vsock 2056.
- **Exit:** the output boots (`vzvmm boot`, see Status; uvmtester can't serve the disk shares the GCS mounts) and reaches `STAGE init`, and the GCS log arrives on port 109. Running the build twice gives the same sha256 for the Go binaries.

### MAC2 — GCS bridge over virtio-vsock (no hcsshim VM code yet)
- `gcsprobe` builds for darwin. `uvmtester-macos --vsock-forward` relays the bridge port `0x40000000`, entropy on port 1 and the log on 109 to gcsprobe's sockets.
- **Exit:** the NegotiateProtocol v4 handshake passes. This settles transport the way D2 did on Linux, and shows the bridge protocol is unchanged in the macOS GCS build.

**Re-planned after D-M10 (option C, chosen by the user).** OpenVMM on Hypervisor.framework comes first: macOS reuses the Linux port's VM backend (`internal/openvmm`, `vmmanager`), shim and snapshotter, with the **standard guest** (GCS without `virtioguest`, kernel from `kernel-hv.config`). VZ stays a secondary backend. The VZ work done so far (the `virtioguest` disk path, `vzvmm boot`, `boot-vz.sh`) is kept, and the rest of it moves to the [VZ track](#vz-track-secondary-deferred). Milestones MAC3 onwards were renumbered for the change.

### MAC3 — The shim's VM backend on macOS (OpenVMM-HVF)
- Build tags: the Linux port's shared patterns (`(windows && lcow) || linux`, `(windows && (lcow || wcow)) || linux`, `windows || linux`) gain `|| darwin`, extending D5. Host-side `_linux.go` files that are really OpenVMM-generic (`uvm_linux.go` and others) get `linux || darwin` names and tags; genuinely Linux-only pieces (tap NICs, `Pdeathsig`, netns) get darwin counterparts or clear errors.
- OpenVMM's binary must carry `com.apple.security.hypervisor`. On macOS the VM manager looks for an `openvmm` signed that way beside the shim, as on Linux.
- `gcsprobe -vmmanager` runs on darwin.
- **Exit:** the container test passes through `vmmanager`/`guestmanager` on macOS. No VM, OpenVMM process or socket is left afterwards, including after a forced kill of the caller (on Linux this uses `Pdeathsig`; macOS needs another mechanism).

### MAC4 — Shim under containerd on macOS
- `deploy-shim.sh` for macOS: builds the shim, copies and signs `openvmm`, stages the standard guest's boot files, and writes the `lcow` handler (`runtime_platforms` snapshotter, `base_runtime_spec` (D9), `podsandbox` (D8)) into the private containerd's config.
- **Exit:** `crictl runp/create/start/exec/logs/stop/rm` work on a pod with `io.microsoft.cri.skip-pod-networking`, and teardown leaves no shim, VM or state directory.

### MAC5 — Image layers
- Build `cmd/containerd-lcow-snapshotter` for darwin (pure Go `tar2ext4`, sparse files on APFS), with `deploy-snapshotter.sh`.
- **Exit:** pull (via `containerd.sh pull`) and run unmodified `linux/arm64` images: busybox and `mcr.microsoft.com/mirror/docker/library/ubuntu:resolute`.

### MAC6 — Pod networking (decides D-M3)
- Darwin CRI gives no netns (fact 4), so the shim owns networking (D-M3 (a)). With OpenVMM, the NIC's backend is **Consomme**, OpenVMM's user-mode NAT, instead of a tap device in the pod netns. The guest side is the standard `AddNetworkInterface` path.
- **Exit:** the container resolves names, runs `apt update`, and `ping www.microsoft.com` works (the Linux demo's network checks; ICMP depends on Consomme).

### MAC7 — Host bind mounts
- The Linux port's shim-side Plan9 server over hvsock, unchanged if it builds for darwin. (It did not: its confinement needs mount namespaces; see Status.)
- **Exit:** `cri/ctr-hostbind.json` passes: read-only directory, single file and writable directory, with no access outside the share.

### MAC8 — Conformance and walkthrough
- Run critest against the `lcow` handler on 2.4.x and compare failure by failure with the Linux results in `hack/linux-port/STATUS.md`. Expect the same VM-inherent gaps plus networking ones until D-M3 (b).
- Port `demo-ubuntu.sh` and add a macOS walkthrough to the executive summary.
- **Exit:** results are recorded, and every failure is classified as inherent, also present on Linux/Windows, or a macOS gap.

### MAC9 — Upstream asks
- **containerd:**
  - propose `containerd-patches/0001`–`0004` (MAC8): pulls for the runtime handler's platform and snapshotter, including for the default runtime; `podsandbox` reporting the runtime's platform; StopContainer waiting for an exit being handled; and the pod's hostname, DNS, process and annotations in the pause spec on other hosts.
  - let a VM runtime report the pod IP on darwin (a sandboxer-reported IP), and pass it the pod's port mappings (or implement `PortForward` through the runtime), since darwin CRI treats every pod as host-network. These are the three remaining critest networking failures.
  - container I/O on darwin that doesn't hold an OS thread per FIFO (MAC8: 5000 containers exhaust Go's 10,000 threads).
  - build the pause container's spec for the runtime's platform (its `linux` section and `base_runtime_spec`), which `0004` doesn't cover; the shim still completes it (MAC4).
- **OpenVMM:** whatever the HVF backend needed (MAC3–MAC8), and its GIC system-register gaps. So far: the timesync IC in the VM service and the macOS ICMP fix in Consomme (MAC6 patches); see `hack/linux-port/openvmm-gaps.md` items 4, 9 and 10.
- **hcsshim:** the darwin build of the shim and snapshotter.
- **Apple:** re-tier [APPLE-ASKS.md](APPLE-ASKS.md) for the OpenVMM path. Block hot-plug (A1) is a Virtualization.framework gap that OpenVMM on Hypervisor.framework doesn't have; a confidential VM mode (A2) remains.

### VZ track (secondary, deferred)
The VZ path stays an option, and its guest work is shared with a future Cloud Hypervisor port. Not scheduled:
- **V1 — `vzvmm` VM service and the disk scheme container test.** `vzvmm` serves the D-M9 (a) subset of `vmservice.proto` (`CreateVM`, `ResumeVM`, `WaitVM`, `TeardownVM`) on a Unix socket, on top of the `Machine` and `VsockRelay` from `vzvmm boot`. Then gcsprobe's container test with layer and scratch through `vzdisk` hard links, a verity layer and Rego policy test, and measurements against the Linux figures.
- **V2 — the VZ backend in `vmmanager`.** Selected by configuration next to OpenVMM. Disk add and remove are `vzdisk` hard links, and loss of the GCS bridge counts as VM exit (APPLE-ASKS N10).
- **V3 — VZ networking and shares.** NIC lookup by MAC under `virtioguest` (VZ NAT), and virtio-fs `hcs-shares` for bind mounts.

## Open decisions

| ID | Decision | Options and proposal | When |
|---|---|---|---|
| D-M1 | How the shim drives VZ | **Decided: a separate helper process, `vzvmm`, written in Swift**, mirroring OpenVMM on Linux. The shim stays cgo-free and unsigned; only the helper carries the virtualization entitlement; VMM failures are isolated in their own process. Seeded from uvmtester's `macos-vz`. Rejected: VZ in the shim through `Code-Hex/vz/v4` (needs cgo and a signed shim), and a Go helper on vz v4 (still cgo). | Decided |
| D-M2 | Getting layers and scratch into a running UVM without block hot-plug | **Decided: files on virtio-fs as virtual SCSI disks** ([disk scheme](#disk-scheme-virtio-fs-files-as-virtual-scsi-disks)). Hot-add and remove are hard links in read-only and read-write shares, addressed by (controller, LUN), and the guest attaches loop devices. The host SCSI controller, the messages and the guest verity and policy path are unchanged; only device lookup and unplug differ in the macOS GCS build. Rejected: a virtio-blk pool on NBD, USB mass-storage hot-plug, erofs over virtio-fs. | Decided |
| D-M3 | Pod networking without netns/CNI on darwin | (a) **Proposed first:** the shim attaches and configures the UVM NIC itself. Darwin CRI already treats every pod as host-network (fact 4), so this works with unmodified containerd, but CRI reports no pod IP. (b) An upstream containerd change for darwin so the sandbox (shim) owns networking and reports the pod IP. **Decided (MAC6): (a)**, with a Consomme NIC per VM; (b) stays a MAC9 ask for the pod IP. | Decided |
| D-M4 | Shim identity and build tags | **Decided (MAC3):** the same binary, with shared files tagged `… \|\| darwin`, extending D5, and OpenVMM-generic host files renamed `*_openvmm.go`/`*_unix.go` with `linux \|\| darwin`. | Decided |
| D-M5 | Layer format | **Decided:** the ext4 `layer.vhd` format (D6), for alignment with Windows and Linux; it is what the disk scheme loop-mounts. | Decided |
| D-M6 | amd64 images | **Proposed: arm64 only at first.** Rosetta for Linux (`VZLinuxRosettaDirectoryShare`) could later run amd64 images in the arm64 UVM. | After MAC9 |
| D-M7 | Where guest artefacts are built | **Decided: locally on the Mac.** Go cross-compiles natively. C, the kernel and the rootfs build in a disposable Apple `container` (Azure Linux 3.0 arm64 builder image). Fallback: a local VZ build VM. | Decided |
| D-M8 | How the macOS guest differs | (a) **Decided and in use:** same GCS source, with virtio-guest files behind the **`virtioguest`** build tag for device discovery, mounts and time sync. The tag names the device model, not the VMM (it was `vzguest` until the Cloud Hypervisor analysis), so every virtio VMM shares one guest build; only the disk backend differs, and it is chosen at runtime (`-virtio-disks`). One codebase, the Hyper-V GCS binary byte-for-byte unaffected, and the bridge protocol shared by construction. (b) A runtime flag in a single GCS binary: one artefact, but the Hyper-V guest carries macOS code paths. (c) A separate guest agent: most freedom, but the protocol and container code are duplicated. Kernel: its own virtio-only config in every case. Storage is done (`scsi_virtio.go`, `scsi_virtio_share.go`, `cmd/gcs/platform_virtio.go`); NIC lookup and time sync follow. | Decided |
| D-M9 | Shim ↔ `vzvmm` protocol | **Chosen for now, subject to review: (a)** ttrpc carrying the subset of OpenVMM's `vmservice.proto` the shim uses: `CreateVM`, `ResumeVM`, `ModifyResource` (NIC, bind-mount share), `WaitVM`, `TeardownVM`. Disks need no RPC. macOS-only resources, the virtio-fs shares, go in as extensions. The Go client (`internal/openvmm/vmservice`) and much of `uvm_linux.go` are reused. Its weakness: `vzvmm` becomes an "OpenVMM look-alike", so VZ concepts are forced through another VMM's API. **Review item:** a cleaner end state may be a VMM abstraction owned by hcsshim, with thin adaptors to each host's natural API: HCS on Windows, OpenVMM's VM service on Linux, and a `vzvmm` protocol shaped around VZ on macOS (see [Subsequent work](#subsequent-work-out-of-scope)). (b) gRPC with grpc-swift; (c) JSON over a Unix socket. Hybrid-vsock relaying uses OpenVMM's conventions in every option. | Review with the refactor |
| D-M10 | OpenVMM instead of VZ on macOS | **Decided: (C) OpenVMM on HVF first, VZ kept as a secondary backend** (user decision after the test). **Tested: it works** (see [Status](#status)). The standard guest boots, VMBus SCSI hot-plug works and a container runs, through the Linux port's VM service and gcsprobe unchanged. OpenVMM has a Hypervisor.framework (HVF) backend on Apple silicon. If it is mature enough to boot the LCOW guest and hot-add VMBus SCSI, macOS could run the **standard, unchanged guest**: no `share` disk workaround (D-M2), no Swift helper (D-M1), and the same VMM as the Linux port. Against it: less mature than VZ, no Rosetta, and no VZ virtio-fs for bind mounts (OpenVMM's own virtio-fs or Plan9 would be used instead). **Proposed:** a time-boxed boot and SCSI hot-add test on this Mac, using the Linux port's `gcsprobe`, before MAC3 commits to `vzvmm`. If it works, VZ stays as an option, and the guest work done so far remains useful for Cloud Hypervisor. | Decided |

## Risks

- **CRI on darwin is untested territory.** The podsandbox, the CRI mounts the shim rewrites (`crimounts_linux.go`) and the image-volume paths may hit unexpected darwin stubs. MAC0 and MAC5 find this early.
- **Storage performance and coherency.** Loop devices over virtio-fs add a FUSE round trip per uncached read and may be slower than SCSI on Hyper-V; direct I/O on the loop device avoids double caching. VZ doesn't expose virtio-fs cache settings, so the guest lookup has to tolerate a short delay before a new link is visible (it already retries, as the SCSI rescan does). MAC3 measures both.
- **Host access to disk files.** As with SCSI, the host can change a disk file at any time. dm-verity (read-only) and dm-crypt (scratch) are the protections, unchanged from Hyper-V. Without a policy (the macOS default) there is no protection, exactly as on Hyper-V.
- **Hard links need one APFS volume** for snapshots and VM state. Checked at deploy and at `AddSCSIDisk`; falling back to copying is not allowed for scratch.
- **Apple `container` requirements:** macOS 26+. Resolved for the build: it installs from Homebrew without admin rights, and `tdnf --installroot`, static C and the kernel all build in it (see [Status](#status)). Its stock kernel has no device-mapper, which doesn't matter: verity layers are built and measured on the macOS host (`tar2ext4`/`integrity-vhd`), and guest-side tests boot our kernel with `container run -k`. A guest kernel panic wedges the `container` service until it is restarted ([APPLE-ASKS.md](APPLE-ASKS.md) R1).
- **Guest drift.** A separate macOS GCS build can fall behind the Hyper-V one. Keeping it to build-tagged files in the same tree (D-M8), sharing every bridge and container code path, and building both in CI limits this.
- **A second language in the repo.** `vzvmm` brings Swift (and Xcode) into hcsshim's build. It is kept to one small package, with CI building it on a macOS runner, and only the macOS port needs it.
- **Our own VMM service.** Unlike OpenVMM, `vzvmm` and its protocol are ours to maintain. Reusing `vmservice.proto` (D-M9) keeps the contract familiar, but the Swift ttrpc server is new code. Signing and notarization of `vzvmm` are needed beyond dev machines.
- **Apple silicon only.** Intel Macs are not targeted.

## Subsequent work (out of scope)

- **UVM abstraction refactor.** After this port, hcsshim will have three VM backends (HCS, OpenVMM, VZ) behind `vmmanager`, each with its own device model:
  - storage: SCSI/VMBus, SCSI with patched OpenVMM controllers, and virtio-fs files with loop devices;
  - networking: HNS, tap+tc, and vmnet;
  - shares: HCS Plan9, the shim's Plan9 server, and virtio-fs.

  **Review item from D-M9:** rather than HCS, OpenVMM and an OpenVMM look-alike for VZ, the refactor should consider an abstraction **in hcsshim** with plug-in adaptors to each host's native VMM scheme: HCS on Windows, OpenVMM on Linux, and VZ (through `vzvmm`, with a VZ-shaped protocol) on macOS. That would let `vzvmm` drop `vmservice.proto`.

  **Cloud Hypervisor on Linux/KVM (or MSHV), a likely fourth backend.** This is a light analysis, not a commitment.
  - **Host side.** It is almost entirely the Linux/OpenVMM port: containerd with normal netns/CNI, the snapshotter, the shim, and tap NICs (`AddTapNIC`). What is new is a small Go client for CH's REST API (CH is already a separate process, like OpenVMM) and CH's hybrid-vsock naming (Firecracker style: `<socket>_<port>`, and `CONNECT <port>` for host-initiated connections, instead of OpenVMM's service-GUID names).
  - **Guest side.** This is where it overlaps with macOS. CH is virtio-only, so it reuses the non-VMBus GCS work and the virtio kernel config:
    - NIC lookup by MAC;
    - virtio-fs share mounts in place of Plan9;
    - the device-discovery seam (`GetDevicePath`, `UnplugDevice`, `ActualControllerNumber`);
    - the unchanged verity, policy and dm-crypt path.

    Two things differ from macOS. CH hot-plugs virtio-blk (`vm.add-disk` / `vm.remove-device`), so the disk backend finds devices by virtio-blk serial and the virtio-fs and loop workaround (D-M2) isn't needed. And `ptp_kvm` restores chrony time sync.
  - **Implications.** The refactor should treat the guest device model (VMBus or virtio, with a per-VMM disk backend) separately from the host VMM adaptor. The guest side of this is done: the tag is `virtioguest`, with the disk backend behind a seam, so a Cloud Hypervisor port adds only a `blk` backend in the guest. CH also strengthens the case for native adaptors: its REST API is another example of a VMM that would be forced into an OpenVMM-shaped interface under D-M9 (a).

  The refactor would define a host-neutral UVM interface (lifecycle, transport, storage, network, shares, capabilities), move the backend-specific code behind it, and replace the `(windows && lcow) || linux || darwin` tag pattern with backend selection. **It is not part of this plan.** This plan adds the macOS backend alongside the others and records each duplication it introduces in `hack/macos-port/DUPLICATION.md` as input to that refactor.
- amd64 images via Rosetta (D-M6); live migration and VM snapshot/restore; CRI port-forward over vmnet; productisation (notarized packages, launchd services).
