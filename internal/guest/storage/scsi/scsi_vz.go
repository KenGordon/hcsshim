//go:build linux && vzguest
// +build linux,vzguest

package scsi

// Virtualization.framework (macOS host) device discovery.
//
// VZ has no SCSI controllers and cannot hot-add block devices. The host
// instead hard-links each layer/scratch VHD into a virtio-fs share as
// "c<controller>_l<lun>" (see internal/vzdisk). The functions in this file
// keep the GCS SCSI API (GetDevicePath / UnplugDevice / ActualControllerNumber)
// so that hcsv2.modifyMappedVirtualDisk runs exactly as it does on Hyper-V:
//
//	GetDevicePath  -> wait for the file, attach it to /dev/loopN (the "device arrival")
//	               -> [ AttachCheck hook ]
//	hcsv2          -> ReadVeritySuperBlock(/dev/loopN) -> policy Enforce* -> scsi.Mount
//	scsi.Mount     -> getDevicePath (cached /dev/loopN) -> dm-verity / dm-crypt -> mount
//	UnplugDevice   -> LOOP_CLR_FD (the "device removal"); the host unlinks afterwards.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/sys/unix"

	"github.com/Microsoft/hcsshim/internal/log"
	"github.com/Microsoft/hcsshim/internal/ot"
	"github.com/Microsoft/hcsshim/internal/vzdisk"
)

// AttachCheck, if set, is called for every disk after its loop device has been
// created and before the device path is returned to the caller (and therefore
// before dm-verity superblock parsing and security-policy enforcement).
//
// This is the hook for confidential-guest checks that on Hyper-V would be tied
// to device arrival (for example validating the backing file's identity or
// refusing read-write disks that the policy does not expect). If it returns an
// error the loop device is detached and the error is propagated.
var AttachCheck func(ctx context.Context, backingFile, devicePath string, readOnly bool) error

// Test dependencies.
var (
	vzDiskRoot = vzdisk.GuestRoot
	loopAttach = attachLoop
	loopDetach = detachLoop
)

type vzSlot struct{ controller, lun uint8 }

var (
	vzLoopsMu sync.Mutex
	vzLoops   = map[vzSlot]string{}
)

// ActualControllerNumber is the identity on VZ: there is no VMBus controller
// renumbering, the controller index is only part of the file name.
func ActualControllerNumber(_ context.Context, passedController uint8) (uint8, error) {
	return passedController, nil
}

// GetDevicePath waits for the disk in slot (controller, lun) to appear in the
// virtio-fs disk share and returns the loop device backed by it. It is
// idempotent: hcsv2 and scsi.Mount both call it for the same disk.
func GetDevicePath(ctx context.Context, controller, lun uint8, partition uint64) (_ string, err error) {
	ctx, span := ot.StartSpan(ctx, "scsi::GetDevicePath")
	defer span.End()
	defer func() { ot.SetSpanStatus(span, err) }()
	span.SetAttributes(
		attribute.Int64("controller", int64(controller)),
		attribute.Int64("lun", int64(lun)),
		attribute.Int64("partition", int64(partition)))

	if partition != 0 {
		return "", fmt.Errorf("partition %d requested for controller %d lun %d: partitions are not supported on VZ", partition, controller, lun)
	}

	slot := vzSlot{controller, lun}
	vzLoopsMu.Lock()
	dev, ok := vzLoops[slot]
	vzLoopsMu.Unlock()
	if ok {
		return dev, nil
	}

	// The lock is not held while waiting so that other slots can attach or
	// unplug concurrently, as they can with Hyper-V SCSI.
	backing, readOnly, err := waitForDiskFile(ctx, controller, lun)
	if err != nil {
		return "", err
	}
	dev, err = loopAttach(backing, readOnly)
	if err != nil {
		return "", fmt.Errorf("attach %s to loop device: %w", backing, err)
	}
	discard := func() {
		if derr := loopDetach(dev); derr != nil {
			log.G(ctx).WithError(derr).WithField("device", dev).Warn("failed to detach loop device")
		}
	}
	if AttachCheck != nil {
		if err := AttachCheck(ctx, backing, dev, readOnly); err != nil {
			discard()
			return "", err
		}
	}

	vzLoopsMu.Lock()
	defer vzLoopsMu.Unlock()
	if existing, ok := vzLoops[slot]; ok {
		// Lost a race with a concurrent lookup of the same slot.
		discard()
		return existing, nil
	}
	vzLoops[slot] = dev
	log.G(ctx).WithFields(map[string]interface{}{
		"backing":  backing,
		"device":   dev,
		"readOnly": readOnly,
	}).Debug("attached VZ disk")
	return dev, nil
}

// waitForDiskFile polls the ro and rw shares for the disk link. Which share
// it appears in determines whether the loop device is read-only.
func waitForDiskFile(ctx context.Context, controller, lun uint8) (string, bool, error) {
	name := vzdisk.FileName(controller, lun)
	roPath := filepath.Join(vzDiskRoot, vzdisk.SubDir(true), name)
	rwPath := filepath.Join(vzDiskRoot, vzdisk.SubDir(false), name)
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
			log.G(ctx).WithField("disk", name).Warn("scsi::GetDevicePath blocked for more than 5 seconds waiting for VZ disk file")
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

// UnplugDevice detaches the loop device for slot (controller, lun). After it
// returns the guest no longer holds the backing file open and the host may
// unlink it. If the disk is not attached it returns no error.
func UnplugDevice(ctx context.Context, controller, lun uint8) (err error) {
	_, span := ot.StartSpan(ctx, "scsi::UnplugDevice")
	defer span.End()
	defer func() { ot.SetSpanStatus(span, err) }()
	span.SetAttributes(
		attribute.Int64("controller", int64(controller)),
		attribute.Int64("lun", int64(lun)))

	slot := vzSlot{controller, lun}
	vzLoopsMu.Lock()
	defer vzLoopsMu.Unlock()
	dev, ok := vzLoops[slot]
	if !ok {
		return nil
	}
	if err := loopDetach(dev); err != nil {
		return fmt.Errorf("detach loop device %s: %w", dev, err)
	}
	delete(vzLoops, slot)
	return nil
}

// MountDiskShares mounts the host's read-only and read-write disk shares at
// vzdisk.GuestRoot/{ro,rw}. It is called once at GCS start-up.
func MountDiskShares() error {
	for _, s := range []struct {
		tag   string
		ro    bool
		flags uintptr
	}{
		{vzdisk.ReadOnlyShareTag, true, unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC},
		{vzdisk.ReadWriteShareTag, false, unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC},
	} {
		target := filepath.Join(vzDiskRoot, vzdisk.SubDir(s.ro))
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
