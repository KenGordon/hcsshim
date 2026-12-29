# Repository guidance

## Architecture and current port direction

- This Go module provides Windows HCS/HNS host APIs and container tooling. The LCOW v2 shim (`cmd/containerd-shim-lcow-v2`, built with `windows && lcow`) manages a Linux utility VM through host-side code such as `internal/uvm`; the Linux guest agent is a separate binary in `cmd/gcs`, with guest-side runtime and transport code under `internal/guest`.
- Attested container policy is implemented across `pkg/securitypolicy` and `internal/regopolicyinterpreter`, then enforced by guest/runtime call paths. Keep the existing C-ACI/CCE policy schema and enforcement semantics compatible across host implementations.
- The planned Linux-host work is staged: first build a Linux `uvmtester` around OpenVMM that boots an ordinary, non-confidential Linux guest. Base its versioned Linux JSON contract and lifecycle on OpenVMM's actual management interface, not on HCS JSON. Defer SNP, GCS/containerd integration, snapshotter, and VM snapshot/restore work until the earlier lifecycle stages are validated. The current Linux guest agent is not itself a Linux host runtime.
- The repository has two Go modules: the root and `test/`. Run module commands from the appropriate directory; `./...` at the root does not include `test/`.

## Build, test, and lint

Use the Go version declared in `go.mod`.

Linux guest-agent build:

```sh
go build ./cmd/gcs
```

Windows LCOW shim build (run on Windows):

```powershell
$env:GOOS="windows"
go build -tags lcow ./cmd/containerd-shim-lcow-v2
```

To package the guest agent with a base root filesystem, create a rootfs tarball and set `BASE` as in `README.md`, then run `BASE=./base.tar.gz make all`; this produces `out/initrd.img` and `out/rootfs.tar.gz`.

Focused Linux tests used by CI:

```sh
go test ./internal/guest/...
go test ./internal/regopolicyinterpreter/...
go test -tags=rego ./pkg/securitypolicy/...
```

Run one test by package and name, for example:

```sh
go test ./internal/guest/runtime/hcsv2 -run '^TestRegisterAndResolveSandboxRoot$' -count=1
```

`make test` is a guest-only shortcut for `go test -v ./internal/guest/...`. On a Windows host, the main shim test variants are:

```powershell
go test ./...
go test -tags=lcow ./...
go test -tags=wcow ./...
```

The `test/` module has its own test dependencies and commands. For example, run LCOW parity tests from that module on Windows:

```powershell
cd test
go test -tags=lcow ./parity/...
```

For a single test in that module, use the same `-run '^TestName$' -count=1` flags with its package path. Linux and Windows CI each exercise different platform-specific packages; use the relevant host OS and build tags when validating host changes.

Lint both modules, on the target OSes and with applicable shim tags:

```sh
golangci-lint run
(cd test && golangci-lint run)
GOOS=linux golangci-lint run
GOOS=windows golangci-lint run --build-tags lcow
GOOS=windows golangci-lint run --build-tags wcow
```

When changing generated code, regenerate rather than hand-editing generated outputs. The repository documents `go generate ./...` in both modules; protobuf updates use `scripts/Update-Proto.ps1`.

### Linux-host port: remote builds

`hack/linux-port/` scripts run on the development machine and drive a disposable Linux MSHV host over SSH (see its README). The local checkout is the source of truth. Never edit files on the remote host; change them locally and rerun the script.

```sh
hack/linux-port/setup-host.sh    # only step that changes the remote system
hack/linux-port/build-initrd.sh  # push source, build Azure Linux 3.0 base + `make all` remotely, fetch out/linux-port/<ts>-<commit>-<base>/
hack/linux-port/fetch-kernel.sh  # stage the Azure Linux 3.0 kernel (Hyper-V drivers built in) on the host
hack/linux-port/boot-openvmm.sh  # boot the newest initrd under OpenVMM/MSHV with VMBus vsock; fetch logs to out/linux-port/boot/<ts>/
```

## Codebase conventions

- Platform and feature variants are selected with Go build constraints such as `linux`, `windows`, `windows && lcow`, and `windows && wcow`. Keep OS-specific implementations and tests behind the corresponding constraints; the LCOW shim tag does not mean a Linux-hosted shim.
- Security-policy enforcement points span the enforcer interface and implementations, runtime call sites, Rego API/framework/policy files, serialization, and tests. Follow the checklist in `pkg/securitypolicy/README.md`, including its API versioning guidance; do not introduce a Linux-only policy dialect.
- Generated syscall bindings, protobufs, mocks, and Windows resource files have generator directives or scripts. Update their source definitions and run the relevant generator.
- Contributions require DCO sign-off (`git commit --signoff`) as described in `README.md`.
