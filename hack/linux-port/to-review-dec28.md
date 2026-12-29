# For review: containerd integration (summary)

Short version of M5 in [PLAN.md](PLAN.md). Non-confidential only; confidential mode is a later, separate step that will revisit these choices.

## Goal

`crictl` on the Linux L1 runs a Linux container inside an hcsshim UVM under OpenVMM on MSHV, driven by **unmodified upstream containerd 2.3.x** (LTS, the version hcsshim already depends on), then 2.4.x.

## Approach

- Reuse the existing sandbox-API shim, `containerd-shim-lcow-v2`. Its controllers (pod, container, process, SCSI) are shared; only the backends underneath are new.
- New VM backend drives OpenVMM through its ttrpc VM service API, not the interactive REPL.
- The existing host-side GCS bridge client (`internal/gcs`) is made to build on Linux, over OpenVMM's hybrid-vsock Unix sockets. The guest is unchanged.
- Layers come from a Linux port of containerd's Windows-only "lcow" snapshotter and differ, run as a containerd proxy plugin, producing the same ext4 `layer.vhd` format.
- Anything containerd lacks becomes a plugin or an upstream PR, never a fork.

## Steps

1. Private containerd on the L1 (pinned release binaries; never touches the host's containerd).
2. OpenVMM API spike: create, start and hot-add SCSI disks on MSHV. Gates step 4.
3. Bridge client on Linux: run `echo hello` in a container from a pre-made layer.
4. Linux VM backend for the shim's controllers.
5. Shim built for Linux: `crictl runp/create/start/exec/stop` with clean teardown.
6. Snapshotter: pull and run an unmodified registry image.
7. Networking: CNI tap device attached as a VMBus NIC.
8. Conformance: `critest` subset on 2.3.x and 2.4.x, compared with Windows LCOW.

Steps 1 and 2 can run in parallel.

## Decisions for you

- **Shim name on Linux:** same `containerd-shim-lcow-v2` with a `linux && lcow` build tag, or a new name? (`lcow` means Windows host today.) Upstream maintainers' view matters.
- **Layer format:** recommend the existing ext4 `layer.vhd` (everything reused; no guest change). The alternative is containerd's erofs snapshotter (no snapshotter to write, but the guest needs the erofs module and a new mount type).
- **VM config:** recommend translating the HCS VM document hcsshim already builds into an OpenVMM request (one meaning for options and annotations), rather than a separate OpenVMM builder.

## Main risks

- How complete OpenVMM's API is on MSHV, especially hot-add and hot-remove of disks.
- No Plan9 equivalent yet for host bind mounts.
- Per-process vsock listeners for container stdio.
- Unix socket path limit (108 characters) with hybrid-vsock names.
