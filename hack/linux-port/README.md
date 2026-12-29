# Linux-host port: remote build helpers

Scripts for the Linux-host (OpenVMM/MSHV) port. Run them on the development machine (macOS or Linux). They drive a **disposable** remote Linux host over SSH:

- The source of truth is this checkout. The remote host only ever holds copies pushed by these scripts, downloaded toolchains, and build outputs; never edit files there.
- `setup-host.sh` is the only script that changes the remote system (installs packages with `tdnf`). Everything else stays under `~/$LP_REMOTE_DIR` (default `~/hcsshim-linux-port`). The Azure Linux base is built there with `tdnf --installroot`, which needs `sudo` but doesn't touch the host's own packages.
- Outputs are copied back to `out/linux-port/` (ignored by Git) with `SHA256SUMS` and `build-info.txt`.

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
hack/linux-port/clean-host.sh     # remove ~/$LP_REMOTE_DIR (add --caches for Go caches)
```

`build-initrd.sh` passes extra arguments to `make`, for example `build-initrd.sh DEV_BUILD=1`.

## Guest base rootfs

`LP_BASE` selects the `BASE` given to `make all`:

- `azl3` (default): Azure Linux 3.0 built from Azure Linux 3.0 RPMs on the remote host with `tdnf --installroot` (`remote/make-azl3-base.sh`), inside the remote working directory. It follows parma-azure's `internal/linux/azurelinux-build-config/utilityvm-base.json`: the same package list (`LP_AZL3_PACKAGES` in `common.sh`, including `moby-runc`), then its `remove-unused-files.sh` and `symlink-busybox.sh` steps. The result is reused until the package list changes; set `LP_REBUILD_BASE=1` to pick up newer RPMs. The output folder's `base-packages.txt` records the exact packages. Azure Linux is usr-merged, so builds pass `USR_MERGED_ROOTFS=1`.
- `alpine`: the pinned Alpine minirootfs. It is only for smoke-testing boot and GCS, because it has no `runc`.

Both build `gcs` with `GO_BUILD_TAGS=rego`, which the C-ACI Rego policy enforcer requires. Passing `GO_BUILD_TAGS=...` as a make argument overrides this.

Pinned inputs (Go version and hash, Alpine URL and hash, package lists) are in `common.sh`. `LP_GO_VERSION` must match the `go` directive in `go.mod`; the scripts fail if they differ. The Azure Linux package versions come from the live Azure Linux 3.0 repositories, not a pinned snapshot.
