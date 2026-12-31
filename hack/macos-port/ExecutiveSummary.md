# Linux containers in utility VMs on macOS

*Executive summary of the hcsshim macOS-host port (branch `macos-port` on `KenGordon/hcsshim`), with captured evidence. Updated at milestone MAC8, 31 December 2026.*

## TL;DR

- **What:** the macOS port is the third host for hcsshim's LCOW stack, after Windows/HCS and the Linux/OpenVMM port ([../linux-port/ExecutiveSummary.md](../linux-port/ExecutiveSummary.md)). Each pod runs in its own Linux utility VM (UVM) on Apple silicon, driven by upstream containerd and crictl. Only Linux containers are supported, arm64 only for now.
- **How:** **OpenVMM on Apple's Hypervisor.framework** runs the **standard, unchanged LCOW guest**: the same GCS, the same VMBus devices, SCSI hot-plug for layers and scratch, and dm-verity and policy where they always were. On the host, the macOS port reuses the Linux port's shim, VM backend and lcow snapshotter, built for darwin. It adds three darwin pieces:
  - networking through Consomme, OpenVMM's user-mode NAT, so the port needs no network namespaces, tap devices or privileges;
  - an in-process Plan9 server for host bind mounts, confined with Go's `os.Root`;
  - shim-side completion of what darwin CRI leaves out of Linux specs.

  Everything runs as the user.
- **Status:** an Ubuntu 26.04 pod runs end to end on the Mac (the [walkthrough](#walkthrough-ubuntu-2604-in-an-lcow-pod-on-macos)). It pulls through CRI, runs `apt`, reaches the network with ICMP and HTTPS, reads and writes host directories, and reports stats, and teardown leaves nothing behind.
  - critest 1.38: **56 passed, 4 failed, 11 skipped** ([conformance](#conformance-critest-138)). The 4 failures are 3 that need host port forwarding (not wired up yet) and DNS `options`, which Windows and Linux LCOW also drop.
  - That needs four small CRI fixes in containerd, kept as patches in `containerd-patches/` and proposed upstream (MAC9): darwin CRI otherwise pulls darwin images and builds darwin specs for a Linux VM runtime.
- **History:** the port began on Virtualization.framework (VZ). VZ needs a Swift helper (`vzvmm`) and a guest built for virtio (`virtioguest`), and VZ can't hot-plug block devices. The design for that gap (disk files in a virtio-fs share, attached as loop devices) is implemented and proven below. OpenVMM on Hypervisor.framework (decision D-M10) avoids all three, so it became the primary path. VZ remains a secondary track, and its virtio guest work carries over to a Cloud Hypervisor port.

## How it works (OpenVMM on Hypervisor.framework)

```mermaid
flowchart LR
  crictl["crictl / kubelet"] -->|CRI| ctrd["containerd 2.4.4<br/>(darwin build + CRI patches)"]
  ctrd -->|snapshot + diff API| snap["lcow snapshotter<br/>layer.vhd / sandbox.vhd on APFS"]
  ctrd -->|task API| shim["containerd-shim-lcow-v2<br/>(darwin build, no cgo)"]
  shim -->|VM service, ttrpc| ovmm["OpenVMM process<br/>Hypervisor.framework"]
  shim -->|GCS bridge over hvsocket| gcs
  shim -->|Plan9 over hvsocket| p9["in-process Plan9 server<br/>(os.Root)"]
  ovmm -.Consomme NAT.-> net(("host sockets"))
  ovmm -.-> uvm
  subgraph uvm["Utility VM per pod (standard LCOW guest, VMBus)"]
    gcs["GCS"] --> runc["runc"] --> c["containers"]
  end
```

| Piece | Windows (HCS) | Linux (`linux-port`) | macOS (this port) |
|---|---|---|---|
| VMM | HCS | OpenVMM process on `/dev/mshv` | OpenVMM process on Hypervisor.framework |
| Device model seen by the guest | VMBus | VMBus (emulated by OpenVMM) | VMBus (emulated by OpenVMM) |
| Guest | LCOW guest | unchanged | unchanged (kernel config `kernel-hv.config`, arm64) |
| Layers and scratch | SCSI hot-add | SCSI hot-add | SCSI hot-add |
| Pod network | HNS endpoint | tap device in the CNI netns | Consomme NAT, one NIC per VM, no host privileges |
| Host bind mounts | Plan9 (HCS) | Plan9 server, chroot helper | Plan9 server in the shim, `os.Root` |
| Guest artefact build | Windows pipeline | remote Linux VM | locally on the Mac (Apple `container`) |

## Walkthrough: Ubuntu 26.04 in an LCOW pod on macOS

Captured with `demo-ubuntu.sh` on an M2 Max (macOS 27.3.1) at the MAC8 commit. The VMM is OpenVMM on Hypervisor.framework, the guest is the standard (Hyper-V device model) LCOW guest with the `kernel-hv.config` kernel, and containerd is upstream 2.4.4 built for darwin with the four CRI patches in `containerd-patches/`. Everything runs as the user: no root, no kernel extension, no Linux helper VM.

### 1. The host: a private containerd with the `lcow` runtime

`lcow` is the default runtime, and its `runtime_platforms` entry makes CRI pull `linux/arm64` images into the lcow snapshotter.

```text
$ sw_vers; uname -sm; sysctl -n hw.ncpu hw.memsize
ProductName:		macOS
ProductVersion:		27.3.1
BuildVersion:		26C91
Darwin arm64
12
68719476736
$ crictl version
Version:  0.1.0
RuntimeName:  containerd
RuntimeVersion:  v2.4.4
RuntimeApiVersion:  v1
$ sed -n '1,22p' ~/hcsshim-macos-port/ctrd/conf.d/lcow.toml
[plugins."io.containerd.cri.v1.runtime".containerd]
  default_runtime_name = "lcow"
[plugins."io.containerd.cri.v1.images".runtime_platforms.lcow]
  platform = "linux/arm64"
  snapshotter = "lcow"
[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.lcow]
  runtime_type = "io.containerd.runhcs.v1"
  runtime_path = "~/hcsshim-macos-port/shim/containerd-shim-lcow-v2"
  sandboxer = "podsandbox"
  snapshotter = "lcow"
  base_runtime_spec = "~/hcsshim-macos-port/shim/base-spec.json"
  pod_annotations = ["io.microsoft.*"]
  container_annotations = ["io.microsoft.*"]
  [plugins."io.containerd.cri.v1.runtime".containerd.runtimes.lcow.options]
    Debug = true
    LogLevel = "debug"
    SandboxPlatform = "linux/arm64"
    BootFilesRootPath = "~/hcsshim-macos-port/shim/LinuxBootFiles"
$ ls hack/macos-port/containerd-patches
0001-cri-pull-images-for-the-runtime-handler-s-platform.patch
0002-cri-podsandbox-reports-the-runtime-s-platform.patch
0003-cri-stopcontainer-waits-for-an-exit-being-handled.patch
0004-cri-podsandbox-gives-vm-runtimes-on-other-hosts-the-pod-s-hostname-dns-and-annotations.patch
```

### 2. Pulling: each layer becomes an ext4 `layer.vhd` on APFS

The snapshotter converts each layer with the pure-Go `tar2ext4`; nothing Linux runs on the host.

```text
$ crictl rmi mcr.microsoft.com/mirror/docker/library/ubuntu:resolute >/dev/null
$ time crictl pull mcr.microsoft.com/mirror/docker/library/ubuntu:resolute
Image is up to date for sha256:0451ca0f4ace371d58fd8147a8f7312f5e11a87040059f60e58433325047d7f6

real	0m17.123s
user	0m0.011s
sys	0m0.008s
$ find ~/hcsshim-macos-port/ctrd/lcow/root/snapshots -name layer.vhd -newer $TMP/t0 -exec ls -lsh {} +
296008 -rw-r--r--  1 user  staff   132M 31 Dec 22:30 ~/hcsshim-macos-port/ctrd/lcow/root/snapshots/10783/layer.vhd
   136 -rw-r--r--  1 user  staff    65K 31 Dec 22:30 ~/hcsshim-macos-port/ctrd/lcow/root/snapshots/10784/layer.vhd
$ file -b ~/hcsshim-macos-port/ctrd/lcow/root/snapshots/10783/layer.vhd
Linux rev 1.0 ext2 filesystem data, UUID=00000000-0000-0000-0000-000000000000 (extents) (large files) (huge files)
$ file -b ~/hcsshim-macos-port/ctrd/lcow/root/snapshots/10784/layer.vhd
Linux rev 1.0 ext2 filesystem data, UUID=00000000-0000-0000-0000-000000000000 (extents) (large files) (huge files)
```

### 3. The pod: one OpenVMM utility VM per pod

The pod starts in under a second. The shim and its OpenVMM process are ordinary user processes.

```text
$ cat pod.json
{"metadata":{"name":"mac-net","namespace":"default","uid":"mac-net-uid","attempt":1},
 "hostname":"mac-net",
 "log_directory":"/tmp/lcow-pod-logs"}
$ time crictl runp pod.json
5ffb1158a9f3ffb776cf309afc73353169de3fdfe86d1287bdbc3554aab3b7b0

real	0m0.892s
user	0m0.013s
sys	0m0.009s
$ crictl pods
POD ID              CREATED                  STATE               NAME                NAMESPACE           ATTEMPT             RUNTIME
5ffb1158a9f3f       Less than a second ago   Ready               mac-net             default             1                   (default)
$ ps -eo pid,comm | awk '$2 ~ /(containerd-shim-lcow-v2|openvmm)$/'
39432 ~/hcsshim-macos-port/shim/containerd-shim-lcow-v2
39434 ~/hcsshim-macos-port/shim/openvmm
```

### 4. The container

```text
$ cat ctr-ubuntu.json
{"metadata":{"name":"ubuntu"},"image":{"image":"mcr.microsoft.com/mirror/docker/library/ubuntu:resolute"},
 "command":["/bin/sh","-c","echo hello from ubuntu in lcow; exec sleep infinity"],"log_path":"ubuntu.log"}
$ CTR=$(crictl create $POD ctr-ubuntu.json pod.json); echo $CTR
c03e96381d951f9dd657d7f3cbeddee7c545e4032ff300f0ee166a4740fe6fdf
$ crictl start $CTR
c03e96381d951f9dd657d7f3cbeddee7c545e4032ff300f0ee166a4740fe6fdf
$ crictl ps
CONTAINER           IMAGE                                                     CREATED                  STATE               NAME                ATTEMPT             POD ID              POD                 NAMESPACE
c03e96381d951       mcr.microsoft.com/mirror/docker/library/ubuntu:resolute   Less than a second ago   Running             ubuntu              0                   5ffb1158a9f3f       unknown             unknown
$ crictl logs $CTR
hello from ubuntu in lcow
```

### 5. Inside the container

The pod's hostname, the guest kernel, Consomme's NAT network (guest `10.0.0.2`, gateway and DNS `10.0.0.1`), `apt`, ICMP and HTTPS out, and CRI stats decoded from the guest's cgroup metrics. The scratch disks are 20 GB sparse files.

```text
$ crictl exec $CTR cat /etc/os-release
PRETTY_NAME="Ubuntu 26.04.1 LTS"
NAME="Ubuntu"
VERSION_ID="26.04"
VERSION="26.04.1 LTS (Resolute Raccoon)"
VERSION_CODENAME=resolute
ID=ubuntu
ID_LIKE=debian
HOME_URL="https://www.ubuntu.com/"
SUPPORT_URL="https://help.ubuntu.com/"
BUG_REPORT_URL="https://bugs.launchpad.net/ubuntu/"
PRIVACY_POLICY_URL="https://www.ubuntu.com/legal/terms-and-policies/privacy-policy"
UBUNTU_CODENAME=resolute
LOGO=ubuntu-logo
$ crictl exec $CTR uname -a
Linux mac-net 6.6.165.2-lcow-hv #1 SMP Thu Dec 31 21:22:45 UTC 2026 aarch64 GNU/Linux
$ crictl exec $CTR hostname
mac-net
$ crictl exec $CTR nproc
2
$ crictl exec $CTR free -m
               total        used        free      shared  buff/cache   available
Mem:             906         217         714         111         127         689
Swap:              0           0           0
$ crictl exec $CTR df -h /
Filesystem      Size  Used Avail Use% Mounted on
overlay          20G   56K   19G   1% /
$ crictl exec $CTR cat /etc/resolv.conf
nameserver 10.0.0.1
$ crictl exec $CTR sh -c 'apt-get update 2>&1 | tail -3'
Get:17 http://archive.ubuntu.com/ubuntu resolute-backports/universe arm64 Packages [3304 B]
Fetched 30.0 MB in 1s (20.6 MB/s)
Reading package lists...
$ crictl exec $CTR sh -c 'DEBIAN_FRONTEND=noninteractive apt-get install -y -q iputils-ping iproute2 curl 2>&1 | tail -2'
Processing triggers for procps (2:4.0.4-9ubuntu1) ...
Processing triggers for libc-bin (2.43-2ubuntu2.7) ...
$ crictl exec $CTR ip -br addr
lo               UNKNOWN        127.0.0.1/8 ::1/128 
eth0             UP             10.0.0.2/24 fd64:a050:cea6::aff:fe00:2/64 fe80::aff:fe00:2/64 
$ crictl exec $CTR ip route
default via 10.0.0.1 dev eth0 
10.0.0.0/24 dev eth0 proto kernel scope link src 10.0.0.2 
$ crictl exec $CTR ping -c 3 1.1.1.1
PING 1.1.1.1 (1.1.1.1) 56(84) bytes of data.
64 bytes from 1.1.1.1: icmp_seq=1 ttl=59 time=16.3 ms
64 bytes from 1.1.1.1: icmp_seq=2 ttl=59 time=10.8 ms
64 bytes from 1.1.1.1: icmp_seq=3 ttl=59 time=10.4 ms

--- 1.1.1.1 ping statistics ---
3 packets transmitted, 3 received, 0% packet loss, time 2006ms
rtt min/avg/max/mdev = 10.370/12.480/16.304/2.708 ms
$ crictl exec $CTR sh -c 'curl -sSI https://www.microsoft.com | head -1'
HTTP/2 200 
$ crictl stats $CTR | sed 's/\x1b\[[0-9;]*[A-Za-z]//g'
CONTAINER           NAME                CPU %               MEM                 DISK                INODES              SWAP
c03e96381d951       ubuntu              0.00                135.3MB             0B                  0                   0B
$ find ~/hcsshim-macos-port/ctrd/lcow/root/snapshots -name sandbox.vhd -newer $TMP/t0 -exec ls -lsh {} +
656464 -rw-------  1 user  staff    20G 31 Dec 22:30 ~/hcsshim-macos-port/ctrd/lcow/root/snapshots/10785/sandbox.vhd
426072 -rw-------  1 user  staff    20G 31 Dec 22:30 ~/hcsshim-macos-port/ctrd/lcow/root/snapshots/10786/sandbox.vhd
```

### 6. Host directories bind-mounted over Plan9

The shim serves each share itself, confined with Go's `os.Root`. The read-only mount refuses writes, and the host sees what the container writes.

```text
$ cat $TMP/ctr-hostbind.json
{"metadata":{"name":"hostbind"},"image":{"image":"docker.io/library/busybox:1.37"},
 "command":["/bin/sh","-c","ls /hostdata; cat /hostfile; echo written-by-container > /rw/out; touch /hostdata/new 2>/dev/null && echo ro-FAILED || echo ro-ok; sleep 3600"],
 "log_path":"hostbind.log",
 "mounts":[{"container_path":"/hostdata","host_path":"$TMP/ro","readonly":true},
           {"container_path":"/hostfile","host_path":"$TMP/ro/file.txt","readonly":true},
           {"container_path":"/rw","host_path":"$TMP/rw"}]}
$ CTR2=$(crictl create $POD $TMP/ctr-hostbind.json pod.json); crictl start $CTR2
3e67007467d8e0c9a3c7ce696a16bddef6889dfc1b1ba30867a9996c622f2d3b
$ crictl logs $CTR2
file.txt
hello from the Mac
ro-ok
$ cat $TMP/rw/out
written-by-container
$ crictl exec $CTR2 sh -c 'mount | grep -e hostdata -e /rw'
/run/mounts/plan9/0-ro on /hostdata type 9p (ro,relatime,aname=0,access=client,msize=65536,trans=fd,rfd=17,wfd=17)
/run/mounts/plan9/2-rw on /rw type 9p (rw,relatime,aname=2,access=client,msize=65536,trans=fd,rfd=17,wfd=17)
```

### 7. Teardown leaves nothing behind

```text
$ crictl stopp $POD; crictl rmp $POD
Stopped sandbox 5ffb1158a9f3ffb776cf309afc73353169de3fdfe86d1287bdbc3554aab3b7b0
Removed sandbox 5ffb1158a9f3ffb776cf309afc73353169de3fdfe86d1287bdbc3554aab3b7b0
$ pgrep -f '~/hcsshim-macos-port/shim/(containerd-shim-lcow-v2|openvmm)' | wc -l
       0
$ find ~/hcsshim-macos-port/ctrd/lcow/root/snapshots -name sandbox.vhd | wc -l
       0
```


## Conformance: critest 1.38

`containerd.sh critest --runtime-handler=lcow`, about 19 minutes: **56 passed, 4 failed, 11 skipped**. The darwin build of critest compiles only the platform-neutral specs (71, against 169 on Linux), so the totals don't compare directly with the Linux port's.

| Failing spec | Class | Why |
|---|---|---|
| DNS config | Also on Windows and Linux LCOW | Name servers and search domains reach the container; `options` don't (`LCOWNetworkAdapter` has no field for them). |
| port mapping, container port only | macOS gap, in containerd | The test dials the pod IP, and darwin CRI reports none. |
| port mapping, host port | macOS gap, in containerd | Consomme can forward host ports, but darwin CRI passes no port mappings to the runtime. |
| portforward | Inherent on Linux; macOS gap, in containerd | CRI `PortForward` isn't implemented on darwin; a VM runtime would need to own it. |

The skips are the 4 Image Volume specs (darwin CRI reports image volumes as unimplemented), 5 specs critest filters out up front, and 2 that skip themselves at run time.

Getting there took four small CRI fixes in containerd. Without them every spec failed, because CRI pulled darwin images; with the pull fix alone, 49 passed. They are in `containerd-patches/` and proposed upstream:
- pulls use the runtime handler's platform and snapshotter, also for the default runtime;
- `podsandbox` reports the runtime's platform, so containers get Linux specs and Linux metrics decoding;
- StopContainer waits for an exit that is being handled;
- the pause spec on other hosts carries the pod's hostname, DNS, process and annotations.

One limit belongs to containerd on darwin whatever the runtime. Go reads FIFOs on darwin with a blocked OS thread each, and CRI reads each container's stdout and stderr. The 5000-container listing spec therefore sits right at Go's 10,000-thread limit: it passed once and, in another run, took containerd down.

## The VZ track: how it would work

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

With VZ, the macOS host would sit alongside the other two like this:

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

## VZ track evidence

All of the following was captured on the Mac at commit `60b7c52`, before the switch to OpenVMM.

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

- **Done** (milestones MAC0–MAC9 in [PLAN.md](PLAN.md)):
  - a private containerd 2.4.4, crictl and critest on the Mac;
  - local builds of the guest initrd, rootfs and kernel;
  - the shim's VM backend on OpenVMM-HVF;
  - the shim and lcow snapshotter under containerd;
  - images;
  - Consomme networking;
  - Plan9 host bind mounts;
  - critest and the walkthrough above.
- **Upstream asks (MAC9):** [UPSTREAM-ASKS.md](UPSTREAM-ASKS.md).
  - **containerd:** four CRI patches ready to propose, plus a pod IP and port mappings for VM runtimes on darwin, and FIFO I/O that doesn't hold a thread per pipe.
  - **OpenVMM:** two patches (timesync IC and Consomme ICMP) and the HVF GIC register gap.
  - **hcsshim:** this branch.
  - **Apple:** one ask, a confidential VM mode ([APPLE-ASKS.md](APPLE-ASKS.md), re-tiered: block hot-plug is only needed on the VZ track).
- **Known gaps:**
  - no host port forwarding into pods yet (Consomme supports it, but it isn't wired to CRI);
  - CRI reports no pod IP on darwin;
  - DNS `options` aren't passed to the guest (as on Windows and Linux LCOW);
  - only arm64 images until Rosetta is wired in (D-M6);
  - no confidential mode on Apple silicon.
- **Open:**
  - the D-M9 review of a VMM abstraction owned by hcsshim, with native adaptors for HCS, OpenVMM, VZ and possibly Cloud Hypervisor;
  - the VZ track (PLAN.md), deferred.
