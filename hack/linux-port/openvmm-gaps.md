# OpenVMM gaps found by the Linux-host port

Items to raise with OpenVMM upstream (pinned revision `ea38b80`, MSHV on an
Azure Linux 3.0 L1). Each lists the workaround the port uses today.

1. **VM service creates the SCSI controller only if `CreateVM` lists a disk.**
   hcsshim starts LCOW UVMs with empty SCSI controllers and hot-adds the
   scratch and layers. Ask: create the controller when VMBus is enabled, or
   add an explicit controller list to `DevicesConfig`. Workaround: create the
   VM with a 1 MiB placeholder disk at LUN 63 and remove it before
   `ResumeVM` (`gcsprobe/vm.go`).
2. **One SCSI controller (`controller must be 0`).** hcsshim's LCOW path uses
   up to four controllers of 64 LUNs. Ask: multiple controllers, matching the
   HCS document's `Scsi` map. Workaround: one controller, at most 64 disks.
3. **The VM service picks the hypervisor itself** (`choose_hypervisor()`),
   ignoring `--hypervisor`. On the L1 `/dev/kvm` is absent, so it picks MSHV,
   but the port requires MSHV never to fall back to KVM. Ask: honour
   `--hypervisor` (or a `CreateVM` field) in VM service mode.
4. **No Hyper-V PTP clock without `--hv`.** With VMBus (the VM service
   default) the clock is present; noted for completeness.
5. **`virt_mshv: dropping sint message … ObjectInUse` warnings** during VMBus
   channel offers on MSHV. Channels work. Cause unknown.
