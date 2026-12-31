# Asks for Apple: virtualization and container support

The macOS port of hcsshim runs Linux containers from upstream containerd and crictl, in a per-pod Linux utility VM (UVM), as described in [PLAN.md](PLAN.md). Windows (HCS) and Linux (OpenVMM) run the same design.

## Re-tiered for the OpenVMM path (MAC9)

The port now runs on **OpenVMM over Hypervisor.framework** with the standard LCOW guest (decision D-M10, working end to end since MAC8). Virtualization.framework (VZ), with the Swift helper `vzvmm`, is a deferred secondary track. That changes what we need from Apple:

| Item | On the OpenVMM path | Why |
|---|---|---|
| **A2: a confidential VM mode** | **The one ask.** | Confidential containers need hardware isolation and attestation, whatever the VMM. |
| A1: block-device hot-plug | Not needed | OpenVMM emulates VMBus SCSI, with hot-plug, on Hypervisor.framework. The VZ disk-file workaround isn't used. It comes back only if the VZ track resumes. |
| N1: a paravirtual clock | Not needed | OpenVMM's Hyper-V timesync IC keeps the guest clock (a patch to OpenVMM's VM service, not an Apple ask). |
| N2: VM networking without the restricted entitlement | Not needed | OpenVMM's Consomme NAT gives each VM a network through ordinary sockets, with no entitlement. |
| N3, N5: a non-Swift control interface; hybrid vsock | Not needed | The shim drives OpenVMM over its VM service; OpenVMM relays hvsocket ports to Unix sockets. |
| N4, N6, N7, N10 | Not needed | VZ-specific. |
| N8: Containerization's VM layer for containerd | Not needed | Strategic only. |
| N9: virtualization on hosted macOS CI | Still useful | It applies to Hypervisor.framework too, but self-hosted runners work. |

Hypervisor.framework itself has given the port everything it needed. OpenVMM's HVF backend doesn't use the in-kernel GIC yet (GICv3 register warnings), but that is OpenVMM's to fix ([UPSTREAM-ASKS.md](UPSTREAM-ASKS.md)), not Apple's.

So the message to Apple is short: **confidential VMs on Apple silicon (A2)**. The rest of this document is the VZ-track analysis, kept for the day the VZ track resumes.

## The VZ track analysis

Each item below was judged on three things:
- **Essential:** does the port, or an important use of it, depend on it?
- **Workaround:** how good is what we do without it? *Good* means little cost or risk. *Tolerable* means it works but costs performance, code or features. *Nasty* means fragile, a lot of extra code, or a hard limit. *None* means no workaround is possible.
- **Reasonable:** is it fair to ask Apple, or is it already in our control? A custom guest kernel is already supported (`VZLinuxBootLoader`, `container run -k`), so kernel-configuration requests are not asks.

The facts come from macOS 27.3.1, Virtualization.framework, `container` 1.8.0 and public documentation.

### Where we genuinely need Apple

Only Apple can fix these, and the workaround is nasty or doesn't exist.

| # | Ask | Essential | Workaround today | Why it needs Apple |
|---|---|---|---|---|
| **A1** | **Hot-plug of block devices on a running VM:** attach and detach virtio-blk (or another block) devices after `start()`, with read-only and caching/sync options. | **Yes.** Every container start attaches image layers and a scratch disk to the running UVM; this is how hcsshim works on HCS and OpenVMM. | **Nasty.** Layers and scratch are hard-linked into a virtio-fs share and loop-mounted in the guest (D-M2). Every uncached read is a FUSE round trip. It needs our own guest code for device arrival and removal (`scsi_vz.go`) and a same-volume restriction for hard links. Host-side file semantics stand in for a device, which complicates any confidential story. | VZ devices are fixed when the VM is configured; only USB mass storage can be attached at runtime, and it is slow and unsuitable. Nothing outside the framework can add a virtio device. |
| **A2** | **A confidential VM mode on Apple silicon:** guest memory isolated from the host, measured launch (kernel, initrd, command line) and a remote attestation report the guest can request, as with SEV-SNP and TDX. | **Yes, for confidential containers** (C-ACI parity). Not needed for the basic port. | **None.** The guest already runs dm-verity, dm-crypt and Rego policy unchanged (hook: `scsi.AttachCheck`), and layer integrity holds. But without hardware isolation and attestation, no confidentiality claim is possible. | It needs a hardware and hypervisor root of trust. |

### Nice to have

**Do not raise these proactively.** Asking a partner team for things we don't need costs credibility. Only A1 and A2 go to Apple. This section is a record of the workarounds we live with, and it lists what we would mention only if Apple asks what else would help. The workaround column says which are merely *tolerable* (N1, N2) and which are *good* (N3 onwards); N1 and N2 are the only ones worth mentioning even then.

| # | Ask | Workaround today | Workaround rating |
|---|---|---|---|
| N1 | **A paravirtual clock:** virtio-rtc, a PTP clock like Hyper-V's or KVM's, or a time-sync channel, with a guest notification after host sleep and wake. Wrong time breaks TLS, logs and token expiry, and a Mac sleeps far more often than a server. | The GCS's Hyper-V PTP sync is disabled. The shim pushes host time over the bridge on wake (it needs a host wake notification and a new GCS message), or the guest runs NTP over the network. Both are new code, and time drifts until corrected. | Tolerable |
| N2 | **Isolated multi-network VM networking without the restricted `com.apple.vm.networking` entitlement:** several host-only or bridged vmnet networks, MAC and MTU control, and a way to learn the guest IP. Needed for Kubernetes-like pod IPs and pod-to-pod traffic. | Shared NAT works with one NIC fixed at boot, which suits a per-pod UVM. Pod isolation, pod-to-pod routing or bridging uses a user-space network stack on `VZFileHandleNetworkDeviceAttachment`, as Lima and Podman do (for example gvisor-tap-vsock). That costs performance and adds a component. CRI netns is a separate containerd issue (D-M3). | Tolerable |
| N3 | A supported control interface usable without Swift or Objective-C (C API, XPC service or daemon protocol). | The Swift `vzvmm` helper process (D-M1), like OpenVMM on Linux. It also isolates the entitlement and VMM crashes from the shim. The costs are one small Swift package, signing and our own RPC protocol. | Good |
| N4 | Adding and removing virtio-fs devices at runtime. | A pool of shares configured at boot, with `VZVirtioFileSystemDevice.share` replaced at runtime (apple/containerization #944), or a single share whose contents the host manages. That covers pod volumes and bind mounts (MAC8). | Good |
| N5 | Host access to guest vsock as Unix sockets ("hybrid vsock"), or host `AF_VSOCK`. | `vzvmm` relays each port to a Unix socket, using OpenVMM's conventions. That costs one copy per byte on stdio; the bridge and log traffic is small. | Good |
| N6 | Memory elasticity: free-page reporting, memory hot-plug, vCPU hot-add. | The traditional balloon device (`VZVirtioTraditionalMemoryBalloonDevice`) driven by the shim, and UVMs sized at pod creation. That is fine for a developer machine. | Good |
| N7 | Virtio-fs tuning: cache mode, entry and attribute timeouts, DAX. | The guest polls for new disk files (as the SCSI rescan does), and the loop device uses direct I/O. Measured in MAC3. | Good |
| N8 | A way to expose Containerization's VM layer to containerd (shim, sandboxer or VM service). | Our own shim and `vzvmm`. This matters strategically, since it would give a shared macOS VMM path for containerd, but nothing is blocked. | Good |
| N9 | Nested virtualization on hosted macOS CI runners, or guidance for headless VZ in CI. | Self-hosted Apple-silicon runners for `vzvmm` and boot tests. Unit tests and builds run anywhere. | Good |
| N10 | A host-chosen action on guest reset (stop instead of restart), like OpenVMM's `GuestPowerActions` or HCS. Today a Linux guest that panics with `panic=-1` reboots in place and the VM is never reported stopped (seen in MAC1). | A reset drops every guest vsock connection, so the host treats the loss of the GCS bridge as VM exit and tears the VM down (VZ track V2 in PLAN.md). | Good |

### Bugs and polish to report (issues, not asks)

| # | Issue |
|---|---|
| R1 | `container`: when a custom kernel (`container run -k`) panics because init exits (in our case `vminitd` needed `binfmt_misc` built in), `container run` never returns. A later `container rm` of the stopped container hangs and blocks every other `container run` until `container system stop/start`. The run should fail and report the panic. |
| R2 | `container`: Homebrew builds report `commit: unspeci` in `--version`, and the downloaded kernel and init image are not checksum-pinned. That makes reproducible builds harder; we pin every other input by sha256. |
| R3 | `container`: document the kernel configuration that `vminitd` needs (for example `binfmt_misc` and cgroup v2 controllers), so custom kernels can be checked before they boot. |

### Withdrawn

- **Device-mapper (dm-verity, dm-crypt) in the default `container` kernel.** Custom kernels are supported, and our own guest kernel has dm built in. Verity layers are built and measured on the macOS host by `tar2ext4`/`integrity-vhd` (plain Go), so a Linux build environment doesn't need dm-verity. It was only wanted for running the guest mount test inside a `container` VM, and `container run -k` with our kernel does that.
- **Compressed arm64 kernel images in `VZLinuxBootLoader`.** We ship the uncompressed `Image`. It's bigger, but that doesn't matter.
- **A documented `vminitd` protocol.** We use our own GCS; interoperating with `vminitd` isn't a goal.
- **Network device hot-plug.** Not needed: with one UVM per pod, the NIC is configured at boot.
- **Runtime hot-plug on the Containerization VZ backend** (apple/containerization #767). This is the same as A1 and N4 from the container side.

### Already good (no ask)

- **Loop devices on virtio-fs files work.** Direct I/O is kept, and read-only shares are enforced on the host. The disk scheme rests on this.
- **Custom guest kernels** boot under VZ and under `container run -k`.
- **`container` builds everything locally:** `tdnf --installroot`, static glibc binaries and a full kernel. It installs from Homebrew without admin rights.
- **Rosetta for Linux** gives a route to amd64 images (D-M6), and **save and restore** a route to fast pod start.
