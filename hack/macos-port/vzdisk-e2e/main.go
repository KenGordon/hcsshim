//go:build !windows

// vzdisk-e2e exercises the macOS "virtio-fs files as virtual SCSI disks"
// scheme end to end using the real host (internal/vzdisk) and guest
// (internal/guest/storage/scsi, virtioguest build) code:
//
//	macOS host:  vzdisk-e2e host-attach <state-dir>   # build verity layer + scratch, hard-link into share
//	VZ guest:    vzdisk-e2e guest                      # loop -> verity superblock -> mount -> unmount -> unplug
//	macOS host:  vzdisk-e2e host-detach <state-dir>   # unlink after the guest released the disks
//	macOS host:  vzdisk-e2e host-tamper <state-dir>   # optional: flip one data byte of the layer;
//	                                                   # the guest must then get EIO through dm-verity
//
// The guest side must be built with GOOS=linux -tags virtioguest and run as root
// with <state-dir>/disks/ro and <state-dir>/disks/rw mounted (virtio-fs) at
// /run/vz/disks/ro and /run/vz/disks/rw.
package main

import (
	"fmt"
	"os"
)

const (
	layerLUN   = 0
	scratchLUN = 1
	helloText  = "hello from a layer built on the macOS host\n"
)

func main() {
	var err error
	switch {
	case len(os.Args) == 3 && os.Args[1] == "host-attach":
		err = hostAttach(os.Args[2])
	case len(os.Args) == 3 && os.Args[1] == "host-detach":
		err = hostDetach(os.Args[2])
	case len(os.Args) == 3 && os.Args[1] == "host-tamper":
		err = hostTamper(os.Args[2])
	case len(os.Args) == 2 && os.Args[1] == "guest":
		err = guest()
	default:
		err = fmt.Errorf("usage: %s host-attach|host-detach|host-tamper <state-dir> | guest", os.Args[0])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}
