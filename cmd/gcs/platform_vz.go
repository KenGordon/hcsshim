//go:build linux && vzguest
// +build linux,vzguest

package main

import "github.com/Microsoft/hcsshim/internal/guest/storage/scsi"

// platformInit mounts the virtio-fs shares through which the macOS
// (Virtualization.framework) host presents layer and scratch disks.
func platformInit() error { return scsi.MountDiskShares() }
