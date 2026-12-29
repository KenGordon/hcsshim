package vmutils

import (
	"fmt"

	hcs "github.com/Microsoft/hcsshim/internal/hcs/v2"
	"github.com/Microsoft/hcsshim/osversion"
	"golang.org/x/sys/windows"
)

// IsVMNotAvailableError reports whether err indicates the underlying compute system is
// no longer available for modification — either it has stopped, no longer
// exists, or is in an invalid state for further modifications..
func IsVMNotAvailableError(err error) bool {
	return hcs.IsNotExist(err) ||
		hcs.IsAlreadyStopped(err) ||
		hcs.IsAlreadyClosed(err) ||
		hcs.IsOperationInvalidState(err)
}

// isGCSLogConnectionReset reports whether err is the GCS log connection
// being closed by the VM.
func isGCSLogConnectionReset(err error) bool {
	return hcs.IsAny(err, windows.WSAECONNABORTED, windows.WSAECONNRESET)
}

func checkVNumaSupported() error {
	// TODO: Add exact OS build version for vNUMA support, or check for dedicated NUMA feature.
	if build := osversion.Build(); build < osversion.V25H1Server {
		return fmt.Errorf("vNUMA topology is not supported on %d version of Windows", build)
	}
	return nil
}
