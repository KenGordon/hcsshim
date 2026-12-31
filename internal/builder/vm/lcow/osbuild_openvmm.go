//go:build linux || darwin

package lcow

import "math"

// hostOSBuild stands in for the Windows build number that gates HCS
// features. An OpenVMM host (Linux or macOS) has none, so those gates pass; whether OpenVMM
// supports a setting is decided when the document is translated
// (internal/openvmm.ConfigFromHCS).
func hostOSBuild() uint16 { return math.MaxUint16 }

// defaultDisableTimeSync is the default for the DisableLCOWTimeSyncService
// annotation. OpenVMM offers no Hyper-V time synchronization integration
// component, so the guest has no "hyperv" PTP clock and GCS would fail to
// start its time sync service.
const defaultDisableTimeSync = true

// kernelDirectBootOnArch reports whether the VMM can boot the kernel
// directly on this architecture: OpenVMM can on amd64 and arm64.
func kernelDirectBootOnArch() bool { return true }
