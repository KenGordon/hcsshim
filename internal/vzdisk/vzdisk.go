// Package vzdisk defines how the macOS (Virtualization.framework) host presents
// "virtual SCSI" disks to the guest, and implements the host side of it.
//
// VZ cannot hot-add block devices, so instead of attaching a VHD to a SCSI
// controller/LUN the host hard-links the VHD into one of two directories that
// are shared with the guest over virtio-fs:
//
//	<root>/ro  -> virtio-fs tag "hcs-ro" (read-only share)  -> guest /run/vz/disks/ro
//	<root>/rw  -> virtio-fs tag "hcs-rw" (read-write share) -> guest /run/vz/disks/rw
//
// The link name encodes the (controller, LUN) slot the host allocated, so the
// existing host/guest protocol (MappedVirtualDisk / SCSIDevice requests) is used
// unchanged. The guest (GCS built with the "virtioguest" tag) waits for the file,
// attaches it to a loop device and hands the loop device to the normal
// dm-verity / policy / mount path. "Hot-remove" is the reverse: the guest detaches
// the loop device in response to the SCSIDevice remove request and only then does
// the host unlink the file.
package vzdisk

import (
	"fmt"
	"path"
)

const (
	// ReadOnlyShareTag is the virtio-fs tag for the read-only disk directory.
	ReadOnlyShareTag = "hcs-ro"
	// ReadWriteShareTag is the virtio-fs tag for the read-write disk directory.
	ReadWriteShareTag = "hcs-rw"

	// GuestRoot is where the guest mounts the two shares, as GuestRoot/ro and
	// GuestRoot/rw.
	GuestRoot = "/run/vz/disks"

	roDir = "ro"
	rwDir = "rw"
)

// FileName is the name of the link for the disk in slot (controller, lun).
func FileName(controller, lun uint8) string {
	return fmt.Sprintf("c%d_l%d", controller, lun)
}

// SubDir is the share subdirectory ("ro" or "rw") for a disk.
func SubDir(readOnly bool) string {
	if readOnly {
		return roDir
	}
	return rwDir
}

// GuestPath is the guest path of the link for the disk in slot (controller, lun).
func GuestPath(controller, lun uint8, readOnly bool) string {
	return path.Join(GuestRoot, SubDir(readOnly), FileName(controller, lun))
}
