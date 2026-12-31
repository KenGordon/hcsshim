//go:build linux && !vzguest
// +build linux,!vzguest

package scsi

// Hyper-V (VMBus storvsc) device discovery. The macOS/Virtualization.framework
// guest replaces these with the virtio-fs file-backed variants in scsi_vz.go.

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/errors"
	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/sys/unix"

	"github.com/Microsoft/hcsshim/internal/log"
	"github.com/Microsoft/hcsshim/internal/ot"
	"github.com/Microsoft/hcsshim/internal/protocol/guestrequest"
)

const (
	scsiDevicesPath  = "/sys/bus/scsi/devices"
	vmbusDevicesPath = "/sys/bus/vmbus/devices"
)

// ActualControllerNumber retrieves the actual controller number assigned to a SCSI controller
// with number `passedController`.
// When HCS creates the UVM it adds 4 SCSI controllers to the UVM but the 1st SCSI
// controller according to HCS can actually show up as 2nd, 3rd or 4th controller inside
// the UVM. So the i'th controller from HCS' perspective could actually be j'th controller
// inside the UVM. However, we can refer to the SCSI controllers with their GUIDs (that
// are hardcoded) and then using that GUID find out the SCSI controller number inside the
// guest. This function does exactly that.
func ActualControllerNumber(_ context.Context, passedController uint8) (uint8, error) {
	// find the controller number by looking for a file named host<N> (e.g host1, host3 etc.)
	// `N` is the controller number.
	// Full file path would be /sys/bus/vmbus/devices/<controller-guid>/host<N>.
	controllerDirPath := path.Join(vmbusDevicesPath, guestrequest.ScsiControllerGuids[passedController])
	entries, err := os.ReadDir(controllerDirPath)
	if err != nil {
		return 0, err
	}

	for _, entry := range entries {
		baseName := path.Base(entry.Name())
		if !strings.HasPrefix(baseName, "host") {
			continue
		}
		controllerStr := baseName[len("host"):]
		controllerNum, err := strconv.ParseUint(controllerStr, 10, 8)
		if err != nil {
			return 0, fmt.Errorf("failed to parse controller number from %s: %w", baseName, err)
		}
		return uint8(controllerNum), nil
	}
	return 0, fmt.Errorf("host<N> directory not found inside %s", controllerDirPath)
}

// GetDevicePath finds the `/dev/sd*` path to the SCSI device on `controller`
// index `lun` with partition index `partition` and also ensures that the device
// is available under that path or context is canceled.
func GetDevicePath(ctx context.Context, controller, lun uint8, partition uint64) (_ string, err error) {
	ctx, span := ot.StartSpan(ctx, "scsi::GetDevicePath")
	defer span.End()
	defer func() { ot.SetSpanStatus(span, err) }()

	span.SetAttributes(
		attribute.Int64("controller", int64(controller)),
		attribute.Int64("lun", int64(lun)),
		attribute.Int64("partition", int64(partition)),
	)

	scsiID := fmt.Sprintf("%d:0:0:%d", controller, lun)
	// Devices matching the given SCSI code should each have a subdirectory
	// under /sys/bus/scsi/devices/<scsiID>/block.
	blockPath := filepath.Join(scsiDevicesPath, scsiID, "block")
	waitStartTime := time.Now()
	logTime := waitStartTime.Add(time.Second * 5)
	logged := false
	var deviceNames []os.DirEntry
	for {
		deviceNames, err = osReadDir(blockPath)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if len(deviceNames) == 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			default:
				if !logged && logTime.Before(time.Now()) {
					log.G(ctx).WithField("blockPath", blockPath).Warn(
						"scsi::GetDevicePath blocked for more than 5 seconds waiting for SCSI device to show up in sysfs",
					)
					logged = true
				}
				time.Sleep(time.Millisecond * 10)
				continue
			}
		}
		break
	}

	if len(deviceNames) > 1 {
		return "", errors.Errorf("more than one block device could match SCSI ID \"%s\"", scsiID)
	}
	deviceName := deviceNames[0].Name()

	// devices that have partitions have a subdirectory under
	// /sys/bus/scsi/devices/<scsiID>/block/<deviceName> for each partition.
	// Partitions use 1-based indexing, so if `partition` is 0, then we should
	// return the device name without a partition index.
	if partition != 0 {
		partitionName := fmt.Sprintf("%s%d", deviceName, partition)
		partitionPath := filepath.Join(blockPath, deviceName, partitionName)

		// Wait for the device partition to show up
		for {
			fi, err := osStat(partitionPath)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return "", err
			} else if fi == nil {
				// if the fileinfo is nil that means we didn't find the device, keep
				// trying until the context is done or the device path shows up
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				default:
					time.Sleep(time.Millisecond * 10)
					continue
				}
			}
			break
		}
		deviceName = partitionName
	}

	devicePath := filepath.Join("/dev", deviceName)
	log.G(ctx).WithField("devicePath", devicePath).Debug("found device path")

	// devicePath can take some time before its actually available under
	// `/dev/sd*`. Retry while we wait for it to show up.
	for {
		f, err := osOpen(devicePath)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENXIO) {
				select {
				case <-ctx.Done():
					log.G(ctx).Warnf("context timed out while retrying to find device %s: %v", devicePath, err)
					return "", err
				default:
					time.Sleep(10 * time.Millisecond)
					continue
				}
			}
			return "", err
		}
		if err := f.Close(); err != nil {
			log.G(ctx).WithError(err).Warnf("failed to close file: %s", devicePath)
		}
		break
	}

	return devicePath, nil
}

// UnplugDevice finds the SCSI device on `controller` index `lun` and issues a
// guest initiated unplug.
//
// If the device is not attached returns no error.
func UnplugDevice(ctx context.Context, controller, lun uint8) (err error) {
	_, span := ot.StartSpan(ctx, "scsi::UnplugDevice")
	defer span.End()
	defer func() { ot.SetSpanStatus(span, err) }()

	span.SetAttributes(
		attribute.Int64("controller", int64(controller)),
		attribute.Int64("lun", int64(lun)))

	scsiID := fmt.Sprintf("%d:0:0:%d", controller, lun)
	f, err := os.OpenFile(filepath.Join(scsiDevicesPath, scsiID, "delete"), os.O_WRONLY, 0644)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()

	if _, err := f.Write([]byte("1\n")); err != nil {
		return err
	}
	return nil
}
