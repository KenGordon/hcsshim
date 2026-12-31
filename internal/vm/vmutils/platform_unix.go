//go:build linux || darwin

package vmutils

import (
	"errors"
	"fmt"
	"net"
	"syscall"

	"github.com/containerd/errdefs"
	"github.com/containerd/ttrpc"
)

// IsVMNotAvailableError reports whether err indicates the utility VM is no
// longer available for modification: OpenVMM's VM service has gone, or the
// VM no longer exists.
func IsVMNotAvailableError(err error) bool {
	return errors.Is(err, ttrpc.ErrClosed) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) ||
		errdefs.IsNotFound(err)
}

// isGCSLogConnectionReset reports whether err is the GCS log connection
// being closed by the VM.
func isGCSLogConnectionReset(err error) bool {
	return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, net.ErrClosed)
}

func checkVNumaSupported() error {
	return fmt.Errorf("vNUMA topology with OpenVMM: %w", errdefs.ErrNotImplemented)
}
