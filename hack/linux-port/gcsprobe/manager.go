//go:build linux || darwin

package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Microsoft/hcsshim/internal/gcs"
	"github.com/Microsoft/hcsshim/internal/gcs/prot"
	hcsschema "github.com/Microsoft/hcsshim/internal/hcs/schema2"
	"github.com/Microsoft/hcsshim/internal/openvmm"
	"github.com/Microsoft/hcsshim/internal/protocol/guestrequest"
	"github.com/Microsoft/hcsshim/internal/vm/guestmanager"
	"github.com/Microsoft/hcsshim/internal/vm/vmmanager"
)

// managerHost implements lcowHost with the shim's VM and guest managers.
type managerHost struct {
	*guestmanager.Guest
	uvm *vmmanager.UtilityVM
}

func (h managerHost) addSCSIDisk(ctx context.Context, lun uint32, path string, ro bool) error {
	return h.uvm.AddSCSIDisk(ctx, hcsschema.Attachment{Type_: "VirtualDisk", Path: path, ReadOnly: ro}, 0, uint(lun))
}

func (h managerHost) removeSCSIDisk(ctx context.Context, lun uint32) error {
	return h.uvm.RemoveSCSIDisk(ctx, 0, uint(lun))
}

// managerMain boots the VM the way the shim's VM controller does: an HCS
// document (as internal/builder/vm/lcow produces) given to vmmanager.Create,
// which runs it with OpenVMM, then guestmanager for the GCS connection. Boot
// progress, guest logs and entropy are served on the side ports as in the
// other modes, then the container test (if any) runs through the managers.
func managerMain(o vmOptions, openvmmPath, logDir string, logPorts []uint32, entropyPort uint32, image string, timeout, hold time.Duration) error {
	id := fmt.Sprintf("gcsprobe-%d", time.Now().UnixNano())
	if err := os.Setenv(vmmanager.OpenVMMPathEnv, openvmmPath); err != nil {
		return err
	}
	doc := &hcsschema.ComputeSystem{
		Owner:         id,
		SchemaVersion: &hcsschema.Version{Major: 2, Minor: 1},
		VirtualMachine: &hcsschema.VirtualMachine{
			Chipset: &hcsschema.Chipset{LinuxKernelDirect: &hcsschema.LinuxKernelDirect{
				KernelFilePath: o.kernel,
				InitRdPath:     o.initrd,
				KernelCmdLine:  o.cmdline,
			}},
			ComputeTopology: &hcsschema.Topology{
				Memory:    &hcsschema.VirtualMachineMemory{SizeInMB: o.memoryMB},
				Processor: &hcsschema.VirtualMachineProcessor{Count: uint32(o.cpus)},
			},
			Devices: &hcsschema.Devices{
				Scsi: map[string]hcsschema.Scsi{
					guestrequest.ScsiControllerGuids[0]: {Attachments: map[string]hcsschema.Attachment{}},
				},
				HvSocket: &hcsschema.HvSocket2{},
			},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	start := time.Now()
	uvm, err := vmmanager.Create(ctx, id, doc)
	if err != nil {
		return err
	}
	stateDir := openvmm.StateDirFor(openvmm.DefaultStateRoot, id)
	defer func() {
		tctx := context.Background()
		if err := uvm.Terminate(tctx); err != nil {
			log.Printf("terminate: %v", err)
		}
		if err := uvm.Close(tctx); err != nil {
			log.Printf("close: %v", err)
		}
		log.Printf("VM terminated and closed")
		copyFile(filepath.Join(stateDir, "openvmm.log"), filepath.Join(logDir, "openvmm.log"))
		_ = os.RemoveAll(stateDir)
	}()
	log.Printf("vmmanager.Create done in %s (state %s)", time.Since(start), stateDir)

	side, err := serveSidePorts(filepath.Join(stateDir, "v"), logDir, logPorts, entropyPort)
	if err != nil {
		return err
	}
	defer func() {
		if stages := side.close(); len(stages) > 0 {
			log.Printf("stages: %s (last: %s)", strings.Join(stages, ", "), stages[len(stages)-1])
		}
	}()
	gm := guestmanager.New(ctx, uvm)
	if err := gm.PrepareConnection(gcs.VsockServiceID(prot.LinuxGcsVsockPort)); err != nil {
		return err
	}
	if err := uvm.Start(ctx); err != nil {
		return err
	}
	log.Printf("vmmanager Start done")
	if err := gm.CreateConnection(ctx, true); err != nil {
		return err
	}
	defer func() { _ = gm.CloseConnection() }()
	log.Printf("guestmanager connected to GCS %s after Create: capabilities %+v", time.Since(start), gm.Capabilities())
	if image != "" {
		if err := containerTest(ctx, managerHost{gm, uvm}, image, logDir, timeout); err != nil {
			return err
		}
	}
	end := time.Now().Add(hold)
	for time.Now().Before(end) && gm.IsBridgeConnected() {
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}

func copyFile(from, to string) {
	in, err := os.Open(from)
	if err != nil {
		return
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return
	}
	defer out.Close()
	_, _ = io.Copy(out, in)
}
