package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	specs "github.com/opencontainers/runtime-spec/specs-go"

	"github.com/Microsoft/hcsshim/ext4/tar2ext4"
	"github.com/Microsoft/hcsshim/internal/gcs"
	hcsschema "github.com/Microsoft/hcsshim/internal/hcs/schema2"
	"github.com/Microsoft/hcsshim/internal/openvmm/vmservice"
	"github.com/Microsoft/hcsshim/internal/protocol/guestrequest"
	"github.com/Microsoft/hcsshim/internal/protocol/guestresource"
)

const containerMarker = "hello from lcow"

// lcowHost is what containerTest needs from the host: hot-adding SCSI disks
// on controller 0, and the guest requests of guestmanager.Guest (which
// implements them directly).
type lcowHost interface {
	addSCSIDisk(ctx context.Context, lun uint32, path string, readOnly bool) error
	removeSCSIDisk(ctx context.Context, lun uint32) error
	AddMappedVirtualDisk(ctx context.Context, settings guestresource.LCOWMappedVirtualDisk) error
	RemoveMappedVirtualDisk(ctx context.Context, settings guestresource.LCOWMappedVirtualDisk) error
	AddCombinedLayers(ctx context.Context, settings guestresource.LCOWCombinedLayers) error
	RemoveCombinedLayers(ctx context.Context, settings guestresource.LCOWCombinedLayers) error
	CreateContainer(ctx context.Context, cid string, config interface{}) (*gcs.Container, error)
	DeleteContainerState(ctx context.Context, cid string) error
}

// probeHost implements lcowHost with the VM service client and a bare
// guest connection.
type probeHost struct {
	*gcs.GuestConnection
	vm *vmClient
}

func (h probeHost) addSCSIDisk(ctx context.Context, lun uint32, path string, ro bool) error {
	return h.vm.scsi(ctx, vmservice.ModifyType_ADD, lun, path, ro)
}

func (h probeHost) removeSCSIDisk(ctx context.Context, lun uint32) error {
	return h.vm.scsi(ctx, vmservice.ModifyType_REMOVE, lun, "", false)
}

func (h probeHost) modify(ctx context.Context, rt guestrequest.RequestType, resource guestrequest.ResourceType, settings interface{}) error {
	return h.Modify(ctx, &guestrequest.ModificationRequest{ResourceType: resource, RequestType: rt, Settings: settings})
}

func (h probeHost) AddMappedVirtualDisk(ctx context.Context, s guestresource.LCOWMappedVirtualDisk) error {
	return h.modify(ctx, guestrequest.RequestTypeAdd, guestresource.ResourceTypeMappedVirtualDisk, s)
}

func (h probeHost) RemoveMappedVirtualDisk(ctx context.Context, s guestresource.LCOWMappedVirtualDisk) error {
	return h.modify(ctx, guestrequest.RequestTypeRemove, guestresource.ResourceTypeMappedVirtualDisk, s)
}

func (h probeHost) AddCombinedLayers(ctx context.Context, s guestresource.LCOWCombinedLayers) error {
	return h.modify(ctx, guestrequest.RequestTypeAdd, guestresource.ResourceTypeCombinedLayers, s)
}

func (h probeHost) RemoveCombinedLayers(ctx context.Context, s guestresource.LCOWCombinedLayers) error {
	return h.modify(ctx, guestrequest.RequestTypeRemove, guestresource.ResourceTypeCombinedLayers, s)
}

// ociDescriptor, ociIndex and ociManifest are the parts of the OCI image
// layout that containerTest reads.
type ociDescriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Platform  *struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
	} `json:"platform,omitempty"`
}

type ociIndex struct {
	Manifests []ociDescriptor `json:"manifests"`
}

type ociManifest struct {
	Layers []ociDescriptor `json:"layers"`
}

// imageLayers extracts an OCI image archive (as written by ctr images export)
// into dir and returns the paths of its layer blobs, base layer first. Only
// the linux image for the host architecture (the guest's) is used.
func imageLayers(archive, dir string) ([]string, error) {
	if out, err := exec.Command("tar", "-xf", archive, "-C", dir).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("extract %s: %w: %s", archive, err, out)
	}
	blob := func(digest string) string {
		return filepath.Join(dir, "blobs", strings.Replace(digest, ":", "/", 1))
	}
	readJSON := func(path string, v interface{}) error {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, v)
	}
	var idx ociIndex
	if err := readJSON(filepath.Join(dir, "index.json"), &idx); err != nil {
		return nil, err
	}
	// Descend through image indexes (manifest lists) to a linux/<GOARCH>
	// manifest whose blob is present; an export for one platform keeps the
	// full list but only that platform's blobs.
	var find func(ds []ociDescriptor, depth int) (string, error)
	find = func(ds []ociDescriptor, depth int) (string, error) {
		for _, d := range ds {
			if d.Platform != nil && (d.Platform.OS != "linux" || d.Platform.Architecture != runtime.GOARCH) {
				continue
			}
			if _, err := os.Stat(blob(d.Digest)); err != nil {
				continue
			}
			if strings.Contains(d.MediaType, "index") || strings.Contains(d.MediaType, "manifest.list") {
				if depth > 2 {
					continue
				}
				var sub ociIndex
				if err := readJSON(blob(d.Digest), &sub); err != nil {
					return "", err
				}
				if m, err := find(sub.Manifests, depth+1); err == nil {
					return m, nil
				}
				continue
			}
			return blob(d.Digest), nil
		}
		return "", fmt.Errorf("no linux/%s image manifest in the archive", runtime.GOARCH)
	}
	m, err := find(idx.Manifests, 0)
	if err != nil {
		return nil, err
	}
	var man ociManifest
	if err := readJSON(m, &man); err != nil {
		return nil, err
	}
	var layers []string
	for _, l := range man.Layers {
		layers = append(layers, blob(l.Digest))
	}
	if len(layers) == 0 {
		return nil, errors.New("image has no layers")
	}
	return layers, nil
}

// convertLayer writes an image layer blob (gzip-compressed or plain tar) as
// an LCOW layer VHD, in the form containerd's lcow differ produces.
func convertLayer(blobPath, vhd string) error {
	in, err := os.Open(blobPath)
	if err != nil {
		return err
	}
	defer in.Close()
	var r io.Reader = in
	var magic [2]byte
	if _, err := io.ReadFull(in, magic[:]); err != nil {
		return err
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if magic == [2]byte{0x1f, 0x8b} {
		gz, err := gzip.NewReader(in)
		if err != nil {
			return err
		}
		defer gz.Close()
		r = gz
	}
	out, err := os.Create(vhd)
	if err != nil {
		return err
	}
	defer out.Close()
	return tar2ext4.Convert(r, out, tar2ext4.ConvertWhiteout, tar2ext4.AppendVhdFooter,
		tar2ext4.MaximumDiskSize(128<<30))
}

// containerSpec is a minimal OCI spec for a standalone LCOW container,
// similar to what containerd's default spec gives.
func containerSpec(root string, args []string) *specs.Spec {
	return &specs.Spec{
		Version: specs.Version,
		Process: &specs.Process{
			Args: args,
			Env:  []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"},
			Cwd:  "/",
		},
		Root:     &specs.Root{Path: root},
		Hostname: "lcow-probe",
		Mounts: []specs.Mount{
			{Destination: "/proc", Type: "proc", Source: "proc", Options: []string{"nosuid", "noexec", "nodev"}},
			{Destination: "/dev", Type: "tmpfs", Source: "tmpfs", Options: []string{"nosuid", "strictatime", "mode=755", "size=65536k"}},
			{Destination: "/dev/pts", Type: "devpts", Source: "devpts", Options: []string{"nosuid", "noexec", "newinstance", "ptmxmode=0666", "mode=0620", "gid=5"}},
			{Destination: "/dev/shm", Type: "tmpfs", Source: "shm", Options: []string{"nosuid", "noexec", "nodev", "mode=1777", "size=65536k"}},
			{Destination: "/dev/mqueue", Type: "mqueue", Source: "mqueue", Options: []string{"nosuid", "noexec", "nodev"}},
			{Destination: "/sys", Type: "sysfs", Source: "sysfs", Options: []string{"nosuid", "noexec", "nodev", "ro"}},
			{Destination: "/sys/fs/cgroup", Type: "cgroup", Source: "cgroup", Options: []string{"nosuid", "noexec", "nodev", "relatime", "ro"}},
		},
		Linux: &specs.Linux{
			Namespaces: []specs.LinuxNamespace{
				{Type: specs.PIDNamespace}, {Type: specs.IPCNamespace},
				{Type: specs.UTSNamespace}, {Type: specs.MountNamespace},
			},
			MaskedPaths:   []string{"/proc/kcore", "/proc/keys", "/proc/timer_list", "/sys/firmware"},
			ReadonlyPaths: []string{"/proc/bus", "/proc/fs", "/proc/irq", "/proc/sys", "/proc/sysrq-trigger"},
		},
	}
}

// lcowProcessParameters matches internal/cmd's: with OCIProcess nil, GCS
// starts the container's init process from the spec.
type lcowProcessParameters struct {
	hcsschema.ProcessParameters
	OCIProcess *specs.Process `json:"OciProcess,omitempty"`
}

// containerTest runs a container from an OCI image archive the way the
// Windows host does for LCOW: each layer becomes a read-only tar2ext4 VHD
// and the scratch a writable ext4 disk, hot-added over SCSI and mapped with
// MappedVirtualDisk, combined with CombinedLayers, then CreateContainer and
// an init process whose stdout must contain containerMarker.
func containerTest(ctx context.Context, h lcowHost, archive, workDir string, timeout time.Duration) (err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	dir := filepath.Join(workDir, "container-test")
	if err := os.MkdirAll(filepath.Join(dir, "image"), 0o755); err != nil {
		return err
	}
	blobs, err := imageLayers(archive, filepath.Join(dir, "image"))
	if err != nil {
		return err
	}
	type disk struct {
		host, guest string
		lun         uint32
		ro          bool
	}
	var disks []disk
	for i, b := range blobs {
		vhd := filepath.Join(dir, fmt.Sprintf("layer-%d.vhd", i))
		if err := convertLayer(b, vhd); err != nil {
			return fmt.Errorf("convert layer %d: %w", i, err)
		}
		disks = append(disks, disk{host: vhd, lun: uint32(i), ro: true})
	}
	scratch := filepath.Join(dir, "scratch.img")
	if err := makeEmptyExt4(scratch, 1<<30); err != nil {
		return err
	}
	disks = append(disks, disk{host: scratch, lun: uint32(len(blobs)), ro: false})
	log.Printf("container-test: %d layer(s) converted, scratch made in %s", len(blobs), time.Since(start))

	var added []disk
	defer func() {
		for i := len(added) - 1; i >= 0; i-- {
			d := added[i]
			if uerr := h.RemoveMappedVirtualDisk(context.Background(), mappedDisk(d.guest, d.lun, d.ro)); uerr != nil {
				log.Printf("container-test: unmap lun %d: %v", d.lun, uerr)
			}
			if rerr := h.removeSCSIDisk(context.Background(), d.lun); rerr != nil {
				log.Printf("container-test: remove lun %d: %v", d.lun, rerr)
			}
		}
	}()
	for i := range disks {
		d := &disks[i]
		d.guest = fmt.Sprintf("/run/mounts/scsi/m%d", d.lun)
		if err := h.addSCSIDisk(ctx, d.lun, d.host, d.ro); err != nil {
			return fmt.Errorf("hot-add lun %d: %w", d.lun, err)
		}
		if err := h.AddMappedVirtualDisk(ctx, mappedDisk(d.guest, d.lun, d.ro)); err != nil {
			_ = h.removeSCSIDisk(context.Background(), d.lun)
			return fmt.Errorf("map lun %d in the guest: %w", d.lun, err)
		}
		added = append(added, *d)
	}
	log.Printf("container-test: %d disk(s) hot-added and mapped", len(disks))

	const cid = "gcsprobe-c1"
	// Deferred cleanup runs in reverse: stop and close the container, remove
	// its combined layers, delete its guest state, then unmap the disks.
	created := false
	defer func() {
		if !created {
			return
		}
		if derr := h.DeleteContainerState(context.Background(), cid); derr != nil {
			log.Printf("container-test: delete container state: %v", derr)
		}
	}()
	bundle := "/run/gcs/c/" + cid
	rootfs := bundle + "/rootfs"
	// As the shim does, the container's scratch is a directory on the scratch
	// disk (the guest removes it on DeleteContainerState).
	scratchDir := disks[len(disks)-1].guest + "/scratch/" + cid + "/" + cid
	var layers []hcsschema.Layer
	// CombinedLayers lists the top-most layer first.
	for i := len(blobs) - 1; i >= 0; i-- {
		layers = append(layers, hcsschema.Layer{Path: disks[i].guest})
	}
	combined := guestresource.LCOWCombinedLayers{
		ContainerID:       cid,
		ContainerRootPath: rootfs,
		Layers:            layers,
		ScratchPath:       scratchDir,
	}
	if err := h.AddCombinedLayers(ctx, combined); err != nil {
		return fmt.Errorf("combine layers: %w", err)
	}
	defer func() {
		if uerr := h.RemoveCombinedLayers(context.Background(), guestresource.LCOWCombinedLayers{ContainerRootPath: rootfs}); uerr != nil {
			log.Printf("container-test: remove combined layers: %v", uerr)
		}
	}()
	log.Printf("container-test: layers combined at %s", rootfs)

	spec := containerSpec(rootfs, []string{"/bin/sh", "-c",
		"echo " + containerMarker + "; echo hostname=$(hostname); uname -r; echo written > /probe && cat /probe; ls /"})
	doc := struct {
		SchemaVersion    *hcsschema.Version
		OciBundlePath    string
		OciSpecification *specs.Spec
		ScratchDirPath   string
	}{&hcsschema.Version{Major: 2, Minor: 1}, bundle, spec, scratchDir}
	c, err := h.CreateContainer(ctx, cid, &doc)
	if err != nil {
		return fmt.Errorf("CreateContainer: %w", err)
	}
	created = true
	defer func() {
		select {
		case <-c.WaitChannel():
		// The exit notification follows the init process exit closely.
		case <-time.After(2 * time.Second):
			if serr := c.Shutdown(context.Background()); serr != nil {
				log.Printf("container-test: shutdown: %v", serr)
				_ = c.Terminate(context.Background())
			}
			select {
			case <-c.WaitChannel():
			case <-time.After(10 * time.Second):
				log.Printf("container-test: container did not exit after shutdown")
			}
		}
		c.Close()
	}()
	log.Printf("container-test: container created")
	if err := c.Start(ctx); err != nil {
		return fmt.Errorf("start container: %w", err)
	}
	p, err := c.CreateProcess(ctx, &lcowProcessParameters{ProcessParameters: hcsschema.ProcessParameters{
		CreateStdOutPipe: true, CreateStdErrPipe: true,
	}})
	if err != nil {
		return fmt.Errorf("start init process: %w", err)
	}
	defer p.Close()
	_, so, se := p.Stdio()
	var stdout, stderr bytes.Buffer
	done := make(chan struct{}, 2)
	// As internal/cmd does, close each stream once it reaches EOF: GCS waits
	// for the host to close its stdio connections before it reports the
	// process exit.
	go func() { _, _ = io.Copy(&stdout, so); _ = p.CloseStdout(ctx); done <- struct{}{} }()
	go func() { _, _ = io.Copy(&stderr, se); _ = p.CloseStderr(ctx); done <- struct{}{} }()
	waitErr := make(chan error, 1)
	go func() { waitErr <- p.Wait() }()
	select {
	case err := <-waitErr:
		if err != nil {
			return fmt.Errorf("wait for init process: %w", err)
		}
	case <-ctx.Done():
		return fmt.Errorf("init process did not exit: %w (stdout so far %q)", ctx.Err(), stdout.String())
	}
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
	code, err := p.ExitCode()
	if err != nil {
		return err
	}
	for _, l := range strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n") {
		log.Printf("container stdout: %s", l)
	}
	if stderr.Len() > 0 {
		log.Printf("container stderr: %s", strings.TrimSpace(stderr.String()))
	}
	if code != 0 {
		return fmt.Errorf("container init exited with %d", code)
	}
	if !strings.Contains(stdout.String(), containerMarker) {
		return fmt.Errorf("container output lacks %q", containerMarker)
	}
	log.Printf("container-test: init exited 0 with the expected output, %s after start", time.Since(start))
	return nil
}

func mappedDisk(mountPath string, lun uint32, ro bool) guestresource.LCOWMappedVirtualDisk {
	return guestresource.LCOWMappedVirtualDisk{
		MountPath:  mountPath,
		Lun:        uint8(lun),
		Controller: 0,
		ReadOnly:   ro,
	}
}

// makeEmptyExt4 creates a sparse raw ext4 image for a container scratch.
func makeEmptyExt4(path string, size int64) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := f.Truncate(size); err != nil {
		f.Close()
		return err
	}
	f.Close()
	if out, err := exec.Command("mkfs.ext4", "-q", "-F", "-E", "lazy_itable_init=1,lazy_journal_init=1", path).CombinedOutput(); err != nil {
		return fmt.Errorf("mkfs.ext4 %s: %w: %s", path, err, out)
	}
	return nil
}
