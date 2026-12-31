package openvmm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Microsoft/go-winio/pkg/guid"
	"github.com/containerd/ttrpc"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/Microsoft/hcsshim/internal/gcs"
	"github.com/Microsoft/hcsshim/internal/openvmm/vmservice"
)

// Options configures an OpenVMM process for one VM.
type Options struct {
	// Binary is the openvmm executable.
	Binary string
	// StateDir holds the VM service socket, the hybrid vsock sockets and
	// openvmm.log. Unix socket paths are limited to 108 bytes, so it must be
	// short (see StateDirFor).
	StateDir string
}

// StateDirFor returns a per-VM state directory under root that is short
// enough for the VM's Unix socket paths, whatever the length of id.
func StateDirFor(root, id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(root, hex.EncodeToString(sum[:8]))
}

// VM is a utility VM run by a dedicated OpenVMM process through its VM
// service.
type VM struct {
	cmd *exec.Cmd
	// lifeline, if set, keeps OpenVMM alive while open (see setProcAttr).
	lifeline io.Closer
	conn     *ttrpc.Client
	svc      vmservice.VMService
	stateDir string

	procDone chan struct{}
	procErr  error

	waitOnce    sync.Once
	exited      chan struct{}
	exitErr     error
	tearingDown atomic.Bool
}

// HVSocketPath is the prefix of the hybrid vsock relay sockets: the guest's
// connections to host vsock port P arrive on <prefix>_<service GUID of P>.
func (vm *VM) HVSocketPath() string { return filepath.Join(vm.stateDir, "v") }

// Start launches OpenVMM as a VM service and connects to it. The process is
// killed if the caller exits (on Linux), and by Close.
func Start(ctx context.Context, opts Options) (_ *VM, err error) {
	if err := os.MkdirAll(opts.StateDir, 0o700); err != nil {
		return nil, err
	}
	logFile, err := os.OpenFile(filepath.Join(opts.StateDir, "openvmm.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer logFile.Close()
	sock := filepath.Join(opts.StateDir, "vm.sock")
	_ = os.Remove(sock)
	cmd := exec.Command(opts.Binary, "--rpc", "path="+sock+",transport=ttrpc")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Dir = opts.StateDir
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=" + opts.StateDir}
	lifeline, err := setProcAttr(cmd)
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		if lifeline != nil {
			lifeline.Close()
		}
		return nil, fmt.Errorf("start %s: %w", opts.Binary, err)
	}
	vm := &VM{
		cmd:      cmd,
		lifeline: lifeline,
		stateDir: opts.StateDir,
		procDone: make(chan struct{}),
		exited:   make(chan struct{}),
	}
	go func() {
		vm.procErr = cmd.Wait()
		close(vm.procDone)
	}()
	defer func() {
		if err != nil {
			vm.kill()
			<-vm.procDone
		}
	}()
	for {
		c, derr := net.Dial("unix", sock)
		if derr == nil {
			vm.conn = ttrpc.NewClient(c)
			vm.svc = vmservice.NewVMClient(vm.conn)
			return vm, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("connect to OpenVMM VM service: %w", derr)
		case <-vm.procDone:
			return nil, fmt.Errorf("OpenVMM exited during start: %v (see %s)", vm.procErr, logFile.Name())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// kill kills OpenVMM.
func (vm *VM) kill() {
	_ = vm.cmd.Process.Kill()
	if vm.lifeline != nil {
		_ = vm.lifeline.Close()
	}
}

// Service returns the VM service client.
func (vm *VM) Service() vmservice.VMService { return vm.svc }

// Create creates the VM, paused.
func (vm *VM) Create(ctx context.Context, req *vmservice.CreateVMRequest) error {
	if _, err := vm.svc.CreateVM(ctx, req); err != nil {
		return fmt.Errorf("OpenVMM CreateVM: %w", err)
	}
	return nil
}

// Resume starts or resumes the VM, and the first time begins watching for
// it to stop.
func (vm *VM) Resume(ctx context.Context) error {
	if _, err := vm.svc.ResumeVM(ctx, &emptypb.Empty{}); err != nil {
		return fmt.Errorf("OpenVMM ResumeVM: %w", err)
	}
	vm.waitOnce.Do(func() { go vm.watch() })
	return nil
}

// Pause pauses the VM.
func (vm *VM) Pause(ctx context.Context) error {
	if _, err := vm.svc.PauseVM(ctx, &emptypb.Empty{}); err != nil {
		return fmt.Errorf("OpenVMM PauseVM: %w", err)
	}
	return nil
}

// watch closes exited when the VM halts, is torn down, or OpenVMM exits.
func (vm *VM) watch() {
	waitDone := make(chan error, 1)
	go func() {
		_, err := vm.svc.WaitVM(context.Background(), &emptypb.Empty{})
		waitDone <- err
	}()
	select {
	case err := <-waitDone:
		// WaitVM fails with "VM torn down" after TeardownVM; that is the
		// expected end of a VM we terminated.
		if err != nil && !errors.Is(err, ttrpc.ErrClosed) && !vm.tearingDown.Load() {
			vm.exitErr = fmt.Errorf("OpenVMM WaitVM: %w", err)
		}
	case <-vm.procDone:
		if vm.procErr != nil && !vm.tearingDown.Load() {
			vm.exitErr = fmt.Errorf("OpenVMM exited: %w", vm.procErr)
		}
	}
	close(vm.exited)
}

// Exited is closed when the VM stops.
func (vm *VM) Exited() <-chan struct{} { return vm.exited }

// ExitError is why the VM stopped, if not a clean halt or teardown. Valid
// after Exited is closed.
func (vm *VM) ExitError() error { return vm.exitErr }

// Wait waits for the VM to stop. Before the VM is resumed it waits for the
// OpenVMM process.
func (vm *VM) Wait(ctx context.Context) error {
	select {
	case <-vm.exited:
		return vm.exitErr
	case <-vm.procDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// AddSCSIDisk hot-adds a disk.
func (vm *VM) AddSCSIDisk(ctx context.Context, disk *vmservice.SCSIDisk) error {
	return vm.modifySCSI(ctx, vmservice.ModifyType_ADD, disk)
}

// RemoveSCSIDisk hot-removes the disk at controller/lun.
func (vm *VM) RemoveSCSIDisk(ctx context.Context, controller, lun uint32) error {
	return vm.modifySCSI(ctx, vmservice.ModifyType_REMOVE, &vmservice.SCSIDisk{Controller: controller, Lun: lun})
}

func (vm *VM) modifySCSI(ctx context.Context, op vmservice.ModifyType, disk *vmservice.SCSIDisk) error {
	_, err := vm.svc.ModifyResource(ctx, &vmservice.ModifyResourceRequest{
		Type:     op,
		Resource: &vmservice.ModifyResourceRequest_ScsiDisk{ScsiDisk: disk},
	})
	if err != nil {
		return fmt.Errorf("OpenVMM SCSI %s controller %d LUN %d: %w", op, disk.Controller, disk.Lun, err)
	}
	return nil
}

// ListenVsock listens for guest connections to host vsock port port.
func (vm *VM) ListenVsock(port uint32) (net.Listener, error) {
	return vm.ListenHvsock(gcs.VsockServiceID(port))
}

// ListenHvsock listens for guest hvsocket connections to serviceID, which
// OpenVMM relays to <HVSocketPath>_<serviceID>.
func (vm *VM) ListenHvsock(serviceID guid.GUID) (net.Listener, error) {
	path := vm.HVSocketPath() + "_" + serviceID.String()
	_ = os.Remove(path)
	return net.Listen("unix", path)
}

// Terminate tears the VM down (powering it off) and waits for it to stop.
func (vm *VM) Terminate(ctx context.Context) error {
	vm.tearingDown.Store(true)
	if _, err := vm.svc.TeardownVM(ctx, &emptypb.Empty{}); err != nil && !errors.Is(err, ttrpc.ErrClosed) {
		return fmt.Errorf("OpenVMM TeardownVM: %w", err)
	}
	return nil
}

// Close asks OpenVMM to exit, kills it if it does not, and removes the
// state directory.
func (vm *VM) Close(ctx context.Context) error {
	// OpenVMM exits while handling Quit, so a closed connection is expected.
	if _, err := vm.svc.Quit(ctx, &emptypb.Empty{}); err != nil && !errors.Is(err, ttrpc.ErrClosed) {
		vm.kill()
	}
	select {
	case <-vm.procDone:
	case <-time.After(5 * time.Second):
		vm.kill()
		<-vm.procDone
	}
	if vm.lifeline != nil {
		_ = vm.lifeline.Close()
	}
	vm.conn.Close()
	// Keep openvmm.log for diagnosis; remove the sockets.
	entries, _ := os.ReadDir(vm.stateDir)
	for _, e := range entries {
		if e.Name() != "openvmm.log" {
			_ = os.RemoveAll(filepath.Join(vm.stateDir, e.Name()))
		}
	}
	return nil
}
