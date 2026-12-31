# Linux-host port: remote build helpers

Scripts for the Linux-host (OpenVMM/MSHV) port. Run them on the development machine (macOS or Linux). They drive a **disposable** remote Linux host over SSH:

- The source of truth is this checkout. The remote host only ever holds copies pushed by these scripts, downloaded toolchains, and build outputs; never edit files there.
- `setup-host.sh` is the only script that changes the remote system (installs packages with `tdnf`). Everything else stays under `~/$LP_REMOTE_DIR` (default `~/hcsshim-linux-port`). The Azure Linux base is built there with `tdnf --installroot`, which needs `sudo` but doesn't touch the host's own packages.
- Outputs are copied back to `out/linux-port/` (ignored by Git) with `SHA256SUMS` and `build-info.txt`.

The port's milestones and status are in [PLAN.md](PLAN.md); the latest progress report is [STATUS.md](STATUS.md). [ExecutiveSummary.md](ExecutiveSummary.md) explains the scheme with a captured end-to-end run.

Tested against an Azure Linux 3 AMD64 MSHV L1 created by [uvmtester](https://github.com/KenGordon/uvmtester)'s `scripts/azure-linux-dev`.

## Configure

```sh
cp hack/linux-port/env.template.sh hack/linux-port/env.sh   # ignored by Git
$EDITOR hack/linux-port/env.sh                               # set LP_SSH_CONFIG, LP_SSH_HOST
```

## Use

```sh
hack/linux-port/setup-host.sh     # once per (re)created host: packages + Go from go.mod
hack/linux-port/build-initrd.sh   # push source, `make all` with an Alpine BASE, fetch outputs
hack/linux-port/push-source.sh    # just refresh the remote source copy
hack/linux-port/fetch-kernel.sh   # stage the Azure Linux 3.0 `kernel` bzImage under ~/$LP_REMOTE_DIR/kernel
hack/linux-port/build-kernel.sh   # then build that kernel with 9p and the bridge built in (for host bind mounts)
hack/linux-port/boot-openvmm.sh   # boot the newest initrd under OpenVMM on MSHV, fetch serial/OpenVMM logs
hack/linux-port/clean-host.sh     # remove ~/$LP_REMOTE_DIR (add --caches for Go caches)
```

## Booting under OpenVMM

`boot-openvmm.sh` is a stopgap for exploration until uvmtester supports what the hcsshim guest needs (tracked in uvmtester's `missing-for-hcsshim.md`). It is not acceptance evidence. Set `LP_OPENVMM` in `env.sh` to a local copy of the OpenVMM musl binary that uvmtester pinned (sha256 checked against `LP_OPENVMM_SHA256`). The script launches it with uvmtester's MSHV flags plus `--hv --vmbus-vsock-path`. It lets the guest run for `LP_BOOT_SECONDS`, then quits OpenVMM and copies `serial.log`, `openvmm.log`, `run-info.txt` and the probe's logs to `out/linux-port/boot/<ts>/`. See the script header for overrides.

The guest kernel is Azure Linux 3.0's standard `kernel` package (`fetch-kernel.sh`), which builds in the Hyper-V vsock, storage, network and utility drivers. The `kernel-uvm` kernel used by uvmtester's smoke tests lacks the Hyper-V socket driver (`CONFIG_HYPERV_VSOCKETS`), so GCS can't reach the host with it.

The packaged kernel has 9p and the bridge as modules, and the initrd carries no modules, so host bind mounts (Plan9) fail with it. `build-kernel.sh` builds the same kernel version from the public Azure Linux source (`LP_KERNEL_SRC_*`, sha256 checked) with the packaged config, those drivers built in, and module signing and BTF off. It points `kernel/vmlinuz` at the result; run `deploy-shim.sh` afterwards. `fetch-kernel.sh` goes back to the packaged kernel.

With VMBus enabled, OpenVMM relays a guest Hyper-V socket connection to service GUID `G` to the Unix socket `<vsock-path>_<G>`. For the GCS bridge (vsock port `0x40000000`) that is `vsock_40000000-facb-11e6-bd58-64006a7986d3`.

### Boot progress on vsock port 2056

Confidential boots have no serial console, and on a Windows L1 serial is awkward at best. So, like the test boots in `Makefile.bootfiles` (`out/simple.vmgs` and `out/v2056*.vmgs`, which run `boot/startup_simple.sh` or `boot/startup_v2056.sh`; production `out/kernel.vmgs` runs `boot/startup.sh` with no progress output), the default `LP_BOOT_MODE=startup` boots `rdinit=/startup_2056.sh`. The script is appended to the initrd at boot time as a second cpio archive, so the built initrd is unchanged. It writes `STAGE <name>` lines (`startup`, `init`, `init-exited rc=N`, `end`) to vsock port 2056 with `vsockexec`, then runs `/init -e 1 /bin/vsockexec -o 2056 -e 109 /bin/gcs ... -disable-time-sync`. GCS stdout goes to 2056 and its log to 109. Add `stage <name>` calls to mark further bring-up steps. `LP_BOOT_MODE=init` boots `rdinit=/init` directly with GCS logging to serial.

`LP_SERIAL=0` disables the guest UARTs (`8250_core.nr_uarts=0`, as the confidential images do), so vsock is the only output.

The script also streams the guest kernel log (`/dev/kmsg`) to vsock port 2058, and reports SCSI disks as they appear and disappear (`STAGE scsi-add sda size=… ro=… marker=…`, `STAGE scsi-remove sda`), rescanning the SCSI hosts as GCS does.

### OpenVMM VM service

`LP_VM_API=vmservice` starts OpenVMM as a ttrpc VM service (`--rpc path=<run>/vm.sock,transport=ttrpc`) instead of passing the VM configuration on the command line. `gcsprobe -vmservice` then creates, resumes and tears down the VM through `internal/openvmm/vmservice`, the Go client generated from OpenVMM's `vmservice.proto`. This is the management interface hcsshim will use; the CLI and REPL are for exploration only. With `LP_SCSI_TEST=1` the probe also hot-adds an lcow-format `layer.vhd` (made with `tar2ext4`) and a raw ext4 scratch disk, waits for the guest to report each with its marker file, then removes them. Gaps found in OpenVMM are listed in [openvmm-gaps.md](openvmm-gaps.md).

### Through the shim's VM manager

`LP_VM_API=vmmanager` runs `gcsprobe -vmmanager`, which boots the VM with the
shim's own code: an HCS document like the one `internal/builder/vm/lcow`
produces is handed to `internal/vm/vmmanager`, which on Linux starts OpenVMM
(`internal/openvmm`) and translates the document, and `internal/vm/guestmanager`
makes the GCS connection. `LP_CONTAINER_TEST` then runs through the managers.
Needs the patched OpenVMM.

### Patched OpenVMM

The port needs VM service features the pinned OpenVMM lacks (at present, SCSI
controllers with HCS's instance IDs; see [openvmm-gaps.md](openvmm-gaps.md)).
`build-openvmm.sh` builds the pinned commit plus `openvmm-patches/*.patch` on
the host (set `LP_OPENVMM_SRC` to a local OpenVMM clone; it installs Rust
under `~/$LP_REMOTE_DIR/toolchain` and the build packages with tdnf). Boot
with `LP_OPENVMM_REMOTE=openvmm-src/src/target/release/openvmm` to use it.

### Container test

`LP_CONTAINER_TEST=<OCI image archive on the host>` (vmservice only, patched
OpenVMM) runs the image as an LCOW container through `internal/gcs`, the way
the shim does: each layer is converted with `tar2ext4` to a `layer.vhd`, the
scratch is a raw ext4 disk, both are hot-added over SCSI and mapped with
`MappedVirtualDisk`, combined with `CombinedLayers`, and the container's init
process must print `hello from lcow` and exit 0. Make an archive with the
private containerd:

```sh
./containerd.sh ctr images pull --platform linux/amd64 docker.io/library/busybox:1.37
./containerd.sh ctr images export --platform linux/amd64 /tmp/busybox.oci.tar docker.io/library/busybox:1.37
# then move it under ~/$LP_REMOTE_DIR/images on the host
LP_VM_API=vmservice LP_SERIAL=0 LP_OPENVMM_REMOTE=openvmm-src/src/target/release/openvmm \
  LP_CONTAINER_TEST=images/busybox-1.37.oci.tar ./boot-openvmm.sh
```

`-disable-time-sync` is passed because the Azure Linux base has no `chronyd`, which GCS otherwise retries every few seconds. With `--hv`, GCS finds the Hyper-V PTP clock; without `--hv` it has none and exits.

OpenVMM connects to an existing listener; it does not create one. Unless `LP_GCS_PROBE=0`, the script cross-builds `gcsprobe/` on the Mac, copies it to the host, and starts it on the bridge socket before booting. The probe plays the host's role in the GCS bridge cold start: NegotiateProtocol v4, then Create and Start on the null container if the guest asks for them. The Linux GCS asks for neither. The probe then keeps the bridge open until the VM quits. The probe also serves init's entropy on port 1 and records the text streams on ports 2056 and 109 to `vsock-2056.log` and `vsock-109.log`, logging each `STAGE` line as it arrives. Its result appears as the `gcsprobe:` and `gcsprobe-stages:` lines in `run-info.txt` (the last stage shows how far the boot got), and the full log is in `probe.log`. It uses only the wire types in `internal/gcs/prot`, which now build on every OS.

## Private containerd

`containerd.sh fetch|start|stop|status|ctr|crictl` runs a pinned upstream containerd (`LP_CONTAINERD=2.3`, the default LTS, or `2.4`) as root on the remote host, entirely under `~/$LP_REMOTE_DIR/ctrd`: binaries, config, per-version root and state, socket and log. It never touches `/etc/containerd`, `/etc/cni` or a system containerd. For example:

```sh
hack/linux-port/containerd.sh fetch && hack/linux-port/containerd.sh start
hack/linux-port/containerd.sh ctr images pull docker.io/library/busybox:1.37
hack/linux-port/containerd.sh crictl info
```

Later steps add runtime handlers and proxy plugins as `conf.d/*.toml`.

## The shim under containerd

`deploy-snapshotter.sh start|stop|status` builds `cmd/containerd-lcow-snapshotter` for Linux and runs it as root on the host. It serves containerd's snapshots and diff APIs on `ctrd/run/lcow.sock` and registers them in `ctrd/conf.d/lcow-snapshotter.toml` as the proxy plugins `lcow` (snapshotter) and `lcow-diff` (the first differ, with `walking` as fallback). Image layers unpack into ext4 `layer.vhd` files and each container gets a sparse ext4 `sandbox.vhd` scratch, in the same `lcow-layer` mounts that containerd produces on Windows.

`deploy-shim.sh [initrd.img]` builds `containerd-shim-lcow-v2` for Linux and stages it on the host under `~/$LP_REMOTE_DIR/shim`. The patched OpenVMM goes beside it (the shim looks there first), and the kernel and initrd go in `LinuxBootFiles/`. It copies the CRI test configs in `cri/` to `~/$LP_REMOTE_DIR/cri`, and writes two CRI runtime handlers to `ctrd/conf.d/lcow.toml`. Both use the `lcow` snapshotter, pass `io.microsoft.*` pod and container annotations to the shim, and set `base_runtime_spec` to `shim/base-spec.json`. That spec is containerd's default spec plus `"windows": {}`, which makes CRI treat the containers as LCOW, as on a Windows host: users named by the image or pod are resolved in the guest, and the image rootfs is never mounted on the host (PLAN.md D9). The handlers:

- `lcow`: upstream containerd's default `podsandbox` sandboxer. CRI runs a pause container, and its task brings up the UVM. Use this one for containers.
- `lcow-sb`: the `shim` sandboxer, where CRI drives the UVM through the shim's Sandbox API. There is no pause container, so it can run pods but not containers.

Both use `runtime_type = "io.containerd.runhcs.v1"`, so that CRI passes runhcs options; the shim is found through a `containerd-shim-runhcs-v1` symlink that `containerd.sh` puts on containerd's PATH. Restart containerd after changing a handler or the snapshotter registration:

```sh
hack/linux-port/deploy-snapshotter.sh start
hack/linux-port/deploy-shim.sh
hack/linux-port/containerd.sh stop; hack/linux-port/containerd.sh start
c='hack/linux-port/containerd.sh crictl --timeout 200s'
pod=$($c runp --runtime lcow '~/hcsshim-linux-port/cri/pod-nonet.json')
ctr=$($c create $pod '~/hcsshim-linux-port/cri/ctr-busybox.json' '~/hcsshim-linux-port/cri/pod-nonet.json')
$c start $ctr; $c logs $ctr; $c exec $ctr mount
$c stop $ctr; $c rm $ctr; $c stopp $pod; $c rmp $pod
```

The test configs:
- `cri/pod.json` is a pod with its own network (CNI). `cri/ctr-net.json` prints its addresses, routes and resolv.conf, pings the bridge gateway and resolves a name.
- `cri/pod-nonet.json` is a host-network pod with `io.microsoft.cri.skip-pod-networking`, so the guest gives it a namespace without NICs. GCS rejects host-network pods without it, as on Windows.
- `cri/pod-host.json` is a host-network pod for `lcow-sb`.
- `cri/ctr-busybox.json` is a plain container; `cri/ctr-user.json` runs as `run_as_username: nobody`, which the guest resolves. `cri/ctr-ubuntu.json` runs Ubuntu 26.04 (`demo-ubuntu.sh`).
- `cri/pull-lcow.json` is a pod config for `crictl pull --pod-config`. Its `io.containerd.cri.runtime-handler: lcow` annotation makes containerd unpack the image with the `lcow` snapshotter at pull time rather than at container create.
- `cri/ctr-hostbind.json` has host bind mounts of `/tmp/lcow-share` (read-only), `/tmp/lcow-share/file.txt` (a single file) and `/tmp/lcow-rw` (writable); create them on the host first. It needs the kernel from `build-kernel.sh`.

### Host bind mounts

OpenVMM has no Plan9 server, so the shim serves Plan9 shares itself (`internal/plan9server`), with no guest change: GCS connects to vsock port 564 and names the share in the 9P attach, as with HCS. Each share has a helper process, the shim re-executed, in its own mount namespace: it bind-mounts the share (read-only, or only the allowed files for a single-file share) under the share name on a read-only tmpfs, chroots into it and serves 9P2000.L with `github.com/hugelgupf/p9`. Guest symlinks therefore resolve inside the share. Helpers exit with the shim, and their mounts go with them. Set `HCSSHIM_PLAN9_DEBUG=1` for `containerd.sh start` to log every 9P message.

### Pod networking

`containerd.sh start` loads the tun, bridge and tc modules. If `ctrd/cni/net.d` is empty, it writes a CNI config: bridge `lcow0` on 10.99.0.0/24 with NAT, plus portmap and firewall. It also accepts input from `lcow0` on hosts whose firewall drops it. For each interface CNI puts in the pod's network namespace, the shim does the following:
1. Creates a tap (`lcowtap0`, ...) in that namespace and joins it to the interface with tc redirects.
2. Passes the tap's fd to OpenVMM, which adds a VMBus NIC with the interface's MAC address.
3. Has GCS give that NIC the interface's addresses and routes in the guest.

The pod's DNS comes from the resolv.conf CRI writes for the pod; set `dns_config` where the host's resolv.conf points at a local stub (127.0.0.53).

### Conformance

`containerd.sh critest [args]` runs cri-tools' `critest` on the host against the private containerd, for example `containerd.sh critest --runtime-handler=lcow`; omit the handler for a runc baseline. PLAN.md M5.7 lists the results and the expected failures.

The shim and the snapshotter log to containerd's log and `ctrd/lcow/snapshotter.log`.

### Walkthrough and UVM exec

`demo-ubuntu.sh` runs an Ubuntu 26.04 container (`mcr.microsoft.com/mirror/docker/library/ubuntu:resolute`) in a networked pod. It pulls the image for the `lcow` handler (`cri/pull-lcow.json`), then inspects the pod and container through crictl, runs `apt` and `ping` in the container, and inspects the UVM. Finally it tears everything down and checks nothing is left. It saves the transcript to `out/linux-port/demo/<ts>/transcript.txt`.

`uvmexec/` is the Linux-host counterpart of `shimdiag exec`, which is Windows-only. `uvmexec <shim socket or bundle dir> <command> [args...]` runs a command in the UVM through the shim's `DiagExecInHost`, relaying its output through FIFOs; there is no terminal or stdin. `demo-ubuntu.sh` builds it and stages it as `~/$LP_REMOTE_DIR/bin/uvmexec`.

`build-initrd.sh` passes extra arguments to `make`, for example `build-initrd.sh DEV_BUILD=1`.

## Guest base rootfs

`LP_BASE` selects the `BASE` given to `make all`:

- `azl3` (default): Azure Linux 3.0 built from Azure Linux 3.0 RPMs on the remote host with `tdnf --installroot` (`remote/make-azl3-base.sh`), inside the remote working directory. It follows parma-azure's `internal/linux/azurelinux-build-config/utilityvm-base.json`: the same package list (`LP_AZL3_PACKAGES` in `common.sh`, including `moby-runc`), then its `remove-unused-files.sh` and `symlink-busybox.sh` steps. The result is reused until the package list changes; set `LP_REBUILD_BASE=1` to pick up newer RPMs. The output folder's `base-packages.txt` records the exact packages. Azure Linux is usr-merged, so builds pass `USR_MERGED_ROOTFS=1`.
- `alpine`: the pinned Alpine minirootfs. It is only for smoke-testing boot and GCS, because it has no `runc`.

Both build `gcs` with `GO_BUILD_TAGS=rego`, which the C-ACI Rego policy enforcer requires. Passing `GO_BUILD_TAGS=...` as a make argument overrides this.

Pinned inputs (Go version and hash, Alpine URL and hash, package lists) are in `common.sh`. `LP_GO_VERSION` must match the `go` directive in `go.mod`; the scripts fail if they differ. The Azure Linux package versions come from the live Azure Linux 3.0 repositories, not a pinned snapshot.
