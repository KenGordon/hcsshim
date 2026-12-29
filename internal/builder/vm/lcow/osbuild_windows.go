//go:build windows && lcow

package lcow

import "github.com/Microsoft/hcsshim/osversion"

// hostOSBuild is the host's Windows build, which gates HCS features.
func hostOSBuild() uint16 { return osversion.Build() }

// defaultDisableTimeSync is the default for the DisableLCOWTimeSyncService
// annotation.
const defaultDisableTimeSync = false
