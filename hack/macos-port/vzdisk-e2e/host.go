//go:build !windows

package main

import (
	"archive/tar"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Microsoft/hcsshim/ext4/dmverity"
	"github.com/Microsoft/hcsshim/ext4/tar2ext4"
	"github.com/Microsoft/hcsshim/internal/vzdisk"
)

func hostAttach(state string) error {
	if err := os.MkdirAll(state, 0o700); err != nil {
		return err
	}
	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
	if err := tw.WriteHeader(&tar.Header{Name: "hello.txt", Mode: 0o644, Size: int64(len(helloText)), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := io.WriteString(tw, helloText); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}

	layer := filepath.Join(state, "layer.vhd")
	f, err := os.Create(layer)
	if err != nil {
		return err
	}
	if err := tar2ext4.Convert(&tb, f, tar2ext4.ConvertWhiteout, tar2ext4.AppendDMVerity, tar2ext4.AppendVhdFooter); err != nil {
		f.Close()
		return err
	}
	f.Close()
	rf, err := os.Open(layer)
	if err != nil {
		return err
	}
	size, _, err := tar2ext4.Ext4FileSystemSize(rf)
	rf.Close()
	if err != nil {
		return err
	}
	vi, err := dmverity.ReadDMVerityInfo(layer, size)
	if err != nil {
		return err
	}
	fmt.Printf("host: built %s (ext4 %d bytes + dm-verity), root hash %s\n", layer, size, vi.RootDigest)

	scratch := filepath.Join(state, "sandbox.vhd")
	if err := os.WriteFile(scratch, nil, 0o600); err != nil {
		return err
	}
	if err := os.Truncate(scratch, 64<<20); err != nil {
		return err
	}

	h, err := vzdisk.NewHostDir(filepath.Join(state, "disks"))
	if err != nil {
		return err
	}
	for _, d := range []struct {
		src string
		lun uint8
		ro  bool
	}{{layer, layerLUN, true}, {scratch, scratchLUN, false}} {
		dst, err := h.Attach(d.src, 0, d.lun, d.ro)
		if err != nil {
			return err
		}
		fmt.Printf("host: AddSCSIDisk controller=0 lun=%d read-only=%v -> hard link %s\n", d.lun, d.ro, dst)
	}
	return nil
}

func hostDetach(state string) error {
	h, err := vzdisk.NewHostDir(filepath.Join(state, "disks"))
	if err != nil {
		return err
	}
	for _, lun := range []uint8{layerLUN, scratchLUN} {
		if err := h.Detach(0, lun); err != nil {
			return err
		}
		fmt.Printf("host: RemoveSCSIDisk controller=0 lun=%d -> link removed\n", lun)
	}
	// The guest formatted the scratch disk as ext4 through the rw share; the
	// write must be visible in the host's original file.
	f, err := os.Open(filepath.Join(state, "sandbox.vhd"))
	if err != nil {
		return err
	}
	defer f.Close()
	var magic uint16
	if _, err := f.Seek(1024+0x38, io.SeekStart); err != nil {
		return err
	}
	if err := binary.Read(f, binary.LittleEndian, &magic); err != nil {
		return err
	}
	if magic != 0xEF53 {
		return fmt.Errorf("sandbox.vhd has no ext4 superblock (magic %#x)", magic)
	}
	fmt.Println("host: sandbox.vhd now contains the ext4 filesystem the guest created (magic 0xEF53)")
	return nil
}

// hostTamper changes one byte of hello.txt's data inside the attached layer,
// as a malicious host could through the shared file.
func hostTamper(state string) error {
	layer := filepath.Join(state, "layer.vhd")
	b, err := os.ReadFile(layer)
	if err != nil {
		return err
	}
	i := bytes.Index(b, []byte(helloText))
	if i < 0 {
		return fmt.Errorf("hello.txt data not found in %s", layer)
	}
	f, err := os.OpenFile(layer, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.WriteAt([]byte{'J'}, int64(i)); err != nil {
		return err
	}
	fmt.Printf("host: tampered with layer.vhd at offset %d (hello.txt data block)\n", i)
	return nil
}
