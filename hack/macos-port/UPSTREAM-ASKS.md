# Upstream asks from the macOS port (MAC9)

This is what the macOS port of hcsshim (OpenVMM on Hypervisor.framework, the standard LCOW guest, upstream containerd built for darwin) needed from the projects it builds on. Each item gives the evidence from this port, whether a patch exists, and how much it matters. The port runs today with the patches applied locally; nothing below blocks it.

The rule for every list: ask only for what the port actually needed, with the evidence. Things we can live with are recorded as such, not asked for.

Summary:

| Project | Patches ready | Asks without a patch | Where |
|---|---|---|---|
| containerd (CRI) | 4 | 3 | `containerd-patches/` |
| OpenVMM | 2 (macOS-relevant; 1 more from the Linux port) | 2 | `openvmm-patches/`, `../linux-port/openvmm-patches/` |
| hcsshim | the `macos-port` branch | – | this branch |
| Apple | – | 1 (2 if the VZ track resumes) | [APPLE-ASKS.md](APPLE-ASKS.md) |

## containerd

containerd's CRI on darwin assumes the pod runs on the host's platform. For a VM runtime that runs Linux guests that is wrong everywhere it matters: pulls, container specs, metrics and the pause spec. The four patches fix the parts that are small and self-contained. They are against v2.4.4, each with a commit message and tests, and `containerd.sh fetch` applies them.

### Patches ready to propose

| Patch | Problem (evidence) | Change | Impact |
|---|---|---|---|
| `0001-cri-pull-images-for-the-runtime-handler-s-platform` | CRI pulled every image for `platforms.DefaultSpec()`. On darwin that is a darwin image, so `crictl pull` and every critest pull failed (critest: 0 passed). A pull with no runtime handler also ignored the default runtime's snapshotter. | PullImage pulls and unpacks for the handler's `runtime_platforms` platform and snapshotter. A pull that names no handler is for the default runtime, as a sandbox without a handler is. | Essential for any VM runtime on darwin. It touches no Linux behaviour unless `runtime_platforms` sets a platform. |
| `0002-cri-podsandbox-reports-the-runtime-s-platform` | `podsandbox`'s `Platform()` returned the host's platform. CRI then built darwin specs for Linux containers (no namespace paths, bare bind options, no `/etc/hosts`) and could not decode their metrics: "container metrics for platform darwin: not implemented" (5 critest stats specs). | `Platform()` returns the sandbox runtime's `runtime_platforms` platform, else the host's. | Essential. Runtimes without a `runtime_platforms` platform are unaffected. |
| `0003-cri-stopcontainer-waits-for-an-exit-being-handled` | When a container's task was not found, StopContainer returned success even while the container was still running. That is the case while the exit handler is deleting the task of a container that has just exited, and a following RemoveContainer then failed with "container is still running" (critest image-identifier consistency). The window is small with runc; an LCOW task delete releases disks in the guest (about 100 ms). | StopContainer waits, for at most 10 s, for the exit to be recorded. | A real race on every platform. Any runtime with a slow delete hits it, including Windows LCOW. |
| `0004-cri-podsandbox-gives-vm-runtimes-on-other-hosts-the-pod-s-hostname-dns-and-annotations` | On hosts other than Linux and Windows, the pause spec had annotations only: no process, hostname, DNS or passthrough `pod_annotations` (critest: hostname and DNS failed). | The pause spec gets the pause image's process, the pod's hostname and passthrough annotations, and, for a pod with a DNS config, its `resolv.conf` (as Linux CRI adds for Kata). | Needed by any VM runtime on darwin or freebsd. |

### Asks without a patch

| Ask | Evidence | Workaround today | Rating |
|---|---|---|---|
| **A pod IP and port mappings for VM runtimes on darwin.** Darwin CRI treats every pod as host-network: no netns and no pod IP, and the pod's port mappings never reach the runtime. A sandboxer-reported IP (the sandbox API has a field for it) and the port mappings in the pause spec or sandbox API would let the runtime own networking. `PortForward` isn't implemented on darwin either. | The 3 remaining critest networking failures (port mapping ×2, portforward). | The shim gives every pod a Consomme NAT network of its own, which works for outbound traffic. Nothing can reach a pod from the host. | Essential for Kubernetes-like use, not for a developer machine. Raise it as a design discussion, with the sandbox API as the natural place. |
| **Container I/O on darwin that doesn't hold an OS thread per FIFO.** Go doesn't poll FIFOs on darwin (kqueue misses the last writer's close, golang/go#24164), so each FIFO read holds a thread. CRI reads every container's stdout and stderr, about 2 threads per container. | critest's 5000-container listing passed once, and in another run containerd died with `fatal error: thread exhaustion`: 9,967 threads were blocked in FIFO reads, against Go's limit of 10,000. macOS allows 16,384 threads per process. | None; keep well below about 4,500 containers per containerd. | A real limit for any runtime under containerd on darwin. It is not urgent for a developer machine. The fix may belong in `containerd/fifo` or Go. |
| **Build the pause spec for the runtime's platform.** On darwin the pause spec still has no `linux` section and doesn't get the handler's `base_runtime_spec`. | The shim completes it (`completeSandboxSpec`): Linux namespaces, masked and read-only paths, and the default mounts. | Good. The shim only acts when the `linux` section is missing. | Nice to have; it would remove shim code. Mention it with `0004`. |

## OpenVMM

The port uses OpenVMM's VM service (`--rpc`, ttrpc) with its Hypervisor.framework backend, pinned at `MP_OPENVMM_COMMIT` (`common.sh`). `build-openvmm.sh` applies the patches. The Linux port's list ([../linux-port/openvmm-gaps.md](../linux-port/openvmm-gaps.md)) still applies; these are the items the macOS port hit.

### Patches ready to propose

| Patch | Problem (evidence) | Change | Impact |
|---|---|---|---|
| `../linux-port/openvmm-patches/0002` (timesync IC) | The VM service offered only the shutdown IC. An arm64 guest has no RTC, so it started in 1970, and TLS and `apt` failed. | Offer the timesync IC from the VM service, as the CLI does. | Essential on arm64. |
| `openvmm-patches/0001` (Consomme ICMP on macOS) | Consomme dropped every ICMP reply on macOS. macOS returns the IP header of an ICMP datagram socket with `ip_len`/`ip_off` in host byte order, and `ip_len` excluding the header (`ping` failed). | Restore the header on macOS before forwarding. | Needed for ICMP on macOS hosts. |
| `../linux-port/openvmm-patches/0001` (SCSI controllers) | From the Linux port, and needed here too: empty, numbered SCSI controllers with the instance IDs the guest expects. | `DevicesConfig.scsi_controllers`. | Essential for LCOW on any host. |

### Asks without a patch

| Ask | Evidence | Workaround | Rating |
|---|---|---|---|
| **GICv3 CPU-interface registers on the HVF backend.** Every boot logs "unknown system register" for `ICC_CTLR_EL1`, `ICC_PMR_EL1`, `ICC_IGRPEN1_EL1` and `ICC_BPR1_EL1`: reads return zero and writes are ignored. Hypervisor.framework has had an in-kernel GIC since macOS 15 (`hv_gic_*`). | `openvmm.log` of every VM. | None needed so far: interrupts work and the guest runs normally. | Report as an issue with the log. Not urgent, but a correctness risk under load or with interrupt priorities. |
| **Honour `SCSIDisk.type` in the VM service** (Linux list, item 6). | The scratch must be named `sandbox.vhd` rather than `.vhdx`, because the format is picked by file extension. | `layers.LCOWScratchFile` uses `.vhd` on non-Windows hosts. | Good workaround; it is already on the Linux list, so don't repeat it. |

Consomme NICs can only be added at VM creation (Linux list, item 9). That suits one VM per pod, so it isn't an ask.

## hcsshim (Microsoft/hcsshim)

The `macos-port` branch is the proposal. It builds the new shim (`containerd-shim-lcow-v2`) and the lcow snapshotter for darwin, alongside the Linux port they extend. Changes reviewers should see separately:

- **Build tags and darwin files.** The Linux port's patterns gain `|| darwin`. Host files that are really OpenVMM-generic are shared (`linux || darwin`), and darwin variants cover the VM lifeline, Consomme networking and the Plan9 server.
- **A fix for every host:** a shim whose implicit-sandbox VM failed to be created ignored `Shutdown` and stayed running (`service_podsandbox.go`).
- **A fix for every host:** killing a container's init process before it was started left the container in Created, and the shim published no `TaskExit`. CRI waits for that exit, so a pod with such a container could never be stopped. It happens when containerd dies between task create and start. The container now moves to Stopped and the exit is published, as runc's shim does (`linuxcontainer.KillProcess`, `killInternal`).
- **The Plan9 server on Go's `os.Root`** (`plan9server/rootfs_darwin.go`). It confines a share without privileges, chroot or a helper, through symlinks and `..`. It could replace the Linux helper process too; that is worth a separate review.
- **Darwin CRI completion** (`crimounts_unix.go`): it only acts on what unpatched darwin CRI leaves out, so it can shrink as the containerd patches land.
- **Optional: `linuxcontainer.DeleteProcess` holds the container's lock while it releases the guest disks** (about 100 ms), so a concurrent `State` waits and then reports NotFound. containerd patch `0003` fixes the race this exposed. Releasing outside the lock would be cleaner, but `Save`/`Resume` (migration) share those fields, so it needs the code's owners.
- **D-M9 review:** a VMM abstraction owned by hcsshim, with native adaptors for HCS, OpenVMM, Virtualization.framework and Cloud Hypervisor (PLAN.md).

## Apple

[APPLE-ASKS.md](APPLE-ASKS.md) is re-tiered for the OpenVMM path. With OpenVMM on Hypervisor.framework, block hot-plug (A1) is not needed, because OpenVMM emulates VMBus SCSI with hot-plug. The only ask is a confidential VM mode (A2), for confidential containers. A1 returns only if the VZ track is resumed.
