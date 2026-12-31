//go:build linux && virtioguest
// +build linux,virtioguest

package scsi

// The "share" virtio disk backend, for VMMs that cannot hot-plug block
// devices (Virtualization.framework on macOS).
//
// The host hard-links each layer/scratch VHD into a virtio-fs share as
// "c<controller>_l<lun>" (see internal/vzdisk): read-only disks in the
// "hcs-ro" share, read-write disks in "hcs-rw". attach waits for the file and
// attaches it to a loop device; detach detaches the loop device, after which
// the host unlinks the file.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Microsoft/hcsshim/internal/log"
	"github.com/Microsoft/hcsshim/internal/vzdisk"
)

// Test dependencies.
var (
	shareDiskRoot = vzdisk.GuestRoot
	loopAttach    = attachLoop
	loopDetach    = detachLoop
)

type shareBackend struct{}

func (shareBackend) attach(ctx context.Context, controller, lun uint8) (string, string, bool, error) {
	backing, readOnly, err := waitForDiskFile(ctx, controller, lun)
	if err != nil {
		return "", "", false, err
	}
	dev, err := loopAttach(backing, readOnly)
	if err != nil {
		return "", "", false, fmt.Errorf("attach %s to loop device: %w", backing, err)
	}
	return dev, backing, readOnly, nil
}

func (shareBackend) detach(_ context.Context, dev string) error {
	return loopDetach(dev)
}

// waitForDiskFile polls the ro and rw shares for the disk link. Which share
// it appears in determines whether the loop device is read-only.
func waitForDiskFile(ctx context.Context, controller, lun uint8) (string, bool, error) {
	name := vzdisk.FileName(controller, lun)
	roPath := filepath.Join(shareDiskRoot, vzdisk.SubDir(true), name)
	rwPath := filepath.Join(shareDiskRoot, vzdisk.SubDir(false), name)
	logTime := time.Now().Add(5 * time.Second)
	logged := false
	for {
		ro, err := regularFileExists(roPath)
		if err != nil {
			return "", false, err
		}
		rw, err := regularFileExists(rwPath)
		if err != nil {
			return "", false, err
		}
		switch {
		case ro && rw:
			return "", false, fmt.Errorf("disk %s present in both read-only and read-write shares", name)
		case ro:
			return roPath, true, nil
		case rw:
			return rwPath, false, nil
		}
		select {
		case <-ctx.Done():
			return "", false, ctx.Err()
		default:
		}
		if !logged && time.Now().After(logTime) {
			log.G(ctx).WithField("disk", name).Warn("scsi::GetDevicePath blocked for more than 5 seconds waiting for disk file in virtio-fs share")
			logged = true
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func regularFileExists(p string) (bool, error) {
	fi, err := osStat(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !fi.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file", p)
	}
	return true, nil
}

// MountDiskShares mounts the host's read-only and read-write disk shares at
// vzdisk.GuestRoot/{ro,rw}. It is called once at GCS start-up when the
// "share" backend is selected.
func MountDiskShares() error {
	for _, s := range []struct {
		tag   string
		ro    bool
		flags uintptr
	}{
		{vzdisk.ReadOnlyShareTag, true, unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC},
		{vzdisk.ReadWriteShareTag, false, unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC},
	} {
		target := filepath.Join(shareDiskRoot, vzdisk.SubDir(s.ro))
		if err := osMkdirAll(target, 0o700); err != nil {
			return err
		}
		if err := unixMount(s.tag, target, "virtiofs", s.flags, ""); err != nil {
			return fmt.Errorf("mount virtio-fs %q at %s: %w", s.tag, target, err)
		}
	}
	return nil
}

func attachLoop(backing string, readOnly bool) (string, error) {
	flags := os.O_RDWR
	if readOnly {
		flags = os.O_RDONLY
	}
	bf, err := os.OpenFile(backing, flags|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	defer bf.Close()

	ctl, err := os.OpenFile("/dev/loop-control", os.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	defer ctl.Close()

	loFlags := uint32(unix.LO_FLAGS_DIRECT_IO)
	if readOnly {
		loFlags |= unix.LO_FLAGS_READ_ONLY
	}

	// LOOP_CTL_GET_FREE can race with other loop users; retry on EBUSY.
	for attempt := 0; attempt < 16; attempt++ {
		n, err := unix.IoctlRetInt(int(ctl.Fd()), unix.LOOP_CTL_GET_FREE)
		if err != nil {
			return "", fmt.Errorf("LOOP_CTL_GET_FREE: %w", err)
		}
		dev := fmt.Sprintf("/dev/loop%d", n)
		lf, err := os.OpenFile(dev, flags|unix.O_CLOEXEC, 0)
		if err != nil {
			return "", err
		}
		cfg := unix.LoopConfig{Fd: uint32(bf.Fd())}
		cfg.Info.Flags = loFlags
		err = unix.IoctlLoopConfigure(int(lf.Fd()), &cfg)
		if errors.Is(err, unix.EINVAL) && cfg.Info.Flags&unix.LO_FLAGS_DIRECT_IO != 0 {
			// The backing filesystem may not support O_DIRECT; fall back to
			// buffered I/O rather than failing the attach.
			cfg.Info.Flags &^= unix.LO_FLAGS_DIRECT_IO
			err = unix.IoctlLoopConfigure(int(lf.Fd()), &cfg)
		}
		lf.Close()
		if errors.Is(err, unix.EBUSY) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("LOOP_CONFIGURE %s: %w", dev, err)
		}
		return dev, nil
	}
	return "", errors.New("no free loop device after retries")
}

func detachLoop(dev string) error {
	f, err := os.OpenFile(dev, os.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := unix.IoctlSetInt(int(f.Fd()), unix.LOOP_CLR_FD, 0); err != nil && !errors.Is(err, unix.ENXIO) {
		return err
	}
	return nil
}
