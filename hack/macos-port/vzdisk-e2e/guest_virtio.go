//go:build linux && virtioguest

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Microsoft/hcsshim/internal/guest/storage/scsi"
	"github.com/Microsoft/hcsshim/internal/protocol/guestresource"
	"github.com/Microsoft/hcsshim/internal/verity"
)

func show(title string, args ...string) {
	out, _ := exec.Command(args[0], args[1:]...).CombinedOutput()
	fmt.Printf("guest: %s\n%s", title, indent(string(out)))
}

func indent(s string) string {
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		b.WriteString("    " + l + "\n")
	}
	return b.String()
}

func guest() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, dmErr := os.Stat("/dev/mapper/control")
	haveDM := dmErr == nil

	// 1. Device arrival: what hcsv2.modifyMappedVirtualDisk does first.
	dev, err := scsi.GetDevicePath(ctx, 0, layerLUN, 0)
	if err != nil {
		return err
	}
	fmt.Printf("guest: GetDevicePath(controller=0, lun=%d) = %s\n", layerLUN, dev)
	backing, _ := os.ReadFile(filepath.Join("/sys/block", filepath.Base(dev), "loop/backing_file"))
	ro, _ := os.ReadFile(filepath.Join("/sys/block", filepath.Base(dev), "ro"))
	dio, _ := os.ReadFile(filepath.Join("/sys/block", filepath.Base(dev), "loop/dio"))
	fmt.Printf("guest:   backing_file=%s ro=%s dio=%s\n", strings.TrimSpace(string(backing)), strings.TrimSpace(string(ro)), strings.TrimSpace(string(dio)))

	// 2. dm-verity superblock, read from the block device before any policy
	//    enforcement (hcsv2 does this when a security policy is set).
	vi, err := verity.ReadVeritySuperBlock(ctx, dev)
	if err != nil {
		return err
	}
	fmt.Printf("guest: ReadVeritySuperBlock(%s) root hash %s (this is what EnforceDeviceMountPolicy checks)\n", dev, vi.RootDigest)

	// 3. scsi.Mount, as hcsv2 calls it for a read-only layer.
	cfg := &scsi.Config{}
	if haveDM {
		cfg.VerityInfo = vi
	} else {
		fmt.Println("guest: NOTE: kernel has no device-mapper; mounting without the dm-verity target")
	}
	layerMnt := "/run/e2e/layer"
	if err := scsi.Mount(ctx, 0, layerLUN, 0, layerMnt, true, nil, cfg); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(layerMnt, "hello.txt"))
	if err != nil {
		if !haveDM {
			return err
		}
		// Expected when the host has tampered with the layer.
		fmt.Printf("guest: reading %s/hello.txt failed: %v (dm-verity rejected the block)\n", layerMnt, err)
	} else {
		fmt.Printf("guest: %s/hello.txt: %s", layerMnt, b)
	}
	if haveDM {
		show("dm-verity target", "sh", "-c", "for d in /sys/block/dm-*; do echo $(basename $d) name=$(cat $d/dm/name) slaves=$(ls $d/slaves) ro=$(cat $d/ro); done")
	}

	// 4. Read-write scratch, formatted on first use as for a sandbox.vhd.
	scratchCfg := &scsi.Config{EnsureFilesystem: true, Filesystem: "ext4"}
	scratchMnt := "/run/e2e/scratch"
	if err := scsi.Mount(ctx, 0, scratchLUN, 0, scratchMnt, false, nil, scratchCfg); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(scratchMnt, "written-in-guest"), []byte("ok\n"), 0o644); err != nil {
		return err
	}
	show("mounts", "sh", "-c", "grep -E '/run/(vz|e2e)' /proc/mounts")
	show("losetup", "sh", "-c", "for d in /sys/block/loop*; do [ -f $d/loop/backing_file ] && echo $(basename $d) $(cat $d/loop/backing_file) ro=$(cat $d/ro) dio=$(cat $d/loop/dio); done")

	// 5. Removal, in the order the host drives it: MappedVirtualDisk remove
	//    (unmount) then SCSIDevice remove (unplug).
	layerUnmountCfg := &scsi.Config{}
	if haveDM {
		layerUnmountCfg.VerityInfo = &guestresource.DeviceVerityInfo{RootDigest: vi.RootDigest}
	}
	if err := scsi.Unmount(ctx, 0, layerLUN, 0, layerMnt, layerUnmountCfg); err != nil {
		return err
	}
	if err := scsi.Unmount(ctx, 0, scratchLUN, 0, scratchMnt, scratchCfg); err != nil {
		return err
	}
	for _, lun := range []uint8{layerLUN, scratchLUN} {
		c, err := scsi.ActualControllerNumber(ctx, 0)
		if err != nil {
			return err
		}
		if err := scsi.UnplugDevice(ctx, c, lun); err != nil {
			return err
		}
		fmt.Printf("guest: UnplugDevice(controller=%d, lun=%d) ok\n", c, lun)
	}
	show("loop devices still bound (expect none)", "sh", "-c", "for d in /sys/block/loop*; do [ -f $d/loop/backing_file ] && echo $(basename $d) $(cat $d/loop/backing_file); done; true")
	return nil
}
