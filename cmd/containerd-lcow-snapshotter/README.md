# containerd-lcow-snapshotter

The `lcow` snapshotter and differ for Linux hosts. containerd serves them as proxy plugins, so that the LCOW shim (`containerd-shim-lcow-v2`) gets image layers in the format it expects:

- each layer is unpacked into a `layer.vhd` (ext4 with a VHD footer, made by `tar2ext4`);
- each container gets a scratch, `sandbox.vhdx`, which here is a sparse raw ext4 image formatted with `mkfs.ext4`;
- all of it is presented as a single `lcow-layer` mount.

It is a port of containerd's Windows-only `plugins/snapshots/lcow` and `plugins/diff/lcow` (containerd v2.3.7). Only the scratch creation differs: the Windows snapshotter formats a VHDX in a utility VM. Once containerd builds those plugins on Linux, this proxy can go.

This directory is a separate Go module, so the hcsshim root module does not take on containerd's snapshotter, diff and content-store dependencies. It builds only for Linux:

```sh
cd cmd/containerd-lcow-snapshotter && GOOS=linux go build .
```

`hack/linux-port/deploy-snapshotter.sh` installs it on the test host; see the comment in `main.go` for the containerd configuration.
