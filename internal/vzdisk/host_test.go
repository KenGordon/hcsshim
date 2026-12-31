//go:build !windows

package vzdisk

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAttachDetach(t *testing.T) {
	tmp := t.TempDir()
	h, err := NewHostDir(filepath.Join(tmp, "vm"))
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(tmp, "sandbox.vhd")
	if err := os.WriteFile(src, []byte("scratch"), 0o600); err != nil {
		t.Fatal(err)
	}

	dst, err := h.Attach(src, 0, 3, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(tmp, "vm", "rw", "c0_l3"); dst != want {
		t.Fatalf("link path %q, want %q", dst, want)
	}

	// Writes through the link (as the guest does via virtio-fs) must reach src.
	if err := os.WriteFile(dst, []byte("written by guest"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(src); string(b) != "written by guest" {
		t.Fatalf("src not updated through hard link: %q", b)
	}

	// The slot is busy regardless of which share it is in.
	if _, err := h.Attach(src, 0, 3, true); !errors.Is(err, ErrSlotInUse) {
		t.Fatalf("expected ErrSlotInUse, got %v", err)
	}

	if err := h.Detach(0, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("link still present after detach: %v", err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("detach removed the source: %v", err)
	}
	if err := h.Detach(0, 3); err != nil {
		t.Fatalf("detach of empty slot: %v", err)
	}
}

func TestAttachRejectsNonRegular(t *testing.T) {
	tmp := t.TempDir()
	h, err := NewHostDir(filepath.Join(tmp, "vm"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Attach(tmp, 0, 0, true); err == nil {
		t.Fatal("expected error attaching a directory")
	}
}
