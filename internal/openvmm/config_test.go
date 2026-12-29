package openvmm

import (
	"strings"
	"testing"

	hcsschema "github.com/Microsoft/hcsshim/internal/hcs/schema2"
	"github.com/Microsoft/hcsshim/internal/protocol/guestrequest"
)

func lcowDoc() *hcsschema.ComputeSystem {
	return &hcsschema.ComputeSystem{
		Owner: "pod1",
		VirtualMachine: &hcsschema.VirtualMachine{
			Chipset: &hcsschema.Chipset{LinuxKernelDirect: &hcsschema.LinuxKernelDirect{
				KernelFilePath: "/boot/vmlinux", InitRdPath: "/boot/initrd.img", KernelCmdLine: "console=ttyS0",
			}},
			ComputeTopology: &hcsschema.Topology{
				Memory:    &hcsschema.VirtualMachineMemory{SizeInMB: 1024},
				Processor: &hcsschema.VirtualMachineProcessor{Count: 2},
			},
			Devices: &hcsschema.Devices{
				Scsi: map[string]hcsschema.Scsi{
					guestrequest.ScsiControllerGuids[1]: {Attachments: map[string]hcsschema.Attachment{}},
					guestrequest.ScsiControllerGuids[0]: {Attachments: map[string]hcsschema.Attachment{
						"1": {Type_: "VirtualDisk", Path: "/l/scratch.img"},
						"0": {Type_: "VirtualDisk", Path: "/l/rootfs.vhd", ReadOnly: true},
					}},
				},
				HvSocket: &hcsschema.HvSocket2{},
			},
		},
	}
}

func TestConfigFromHCS(t *testing.T) {
	req, ctrls, err := ConfigFromHCS(lcowDoc(), "/run/x/v")
	if err != nil {
		t.Fatal(err)
	}
	cfg := req.Config
	if cfg.MemoryConfig.MemoryMb != 1024 || cfg.ProcessorConfig.ProcessorCount != 2 {
		t.Errorf("memory/processors: %v %v", cfg.MemoryConfig, cfg.ProcessorConfig)
	}
	if b := cfg.GetDirectBoot(); b == nil || b.KernelPath != "/boot/vmlinux" || b.InitrdPath != "/boot/initrd.img" || b.KernelCmdline != "console=ttyS0" {
		t.Errorf("boot: %v", cfg.BootConfig)
	}
	if cfg.HvsocketConfig.GetPath() != "/run/x/v" {
		t.Errorf("hvsocket path %q", cfg.HvsocketConfig.GetPath())
	}
	if len(ctrls) != 2 || ctrls[0].Index != 0 || ctrls[0].InstanceID != guestrequest.ScsiControllerGuids[0] || ctrls[1].Index != 1 {
		t.Fatalf("controllers: %+v", ctrls)
	}
	sc := cfg.DevicesConfig.ScsiControllers
	if len(sc) != 2 || sc[0].InstanceId != guestrequest.ScsiControllerGuids[0] || sc[1].Controller != 1 {
		t.Errorf("declared controllers: %v", sc)
	}
	d := cfg.DevicesConfig.ScsiDisks
	if len(d) != 2 || d[0].Lun != 0 || !d[0].ReadOnly || d[0].HostPath != "/l/rootfs.vhd" || d[1].Lun != 1 || d[1].ReadOnly {
		t.Errorf("disks: %v", d)
	}
}

func TestConfigFromHCSRejects(t *testing.T) {
	for name, mod := range map[string]func(*hcsschema.ComputeSystem){
		"uefi": func(d *hcsschema.ComputeSystem) {
			d.VirtualMachine.Chipset = &hcsschema.Chipset{Uefi: &hcsschema.Uefi{}}
		},
		"snp": func(d *hcsschema.ComputeSystem) {
			d.VirtualMachine.SecuritySettings = &hcsschema.SecuritySettings{Isolation: &hcsschema.IsolationSettings{IsolationType: "SecureNestedPaging"}}
		},
		"vpmem": func(d *hcsschema.ComputeSystem) {
			d.VirtualMachine.Devices.VirtualPMem = &hcsschema.VirtualPMemController{Devices: map[string]hcsschema.VirtualPMemDevice{"0": {}}}
		},
		"unknown controller": func(d *hcsschema.ComputeSystem) {
			d.VirtualMachine.Devices.Scsi["00000000-0000-0000-0000-000000000001"] = hcsschema.Scsi{}
		},
		"passthru disk": func(d *hcsschema.ComputeSystem) {
			d.VirtualMachine.Devices.Scsi[guestrequest.ScsiControllerGuids[0]].Attachments["2"] = hcsschema.Attachment{Type_: "PassThru", Path: "/dev/sdz"}
		},
	} {
		doc := lcowDoc()
		mod(doc)
		if _, _, err := ConfigFromHCS(doc, "/v"); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestStateDirForIsShort(t *testing.T) {
	d := StateDirFor(DefaultStateRoot, strings.Repeat("c", 64))
	// The longest socket is <dir>/v_<36-character GUID>.
	if n := len(d + "/v_00000000-0000-0000-0000-000000000000"); n > 100 {
		t.Errorf("socket path length %d", n)
	}
}
