# OpenVMM gaps found by the Linux-host port

Items to raise with OpenVMM upstream (pinned revision `ea38b80`, MSHV on an
Azure Linux 3.0 L1). Each lists the workaround the port uses today.

1. **SCSI controllers: created only if `CreateVM` lists a disk, only
   controller 0, and with a fixed VMBus instance ID** (`ba6163d9-…`).
   hcsshim starts LCOW UVMs with empty SCSI controllers, hot-adds the scratch
   and layers to them, and uses up to four controllers. The guest (GCS) finds
   controller N by the instance ID HCS gives it
   (`guestrequest.ScsiControllerGuids[N]`, for N=0
   `df6d0690-79e5-55b6-a5ec-c1e2f77f580a`), so with OpenVMM's fixed ID a
   `MappedVirtualDisk` request cannot find its disk.
   **Fix (proposed upstream):** `openvmm-patches/0001-…` adds
   `DevicesConfig.scsi_controllers` (index plus instance ID). Declared
   controllers are created even with no disks, and `SCSIDisk.controller`
   selects one; undeclared requests behave as before. `build-openvmm.sh`
   builds the patched binary and `internal/openvmm/vmservice` carries the
   new field. (Before the patch the port used a 1 MiB placeholder disk at LUN
   63, removed before `ResumeVM`.)
2. (Merged into 1.)
3. **The VM service picks the hypervisor itself** (`choose_hypervisor()`),
   ignoring `--hypervisor`. On the L1 `/dev/kvm` is absent, so it picks MSHV,
   but the port requires MSHV never to fall back to KVM. Ask: honour
   `--hypervisor` (or a `CreateVM` field) in VM service mode.
4. **No Hyper-V PTP clock in VM service mode.** A UVM created through
   `CreateVM` has no `hyperv` PTP clock (the Hyper-V time synchronization
   integration component is not offered), so GCS's time sync service fails
   with `no PTP device found with name "hyperv"` and GCS exits. Workaround:
   on Linux hosts the shim defaults `DisableLCOWTimeSyncService` to true
   (the annotation still overrides it); `gcsprobe` boots pass
   `-disable-time-sync`. Ask: offer the time sync IC from the VM service.
   **Fix (proposed upstream):** `openvmm-patches/0002-…` adds the timesync IC
   beside the shutdown IC, as the CLI does. It matters most on aarch64
   (macOS port), where there is no RTC and the guest otherwise starts at the
   epoch, which breaks TLS and `apt`. The shim's default above is unchanged.
5. **`virt_mshv: dropping sint message … ObjectInUse` warnings** during VMBus
   channel offers on MSHV. Channels work. Cause unknown.
6. **The VM service ignores `SCSIDisk.type` and picks the disk format from
   the file extension** (`openvmm_helpers::disk::open_disk_type`): `.vhd` is
   a fixed VHD1, `.vhdx` goes to the VHDX parser, anything else is raw. An
   ext4 scratch named `sandbox.vhdx`, as on Windows, fails with "VHDX file is
   corrupt: invalid file identifier signature". Workaround: on Linux hosts
   the scratch is `sandbox.vhd`, a fixed VHD (`layers.LCOWScratchFile`).
   Ask: honour the requested type.
7. **No Plan9 shares in the VM service.** LCOW serves host directory bind
   mounts over Plan9. Worked around in the shim, with no guest or OpenVMM
   change: the guest reaches the Plan9 server over vsock port 564, which
   OpenVMM relays to a Unix socket, so the shim serves the shares itself
   (`internal/plan9server`). No ask; virtio-fs remains an alternative if
   performance needs it.
8. **Only consomme NICs can be removed or updated through
   `ModifyResource`.** A tap-backed VMBus NIC can be hot-added (with the tap
   fd passed by name over the resource-passing protocol), but `REMOVE` goes
   to the consomme path and fails. The shim leaves pod NICs in place; they go
   away with the VM. Ask: hot-remove for VMBus NICs.
9. **Consomme NICs can only be added at VM creation** (macOS port).
   `ModifyResource` rejects adding one. The macOS port adds a Consomme NIC to
   every VM at creation and configures it in the guest when the pod's network
   is set up. Ask: none needed while one VM serves one pod.
10. **Consomme drops every ICMP reply on macOS.** macOS delivers the IP
    header on an ICMP socket with `ip_len`/`ip_off` in host byte order and
    `ip_len` excluding the header; Consomme forwarded it unchanged, so the
    guest saw a malformed packet. **Fix (proposed upstream):**
    `hack/macos-port/openvmm-patches/0001-…` restores the header on macOS.
11. **The HVF backend doesn't handle the GICv3 CPU-interface registers**
    (macOS port). Every boot logs "unknown system register" for
    `ICC_CTLR_EL1`, `ICC_PMR_EL1`, `ICC_IGRPEN1_EL1` and `ICC_BPR1_EL1`:
    reads return zero and writes are ignored. Interrupts work and the guest
    runs normally. Hypervisor.framework has an in-kernel GIC since macOS 15
    (`hv_gic_*`). Ask: report it with the log.
