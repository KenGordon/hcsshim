//go:build linux && virtioguest
// +build linux,virtioguest

package main

import (
	"flag"

	"github.com/Microsoft/hcsshim/internal/guest/storage/scsi"
)

var virtioDisks = flag.String("virtio-disks", "share",
	"How the VMM presents layer and scratch disks to this virtio guest: share (virtio-fs files, Virtualization.framework).")

// platformInit sets up the virtio guest's disk backend before the bridge
// starts. For the "share" backend it mounts the virtio-fs shares through
// which the host presents layer and scratch disks.
func platformInit() error {
	if err := scsi.SelectDiskBackend(*virtioDisks); err != nil {
		return err
	}
	if *virtioDisks == "share" {
		return scsi.MountDiskShares()
	}
	return nil
}
