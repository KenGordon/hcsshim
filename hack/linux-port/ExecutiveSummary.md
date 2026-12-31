# Linux containers in Hyper-V-style utility VMs on a Linux host

*Executive summary of the hcsshim Linux-host port (branch `linux-port` on `KenGordon/hcsshim`), with a captured end-to-end run. 31 December 2026.*

## TL;DR

- **What:** hcsshim's LCOW stack (the shim, the guest agent GCS and the ext4 layer format) now runs on a **Linux** host. Each Kubernetes pod runs in its own small utility VM (UVM), driven by **OpenVMM on the Microsoft Hypervisor (`/dev/mshv`)** instead of HCS on Windows.
- **How:** unmodified upstream **containerd 2.3.9 / 2.4.4** drives `containerd-shim-lcow-v2`, built for Linux. The shim gets a Linux VM backend that speaks OpenVMM's ttrpc VM service, and the rest of the stack is reused. The **guest is unchanged**: same initrd, same GCS and the same bridge protocol, plus an Azure Linux 6.6 kernel with 9p and the bridge built in.
- **Status:** non-confidential pods work end to end: registry images, CNI networking, exec, logs, stats and host bind mounts. Teardown leaves nothing behind. On containerd 2.4.4, critest passes 92 of 119 tests that ran; most of the failures are inherent to VM isolation or also affect Windows LCOW. Confidential (SNP) mode and a side-by-side Windows LCOW run are still to do.

## How it works

```mermaid
flowchart LR
  crictl["crictl / kubelet"] -->|CRI| ctrd["containerd 2.4.4<br/>(upstream, unmodified)"]
  ctrd -->|snapshot + diff API| snap["lcow snapshotter<br/>layer.vhd / sandbox.vhd"]
  ctrd -->|task API| shim["containerd-shim-lcow-v2<br/>(built for Linux)"]
  shim -->|VM service, ttrpc| vmm["OpenVMM on /dev/mshv"]
  shim -->|GCS bridge over hybrid vsock| gcs
  vmm -.-> uvm
  subgraph uvm["Utility VM per pod (same guest as Windows LCOW)"]
    gcs["GCS"] --> runc["runc"] --> c["containers"]
  end
```

The shim's controllers (pod, container, process, network, mounts) already reached the VM and guest through small interfaces. The port supplies Linux implementations below those interfaces and leaves the controllers and the guest alone:

| Piece | Windows host (ContainerPlat) | Linux host (this port) |
|---|---|---|
| VM lifecycle | HCS | OpenVMM's ttrpc VM service. The HCS document the shim already builds is translated into OpenVMM calls (`internal/vm/vmmanager`, `internal/openvmm`) |
| Host ↔ guest channel | Hyper-V sockets | OpenVMM hybrid vsock (Hyper-V sockets relayed to Unix sockets); `internal/gcs` now builds on Linux |
| Image layers | `windows-lcow` snapshotter, ext4 `layer.vhd` | `lcow` proxy snapshotter and differ ported to Linux, with **the same `layer.vhd` format** |
| Container scratch | `sandbox.vhdx` | sparse fixed-format `sandbox.vhd` |
| Pod NIC | HNS endpoint → VMBus NIC | CNI veth → tap (tc redirect) → fd passed to OpenVMM → VMBus NIC |
| Host bind mounts | HCS Plan9 server | Plan9 served by the shim on vsock port 564 (sandboxed helper per share) |
| CRI "this is LCOW" | containerd on Windows sees a `windows` spec section | a `base_runtime_spec` with `"windows": {}` (configuration only, no containerd change) |
| Guest (kernel, initrd, GCS) | C-ACI / LCOW guest | **unchanged** (Azure Linux 6.6 kernel built with 9p and the bridge) |

## Walkthrough: Ubuntu 26.04 in an LCOW pod on a Linux host

The run below comes from [`demo-ubuntu.sh`](demo-ubuntu.sh), driven over SSH from a Mac against an Azure Linux 3 VM that has MSHV. The raw transcript is saved locally (not committed) as `out/linux-port/demo/20261231T112539Z/transcript.txt`. To keep it readable:
- 64-character pod and container IDs are shortened to 12 characters (`a8be0ccf5299…` is the pod, `a6d9f8626eca…` the container);
- `/home/azureuser/hcsshim-linux-port` is shown as `~/hcsshim-linux-port`;
- long lines and lists are trimmed where marked `[…]`, and `time` output is cut to `real`;
- one-per-line `ls` output is joined onto one line, and JSON is laid out more compactly. No values are changed.

The tools used:
- **`crictl`:** the stock cri-tools client, pointed at the private containerd.
- **`uvmexec`:** a small Linux client for the shim's existing `DiagExecInHost` call, the Linux equivalent of `shimdiag exec`. It runs a command in the UVM itself rather than in a container.
- **`jsel`:** a few lines of Python that print chosen fields of the JSON output.

### 1. The host: MSHV, no KVM, upstream containerd

The host is an Azure Linux 3 L1 VM with the Microsoft Hypervisor exposed as `/dev/mshv`; there is no KVM. containerd is the upstream 2.4.4 release, with the shim registered as a runtime handler and the snapshotter as a proxy plugin.

```console
$ uname -sr; grep PRETTY_NAME /etc/os-release; nproc; free -g | head -2
Linux 6.18.58.mshv7-1.azl3
PRETTY_NAME="Microsoft Azure Linux 3.0"
8
               total        used        free      shared  buff/cache   available
Mem:              30           2          15           0          13          28
$ ls -l /dev/mshv /dev/kvm
ls: cannot access '/dev/kvm': No such file or directory
crw------- 1 root root 10, 260 Dec 28 21:58 /dev/mshv
$ crictl version
Version:  0.1.0
RuntimeName:  containerd
RuntimeVersion:  v2.4.4
RuntimeApiVersion:  v1
$ sed -n '1,14p' ~/hcsshim-linux-port/ctrd/conf.d/lcow.toml
[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.lcow]
  runtime_type = "io.containerd.runhcs.v1"
  runtime_path = "~/hcsshim-linux-port/shim/containerd-shim-lcow-v2"
  sandboxer = "podsandbox"
  snapshotter = "lcow"
  base_runtime_spec = "~/hcsshim-linux-port/shim/base-spec.json"
  pod_annotations = ["io.microsoft.*"]
  container_annotations = ["io.microsoft.*"]
  [plugins."io.containerd.cri.v1.runtime".containerd.runtimes.lcow.options]
    Debug = true
    LogLevel = "debug"
    SandboxPlatform = "linux/amd64"
    BootFilesRootPath = "~/hcsshim-linux-port/shim/LinuxBootFiles"
$ cat ~/hcsshim-linux-port/ctrd/conf.d/lcow-snapshotter.toml
[proxy_plugins.lcow]
  type = "snapshot"
  address = "~/hcsshim-linux-port/ctrd/run/lcow.sock"
[proxy_plugins.lcow-diff]
  type = "diff"
  address = "~/hcsshim-linux-port/ctrd/run/lcow.sock"
[…]
```

### 2. Pulling: each image layer becomes an ext4 `layer.vhd`

The pull names the `lcow` runtime handler, so containerd unpacks the image with the `lcow` snapshotter and differ. Each layer is converted with `tar2ext4` into a read-only ext4 image with a VHD footer, the same `layer.vhd` that Windows LCOW hot-plugs into the UVM. `file` reports these images as "ext2" because they have no journal, but they use ext4 features (extents, huge files). `conectix` is the VHD footer cookie.

```console
$ crictl rmi mcr.microsoft.com/mirror/docker/library/ubuntu:resolute
Deleted: mcr.microsoft.com/mirror/docker/library/ubuntu:resolute
$ cat pull-lcow.json
{"metadata":{"name":"pull","namespace":"default","uid":"pull-uid"},
 "annotations":{"io.containerd.cri.runtime-handler":"lcow"}}
$ time crictl pull --pod-config pull-lcow.json mcr.microsoft.com/mirror/docker/library/ubuntu:resolute
Image is up to date for sha256:5460c829cde1fdfeda7739cb11ab3368202f5a8e11767112f818355727bc4a48

real	0m2.582s
$ sudo find $snaps -name layer.vhd -newer t0 -exec ls -lsh {} +
114M -rw-r--r-- 1 root root 114M Dec 31 11:25 $snaps/5351/layer.vhd
 68K -rw-r--r-- 1 root root  65K Dec 31 11:25 $snaps/5352/layer.vhd
$ sudo file -b $snaps/5351/layer.vhd; sudo tail -c 512 $snaps/5351/layer.vhd | head -c 8; echo
Linux rev 1.0 ext2 filesystem data, UUID=00000000-0000-0000-0000-000000000000 (extents) (large files) (huge files)
conectix
```

(`$snaps` is `~/hcsshim-linux-port/ctrd/v2.4.4/lcow/snapshots`. "Image is up to date" is crictl's normal success message.)

### 3. The pod: one UVM per pod

`crictl runp` with the `lcow` handler makes containerd start the shim. The shim boots a UVM through OpenVMM, connects to GCS in the guest, and runs the pod's pause container inside the UVM. CNI has already set up the pod's network namespace, so the shim carries that network into the VM. The whole sandbox, including the VM boot, takes about 1.3 s.

```console
$ cat pod.json
{"metadata":{"name":"lcow-net","namespace":"default","uid":"lcow-net-uid","attempt":1},
 "hostname":"lcow-net",
 "dns_config":{"servers":["168.63.129.16"],"searches":["internal.example"]},
 "log_directory":"/tmp/lcow-pod-logs"}
$ time crictl runp --runtime lcow pod.json
a8be0ccf5299…

real	0m1.289s
$ crictl pods
POD ID              CREATED             STATE               NAME                NAMESPACE           ATTEMPT             RUNTIME
a8be0ccf52998       1 second ago        Ready               lcow-net            default             1                   lcow
```

The pod as CRI reports it. `info.pid` is the pause process's PID **inside the UVM** (compare the `ps` in step 6):

```console
$ crictl inspectp $POD | jsel status info.pid info.runtimeType info.runtimeOptions info.snapshotter info.runtimeSpec.linux.namespaces
```
```json
{
  "status": {
    "annotations": {},
    "createdAt": "2026-12-31T11:25:47.18943576Z",
    "id": "a8be0ccf5299…",
    "labels": {},
    "linux": { "namespaces": {} },
    "metadata": { "attempt": 1, "name": "lcow-net", "namespace": "default", "uid": "lcow-net-uid" },
    "network": { "additionalIps": [], "ip": "10.99.0.197" },
    "runtimeHandler": "lcow",
    "state": "SANDBOX_READY"
  },
  "info": {
    "pid": 199,
    "runtimeType": "io.containerd.runhcs.v1",
    "runtimeOptions": {
      "boot_files_root_path": "~/hcsshim-linux-port/shim/LinuxBootFiles",
      "debug": true,
      "log_level": "debug",
      "sandbox_platform": "linux/amd64"
    },
    "snapshotter": "lcow",
    "runtimeSpec": {
      "linux": {
        "namespaces": [
          { "type": "pid" }, { "type": "ipc" }, { "type": "uts" }, { "type": "mount" },
          { "path": "/var/run/netns/cni-c257f9ee-6501-1cb6-7a20-7b80589d4c72", "type": "network" }
        ]
      }
    }
  }
}
```

On the host, the pod is just two processes: the shim and its OpenVMM, controlled over a ttrpc socket. In the pod's network namespace, CNI's veth `eth0` sits beside the shim's `lcowtap0`. Traffic is redirected between them with tc, and OpenVMM holds the tap's fd as the backend of the UVM's VMBus NIC.

```console
$ ps -eo pid,comm,args | awk '$2 ~ /^(containerd-shim|openvmm)/'
 406235 containerd-shim ~/hcsshim-linux-port/shim/containerd-shim-lcow-v2 -namespace k8s.io -id a8be0ccf5299… -address […]
 406245 openvmm         ~/hcsshim-linux-port/shim/openvmm --rpc path=/run/hcsshim/vm/26d23c2590230f43/vm.sock,transport=ttrpc
$ sudo ip netns exec cni-c257f9ee-6501-1cb6-7a20-7b80589d4c72 ip -br link
lo               UNKNOWN        00:00:00:00:00:00 <LOOPBACK,UP,LOWER_UP>
eth0@if706       UP             f2:37:4f:59:a5:0e <BROADCAST,MULTICAST,UP,LOWER_UP>
lcowtap0         UNKNOWN        52:d0:3c:5f:60:55 <BROADCAST,MULTICAST,UP,LOWER_UP>
```

### 4. The container

The container is created and started with plain CRI calls. Two details in the JSON show the LCOW path at work:
- **`runtimeSpec.windows`:** this section, from the base runtime spec, tells CRI to treat the container as LCOW. Users are then resolved in the guest, and the rootfs is never mounted on the host.
- **`info.pid`:** this is again a PID inside the UVM.

```console
$ cat ctr-ubuntu.json
{"metadata":{"name":"ubuntu"},"image":{"image":"mcr.microsoft.com/mirror/docker/library/ubuntu:resolute"},
 "command":["/bin/sh","-c","echo hello from ubuntu in lcow; exec sleep infinity"],"log_path":"ubuntu.log"}
$ CTR=$(crictl create $POD ctr-ubuntu.json pod.json); echo $CTR
a6d9f8626eca…
$ crictl start $CTR
a6d9f8626eca…
$ crictl ps
CONTAINER           IMAGE                                                     CREATED                  STATE               NAME                ATTEMPT             POD ID              […]
a6d9f8626eca7       mcr.microsoft.com/mirror/docker/library/ubuntu:resolute   Less than a second ago   Running             ubuntu              0                   a8be0ccf52998       […]
$ crictl inspect $CTR | jsel status info.pid info.snapshotter info.runtimeSpec.root info.runtimeSpec.windows info.runtimeSpec.process.args
```
```json
{
  "status": {
    "annotations": {},
    "createdAt": "2026-12-31T11:25:48.616928493Z",
    "exitCode": 0,
    "finishedAt": "0001-01-01T00:00:00Z",
    "id": "a6d9f8626eca…",
    "image": {
      "annotations": {},
      "image": "mcr.microsoft.com/mirror/docker/library/ubuntu:resolute",
      "imageRef": "",
      "runtimeHandler": "",
      "userSpecifiedImage": ""
    },
    "imageId": "sha256:5460c829cde1fdfeda7739cb11ab3368202f5a8e11767112f818355727bc4a48",
    "imageRef": "mcr.microsoft.com/mirror/docker/library/ubuntu@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd",
    "labels": {},
    "logPath": "/tmp/lcow-pod-logs/ubuntu.log",
    "message": "",
    "metadata": { "attempt": 0, "name": "ubuntu" },
    "mounts": [],
    "reason": "",
    "resources": {
      "windows": {
        "affinityCpus": [], "cpuCount": "0", "cpuMaximum": "0", "cpuShares": "0",
        "memoryLimitInBytes": "0", "rootfsSizeInBytes": "0"
      }
    },
    "startedAt": "2026-12-31T11:25:48.77369753Z",
    "state": "CONTAINER_RUNNING",
    "stopSignal": "SIGNAL_SIGTERM",
    "user": { "linux": { "gid": "0", "supplementalGroups": [], "uid": "0" } }
  },
  "info": {
    "pid": 226,
    "snapshotter": "lcow",
    "runtimeSpec": {
      "root": { "path": "rootfs" },
      "windows": { "layerFolders": null },
      "process": { "args": [ "/bin/sh", "-c", "echo hello from ubuntu in lcow; exec sleep infinity" ] }
    }
  }
}
```
```console
$ crictl logs $CTR
hello from ubuntu in lcow
$ sudo find $snaps -name sandbox.vhd -newer t0 -exec ls -lsh {} +
192K -rw------- 1 root root 21G Dec 31 11:25 $snaps/5353/sandbox.vhd
192K -rw------- 1 root root 21G Dec 31 11:25 $snaps/5354/sandbox.vhd
```

The two `sandbox.vhd` files are the writable scratch disks of the pause container and the Ubuntu container: 21 GB sparse, 192 KB actually allocated.

### 5. Inside the container

From inside, this is an ordinary Ubuntu 26.04 container. The kernel, CPU count and memory, though, are the UVM's: kernel `6.6.165.2-lcow`, 2 vCPUs and about 1 GB, against the host's `6.18.58.mshv7`, 8 CPUs and 30 GB. The root filesystem is an overlay whose lower layers are the hot-plugged `layer.vhd` disks (`/run/mounts/scsi/…`). The upper layer is a directory on the container's scratch disk.

```console
$ crictl exec $CTR cat /etc/os-release
PRETTY_NAME="Ubuntu 26.04.1 LTS"
NAME="Ubuntu"
VERSION_ID="26.04"
VERSION="26.04.1 LTS (Resolute Raccoon)"
[…]
$ crictl exec $CTR uname -a
Linux lcow-net 6.6.165.2-lcow #1 SMP PREEMPT_DYNAMIC Wed Dec 30 00:52:31 UTC 2026 x86_64 GNU/Linux
$ crictl exec $CTR pwd
/
$ crictl exec $CTR ls /
bin  boot  dev  etc  home  lib  lib64  lost+found  media  mnt  opt  proc  root  run  sbin  srv  sys  tmp  usr  var
$ crictl exec $CTR mount
overlay on / type overlay (rw,relatime,lowerdir=/run/mounts/scsi/0_2_0:/run/mounts/scsi/0_3_0,upperdir=/run/mounts/scsi/0_4_0/scratch/a8be0ccf5299…/a6d9f8626eca…/upper,workdir=/run/mounts/scsi/0_4_0/scratch/a8be0ccf5299…/a6d9f8626eca…/work,uuid=on)
proc on /proc type proc (rw,nosuid,nodev,noexec,relatime)
tmpfs on /dev type tmpfs (rw,nosuid,size=65536k,mode=755)
devpts on /dev/pts type devpts (rw,nosuid,noexec,relatime,gid=5,mode=620,ptmxmode=666)
mqueue on /dev/mqueue type mqueue (rw,nosuid,nodev,noexec,relatime)
sysfs on /sys type sysfs (ro,nosuid,nodev,noexec,relatime)
cgroup on /sys/fs/cgroup type cgroup2 (ro,nosuid,nodev,noexec,relatime)
shm on /dev/shm type tmpfs (rw,nosuid,nodev,noexec,relatime,size=65536k)
/dev/sdb on /etc/hostname type ext4 (rw,relatime)
/dev/sdb on /etc/hosts type ext4 (rw,relatime)
/dev/sdb on /etc/resolv.conf type ext4 (rw,relatime)
$ crictl exec $CTR df -h
Filesystem      Size  Used Avail Use% Mounted on
overlay          20G   56K   19G   1% /
tmpfs            64M     0   64M   0% /dev
shm              64M     0   64M   0% /dev/shm
/dev/sdb         20G   96K   19G   1% /etc/hosts
$ crictl exec $CTR nproc
2
$ crictl exec $CTR free -m
               total        used        free      shared  buff/cache   available
Mem:             972         216         779         106         124         755
Swap:              0           0           0
$ crictl exec $CTR cat /etc/resolv.conf
search internal.example
nameserver 168.63.129.16
```

The network works like any other pod's. `apt` reaches the Ubuntu archive, installs packages into the container's scratch layer, and `ping` reaches `www.microsoft.com`. `eth0` in the container has CNI's address and the **same MAC as the host-side veth** (`f2:37:4f:59:a5:0e`, step 3): the shim gives the VMBus NIC that MAC, and GCS configures CNI's addresses and routes on it.

```console
$ crictl exec $CTR sh -c 'apt-get update 2>&1 | tail -5'
Get:15 http://archive.ubuntu.com/ubuntu resolute-updates/main amd64 Packages [1350 kB]
Get:16 http://archive.ubuntu.com/ubuntu resolute-updates/multiverse amd64 Packages [41.0 kB]
Get:17 http://archive.ubuntu.com/ubuntu resolute-backports/universe amd64 Packages [3308 B]
Fetched 29.4 MB in 1s (30.1 MB/s)
Reading package lists...
$ crictl exec $CTR sh -c 'DEBIAN_FRONTEND=noninteractive apt-get install -y -q iputils-ping iproute2 2>&1 | tail -4'
Setting up libtirpc3t64:amd64 (1.3.7-0.1ubuntu0.1) ...
Setting up iproute2 (6.19.0-1ubuntu1.1) ...
Processing triggers for procps (2:4.0.4-9ubuntu1) ...
Processing triggers for libc-bin (2.43-2ubuntu2.7) ...
$ crictl exec $CTR ip -br addr
lo               UNKNOWN        127.0.0.1/8 ::1/128
eth0             UP             10.99.0.197/24 fe80::f037:4fff:fe59:a50e/64
$ crictl exec $CTR ip route
default via 10.99.0.1 dev eth0
10.99.0.0/24 dev eth0 proto kernel scope link src 10.99.0.197
$ crictl exec $CTR ping -c 4 www.microsoft.com
PING e13678.dscb.akamaiedge.net (2.21.158.61) 56(84) bytes of data.
64 bytes from a2-21-158-61.deploy.static.akamaitechnologies.com (2.21.158.61): icmp_seq=1 ttl=52 time=2.52 ms
64 bytes from a2-21-158-61.deploy.static.akamaitechnologies.com (2.21.158.61): icmp_seq=2 ttl=52 time=2.57 ms
64 bytes from a2-21-158-61.deploy.static.akamaitechnologies.com (2.21.158.61): icmp_seq=3 ttl=52 time=19.4 ms
64 bytes from a2-21-158-61.deploy.static.akamaitechnologies.com (2.21.158.61): icmp_seq=4 ttl=52 time=3.32 ms

--- e13678.dscb.akamaiedge.net ping statistics ---
4 packets transmitted, 4 received, 0% packet loss, time 3005ms
```

### 6. Inside the utility VM

`uvmexec` asks the shim to run a command in the UVM itself, outside any container. The UVM boots the hcsshim initrd: `/init` starts GCS, which talks to the shim over vsock. GCS is the only real service. Beside it are the pod's `/pause` (PID 199) and the container's `sleep infinity` (PID 226), the same PIDs CRI reported.

```console
$ uvmexec uname -a
Linux 6.6.165.2-lcow #1 SMP PREEMPT_DYNAMIC Wed Dec 30 00:52:31 UTC 2026 x86_64 x86_64 x86_64 GNU/Linux
$ uvmexec cat /proc/cmdline
initcall_blacklist=virtio_vsock_init 8250_core.nr_uarts=0 panic=-1 quiet pci=off nr_cpus=2 brd.rd_nr=0 pmtmr=0 -- -e 1 /bin/vsockexec -e 109 /bin/gcs -v4 -log-format json -loglevel debug -disable-time-sync
$ uvmexec sh -c 'ps -o pid,args | grep -v "]$"'
PID   COMMAND
    1 /init -e 1 /bin/vsockexec -e 109 /bin/gcs -v4 -log-format json -loglevel debug -disable-time-sync
  177 /bin/gcs -v4 -log-format json -loglevel debug -disable-time-sync
  199 /pause
  226 sleep infinity
[…]
```

Every container filesystem piece is a SCSI disk hot-added through OpenVMM. The sizes line up with the files on the host:

| UVM disk | Size | Host file | Mounted at |
|---|---|---|---|
| `sda` | 776 KB | pause image `layer.vhd` | `/run/mounts/scsi/0_0_0` (ro) |
| `sdb` | 20 GB | pause container `sandbox.vhd` | `/run/mounts/scsi/0_1_0` |
| `sdc` | 64 KB | Ubuntu `layer.vhd` (65K) | `/run/mounts/scsi/0_2_0` (ro) |
| `sdd` | 113 MB | Ubuntu `layer.vhd` (114M) | `/run/mounts/scsi/0_3_0` (ro) |
| `sde` | 20 GB | Ubuntu container `sandbox.vhd` | `/run/mounts/scsi/0_4_0` |

```console
$ uvmexec cat /proc/partitions
major minor  #blocks  name

   8        0        776 sda
   8       16   20971520 sdb
   8       32         64 sdc
   8       48     115724 sdd
   8       64   20971520 sde
$ uvmexec sh -c 'mount | grep -e /run/mounts -e /run/gcs'
/dev/sda on /run/mounts/scsi/0_0_0 type ext4 (ro,relatime,norecovery)
/dev/sdb on /run/mounts/scsi/0_1_0 type ext4 (rw,relatime)
[… the pause container's bundle, overlay rootfs and sandbox mounts on sdb …]
/dev/sdc on /run/mounts/scsi/0_2_0 type ext4 (ro,relatime,norecovery)
/dev/sdd on /run/mounts/scsi/0_3_0 type ext4 (ro,relatime,norecovery)
/dev/sde on /run/mounts/scsi/0_4_0 type ext4 (rw,relatime)
/dev/sde on /run/gcs/pods/a8be0ccf5299…/a6d9f8626eca… type ext4 (rw,relatime)
overlay on /run/gcs/pods/a8be0ccf5299…/a6d9f8626eca…/rootfs type overlay (rw,relatime,lowerdir=/run/mounts/scsi/0_2_0:/run/mounts/scsi/0_3_0,upperdir=/run/mounts/scsi/0_4_0/scratch/a8be0ccf5299…/a6d9f8626eca…/upper,workdir=/run/mounts/scsi/0_4_0/scratch/a8be0ccf5299…/a6d9f8626eca…/work,uuid=on)
$ uvmexec df -h
Filesystem                Size      Used Available Use% Mounted on
dev                     462.4M         0    462.4M   0% /dev
tmpfs                   486.0M     32.0K    486.0M   0% /run
[…]
/dev/sda                756.0K    728.0K     16.0K  98% /run/mounts/scsi/0_0_0
/dev/sdb                 19.7G     96.0K     18.7G   0% /run/mounts/scsi/0_1_0
[…]
/dev/sdc                 44.0K     16.0K     28.0K  36% /run/mounts/scsi/0_2_0
/dev/sdd                111.4M    111.4M         0 100% /run/mounts/scsi/0_3_0
/dev/sde                 19.7G     56.3M     18.6G   0% /run/mounts/scsi/0_4_0
overlay                  19.7G     56.3M     18.6G   0% /run/gcs/pods/a8be0ccf5299…/a6d9f8626eca…/rootfs
```

GCS keeps each container's OCI bundle under `/run/gcs/pods/<pod>/<container>`. The 56 MB used on `sde` is what `apt` wrote. The newly installed `ping` binary is in the container's upper directory on that scratch disk, not in any image layer:

```console
$ uvmexec ls /run/gcs/pods/$POD
a6d9f8626eca…
a8be0ccf5299…
$ uvmexec ls /run/gcs/pods/$POD/$CTR
config.json
rootfs
runc.log
$ uvmexec ls /run/gcs/pods/$POD/$CTR/rootfs
bin  boot  dev  etc  home  lib  lib64  lost+found  media  mnt  opt  proc  root  run  sbin  srv  sys  tmp  usr  var
$ uvmexec sh -c 'ls -l /run/mounts/scsi/*/scratch/$POD/$CTR/upper/usr/bin/ping'
-rwxr-xr-x    1 root     root        159552 Oct 31  2025 /run/mounts/scsi/0_4_0/scratch/a8be0ccf5299…/a6d9f8626eca…/upper/usr/bin/ping
```

### 7. Teardown leaves nothing behind

After stopping and removing the container and pod, no shim or OpenVMM process, network namespace or scratch disk is left. The image layers stay cached for the next pod.

```console
$ crictl stop $CTR; crictl rm $CTR; crictl stopp $POD; crictl rmp $POD
a6d9f8626eca…
a6d9f8626eca…
Stopped sandbox a8be0ccf5299…
Removed sandbox a8be0ccf5299…
$ ps -eo comm | grep -c -e '^openvmm' -e '^containerd-shim'
0
$ ip netns | wc -l
0
$ sudo find $snaps -name sandbox.vhd | wc -l
0
```

## Where it stands

- **Conformance:** critest 1.38.0 on containerd 2.4.4 gives 92 passed, 27 failed and 50 skipped; on 2.3.9 it gives 90, 28 and 51. Nine of the failures are AppArmor tests that runc fails on the same host. The rest are listed in [STATUS.md](STATUS.md):
  - inherent to VM isolation: host namespaces, mount propagation, image volumes and port-forward;
  - also present in Windows LCOW: OOM reason, DNS options and supplemental groups;
  - privileged containers, which LCOW handles through its own annotation.
- **Stability:** 20 consecutive networked pods with bind mounts ran with no leaks.
- **Not done yet:**
  - confidential (SNP/IGVM) boot and security-policy parity with C-ACI;
  - a side-by-side critest run against Windows/HCS LCOW;
  - upstreaming the OpenVMM changes listed in [openvmm-gaps.md](openvmm-gaps.md).

Milestones and design decisions are in [PLAN.md](PLAN.md).
