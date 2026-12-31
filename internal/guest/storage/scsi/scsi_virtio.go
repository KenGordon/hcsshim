//go:build linux && virtioguest
// +build linux,virtioguest

package scsi

// Device discovery for the virtio guest (GCS built with the "virtioguest"
// tag), used on hosts whose VMM presents virtio devices instead of VMBus:
// Virtualization.framework on macOS today, and Cloud Hypervisor on Linux
// later.
//
// The host keeps the SCSI model: it allocates (controller, LUN) slots and
// sends the unchanged MappedVirtualDisk / SCSIDevice requests. These
// functions keep the GCS SCSI API (GetDevicePath / UnplugDevice /
// ActualControllerNumber), so hcsv2.modifyMappedVirtualDisk runs exactly as
// it does on Hyper-V:
//
//	GetDevicePath  -> disk backend attach (the "device arrival") -> [ AttachCheck hook ]
//	hcsv2          -> ReadVeritySuperBlock(dev) -> policy Enforce* -> scsi.Mount
//	scsi.Mount     -> getDevicePath (cached dev) -> dm-verity / dm-crypt -> mount
//	UnplugDevice   -> disk backend detach (the "device removal")
//
// How a slot becomes a block device depends on the VMM, so it sits behind
// virtioDiskBackend. The only backend today is "share" (scsi_virtio_share.go):
// files in virtio-fs shares attached to loop devices, for VMMs without block
// hot-plug (VZ). A "blk" backend (hot-plugged virtio-blk found by serial)
// would be added for Cloud Hypervisor.

import (
	"context"
	"fmt"
	"sync"

	"go.opentelemetry.io/otel/attribute"

	"github.com/Microsoft/hcsshim/internal/log"
	"github.com/Microsoft/hcsshim/internal/ot"
)

// virtioDiskBackend turns a (controller, LUN) slot into a block device.
type virtioDiskBackend interface {
	// attach waits until the host has attached the disk in the slot and
	// returns its block device, a description of its source for logging and
	// AttachCheck, and whether the host attached it read-only.
	attach(ctx context.Context, controller, lun uint8) (dev, source string, readOnly bool, err error)
	// detach releases the block device so that the host can remove the disk.
	detach(ctx context.Context, dev string) error
}

// AttachCheck, if set, is called for every disk after its block device has
// been attached and before the device path is returned to the caller, and
// therefore before dm-verity superblock parsing and security-policy
// enforcement.
//
// This is the hook for confidential-guest checks that on Hyper-V would be tied
// to device arrival, for example validating the disk's source or refusing
// read-write disks that the policy does not expect. If it returns an error the
// device is detached and the error is propagated.
var AttachCheck func(ctx context.Context, source, devicePath string, readOnly bool) error

// diskBackend is the backend in use; see SelectDiskBackend.
var diskBackend virtioDiskBackend = shareBackend{}

// SelectDiskBackend chooses how disks are presented by the VMM. It is called
// once at GCS start-up. Valid names: "share".
func SelectDiskBackend(name string) error {
	switch name {
	case "share":
		diskBackend = shareBackend{}
	default:
		return fmt.Errorf("unknown virtio disk backend %q", name)
	}
	return nil
}

type virtioSlot struct{ controller, lun uint8 }

var (
	virtioDisksMu sync.Mutex
	virtioDisks   = map[virtioSlot]string{}
)

// ActualControllerNumber is the identity on virtio guests: there is no VMBus
// controller renumbering, the controller index only names the slot.
func ActualControllerNumber(_ context.Context, passedController uint8) (uint8, error) {
	return passedController, nil
}

// GetDevicePath waits for the disk in slot (controller, lun) and returns its
// block device. It is idempotent: hcsv2 and scsi.Mount both call it for the
// same disk.
func GetDevicePath(ctx context.Context, controller, lun uint8, partition uint64) (_ string, err error) {
	ctx, span := ot.StartSpan(ctx, "scsi::GetDevicePath")
	defer span.End()
	defer func() { ot.SetSpanStatus(span, err) }()
	span.SetAttributes(
		attribute.Int64("controller", int64(controller)),
		attribute.Int64("lun", int64(lun)),
		attribute.Int64("partition", int64(partition)))

	if partition != 0 {
		return "", fmt.Errorf("partition %d requested for controller %d lun %d: partitions are not supported on virtio guests", partition, controller, lun)
	}

	slot := virtioSlot{controller, lun}
	virtioDisksMu.Lock()
	dev, ok := virtioDisks[slot]
	virtioDisksMu.Unlock()
	if ok {
		return dev, nil
	}

	// The lock is not held while waiting so that other slots can attach or
	// unplug concurrently, as they can with Hyper-V SCSI.
	dev, source, readOnly, err := diskBackend.attach(ctx, controller, lun)
	if err != nil {
		return "", err
	}
	discard := func() {
		if derr := diskBackend.detach(ctx, dev); derr != nil {
			log.G(ctx).WithError(derr).WithField("device", dev).Warn("failed to detach virtio disk")
		}
	}
	if AttachCheck != nil {
		if err := AttachCheck(ctx, source, dev, readOnly); err != nil {
			discard()
			return "", err
		}
	}

	virtioDisksMu.Lock()
	defer virtioDisksMu.Unlock()
	if existing, ok := virtioDisks[slot]; ok {
		// Lost a race with a concurrent lookup of the same slot.
		discard()
		return existing, nil
	}
	virtioDisks[slot] = dev
	log.G(ctx).WithFields(map[string]interface{}{
		"source":   source,
		"device":   dev,
		"readOnly": readOnly,
	}).Debug("attached virtio disk")
	return dev, nil
}

// UnplugDevice releases the block device for slot (controller, lun). After it
// returns the guest no longer uses the disk and the host may remove it. If
// the disk is not attached it returns no error.
func UnplugDevice(ctx context.Context, controller, lun uint8) (err error) {
	ctx, span := ot.StartSpan(ctx, "scsi::UnplugDevice")
	defer span.End()
	defer func() { ot.SetSpanStatus(span, err) }()
	span.SetAttributes(
		attribute.Int64("controller", int64(controller)),
		attribute.Int64("lun", int64(lun)))

	slot := virtioSlot{controller, lun}
	virtioDisksMu.Lock()
	defer virtioDisksMu.Unlock()
	dev, ok := virtioDisks[slot]
	if !ok {
		return nil
	}
	if err := diskBackend.detach(ctx, dev); err != nil {
		return fmt.Errorf("detach %s: %w", dev, err)
	}
	delete(virtioDisks, slot)
	return nil
}
