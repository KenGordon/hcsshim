//go:build !windows

package vzdisk

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

var (
	// ErrSlotInUse is returned when a (controller, LUN) slot already has a disk.
	ErrSlotInUse = errors.New("vzdisk: slot already in use")
	// ErrCrossDevice is returned when the VHD is not on the same volume as the
	// disk directory, so it cannot be hard-linked.
	ErrCrossDevice = errors.New("vzdisk: disk must be on the same volume as the VM state directory")
)

// HostDir is the per-UVM host directory whose "ro" and "rw" subdirectories
// are exported to the guest as the ReadOnlyShareTag/ReadWriteShareTag
// virtio-fs shares.
type HostDir struct {
	root string
}

// NewHostDir creates (if needed) root/ro and root/rw.
func NewHostDir(root string) (*HostDir, error) {
	for _, d := range []string{roDir, rwDir} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			return nil, err
		}
	}
	return &HostDir{root: root}, nil
}

// ShareDir is the host directory to export with the given virtio-fs tag
// semantics (read-only or read-write).
func (h *HostDir) ShareDir(readOnly bool) string {
	return filepath.Join(h.root, SubDir(readOnly))
}

func (h *HostDir) linkPath(controller, lun uint8, readOnly bool) string {
	return filepath.Join(h.ShareDir(readOnly), FileName(controller, lun))
}

// Attach makes the VHD at src visible to the guest in slot (controller, lun).
// A hard link (not a copy or symlink) is used so that writes the guest makes
// to a read-write scratch disk land in the caller's file, and so that nothing
// outside the share directory is reachable from the guest.
func (h *HostDir) Attach(src string, controller, lun uint8, readOnly bool) (string, error) {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if !srcInfo.Mode().IsRegular() {
		return "", fmt.Errorf("vzdisk: %s is not a regular file", src)
	}
	dirInfo, err := os.Stat(h.ShareDir(readOnly))
	if err != nil {
		return "", err
	}
	if deviceOf(srcInfo) != deviceOf(dirInfo) {
		return "", fmt.Errorf("%w: %s", ErrCrossDevice, src)
	}
	for _, ro := range []bool{true, false} {
		if _, err := os.Lstat(h.linkPath(controller, lun, ro)); err == nil {
			return "", fmt.Errorf("%w: controller %d lun %d", ErrSlotInUse, controller, lun)
		}
	}
	dst := h.linkPath(controller, lun, readOnly)
	if err := os.Link(src, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// Detach removes the disk in slot (controller, lun). It must only be called
// after the guest has released the disk (SCSIDevice remove completed). It is
// not an error if the slot is empty.
func (h *HostDir) Detach(controller, lun uint8) error {
	var errs []error
	for _, ro := range []bool{true, false} {
		if err := os.Remove(h.linkPath(controller, lun, ro)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func deviceOf(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev) //nolint:unconvert // int32 on darwin, uint64 on linux
	}
	return 0
}
