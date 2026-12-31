# hack/macos-port

Running hcsshim's LCOW stack on macOS: OpenVMM on Hypervisor.framework with the standard guest, and Virtualization.framework as a deferred track. Start with [ExecutiveSummary.md](ExecutiveSummary.md). See [PLAN.md](PLAN.md) for the plan, status and results, [UPSTREAM-ASKS.md](UPSTREAM-ASKS.md) for what the port needs from containerd, OpenVMM, hcsshim and Apple, and [APPLE-ASKS.md](APPLE-ASKS.md) for the Apple analysis.

Prerequisites: Go and Xcode command-line tools, plus Apple's `container` CLI (`brew install container && container system start`). Outputs go to `out/macos-port/` (ignored by Git).

| Script | What it does |
|---|---|
| `build-guest.sh` | Builds the guest `initrd.img` / `rootfs.tar.gz` / `delta.tar.gz`. Go is cross-compiled natively (tags `rego virtioguest`); C `init`/`vsockexec` and the Azure Linux 3.0 aarch64 base are built in an Azure Linux `container`, using the repository `Makefile`. |
| `build-kernel.sh`, `kernel-vz.config` | Builds the arm64 guest kernel `Image` (Azure Linux 6.6 source with the `kernel-vz.config` fragment: VZ device model built in, no Hyper-V) in an Azure Linux `container`. |
| `build-vzvmm.sh`, `vzvmm/` | Builds `vzvmm`, the Swift Virtualization.framework helper, and ad-hoc signs it with the virtualization entitlement (`~/hcsshim-macos-port/bin/vzvmm`). |
| `boot-vz.sh` | Boots the newest guest and kernel with `vzvmm` and connects `gcsprobe` over hybrid vsock (stages, logs, entropy and the GCS bridge). Extra arguments go to `gcsprobe`. |
| `containerd.sh`, `containerd-patches/` | Builds containerd v2.4.4 for darwin from a pinned commit plus `containerd-patches/` (CRI fixes for VM runtimes on darwin, proposed upstream; see PLAN MAC8), fetches crictl/critest, and runs a private containerd as the user (`fetch`, `start`, `stop`, `status`, `pull`, `ctr`, `crictl`, `critest`). |
| `hvf-probe.sh`, `kernel-hv.config` | D-M10/MAC3: runs the standard (Hyper-V device model) guest on OpenVMM's Hypervisor.framework backend, driven by gcsprobe through the VM service (`-scsi-test`, `-container-test`), or with `-vmmanager` through the shim's `vmmanager`/`guestmanager`. |
| `killtest.sh` | MAC3: SIGKILLs `gcsprobe -vmmanager` with the guest up and checks that OpenVMM goes too (the darwin lifeline). |
| `build-openvmm.sh`, `openvmm-patches/` | Builds OpenVMM for macOS from the pinned commit plus the Linux port's patches and the macOS ones (`$MP_STATE/openvmm-src`). |
| `deploy-snapshotter.sh` | MAC4: builds and runs the lcow snapshotter as the user and registers it (and its differ) with the private containerd. |
| `deploy-shim.sh` | MAC4: builds the shim, places a signed `openvmm` and the standard guest's boot files beside it, and writes the `lcow` runtime handler. Restart containerd after the first run. |
| `cri-smoke.sh [n]` | MAC4/MAC6: runs a pod with a busybox container through CRI `n` times, checks its log, exec and network (DNS, ping), and checks that teardown leaves nothing behind. |
| `demo-ubuntu.sh` | MAC8: walks through an Ubuntu pod through CRI (pull, pod, container, network, Plan9 bind mounts, stats, teardown) and saves the transcript under `out/macos-port/demo/`. |
| `stub-shim.sh`, `cri/` | MAC0 stub runtime handler; pod and container configs. |
| `vzdisk-e2e/` | Runs the disk scheme end to end: host `internal/vzdisk` ↔ guest `internal/guest/storage/scsi` (`virtioguest`, `share` disk backend). |

## Running a pod

```sh
hack/macos-port/containerd.sh start
hack/macos-port/build-openvmm.sh
hack/macos-port/deploy-snapshotter.sh
hack/macos-port/deploy-shim.sh
hack/macos-port/containerd.sh stop; hack/macos-port/containerd.sh start   # picks up the lcow handler
hack/macos-port/cri-smoke.sh
hack/macos-port/demo-ubuntu.sh
hack/macos-port/containerd.sh critest --runtime-handler=lcow   # about 20 minutes
```

`containerd.sh crictl …` drives the same pod by hand (`runp -r lcow cri/pod.json`, `create <pod> cri/ctr-busybox.json cri/pod.json`, `start`, `logs`, `exec`, `stopp`, `rmp`); `cri/ctr-ubuntu.json` runs `ubuntu:resolute` (MAC5). `cri/ctr-hostbind.json` (MAC7) bind-mounts `/tmp/lcow-share` read-only, `/tmp/lcow-share/file.txt` and `/tmp/lcow-rw` writable; create them first (`mkdir -p /tmp/lcow-share /tmp/lcow-rw; echo hi > /tmp/lcow-share/file.txt`). `lcow` is the default runtime and its `runtime_platforms` entry is `linux/arm64`, so `crictl pull` fetches Linux images into the lcow snapshotter (containerd-patches/0001).

## Disk scheme end to end

Run from the repository root:

```sh
S=/tmp/vzdisk-e2e K=out/macos-port/<ts>-kernel/Image
go build -o $S/bin/host ./hack/macos-port/vzdisk-e2e
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags virtioguest -o $S/bin/guest ./hack/macos-port/vzdisk-e2e
$S/bin/host host-attach $S/state
container run --rm --cap-add ALL -k $K \
  --mount type=bind,source=$S/state/disks/ro,target=/run/vz/disks/ro,readonly \
  -v $S/state/disks/rw:/run/vz/disks/rw -v $S/bin:/e2e \
  docker.io/library/golang:1.27 sh -c 'apt-get -qq update && apt-get -qq install -y e2fsprogs >/dev/null; /e2e/guest guest'
$S/bin/host host-tamper $S/state   # optional, then run the guest again
$S/bin/host host-detach $S/state
```

Transcript from macOS 27.3.1 on an M2 Max, with kernel `6.6.165.2-lcow-vz` from `build-kernel.sh`:

```text
host: built /tmp/vzdisk-e2e/state/layer.vhd (ext4 32768 bytes + dm-verity), root hash 5f938366fa6c7ee98d67b9ac5343f3058073a590edf0fa0d5822324323e44cb2
host: AddSCSIDisk controller=0 lun=0 read-only=true -> hard link /tmp/vzdisk-e2e/state/disks/ro/c0_l0
host: AddSCSIDisk controller=0 lun=1 read-only=false -> hard link /tmp/vzdisk-e2e/state/disks/rw/c0_l1
guest kernel: 6.6.165.2-lcow-vz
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

host: tampered with layer.vhd at offset 8192 (hello.txt data block)
guest: ReadVeritySuperBlock(/dev/loop0) root hash 5f938366fa6c7ee98d67b9ac5343f3058073a590edf0fa0d5822324323e44cb2 (this is what EnforceDeviceMountPolicy checks)
guest: reading /run/e2e/layer/hello.txt failed: read /run/e2e/layer/hello.txt: input/output error (dm-verity rejected the block)

host: RemoveSCSIDisk controller=0 lun=0 -> link removed
host: RemoveSCSIDisk controller=0 lun=1 -> link removed
host: sandbox.vhd now contains the ext4 filesystem the guest created (magic 0xEF53)
```

The tampered layer still reports the original root hash, because only a data block changed. dm-verity detects the change on read. If a host rewrites the hash tree as well, the root hash changes and `EnforceDeviceMountPolicy` rejects the mount.
