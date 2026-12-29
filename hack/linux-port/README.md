# Linux-host port: remote build helpers

Scripts for the Linux-host (OpenVMM/MSHV) port. Run them on the development machine (macOS or Linux). They drive a **disposable** remote Linux host over SSH:

- The source of truth is this checkout. The remote host only ever holds copies pushed by these scripts, downloaded toolchains, and build outputs; never edit files there.
- `setup-host.sh` is the only script that changes the remote system (installs packages with `tdnf`). Everything else stays under `~/$LP_REMOTE_DIR` (default `~/hcsshim-linux-port`). The Azure Linux base is built there with `tdnf --installroot`, which needs `sudo` but doesn't touch the host's own packages.
- Outputs are copied back to `out/linux-port/` (ignored by Git) with `SHA256SUMS` and `build-info.txt`.

The port's milestones and status are in [PLAN.md](PLAN.md).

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
hack/linux-port/boot-openvmm.sh   # boot the newest initrd under OpenVMM on MSHV, fetch serial/OpenVMM logs
hack/linux-port/clean-host.sh     # remove ~/$LP_REMOTE_DIR (add --caches for Go caches)
```

## Booting under OpenVMM

`boot-openvmm.sh` is a stopgap for exploration until uvmtester supports what the hcsshim guest needs (tracked in uvmtester's `missing-for-hcsshim.md`). It is not acceptance evidence. Set `LP_OPENVMM` in `env.sh` to a local copy of the OpenVMM musl binary that uvmtester pinned (sha256 checked against `LP_OPENVMM_SHA256`). The script launches it with uvmtester's MSHV flags plus `--hv --vmbus-vsock-path`, and runs `/init -- /bin/gcs ... -disable-time-sync`. It lets the guest run for `LP_BOOT_SECONDS`, then quits OpenVMM and copies `serial.log`, `openvmm.log` and `run-info.txt` to `out/linux-port/boot/<ts>/`. See the script header for overrides.

The guest kernel is Azure Linux 3.0's standard `kernel` package (`fetch-kernel.sh`), which builds in the Hyper-V vsock, storage, network and utility drivers. The `kernel-uvm` kernel used by uvmtester's smoke tests lacks the Hyper-V socket driver (`CONFIG_HYPERV_VSOCKETS`), so GCS can't reach the host with it.

With VMBus enabled, OpenVMM relays a guest Hyper-V socket connection to service GUID `G` to the Unix socket `<vsock-path>_<G>`. For the GCS bridge (vsock port `0x40000000`) that is `vsock_40000000-facb-11e6-bd58-64006a7986d3`.

OpenVMM connects to an existing listener; it does not create one. Unless `LP_GCS_PROBE=0`, the script cross-builds `gcsprobe/` on the Mac, copies it to the host, and starts it on the bridge socket before booting. The probe plays the host's role in the GCS bridge cold start: NegotiateProtocol v4, then Create and Start on the null container if the guest asks for them. The Linux GCS asks for neither. The probe then keeps the bridge open until the VM quits. Its result appears as the `gcsprobe:` line in `run-info.txt`, and the full log is in `probe.log`. It uses only the wire types in `internal/gcs/prot`, which now build on every OS.

`build-initrd.sh` passes extra arguments to `make`, for example `build-initrd.sh DEV_BUILD=1`.

## Guest base rootfs

`LP_BASE` selects the `BASE` given to `make all`:

- `azl3` (default): Azure Linux 3.0 built from Azure Linux 3.0 RPMs on the remote host with `tdnf --installroot` (`remote/make-azl3-base.sh`), inside the remote working directory. It follows parma-azure's `internal/linux/azurelinux-build-config/utilityvm-base.json`: the same package list (`LP_AZL3_PACKAGES` in `common.sh`, including `moby-runc`), then its `remove-unused-files.sh` and `symlink-busybox.sh` steps. The result is reused until the package list changes; set `LP_REBUILD_BASE=1` to pick up newer RPMs. The output folder's `base-packages.txt` records the exact packages. Azure Linux is usr-merged, so builds pass `USR_MERGED_ROOTFS=1`.
- `alpine`: the pinned Alpine minirootfs. It is only for smoke-testing boot and GCS, because it has no `runc`.

Both build `gcs` with `GO_BUILD_TAGS=rego`, which the C-ACI Rego policy enforcer requires. Passing `GO_BUILD_TAGS=...` as a make argument overrides this.

Pinned inputs (Go version and hash, Alpine URL and hash, package lists) are in `common.sh`. `LP_GO_VERSION` must match the `go` directive in `go.mod`; the scripts fail if they differ. The Azure Linux package versions come from the live Azure Linux 3.0 repositories, not a pinned snapshot.
