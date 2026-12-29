package gcs

import (
	"errors"

	"golang.org/x/sys/windows"
)

// resultMessage returns the system message for an HRESULT returned by the guest.
func resultMessage(result int32) string {
	return windows.Errno(result).Error()
}

// isLocalDisconnectError reports whether err is the error a read returns after
// the host closed its end of the bridge.
func isLocalDisconnectError(err error) bool {
	return errors.Is(err, windows.WSAECONNABORTED)
}
