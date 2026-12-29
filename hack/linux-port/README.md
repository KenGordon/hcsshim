# Linux-host port: remote build helpers

Scripts for the Linux-host (OpenVMM/MSHV) port. Run them on the development machine (macOS or Linux). They drive a **disposable** remote Linux host over SSH:

- The source of truth is this checkout. The remote host only ever holds copies pushed by these scripts, downloaded toolchains, and build outputs; never edit files there.
- `setup-host.sh` is the only script that changes the remote system (installs packages with `tdnf`). Everything else stays under `~/$LP_REMOTE_DIR` (default `~/hcsshim-linux-port`).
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

`build-initrd.sh` passes extra arguments to `make`, for example `build-initrd.sh USR_MERGED_ROOTFS=0`.

Pinned inputs (Go version and hash, Alpine minirootfs URL and hash, package list) are in `common.sh`. `LP_GO_VERSION` must match the `go` directive in `go.mod`; the scripts fail if they differ.

The Alpine minirootfs base is enough to boot `init` and `gcs`. It does not contain the extra tooling a production LCOW rootfs has (for example `runc`), so running containers needs a different `BASE`.
