package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/containerd/ttrpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/Microsoft/hcsshim/ext4/tar2ext4"
	"github.com/Microsoft/hcsshim/internal/openvmm/vmservice"
)

// placeholderLUN holds a tiny disk at VM creation, because OpenVMM's VM
// service only creates the SCSI controller when CreateVM lists a disk. It is
// removed again before the guest starts.
const placeholderLUN = 63

type vmOptions struct {
	rpc, kernel, initrd, cmdline, workDir string
	cpus                                  uint
	memoryMB                              uint64
	scsiTest                              bool
}

type vmClient struct {
	conn *ttrpc.Client
	svc  vmservice.VMService
}

// dialVMService connects to an OpenVMM process started with
// --rpc path=<socket>,transport=ttrpc, waiting for the socket to appear.
func dialVMService(ctx context.Context, path string) (*vmClient, error) {
	for {
		c, err := net.Dial("unix", path)
		if err == nil {
			conn := ttrpc.NewClient(c)
			return &vmClient{conn: conn, svc: vmservice.NewVMClient(conn)}, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("connect to OpenVMM VM service %s: %w", path, err)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (v *vmClient) create(ctx context.Context, o vmOptions, vsockPrefix string) error {
	caps, err := v.svc.CapabilitiesVM(ctx, &emptypb.Empty{})
	if err != nil {
		return fmt.Errorf("CapabilitiesVM: %w", err)
	}
	b, _ := protojson.Marshal(caps)
	log.Printf("VM service capabilities: %s", b)

	placeholder := filepath.Join(o.workDir, "placeholder.img")
	if err := os.WriteFile(placeholder, make([]byte, 1<<20), 0o600); err != nil {
		return err
	}
	req := &vmservice.CreateVMRequest{
		LogId: "gcsprobe",
		Config: &vmservice.VMConfig{
			MemoryConfig:    &vmservice.MemoryConfig{MemoryMb: o.memoryMB},
			ProcessorConfig: &vmservice.ProcessorConfig{ProcessorCount: uint32(o.cpus)},
			BootConfig: &vmservice.VMConfig_DirectBoot{DirectBoot: &vmservice.DirectBoot{
				KernelPath:    o.kernel,
				InitrdPath:    o.initrd,
				KernelCmdline: o.cmdline,
			}},
			DevicesConfig: &vmservice.DevicesConfig{ScsiDisks: []*vmservice.SCSIDisk{{
				Controller: 0, Lun: placeholderLUN, HostPath: placeholder, ReadOnly: true,
			}}},
			HvsocketConfig: &vmservice.HVSocketConfig{Path: vsockPrefix},
		},
	}
	start := time.Now()
	if _, err := v.svc.CreateVM(ctx, req); err != nil {
		return fmt.Errorf("CreateVM: %w", err)
	}
	log.Printf("CreateVM done in %s", time.Since(start))
	if err := v.scsi(ctx, vmservice.ModifyType_REMOVE, placeholderLUN, placeholder, true); err != nil {
		return fmt.Errorf("remove placeholder disk: %w", err)
	}
	if _, err := v.svc.ResumeVM(ctx, &emptypb.Empty{}); err != nil {
		return fmt.Errorf("ResumeVM: %w", err)
	}
	log.Printf("ResumeVM done")
	return nil
}

func (v *vmClient) scsi(ctx context.Context, op vmservice.ModifyType, lun uint32, path string, ro bool) error {
	_, err := v.svc.ModifyResource(ctx, &vmservice.ModifyResourceRequest{
		Type: op,
		Resource: &vmservice.ModifyResourceRequest_ScsiDisk{ScsiDisk: &vmservice.SCSIDisk{
			Controller: 0, Lun: lun, HostPath: path, ReadOnly: ro,
		}},
	})
	if err == nil {
		log.Printf("SCSI %s lun %d %s", op, lun, filepath.Base(path))
	}
	return err
}

// teardown releases the VM and asks the OpenVMM process to exit.
func (v *vmClient) teardown(ctx context.Context) {
	if _, err := v.svc.TeardownVM(ctx, &emptypb.Empty{}); err != nil {
		log.Printf("TeardownVM: %v", err)
	} else {
		log.Printf("TeardownVM done")
	}
	// OpenVMM exits while handling Quit, so the connection closing is the
	// expected result.
	if _, err := v.svc.Quit(ctx, &emptypb.Empty{}); err != nil && !errors.Is(err, ttrpc.ErrClosed) {
		log.Printf("Quit: %v", err)
	}
	v.conn.Close()
}

// scsiHotplugTest hot-adds a read-only lcow-format layer (tar2ext4 with a
// VHD footer) and a writable raw ext4 scratch, checks that the guest's
// startup script reports each with its marker file, then removes them.
func (v *vmClient) scsiHotplugTest(ctx context.Context, workDir string, side *sidePorts, timeout time.Duration) error {
	layer := filepath.Join(workDir, "test-layer.vhd")
	if err := makeLayerVHD(layer, "lcow-layer-vhd"); err != nil {
		return err
	}
	scratch := filepath.Join(workDir, "test-scratch.img")
	if err := makeRawExt4(scratch, "raw-scratch"); err != nil {
		return err
	}
	disks := []struct {
		lun    uint32
		path   string
		ro     bool
		marker string
	}{
		{0, layer, true, "lcow-layer-vhd"},
		{1, scratch, false, "raw-scratch"},
	}
	for _, d := range disks {
		start := time.Now()
		if err := v.scsi(ctx, vmservice.ModifyType_ADD, d.lun, d.path, d.ro); err != nil {
			return fmt.Errorf("hot-add lun %d: %w", d.lun, err)
		}
		want := fmt.Sprintf("ro=%d marker=%s", map[bool]int{false: 0, true: 1}[d.ro], d.marker)
		s, err := side.waitStage("scsi-add ", want, timeout)
		if err != nil {
			return fmt.Errorf("guest did not report lun %d: %w", d.lun, err)
		}
		log.Printf("guest saw lun %d after %s: %s", d.lun, time.Since(start), s)
	}
	for _, d := range disks {
		start := time.Now()
		if err := v.scsi(ctx, vmservice.ModifyType_REMOVE, d.lun, d.path, d.ro); err != nil {
			return fmt.Errorf("hot-remove lun %d: %w", d.lun, err)
		}
		s, err := side.waitStage("scsi-remove ", "", timeout)
		if err != nil {
			return fmt.Errorf("guest did not report removal of lun %d: %w", d.lun, err)
		}
		log.Printf("guest saw removal of lun %d after %s: %s", d.lun, time.Since(start), s)
	}
	return nil
}

// makeLayerVHD writes an lcow-format layer: an ext4 image converted from a
// tar stream with tar2ext4 and a fixed VHD footer, as containerd's lcow
// differ produces.
func makeLayerVHD(path, marker string) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	body := []byte(marker + "\n")
	if err := tw.WriteHeader(&tar.Header{Name: "lp-marker", Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := tw.Write(body); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	return tar2ext4.Convert(&buf, f, tar2ext4.ConvertWhiteout, tar2ext4.AppendVhdFooter)
}

// makeRawExt4 writes a 64 MiB raw ext4 image populated with a marker file.
func makeRawExt4(path, marker string) error {
	src, err := os.MkdirTemp(filepath.Dir(path), "ext4src")
	if err != nil {
		return err
	}
	defer os.RemoveAll(src)
	if err := os.WriteFile(filepath.Join(src, "lp-marker"), []byte(marker+"\n"), 0o644); err != nil {
		return err
	}
	_ = os.Remove(path)
	out, err := exec.Command("/usr/sbin/mkfs.ext4", "-q", "-F", "-d", src, path, "64M").CombinedOutput()
	if err != nil {
		return fmt.Errorf("mkfs.ext4: %w: %s", err, out)
	}
	return nil
}
