# Status: containerd integration on a Linux host (30 December 2026)

Progress on [PLAN.md](PLAN.md) M5, worked through unattended with M3 (confidential) skipped. M5 is complete apart from the Windows LCOW comparison run, which needs a Windows host. Everything is on `KenGordon/hcsshim`, branch `linux-port`.

## Milestones

| Milestone | Commit | Result |
|---|---|---|
| M5.0 Private containerd | `f6cd52e` | Pinned upstream containerd 2.3.9 / 2.4.4, runc, CNI, cri-tools under `~/$LP_REMOTE_DIR/ctrd` |
| M5.1 OpenVMM VM service | `e06805f` | Create, start and hot-add SCSI disks on MSHV through the ttrpc API |
| M5.2 Bridge client on Linux | `ad1ecb9` | `internal/gcs` over OpenVMM hybrid vsock |
| M5.3 Linux VM backend | `9e3af8a` | `internal/vm/vmmanager` on OpenVMM |
| M5.4 Shim on Linux | `3c8fdd8` | `containerd-shim-lcow-v2` under containerd; implicit sandbox via `podsandbox` |
| M5.5 Snapshotter and differ | `47da977` | Unmodified registry images through the `lcow` proxy snapshotter/differ (ext4 `layer.vhd`) |
| M5.6 Networking | `e4342d0` | CNI veth carried into the UVM as a tap-backed VMBus NIC |
| M5.7 Conformance | `5a8691a`, `0c432aa`, `181d32b` | critest on containerd 2.3.9 and 2.4.4 (results below) |
| M5.8 Host bind mounts (Plan9) | `2e49226` and later | The shim serves Plan9 shares; no guest or OpenVMM change |

## M5.7 Conformance

- **Base runtime spec.** The handlers set `base_runtime_spec` to containerd's default spec plus `"windows": {}`. CRI then builds LCOW-shaped specs as it does on a Windows host: users are resolved in the guest and the image rootfs is never mounted on the host (D9). No containerd change was needed.
- **Shim fixes.**
  - Stats return the guest's cgroup1 metrics, the format CRI on a Linux host decodes.
  - Exec with a terminal ignores the stderr FIFO that containerd on Unix always passes.
- **containerd 2.4.** It pulls CRI images through the transfer service, which unpacks only for snapshotters listed in its `unpack_config`. `deploy-snapshotter.sh` adds entries for overlayfs (walking differ) and lcow (`lcow-diff`).
- **Per-version snapshotter root.** Snapshot keys are unique only within one containerd's metadata. The snapshotter now keeps a root per containerd version, and `containerd.sh start` restarts it on the matching root.

## M5.8 Host bind mounts (Plan9)

- **Approach.** OpenVMM has no Plan9 server, but the guest needs none from the VMM: GCS dials vsock port 564 and names the share in the 9P attach, and OpenVMM relays that port to a Unix socket. `internal/plan9server` serves the shares from the shim, so `AddPlan9`/`RemovePlan9` work on Linux hosts with no guest change.
- **Isolation.** Each share has a helper process, the shim re-executed, in a private mount namespace:
  - it mounts the share (read-only, or only the allowed files for single-file shares) under the share name on a read-only tmpfs, `nosuid,nodev`;
  - it chroots into that tree and serves 9P2000.L with `github.com/hugelgupf/p9` (Apache-2.0);
  - a symlink in a writable share therefore cannot reach host files;
  - helpers exit with the shim, including after `kill -9`, and their mounts go with them.
- **Guest kernel.** The packaged Azure Linux kernel builds 9p as a module, and the initrd carries no modules. The C-ACI kernel source needs interactive credentials, so `build-kernel.sh` builds the same Azure Linux kernel version (6.6.165.2) from its public source instead. It uses the packaged config with 9p and the bridge built in. The C-ACI 6.6 config already builds these in.
- **Throughput.** Measured from a container, with the guest's fixed 64 KiB `msize` (as on Windows):
  - 256 MiB read in 3.1 s (about 80 MB/s), written in 3.6 s;
  - 1000 small files created in 3.2 s.
  - That suits configmaps, secrets and logs, not bulk data; virtio-fs is the fallback.
- **Stability.** 20 consecutive pods (CNI network plus three bind mounts) ran and tore down in 258 s, leaving no OpenVMM, helper, shim, state directory, netns, veth or tap.

## critest results

critest 1.38.0. The runc baseline on the same host fails only the 9 AppArmor tests, which are environmental (the host cannot load the test profiles); lcow fails them too.

| Run | Passed | Failed | Skipped |
|---|---|---|---|
| runc baseline, 2.3.9 | 118 | 9 | 42 |
| lcow, 2.3.9, before M5.8 | 87 | 31 | 51 |
| lcow, 2.4.4, before M5.8 | 89 | 30 | 50 |
| lcow, 2.3.9, after M5.8 | 90 | 28 | 51 |
| lcow, 2.4.4, after M5.8 | 92 | 27 | 50 |

M5.8 fixed both host-path volume tests and "adding capability", which needed the bridge built into the guest kernel. Pod sandbox metrics pass on 2.4.4 only.

The remaining lcow failures, beyond AppArmor:
- **Inherent to running in a VM:**
  - HostPID, HostIpc, HostNetwork;
  - mount propagation (3);
  - Image Volume (3), because CRI mounts the image on the host;
  - port-forward (2), because CRI dials inside the host netns while the service runs in the guest;
  - non-recursive read-only host mounts, because the guest mounts a read-only 9P share read-only as a whole.
- **Gaps Windows LCOW has too:**
  - no OOMKilled reason, as the guest sends no OOM events;
  - DNS `options` dropped, as `LCOWNetworkAdapter` has no field for them;
  - supplemental-groups Merge/Strict. A named non-root user keeps supplementary group 0; not changed, because of policy semantics.
- **Left alone, policy-related:** Privileged and the privileged seccomp test. CRI on a Linux host lists all the host's devices for a privileged container, and the guest cannot find them. Privileged LCOW containers use the `io.microsoft.virtualmachine.lcow.privileged` annotation instead.

## Not done

- **Windows LCOW comparison run (M2.7):** needs a Windows host.
- **Confidential (M3, M4.4):** skipped as asked.

## Notes for the owner

- **NSG rule.** `allow-operator-ssh` on `kegordo-azl3-mshv-nsg` is widened to `92.40.174.128/26`; consider tightening it.
- **Still running on the VM.** containerd 2.4.4 and the lcow snapshotter (`containerd.sh stop`, `deploy-snapshotter.sh stop`).
- **Guest kernel on the VM.** The VM boots the kernel from `build-kernel.sh`; `fetch-kernel.sh` reverts to the packaged one.
- **uvmtester.** An update to item 9 of `../uvmtester/missing-for-hcsshim.md` is left uncommitted there, because that repository has another agent's uncommitted changes. hcsshim now boots its own bzImage build, so uvmtester needs nothing new.
- **OpenVMM upstream.** The patch and the remaining gaps (disk type chosen by file extension, no NIC hot-remove) are in [openvmm-gaps.md](openvmm-gaps.md). Plan9 is no longer an ask.
