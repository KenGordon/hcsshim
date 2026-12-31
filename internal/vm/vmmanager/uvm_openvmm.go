//go:build linux || darwin

package vmmanager

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Microsoft/go-winio/pkg/guid"
	"github.com/containerd/errdefs"
	"github.com/sirupsen/logrus"

	hcsschema "github.com/Microsoft/hcsshim/internal/hcs/schema2"
	"github.com/Microsoft/hcsshim/internal/log"
	"github.com/Microsoft/hcsshim/internal/logfields"
	"github.com/Microsoft/hcsshim/internal/openvmm"
	"github.com/Microsoft/hcsshim/internal/plan9server"
)

// OpenVMMPathEnv names the environment variable with the openvmm binary to
// run utility VMs with on Linux hosts. The default is "openvmm" beside the
// running executable if there is one, else "openvmm" on PATH.
const OpenVMMPathEnv = "HCSSHIM_OPENVMM_PATH"

func openVMMBinary() string {
	if p := os.Getenv(OpenVMMPathEnv); p != "" {
		return p
	}
	if self, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(self), "openvmm")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "openvmm"
}

// UtilityVM is a utility VM run by OpenVMM on a Linux host. It has the
// method set of the HCS-backed UtilityVM that the controllers use;
// operations OpenVMM cannot do yet return [errdefs.ErrNotImplemented].
type UtilityVM struct {
	id   string
	vmID guid.GUID
	vm   *openvmm.VM
	// stateDir is the VM's runtime directory (OpenVMM's sockets, Plan9).
	stateDir string

	mu          sync.Mutex
	startedTime time.Time
	stoppedTime time.Time
	// plan9 serves the VM's Plan9 shares; started by the first AddPlan9.
	plan9 *plan9server.Server
	// consomme is the VM's Consomme NIC, added at creation on hosts where
	// pods have no network namespace to carry into the VM (macOS); nil
	// elsewhere.
	consomme *openvmm.ConsommeNIC
}

// Create starts an OpenVMM process for the VM and creates the VM, paused,
// from the HCS document (translated by [openvmm.ConfigFromHCS]).
func Create(ctx context.Context, id string, config *hcsschema.ComputeSystem) (_ *UtilityVM, err error) {
	vmID, err := guid.NewV4()
	if err != nil {
		return nil, err
	}
	binary := openVMMBinary()
	stateDir := openvmm.StateDirFor(openvmm.DefaultStateRoot, id)
	vm, err := openvmm.Start(ctx, openvmm.Options{Binary: binary, StateDir: stateDir})
	if err != nil {
		return nil, fmt.Errorf("failed to start OpenVMM: %w", err)
	}
	defer func() {
		if err != nil {
			_ = vm.Close(context.WithoutCancel(ctx))
		}
	}()
	req, _, err := openvmm.ConfigFromHCS(config, vm.HVSocketPath())
	if err != nil {
		return nil, fmt.Errorf("failed to translate VM configuration for OpenVMM: %w", err)
	}
	if req.LogId == "" {
		req.LogId = id
	}
	consomme, err := createTimeNIC(req)
	if err != nil {
		return nil, err
	}
	if err := vm.Create(ctx, req); err != nil {
		return nil, fmt.Errorf("failed to create compute system: %w", err)
	}
	uvm := &UtilityVM{id: id, vmID: vmID, vm: vm, stateDir: stateDir, consomme: consomme}
	log.G(ctx).WithFields(logrus.Fields{
		logfields.UVMID: id,
		"runtime-id":    vmID.String(),
		"state-dir":     stateDir,
	}).Debug("created utility VM with OpenVMM")
	return uvm, nil
}

func (uvm *UtilityVM) ID() string { return uvm.id }

// RuntimeID is a GUID generated for the VM (HCS assigns one on Windows).
func (uvm *UtilityVM) RuntimeID() guid.GUID { return uvm.vmID }

func (uvm *UtilityVM) Start(ctx context.Context) error {
	if err := uvm.vm.Resume(ctx); err != nil {
		return fmt.Errorf("failed to start utility VM: %w", err)
	}
	uvm.mu.Lock()
	uvm.startedTime = time.Now()
	uvm.mu.Unlock()
	go func() {
		<-uvm.vm.Exited()
		uvm.mu.Lock()
		uvm.stoppedTime = time.Now()
		uvm.mu.Unlock()
	}()
	return nil
}

func (uvm *UtilityVM) Terminate(ctx context.Context) error {
	if err := uvm.vm.Terminate(ctx); err != nil {
		return fmt.Errorf("failed to terminate utility VM: %w", err)
	}
	if err := uvm.Wait(ctx); err != nil {
		return fmt.Errorf("failed to wait for utility VM termination: %w", err)
	}
	return nil
}

func (uvm *UtilityVM) Close(ctx context.Context) error {
	uvm.mu.Lock()
	p9 := uvm.plan9
	uvm.plan9 = nil
	uvm.mu.Unlock()
	if p9 != nil {
		_ = p9.Close()
	}
	if err := uvm.vm.Close(ctx); err != nil {
		return fmt.Errorf("failed to close utility VM: %w", err)
	}
	return nil
}

func (uvm *UtilityVM) Pause(ctx context.Context) error {
	if err := uvm.vm.Pause(ctx); err != nil {
		return fmt.Errorf("failed to pause utility VM: %w", err)
	}
	return nil
}

func (uvm *UtilityVM) Resume(ctx context.Context) error {
	if err := uvm.vm.Resume(ctx); err != nil {
		return fmt.Errorf("failed to resume utility VM: %w", err)
	}
	return nil
}

func (uvm *UtilityVM) Save(context.Context, hcsschema.SaveOptions) error {
	return fmt.Errorf("save with OpenVMM: %w", errdefs.ErrNotImplemented)
}

func (uvm *UtilityVM) Wait(ctx context.Context) error { return uvm.vm.Wait(ctx) }

func (uvm *UtilityVM) PropertiesV2(context.Context, ...hcsschema.PropertyType) (*hcsschema.Properties, error) {
	return nil, fmt.Errorf("VM properties with OpenVMM: %w", errdefs.ErrNotImplemented)
}

func (uvm *UtilityVM) PropertiesV3(context.Context, *hcsschema.PropertyQuery) (*hcsschema.Properties, error) {
	return nil, fmt.Errorf("VM properties with OpenVMM: %w", errdefs.ErrNotImplemented)
}

func (uvm *UtilityVM) StartedTime() time.Time {
	uvm.mu.Lock()
	defer uvm.mu.Unlock()
	return uvm.startedTime
}

func (uvm *UtilityVM) StoppedTime() time.Time {
	uvm.mu.Lock()
	defer uvm.mu.Unlock()
	return uvm.stoppedTime
}

func (uvm *UtilityVM) ExitError() error { return uvm.vm.ExitError() }

// ListenHvsock listens for guest hvsocket connections to serviceID.
func (uvm *UtilityVM) ListenHvsock(serviceID guid.GUID) (net.Listener, error) {
	return uvm.vm.ListenHvsock(serviceID)
}

func (uvm *UtilityVM) AddSCSIDisk(ctx context.Context, disk hcsschema.Attachment, controller uint, lun uint) error {
	d, err := openvmm.SCSIDisk(disk, uint32(controller), uint32(lun))
	if err != nil {
		return err
	}
	if err := uvm.vm.AddSCSIDisk(ctx, d); err != nil {
		return fmt.Errorf("failed to add SCSI disk %s: %w", disk.Path, err)
	}
	return nil
}

func (uvm *UtilityVM) RemoveSCSIDisk(ctx context.Context, controller uint, lun uint) error {
	if err := uvm.vm.RemoveSCSIDisk(ctx, uint32(controller), uint32(lun)); err != nil {
		return fmt.Errorf("failed to remove SCSI disk %d:%d: %w", controller, lun, err)
	}
	return nil
}

func notImplemented(what string) error {
	return fmt.Errorf("%s with OpenVMM: %w", what, errdefs.ErrNotImplemented)
}

// AddNIC is for HNS endpoints; Linux hosts add tap-backed NICs with
// AddTapNIC (uvm_openvmm_linux.go).
func (uvm *UtilityVM) AddNIC(context.Context, string, *hcsschema.NetworkAdapter) error {
	return notImplemented("HNS network adapters")
}

// RemoveNIC: OpenVMM cannot hot-remove a tap-backed VMBus NIC; it goes away
// with the VM.
func (uvm *UtilityVM) RemoveNIC(context.Context, string, *hcsschema.NetworkAdapter) error {
	return notImplemented("removing network adapters")
}

func (uvm *UtilityVM) UpdateNIC(context.Context, string, *hcsschema.NetworkAdapter) error {
	return notImplemented("network adapters")
}

func (uvm *UtilityVM) AddDevice(context.Context, guid.GUID, hcsschema.VirtualPciDevice) error {
	return notImplemented("assigned devices")
}

func (uvm *UtilityVM) RemoveDevice(context.Context, guid.GUID) error {
	return notImplemented("assigned devices")
}

// AddPlan9 serves a host directory to the guest over Plan9. OpenVMM has no
// Plan9 server, so the shim serves the shares itself on the vsock port the
// guest connects to (see [plan9server]).
func (uvm *UtilityVM) AddPlan9(ctx context.Context, share hcsschema.Plan9Share) error {
	uvm.mu.Lock()
	defer uvm.mu.Unlock()
	if uvm.plan9 == nil {
		ln, err := uvm.vm.ListenVsock(uint32(share.Port))
		if err != nil {
			return fmt.Errorf("listen for Plan9 connections: %w", err)
		}
		uvm.plan9 = plan9server.New(ln, filepath.Join(uvm.stateDir, "plan9"))
	}
	restrict := share.Flags&hcsschema.Plan9ShareFlagsRestrictFileAccess != 0
	if restrict && len(share.AllowedFiles) == 0 {
		return fmt.Errorf("Plan9 share %s restricts access but allows no files", share.Name)
	}
	s := plan9server.Share{
		Name:     share.AccessName,
		Path:     share.Path,
		ReadOnly: share.Flags&hcsschema.Plan9ShareFlagsReadOnly != 0,
	}
	if restrict {
		s.AllowedFiles = share.AllowedFiles
	}
	if err := uvm.plan9.Add(ctx, s); err != nil {
		return fmt.Errorf("failed to add Plan9 share %s: %w", share.Name, err)
	}
	return nil
}

func (uvm *UtilityVM) RemovePlan9(_ context.Context, share hcsschema.Plan9Share) error {
	uvm.mu.Lock()
	p9 := uvm.plan9
	uvm.mu.Unlock()
	if p9 == nil {
		return fmt.Errorf("failed to remove Plan9 share %s: no shares", share.Name)
	}
	if err := p9.Remove(share.AccessName); err != nil {
		return fmt.Errorf("failed to remove Plan9 share %s: %w", share.Name, err)
	}
	return nil
}

func (uvm *UtilityVM) AddVPMemDevice(context.Context, uint32, hcsschema.VirtualPMemDevice) error {
	return notImplemented("VPMem devices")
}

func (uvm *UtilityVM) RemoveVPMemDevice(context.Context, uint32) error {
	return notImplemented("VPMem devices")
}

func (uvm *UtilityVM) SetCPUGroup(context.Context, *hcsschema.CpuGroup) error {
	return notImplemented("CPU groups")
}

func (uvm *UtilityVM) UpdateCPULimits(context.Context, *hcsschema.ProcessorLimits) error {
	return notImplemented("CPU limit updates")
}

func (uvm *UtilityVM) UpdateMemory(context.Context, uint64) error {
	return notImplemented("memory updates")
}
