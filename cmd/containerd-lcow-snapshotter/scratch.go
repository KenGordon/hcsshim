//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"

	"github.com/containerd/log"

	"github.com/Microsoft/hcsshim/ext4/tar2ext4"
)

// scratchConfig makes container scratch disks.
type scratchConfig struct {
	// sizeGB is the default scratch size.
	sizeGB int
	// mkfs is the mkfs.ext4 binary.
	mkfs string
}

// create makes a sparse fixed VHD of sizeGB at path holding an ext4 file
// system with the features hcsshim uses for LCOW scratch disks
// (internal/lcow/scratch.go). Formatting there happens in a utility VM and
// zeroes the inode tables up front; here the image is formatted on the host
// with lazy inode table initialisation, so it stays sparse and is quick to
// create, and the guest kernel initialises the tables after mounting it.
func (c scratchConfig) create(ctx context.Context, path string, sizeGB int) (err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create scratch: %w", err)
	}
	defer func() {
		if err != nil {
			os.Remove(path)
		}
	}()
	err = f.Truncate(int64(sizeGB) << 30)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("size scratch: %w", err)
	}

	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, c.mkfs, "-q", "-F",
		"-E", "lazy_itable_init=1,nodiscard",
		"-O", "^has_journal,sparse_super2,^resize_inode",
		path)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", c.mkfs, path, err, stderr.String())
	}
	if err := tar2ext4.ConvertFileToVhd(path); err != nil {
		return fmt.Errorf("scratch %s: %w", path, err)
	}
	log.G(ctx).WithField("path", path).WithField("sizeGB", sizeGB).Debug("created scratch")
	return nil
}
