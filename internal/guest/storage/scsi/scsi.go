//go:build linux
// +build linux

package scsi

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"golang.org/x/sys/unix"

	"github.com/Microsoft/hcsshim/ext4/tar2ext4"
	"github.com/Microsoft/hcsshim/internal/guest/storage"
	"github.com/Microsoft/hcsshim/internal/guest/storage/crypt"
	dm "github.com/Microsoft/hcsshim/internal/guest/storage/devicemapper"
	"github.com/Microsoft/hcsshim/internal/guest/storage/ext4"
	"github.com/Microsoft/hcsshim/internal/guest/storage/xfs"
	"github.com/Microsoft/hcsshim/internal/log"
	"github.com/Microsoft/hcsshim/internal/ot"
	"github.com/Microsoft/hcsshim/internal/protocol/guestresource"
	"go.opentelemetry.io/otel/attribute"
)

// Test dependencies.
var (
	osMkdirAll  = os.MkdirAll
	osRemoveAll = os.RemoveAll
	osSymlink   = os.Symlink
	unixMount   = unix.Mount

	// mock functions for testing getDevicePath
	osReadDir = os.ReadDir
	osStat    = os.Stat
	osOpen    = os.Open

	// getDevicePath is stubbed to make testing `Mount` easier.
	getDevicePath = GetDevicePath
	// createVerityTarget is stubbed for unit testing `Mount`.
	createVerityTarget = dm.CreateVerityTarget
	// removeDevice is stubbed for unit testing `Mount`.
	removeDevice = dm.RemoveDevice
	// encryptDevice is stubbed for unit testing `mount`
	encryptDevice = crypt.EncryptDevice
	// cleanupCryptDevice is stubbed for unit testing `mount`
	cleanupCryptDevice = crypt.CleanupCryptDevice
	// getDeviceFsType is stubbed for unit testing `mount`
	_getDeviceFsType = getDeviceFsType
	// storageUnmountPath is stubbed for unit testing `unmount`
	storageUnmountPath = storage.UnmountPath
	// tar2ext4.IsDeviceExt4 is stubbed for unit testing `getDeviceFsType`
	_tar2ext4IsDeviceExt4 = tar2ext4.IsDeviceExt4
	// ext4Format is stubbed for unit testing the `EnsureFilesystem` flow
	// in `mount`
	ext4Format = ext4.Format
	// ext4Format is stubbed for unit testing the `EnsureFilesystem` and
	// `Encrypt` flow in `mount`
	xfsFormat = xfs.Format
)

const (
	verityDeviceFmt = "dm-verity-scsi-contr%d-lun%d-p%d-%s"
	cryptDeviceFmt  = "dm-crypt-scsi-contr%d-lun%d-p%d"
)

// Config represents options that are used as part of setup/cleanup before
// mounting or after unmounting a device. This does not include options
// that are sent to the mount or unmount calls.
type Config struct {
	Encrypted        bool
	VerityInfo       *guestresource.DeviceVerityInfo
	EnsureFilesystem bool
	Filesystem       string
	BlockDev         bool
}

// Mount creates a mount from the SCSI device on `controller` index `lun` to
// `target`
//
// `target` will be created. On mount failure the created `target`, as well as
// any associated dm-crypt or dm-verify devices will be automatically cleaned
// up.
//
// If the config has `encrypted` is set to true, the SCSI device will be
// encrypted using dm-crypt.
func Mount(
	ctx context.Context,
	controller,
	lun uint8,
	partition uint64,
	target string,
	readonly bool,
	options []string,
	config *Config) (err error) {
	spnCtx, span := ot.StartSpan(ctx, "scsi::Mount")
	defer span.End()
	defer func() { ot.SetSpanStatus(span, err) }()

	span.SetAttributes(
		attribute.Int64("controller", int64(controller)),
		attribute.Int64("lun", int64(lun)),
		attribute.Int64("partition", int64(partition)),
	)

	source, err := getDevicePath(spnCtx, controller, lun, partition)
	if err != nil {
		return err
	}

	if readonly {
		if config.VerityInfo != nil {
			deviceHash := config.VerityInfo.RootDigest
			dmVerityName := fmt.Sprintf(verityDeviceFmt, controller, lun, partition, deviceHash)
			if source, err = createVerityTarget(spnCtx, source, dmVerityName, config.VerityInfo); err != nil {
				return err
			}
			defer func() {
				if err != nil {
					if err := removeDevice(dmVerityName); err != nil {
						log.G(spnCtx).WithError(err).WithField("verityTarget", dmVerityName).Debug("failed to cleanup verity target")
					}
				}
			}()
		}
	}

	// create and symlink block device mount target
	if config.BlockDev {
		parent := filepath.Dir(target)
		if err := osMkdirAll(parent, 0700); err != nil {
			return err
		}
		log.G(ctx).WithFields(logrus.Fields{
			"source": source,
			"target": target,
		}).Trace("creating block device symlink")
		return osSymlink(source, target)
	}

	if err := osMkdirAll(target, 0700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = osRemoveAll(target)
		}
	}()

	// we only care about readonly mount option when mounting the device
	var flags uintptr
	data := ""
	if readonly {
		flags |= unix.MS_RDONLY
		data = "noload"
	}

	var deviceFS string
	if config.Encrypted {
		cryptDeviceName := fmt.Sprintf(cryptDeviceFmt, controller, lun, partition)
		var encryptedSource string
		encryptedSource, err = encryptDevice(spnCtx, source, cryptDeviceName)
		if err != nil {
			// todo (maksiman): add better retry logic, similar to how SCSI device mounts are
			// retried on unix.ENOENT and unix.ENXIO. The retry should probably be on an
			// error message rather than actual error, because we shell-out to cryptsetup.
			time.Sleep(500 * time.Millisecond)
			if encryptedSource, err = encryptDevice(spnCtx, source, cryptDeviceName); err != nil {
				return fmt.Errorf("failed to mount encrypted device %s: %w", source, err)
			}
		}
		source = encryptedSource
		defer func() {
			if err != nil {
				if err := cleanupCryptDevice(spnCtx, cryptDeviceName); err != nil {
					log.G(spnCtx).WithError(err).WithField("cryptDeviceName", cryptDeviceName).Debug("failed to cleanup dm-crypt device after mount failure")
				}
			}
		}()
	} else {
		// Get the filesystem that is already on the device (if any) and use that
		// as the mountType unless `Filesystem` was given.
		deviceFS, err = _getDeviceFsType(source)
		if err != nil {
			// TODO (ambarve): add better retry logic, SCSI mounts sometimes return ENONENT or
			// ENXIO error if we try to open those devices immediately after mount. retry after a
			// few milliseconds.
			log.G(ctx).WithError(err).Debug("get device filesystem failed, retrying in 500ms")
			time.Sleep(500 * time.Millisecond)
			if deviceFS, err = _getDeviceFsType(source); err != nil {
				if config.Filesystem == "" || !errors.Is(err, ErrUnknownFilesystem) {
					return fmt.Errorf("getting device's filesystem: %w", err)
				}
			}
		}
		log.G(ctx).WithField("filesystem", deviceFS).Debug("filesystem found on device")
	}

	mountType := deviceFS
	if config.Filesystem != "" {
		mountType = config.Filesystem
	}

	// if EnsureFilesystem is set, then we need to check if the device has the
	// correct filesystem configured on it. If it does not, format the device
	// with the corect filesystem. Right now, we only support formatting ext4
	// and xfs.
	if config.EnsureFilesystem {
		// compare the actual fs found on the device to the filesystem requested
		if deviceFS != config.Filesystem {
			// re-format device to the correct fs
			switch config.Filesystem {
			case "ext4":
				if err := ext4Format(ctx, source); err != nil {
					return fmt.Errorf("ext4 format: %w", err)
				}
			case "xfs":
				if err = xfsFormat(source); err != nil {
					return fmt.Errorf("xfs format: %w", err)
				}
			default:
				return fmt.Errorf("unsupported filesystem %s requested for device", config.Filesystem)
			}
		}
	}

	// device should already be present under /dev, so we should not get an error
	// unless the command has actually errored out
	if err := unixMount(source, target, mountType, flags, data); err != nil {
		return fmt.Errorf("mounting: %w", err)
	}

	// remount the target to account for propagation flags
	_, pgFlags, _ := storage.ParseMountOptions(options)
	if len(pgFlags) != 0 {
		for _, pg := range pgFlags {
			if err := unixMount(target, target, "", pg, ""); err != nil {
				return err
			}
		}
	}

	return nil
}

// Unmount SCSI device mounted at `target`. Cleanup associated dm-verity and
// dm-crypt devices when necessary.
func Unmount(
	ctx context.Context,
	controller,
	lun uint8,
	partition uint64,
	target string,
	config *Config,
) (err error) {
	ctx, span := ot.StartSpan(ctx, "scsi::Unmount")
	defer span.End()
	defer func() { ot.SetSpanStatus(span, err) }()

	span.SetAttributes(
		attribute.Int64("controller", int64(controller)),
		attribute.Int64("lun", int64(lun)),
		attribute.Int64("partition", int64(partition)),
		attribute.String("target", target))

	// skip unmount logic for block devices, since they are just symlinks
	if config.BlockDev {
		log.G(ctx).WithField("target", target).Trace("removing block device symlink")
		if err := osRemoveAll(target); err != nil {
			return fmt.Errorf("failed to remove symlink: %w", err)
		}
		return nil
	}

	// unmount target
	if err := storageUnmountPath(ctx, target, true); err != nil {
		return errors.Wrapf(err, "unmount failed: %s", target)
	}

	if config.VerityInfo != nil {
		dmVerityName := fmt.Sprintf(verityDeviceFmt, controller, lun, partition, config.VerityInfo.RootDigest)
		if err := removeDevice(dmVerityName); err != nil {
			// Ignore failures, since the path has been unmounted at this point.
			log.G(ctx).WithError(err).Debugf("failed to remove dm verity target: %s", dmVerityName)
		}
	}

	if config.Encrypted {
		dmCryptName := fmt.Sprintf(cryptDeviceFmt, controller, lun, partition)
		if err := cleanupCryptDevice(ctx, dmCryptName); err != nil {
			return fmt.Errorf("failed to cleanup dm-crypt target %s: %w", dmCryptName, err)
		}
	}

	return nil
}

var ErrUnknownFilesystem = errors.New("could not get device filesystem type")

// getDeviceFsType finds a device's filesystem.
// Right now we only support checking for ext4. In the future, this may
// be expanded to support xfs or other fs types.
func getDeviceFsType(devicePath string) (string, error) {
	if _tar2ext4IsDeviceExt4(devicePath) {
		return "ext4", nil
	}

	return "", ErrUnknownFilesystem
}
