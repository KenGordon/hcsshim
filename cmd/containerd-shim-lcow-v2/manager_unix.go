//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Microsoft/hcsshim/internal/openvmm"
	"github.com/Microsoft/hcsshim/internal/shim"
)

// serveReadyTimeout bounds how long Start waits for the serve process to
// accept connections.
const serveReadyTimeout = 30 * time.Second

// newProcessGroupAttr places the child in its own process group.
func newProcessGroupAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// prepareServe returns the unix socket address the serve process will listen
// on, its -socket argument, and a function that blocks until the socket
// accepts connections.
func prepareServe(ctx context.Context, _, id string) (address, socketArg string, waitReady func(*exec.Cmd) error, cleanup func(), err error) {
	address, err = shim.SocketAddress(ctx, shim.DefaultSocketRoot, id)
	if err != nil {
		return "", "", nil, nil, err
	}
	socketArg = shim.SocketPath(address)
	if err := os.MkdirAll(filepath.Dir(socketArg), 0o711); err != nil {
		return "", "", nil, nil, err
	}
	if err := os.Remove(socketArg); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", nil, nil, fmt.Errorf("remove stale shim socket: %w", err)
	}

	waitReady = func(cmd *exec.Cmd) error {
		exited := make(chan error, 1)
		go func() { exited <- cmd.Wait() }()
		deadline := time.After(serveReadyTimeout)
		for {
			if c, err := shim.AnonDialer(address, 100*time.Millisecond); err == nil {
				c.Close()
				return nil
			}
			select {
			case err := <-exited:
				return fmt.Errorf("shim serve process exited before serving: %v", err)
			case <-deadline:
				return fmt.Errorf("timed out waiting for shim to serve on %s", address)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	return address, socketArg, waitReady, func() {}, nil
}

// terminateVM cleans up after the VM vmID. Its OpenVMM process is a child of
// the serve process and dies with it (Pdeathsig on Linux, a lifeline pipe on
// macOS; see internal/openvmm), so only the state directory remains.
func terminateVM(_ context.Context, vmID string) error {
	_ = os.RemoveAll(openvmm.StateDirFor(openvmm.DefaultStateRoot, vmID))
	return nil
}

// removeShimSocket removes the serve process's socket, which it removes
// itself only when it exits cleanly.
func removeShimSocket(ctx context.Context, id string) {
	if address, err := shim.SocketAddress(ctx, shim.DefaultSocketRoot, id); err == nil {
		_ = os.Remove(shim.SocketPath(address))
	}
}
