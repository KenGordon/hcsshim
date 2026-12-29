//go:build windows && lcow

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	hcs "github.com/Microsoft/hcsshim/internal/hcs/v2"
	"golang.org/x/sys/windows"
)

const (
	// addrFmt is the format of the address used for containerd shim.
	addrFmt = "\\\\.\\pipe\\ProtectedPrefix\\Administrators\\containerd-shim-%s-%s-pipe"

	// serveReadyEventNameFormat is the format string used to construct the named Windows event
	// that signals when the child "serve" process is ready to accept ttrpc connections.
	// It is formatted with the namespace and shim ID (e.g. "<ns>-<id>").
	serveReadyEventNameFormat = "%s-%s"
)

// newProcessGroupAttr places the child in its own process group.
func newProcessGroupAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
	}
}

// prepareServe returns the named pipe address the serve process will listen
// on (both as the bootstrap address and as its -socket argument), and a
// function that blocks until the child signals a named event once its TTRPC
// server is fully initialized.
func prepareServe(_ context.Context, ns, id string) (address, socketArg string, waitReady func(*exec.Cmd) error, cleanup func(), err error) {
	eventName, _ := windows.UTF16PtrFromString(fmt.Sprintf(serveReadyEventNameFormat, ns, id))

	// Create the named event
	handle, err := windows.CreateEvent(nil, 0, 0, eventName)
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("failed to create event: %w", err)
	}
	cleanup = func() {
		_ = windows.CloseHandle(handle)
	}
	waitReady = func(*exec.Cmd) error {
		_, _ = windows.WaitForSingleObject(handle, windows.INFINITE)
		return nil
	}
	address = fmt.Sprintf(addrFmt, ns, id)
	return address, address, waitReady, cleanup, nil
}

// removeShimSocket does nothing: the serve process's named pipe goes away
// with it.
func removeShimSocket(context.Context, string) {}

// terminateVM attempts to find the HCS system vmID and terminate it.
func terminateVM(ctx context.Context, vmID string) error {
	// Attempt to find the hcssystem for this bundle and terminate it.
	if sys, _ := hcs.OpenComputeSystem(ctx, vmID); sys != nil {
		defer sys.Close()
		if err := sys.Terminate(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "failed to terminate %q: %v", vmID, err)
		} else {
			ch := make(chan error, 1)
			go func() { ch <- sys.Wait() }()
			t := time.NewTimer(time.Second * 30)
			select {
			case <-t.C:
				sys.Close()
				return fmt.Errorf("timed out waiting for %q to terminate", vmID)
			case err := <-ch:
				t.Stop()
				if err != nil {
					fmt.Fprintf(os.Stderr, "failed to wait for %q to terminate: %v", vmID, err)
				}
			}
		}
	}
	return nil
}
