# Linux containers in utility VMs on macOS (Virtualization.framework)

*Executive summary of the hcsshim macOS-host port (branch `macos-port` on `KenGordon/hcsshim`, commit `60b7c52`), with captured evidence. 31 December 2026.*

## TL;DR

- **What:** the macOS port is the third host for hcsshim's LCOW stack, after Windows/HCS and the Linux/OpenVMM port ([../linux-port/ExecutiveSummary.md](../linux-port/ExecutiveSummary.md)). Each pod will run in its own Linux utility VM (UVM) on Apple's **Virtualization.framework (VZ)**, driven by unmodified containerd and crictl. Only Linux containers are supported, on Apple silicon (arm64).
- **How:** the shim stays Go and cgo-free. VZ is driven by a small Swift helper process (`vzvmm`), as OpenVMM is on Linux. The guest is the **same GCS source** built with a `virtioguest` tag, so the Hyper-V GCS binary is unaffected. The tag names the device model, not the VMM, so a later Cloud Hypervisor port would reuse the same guest build.
  - The one hard gap is that VZ can't hot-plug block devices, yet every container start attaches its image layers and scratch disk.
  - The port bridges this by presenting those disks as **files in a virtio-fs share** that the guest attaches as **loop devices**. Everything above the device lookup is unchanged: the host SCSI controller, the `MappedVirtualDisk`/`SCSIDevice` messages, and the guest's dm-verity, policy and mount path.
- **Status:** the foundations are done and proven on this Mac.
  - The guest disk scheme is implemented, unit tested, and demonstrated end to end. That includes dm-verity rejecting a layer the host tampered with.
  - The guest initrd, rootfs and kernel now build **entirely locally**, in Apple's `container` tool.
  - The `vzvmm` helper, the shim and the snapshotter on darwin, and containerd/crictl on the Mac are next ([PLAN.md](PLAN.md)).
- **Update after `60b7c52` (direction change, D-M10):** OpenVMM's Hypervisor.framework backend was tested on this Mac and runs the **standard, unchanged guest**: VMBus SCSI hot-plug works, and a busybox container runs through the Linux port's VM service and gcsprobe (`hvf-probe.sh`). The plan is now **OpenVMM on Hypervisor.framework first**, reusing the Linux port's shim, VM backend and snapshotter, with VZ kept as a secondary backend (the VZ track in PLAN.md). The VZ design below stays valid for that track, and its guest work carries over to a Cloud Hypervisor port. The guest also boots under VZ now (`vzvmm boot`, `boot-vz.sh`, MAC1/MAC2).

## How it works

```mermaid
flowchart LR
  crictl["crictl / kubelet"] -->|CRI| ctrd["containerd 2.4.x<br/>(upstream, darwin build)"]
  ctrd -->|snapshot + diff API| snap["lcow snapshotter<br/>layer.vhd / sandbox.vhd"]
  ctrd -->|task API| shim["containerd-shim-lcow-v2<br/>(built for darwin, no cgo)"]
  shim -->|VM service, ttrpc| vzvmm["vzvmm (Swift)<br/>Virtualization.framework"]
  shim -->|GCS bridge over vsock<br/>relayed to Unix sockets| gcs
  shim -->|AddSCSIDisk = hard link| share[("disk shares<br/>ro/ rw/")]
  vzvmm -.-> uvm
  share -.virtio-fs.-> uvm
  subgraph uvm["Utility VM per pod (virtioguest GCS, virtio kernel)"]
    gcs["GCS"] --> loop["loop → dm-verity → mount"] --> runc["runc"] --> c["containers"]
  end
```

The macOS host sits alongside the other two:

| Piece | Windows (HCS) | Linux (`linux-port`) | macOS (this port) |
|---|---|---|---|
| VMM | HCS | OpenVMM process on `/dev/mshv` | `vzvmm` helper on VZ (Swift; the shim stays cgo-free) |
| Device model seen by the guest | VMBus | VMBus (emulated by OpenVMM) | **virtio** |
| Guest | C-ACI / LCOW guest | unchanged | same GCS source with tag `virtioguest`; virtio arm64 kernel |
| Layers and scratch | SCSI hot-add | SCSI hot-add | **hard link into a virtio-fs share → loop device in the guest** |
| Verity / policy / dm-crypt | guest `modifyMappedVirtualDisk` | unchanged | **unchanged** |
| Guest artefact build | Windows pipeline | remote Linux VM | **locally on the Mac**: Go cross-compiled, C, rootfs and kernel built in Apple `container` |

### The disk scheme in one picture

| Step | Hyper-V | macOS |
|---|---|---|
| Host attaches the disk at (controller, LUN) | HCS SCSI hot-add | `vzdisk.HostDir.Attach`: hard link `c<controller>_l<lun>` into `ro/` (layers) or `rw/` (scratch) |
| Guest finds the device | `/sys/bus/scsi/devices/<c>:0:0:<l>/block` → `/dev/sdX` | waits for `/run/vz/disks/{ro,rw}/c<c>_l<l>`, then `LOOP_CONFIGURE` (read-only, direct I/O) → `/dev/loopN` |
| Confidential attach check | – | `scsi.AttachCheck` hook, which runs before the verity read and the policy check |
| Verity, policy, mount | `ReadVeritySuperBlock` → `EnforceDeviceMountPolicy` → dm-verity → mount | **identical code** |
| Guest releases the disk | write to `/sys/.../delete` | `LOOP_CLR_FD` |
| Host removes the disk | SCSI hot-remove | unlink, only after the guest has released it |

Integrity doesn't rest on the share. A host can change a file under the guest, just as it can change a SCSI disk. dm-verity checks every block read against the root hash, and the policy checks that root hash.

## Evidence

All of the following was captured on the Mac at commit `60b7c52`.

> **Note:** after this capture, the guest build tag was renamed from `vzguest` to `virtioguest`. `scsi_vz.go` was split into `scsi_virtio.go` (virtio-level: the slot table, controller mapping, `AttachCheck` and a disk-backend seam) and `scsi_virtio_share.go` (the VZ virtio-fs and loop backend). Behaviour is unchanged, and the test suites in step 4 pass again after the rename. The captured output below keeps the old names.

### 1. The Mac and its tools

```console
$ sw_vers -productVersion; uname -m; sysctl -n machdep.cpu.brand_string
27.3.1
arm64
Apple M2 Max
$ go version
go version go1.27.5 darwin/arm64
$ container --version
container CLI version 1.8.0 (build: release, commit: unspeci)
$ git log --oneline -1
60b7c52 macos-port: plan, virtio-fs disk scheme and local guest build
```

Apple's `container` CLI comes from Homebrew (`brew install container`) and needs no admin rights. Every Linux build step runs inside it, in a throwaway Azure Linux 3.0 arm64 container.

### 2. The guest builds locally

`hack/macos-port/build-guest.sh` first cross-compiles the Go guest binaries natively (`GOOS=linux GOARCH=arm64`, tags `rego virtioguest`). It then builds the following in an Azure Linux 3.0 container, using the repository's own `Makefile`:
- the C `init` and `vsockexec`;
- the Azure Linux base rootfs (`tdnf --installroot`, the same package list as the Linux port);
- `initrd.img`.

```console
$ hack/macos-port/build-guest.sh
...
commit: 60b7c525943684d3b811fc4511514d04a6b72d63
local-changes: 0
go: go version go1.27.5 darwin/arm64 (GOOS=linux GOARCH=arm64 CGO_ENABLED=0 tags: rego vzguest)
host: macOS 27.3.1 arm64, container CLI version 1.8.0 (build: release, commit: unspeci)
builder: Microsoft Azure Linux 3.0 aarch64
gcc: gcc (GCC) 13.2.0
glibc-static: glibc-static-2.38-21.azl3.aarch64
1206cec0ac6581c1233902a9469704760512ed65782c95312deff97f09c8d38f  initrd.img
9e97a0300dd375fe678a9de394348365460f2b3d8ee6ee2865ee0ea3f9922b8f  rootfs.tar.gz
14449e05b1cde6eb5dff86b2fb3526aa5b91bbc5c0311e6125da348ecc65ee57  delta.tar.gz
$ file init usr/bin/{vsockexec,gcs}        # from delta.tar.gz
init:              ELF 64-bit LSB executable, ARM aarch64, version 1 (SYSV), statically linked, for GNU/Linux 4.14.0, stripped
usr/bin/vsockexec: ELF 64-bit LSB executable, ARM aarch64, version 1 (SYSV), statically linked, for GNU/Linux 4.14.0, stripped
usr/bin/gcs:       ELF 64-bit LSB executable, ARM aarch64, version 1 (SYSV), statically linked, stripped
$ tar -tzf rootfs.tar.gz | grep -E 'bin/(gcs|runc|mkfs.ext4|cryptsetup)$'
./usr/bin/runc
./usr/bin/gcs
./usr/sbin/cryptsetup
./usr/sbin/mkfs.ext4
```

The first run takes about 3 minutes, most of it building the base rootfs; later runs reuse the cached base.

### 3. The guest kernel builds locally

`hack/macos-port/build-kernel.sh` builds the Azure Linux 6.6 kernel source, starting from the packaged arm64 config. It builds in VZ's virtio devices and everything the disk path needs, because the initrd carries no modules. VZ boots the uncompressed `Image`.

```console
$ hack/macos-port/build-kernel.sh
...
kernel: 6.6.165.2-lcow-vz (source CBL-Mariner-Linux-Kernel-6.6.165.2.tar.gz)
base-config: kernel-6.6.165.2-1.azl3.aarch64.rpm
4bd2356231918e15c3e2a02d1b4a4fe93eea24366b44187fa25cebb504c39c3e  Image
$ file Image
Image: Linux kernel ARM64 boot executable Image, little-endian, 4K pages
$ grep -E '^CONFIG_(VIRTIO_(PCI|BLK|NET|FS|VSOCKETS)|BLK_DEV_LOOP|DM_(VERITY|CRYPT|INTEGRITY)|OVERLAY_FS|EXT4_FS|BINFMT_MISC)=' config
CONFIG_BINFMT_MISC=y
CONFIG_VIRTIO_VSOCKETS=y
CONFIG_BLK_DEV_LOOP=y
CONFIG_VIRTIO_BLK=y
CONFIG_DM_CRYPT=y
CONFIG_DM_VERITY=y
CONFIG_DM_INTEGRITY=y
CONFIG_VIRTIO_NET=y
CONFIG_VIRTIO_PCI=y
CONFIG_EXT4_FS=y
CONFIG_VIRTIO_FS=y
CONFIG_OVERLAY_FS=y
```

The build takes about 5 minutes. Section 5 boots this kernel under VZ.

### 4. One source tree, two guests, and the Hyper-V guest unchanged

The build tag swaps exactly one file in the SCSI package. All other guest code, including the verity and policy path, is compiled identically in both:

```console
$ go list -f {{.GoFiles}} ./internal/guest/storage/scsi/
[doc.go scsi.go scsi_hyperv.go]
$ go list -tags vzguest -f {{.GoFiles}} ./internal/guest/storage/scsi/
[doc.go scsi.go scsi_vz.go]
```

The guest test suites pass for both builds. They were run as root in a Linux VM through `container`, so the loop-device test uses real ioctls:

```console
$ go test ./internal/guest/storage/... ./internal/guest/runtime/hcsv2/ ./cmd/gcs/ ./internal/vzdisk/   # Hyper-V GCS
ok  	.../internal/guest/storage	2.015s
ok  	.../internal/guest/storage/scsi	7.042s
ok  	.../internal/guest/runtime/hcsv2	0.014s
ok  	.../cmd/gcs	0.004s
...                                                     (11 packages, all ok)
$ go test -tags vzguest ...                                                                           # macOS GCS
ok  	.../internal/guest/storage/scsi	1.121s
...                                                     (11 packages, all ok)
$ go test -tags vzguest -v -run VZ ./internal/guest/storage/scsi/
--- PASS: Test_VZ_GetDevicePath_ReadOnlyLayer_IsCachedAndUnplugged (0.00s)
--- PASS: Test_VZ_GetDevicePath_ReadWriteScratch (0.00s)
--- PASS: Test_VZ_GetDevicePath_WaitsForFile (0.05s)
--- PASS: Test_VZ_GetDevicePath_ContextTimeout (0.03s)
--- PASS: Test_VZ_GetDevicePath_Rejects (0.00s)
--- PASS: Test_VZ_AttachCheck_RejectionDetaches (0.00s)
--- PASS: Test_VZ_ActualControllerNumber_Identity (0.00s)
    scsi_vz_test.go:214: /dev/loop0 backing=.../vz-loop-test-disk read-only=true direct-io=true
    scsi_vz_test.go:214: /dev/loop0 backing=.../vz-loop-test-disk read-only=false direct-io=true
--- PASS: Test_VZ_RealLoopAttachDetach (0.01s)
```

### 5. The disk scheme end to end, across macOS and a VZ VM

`hack/macos-port/vzdisk-e2e` drives the **real** host package (`internal/vzdisk`) on macOS and the **real** guest package (`internal/guest/storage/scsi`, `virtioguest`) inside a VZ VM. The VM is started by `container run -k` with the kernel from step 3, and the two disk directories are shared over virtio-fs at the paths the GCS uses, with `ro` read-only.

**Hot-add on the host.** The host builds a layer the way the snapshotter does (`tar2ext4` with dm-verity appended, all plain Go on macOS), plus a 64 MiB scratch disk, and attaches them at LUNs 0 and 1. The share entries are hard links, with the same inode as the originals:

```console
$ host host-attach $S/state
host: built $S/state/layer.vhd (ext4 32768 bytes + dm-verity), root hash 5f938366fa6c7ee98d67b9ac5343f3058073a590edf0fa0d5822324323e44cb2
host: AddSCSIDisk controller=0 lun=0 read-only=true -> hard link $S/state/disks/ro/c0_l0
host: AddSCSIDisk controller=0 lun=1 read-only=false -> hard link $S/state/disks/rw/c0_l1
$ ls -li ...
85175385 -rw-r--r-- 41472 $S/state/layer.vhd
85175386 -rw------- 67108864 $S/state/sandbox.vhd
$S/state/disks/ro:
85175385 -rw-r--r-- 41472 c0_l0
$S/state/disks/rw:
85175386 -rw------- 67108864 c0_l1
```

**Device arrival, verity, mount, use, removal in the guest.** The guest runs the same calls, in the same order, as the GCS handler for `MappedVirtualDisk` and `SCSIDevice` requests:

```console
$ container run -k Image ... /e2e/guest guest
6.6.165.2-lcow-vz
guest: GetDevicePath(controller=0, lun=0) = /dev/loop0
guest:   backing_file=/run/vz/disks/ro/c0_l0 ro=1 dio=1
guest: ReadVeritySuperBlock(/dev/loop0) root hash 5f938366fa6c7ee98d67b9ac5343f3058073a590edf0fa0d5822324323e44cb2 (this is what EnforceDeviceMountPolicy checks)
guest: /run/e2e/layer/hello.txt: hello from a layer built on the macOS host
guest: dm-verity target
    dm-0 name=dm-verity-scsi-contr0-lun0-p0-5f938366fa6c7ee98d67b9ac5343f3058073a590edf0fa0d5822324323e44cb2 slaves=loop0 ro=1
guest: mounts
    virtiofs /run/vz/disks/rw virtiofs rw,relatime 0 0
    virtiofs /run/vz/disks/ro virtiofs ro,relatime 0 0
    /dev/mapper/dm-verity-scsi-contr0-lun0-p0-5f93...4cb2 /run/e2e/layer ext4 ro,relatime,norecovery 0 0
    /dev/loop1 /run/e2e/scratch ext4 rw,relatime 0 0
guest: losetup
    loop0 /run/vz/disks/ro/c0_l0 ro=1 dio=1
    loop1 /run/vz/disks/rw/c0_l1 ro=0 dio=1
guest: UnplugDevice(controller=0, lun=0) ok
guest: UnplugDevice(controller=0, lun=1) ok
guest: loop devices still bound (expect none)
```

Points to note:
- The guest reads the **same root hash** the host computed on macOS.
- The dm-verity device has the **same name** the Hyper-V guest gives it: `dm-verity-scsi-contr0-lun0-p0-<roothash>`.
- The scratch disk was formatted by the guest on first use (`EnsureFilesystem`), exactly as a `sandbox.vhd` is.
- Nothing is left bound after unplug.

**A malicious host is caught.** The host flips one byte of the layer's file data through the shared file, and the guest runs again:

```console
$ host host-tamper $S/state
host: tampered with layer.vhd at offset 8192 (hello.txt data block)
$ container run -k Image ... /e2e/guest guest
guest: GetDevicePath(controller=0, lun=0) = /dev/loop0
guest: ReadVeritySuperBlock(/dev/loop0) root hash 5f938366fa6c7ee98d67b9ac5343f3058073a590edf0fa0d5822324323e44cb2 (this is what EnforceDeviceMountPolicy checks)
guest: reading /run/e2e/layer/hello.txt failed: read /run/e2e/layer/hello.txt: input/output error (dm-verity rejected the block)
```

Only a data block changed, so the superblock still declares the original root hash. dm-verity refuses the block on read. If the host rewrote the hash tree to match, the root hash would change, and `EnforceDeviceMountPolicy` would reject the mount before it happened.

**Hot-remove on the host.** The host unlinks the files only after the guest has let go. The guest's writes landed in the host's original `sandbox.vhd` through the hard link:

```console
$ host host-detach $S/state
host: RemoveSCSIDisk controller=0 lun=0 -> link removed
host: RemoveSCSIDisk controller=0 lun=1 -> link removed
host: sandbox.vhd now contains the ext4 filesystem the guest created (magic 0xEF53)
$ ls -A $S/state/disks/ro $S/state/disks/rw
$S/state/disks/ro:

$S/state/disks/rw:
```

## Where it stands

- **Done:**
  - the plan ([PLAN.md](PLAN.md)), with decisions D-M1 to D-M10;
  - the guest disk scheme and its host helper, with unit tests and the end-to-end proof above;
  - local builds of the guest initrd, rootfs and kernel;
  - a short list of asks for Apple ([APPLE-ASKS.md](APPLE-ASKS.md)), limited to the two things only Apple can provide: block-device hot-plug and a confidential VM mode.
- **Next** (milestones MAC0–MAC9 in PLAN.md):
  - containerd 2.4.x and crictl on the Mac;
  - booting the built guest and reaching the GCS bridge over vsock;
  - the `vzvmm` helper;
  - the shim and snapshotter on darwin;
  - host-network pods (CNI network namespaces aren't available on darwin, D-M3);
  - then a crictl walkthrough like the Linux port's, and critest.
- **Open before `vzvmm`:**
  - D-M10: whether OpenVMM's macOS (Hypervisor.framework) backend could run the standard, unchanged guest instead;
  - the D-M9 review of a VMM abstraction owned by hcsshim, with native adaptors for HCS, OpenVMM, VZ and possibly Cloud Hypervisor.
- **Known gaps:**
  - no paravirtual clock on VZ (time sync is disabled for now);
  - only arm64 images until Rosetta is wired in (D-M6);
  - no confidential mode on Apple silicon.
