//go:build windows && lcow

package lcow

import (
	"runtime"

	"github.com/Microsoft/hcsshim/osversion"
)

// hostOSBuild is the host's Windows build, which gates HCS features.
func hostOSBuild() uint16 { return osversion.Build() }

// defaultDisableTimeSync is the default for the DisableLCOWTimeSyncService
// annotation.
const defaultDisableTimeSync = false

// kernelDirectBootOnArch reports whether Hyper-V can boot the kernel directly
// on this architecture. It cannot on arm64 yet.
// Todo: enable this by default once KernelDirectBoot on arm64 is supported.
func kernelDirectBootOnArch() bool { return runtime.GOARCH != "arm64" }
