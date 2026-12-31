//go:build linux || darwin

package vm

import (
	"context"
	"fmt"

	"github.com/containerd/errdefs"

	"github.com/Microsoft/hcsshim/cmd/containerd-shim-runhcs-v1/stats"
)

type hostStats struct{}

func (c *Controller) releaseHostStats() {}

// isAlreadyClosed reports whether err is from closing a VM that was never
// started; OpenVMM reports no such error.
func isAlreadyClosed(error) bool { return false }

// Stats returns runtime statistics for the VM. OpenVMM does not report them
// yet.
func (c *Controller) Stats(context.Context) (*stats.VirtualMachineStatistics, error) {
	return nil, fmt.Errorf("VM statistics with OpenVMM: %w", errdefs.ErrNotImplemented)
}

// grantVMAccess is a no-op: OpenVMM runs as the shim's user.
func grantVMAccess(context.Context, string, string) error { return nil }
