// Package openvmm runs a utility VM under OpenVMM through its ttrpc VM
// service, for hosts without HCS (the Linux-host port). It is deliberately
// narrow: it translates the HCS document hcsshim already builds into an
// OpenVMM CreateVM request, so sandbox options and annotations keep a single
// meaning, and wraps the VM service calls the VM manager needs.
package openvmm

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	hcsschema "github.com/Microsoft/hcsshim/internal/hcs/schema2"
	"github.com/Microsoft/hcsshim/internal/openvmm/vmservice"
	"github.com/Microsoft/hcsshim/internal/protocol/guestrequest"
)

// SCSIController is a VMBus SCSI controller of the VM: its index (as used by
// the guest and the SCSI controller in hcsshim) and VMBus instance ID.
type SCSIController struct {
	Index      uint32
	InstanceID string
}

// ConfigFromHCS translates an HCS compute system document for a Linux
// utility VM into an OpenVMM CreateVM request. hvsocketPath is the prefix
// OpenVMM uses for hybrid vsock relay sockets.
//
// Only what a non-confidential LCOW VM needs is supported: kernel direct
// boot, memory, processor count, SCSI controllers and their attachments, and
// hvsocket. Settings that would change the VM's meaning if dropped (UEFI or
// confidential boot, VPMem, Plan9, VSMB, NICs and assigned devices in the
// document) are rejected; tuning settings OpenVMM has no equivalent for are
// ignored.
func ConfigFromHCS(doc *hcsschema.ComputeSystem, hvsocketPath string) (*vmservice.CreateVMRequest, []SCSIController, error) {
	vm := doc.VirtualMachine
	if vm == nil {
		return nil, nil, fmt.Errorf("HCS document has no VirtualMachine")
	}
	if vm.SecuritySettings != nil && vm.SecuritySettings.Isolation != nil &&
		vm.SecuritySettings.Isolation.IsolationType != "" && vm.SecuritySettings.Isolation.IsolationType != "NoIsolation" {
		return nil, nil, fmt.Errorf("isolation type %q is not supported with OpenVMM yet", vm.SecuritySettings.Isolation.IsolationType)
	}
	if vm.GuestState != nil {
		return nil, nil, fmt.Errorf("guest state files are not supported with OpenVMM yet")
	}
	cfg := &vmservice.VMConfig{
		HvsocketConfig: &vmservice.HVSocketConfig{Path: hvsocketPath},
	}

	if vm.Chipset == nil || vm.Chipset.LinuxKernelDirect == nil {
		return nil, nil, fmt.Errorf("only Linux kernel direct boot is supported with OpenVMM")
	}
	kd := vm.Chipset.LinuxKernelDirect
	cfg.BootConfig = &vmservice.VMConfig_DirectBoot{DirectBoot: &vmservice.DirectBoot{
		KernelPath:    kd.KernelFilePath,
		InitrdPath:    kd.InitRdPath,
		KernelCmdline: kd.KernelCmdLine,
	}}

	if t := vm.ComputeTopology; t != nil {
		if t.Memory != nil {
			cfg.MemoryConfig = &vmservice.MemoryConfig{MemoryMb: t.Memory.SizeInMB}
		}
		if t.Processor != nil {
			cfg.ProcessorConfig = &vmservice.ProcessorConfig{ProcessorCount: t.Processor.Count}
		}
	}
	if cfg.MemoryConfig == nil || cfg.MemoryConfig.MemoryMb == 0 {
		return nil, nil, fmt.Errorf("HCS document has no memory size")
	}
	if cfg.ProcessorConfig == nil || cfg.ProcessorConfig.ProcessorCount == 0 {
		cfg.ProcessorConfig = &vmservice.ProcessorConfig{ProcessorCount: 1}
	}

	var controllers []SCSIController
	if d := vm.Devices; d != nil {
		if d.VirtualPMem != nil && len(d.VirtualPMem.Devices) > 0 {
			return nil, nil, fmt.Errorf("VPMem devices are not supported with OpenVMM")
		}
		if d.Plan9 != nil && len(d.Plan9.Shares) > 0 {
			return nil, nil, fmt.Errorf("Plan9 shares are not supported with OpenVMM")
		}
		if len(d.NetworkAdapters) > 0 {
			return nil, nil, fmt.Errorf("network adapters in the VM document are not supported with OpenVMM; hot-add them")
		}
		if len(d.VirtualPci) > 0 {
			return nil, nil, fmt.Errorf("assigned devices are not supported with OpenVMM")
		}
		devices := &vmservice.DevicesConfig{}
		var err error
		controllers, err = scsiControllers(d.Scsi)
		if err != nil {
			return nil, nil, err
		}
		for _, c := range controllers {
			devices.ScsiControllers = append(devices.ScsiControllers, &vmservice.SCSIControllerConfig{
				Controller: c.Index, InstanceId: c.InstanceID,
			})
			for lunKey, a := range d.Scsi[c.InstanceID].Attachments {
				lun, err := strconv.ParseUint(lunKey, 10, 8)
				if err != nil {
					return nil, nil, fmt.Errorf("SCSI controller %s: bad LUN %q", c.InstanceID, lunKey)
				}
				disk, err := SCSIDisk(a, c.Index, uint32(lun))
				if err != nil {
					return nil, nil, err
				}
				devices.ScsiDisks = append(devices.ScsiDisks, disk)
			}
		}
		sort.Slice(devices.ScsiDisks, func(i, j int) bool {
			a, b := devices.ScsiDisks[i], devices.ScsiDisks[j]
			return a.Controller < b.Controller || (a.Controller == b.Controller && a.Lun < b.Lun)
		})
		cfg.DevicesConfig = devices
	}
	return &vmservice.CreateVMRequest{Config: cfg, LogId: doc.Owner}, controllers, nil
}

// scsiControllers orders the document's SCSI controllers (keyed by VMBus
// instance ID) by their index in guestrequest.ScsiControllerGuids, which is
// how the guest numbers them.
func scsiControllers(scsi map[string]hcsschema.Scsi) ([]SCSIController, error) {
	var cs []SCSIController
	for id := range scsi {
		idx := -1
		for i, g := range guestrequest.ScsiControllerGuids {
			if strings.EqualFold(g, id) {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, fmt.Errorf("SCSI controller %s is not one of the LCOW controller IDs", id)
		}
		cs = append(cs, SCSIController{Index: uint32(idx), InstanceID: id})
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].Index < cs[j].Index })
	return cs, nil
}

// SCSIDisk translates an HCS SCSI attachment into an OpenVMM SCSI disk. Only
// virtual disk files are supported: a ".vhd" path is opened as a fixed VHD1
// (OpenVMM chooses the format from the extension) and anything else as a
// raw image.
func SCSIDisk(a hcsschema.Attachment, controller, lun uint32) (*vmservice.SCSIDisk, error) {
	switch a.Type_ {
	case "", "VirtualDisk":
	default:
		return nil, fmt.Errorf("SCSI attachment type %q is not supported with OpenVMM", a.Type_)
	}
	if a.Path == "" {
		return nil, fmt.Errorf("SCSI attachment at controller %d LUN %d has no path", controller, lun)
	}
	return &vmservice.SCSIDisk{
		Controller: controller,
		Lun:        lun,
		HostPath:   a.Path,
		ReadOnly:   a.ReadOnly,
	}, nil
}
