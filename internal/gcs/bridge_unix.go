//go:build !windows

package gcs

import (
	"errors"
	"fmt"
	"net"
)

// resultMessage formats an HRESULT returned by the guest. Linux hosts have no
// system message table for HRESULTs.
func resultMessage(result int32) string {
	return fmt.Sprintf("HRESULT 0x%08x", uint32(result))
}

// isLocalDisconnectError reports whether err is the error a read returns after
// the host closed its end of the bridge.
func isLocalDisconnectError(err error) bool {
	return errors.Is(err, net.ErrClosed)
}
