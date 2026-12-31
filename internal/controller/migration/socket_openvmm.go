//go:build linux || darwin

package migration

import (
	"context"
	"fmt"

	"github.com/containerd/errdefs"
	"golang.org/x/sys/unix"
)

// socketHandle is the duplicated live-migration transport socket.
type socketHandle = int

func closeSocket(s socketHandle) error { return unix.Close(s) }

func migrationSocket(s socketHandle) int { return s }

// RegisterDuplicateSocket is not supported: live migration is not
// implemented for the OpenVMM backend.
func (c *Controller) RegisterDuplicateSocket(context.Context, string, []byte) error {
	return fmt.Errorf("live migration with OpenVMM: %w", errdefs.ErrNotImplemented)
}
