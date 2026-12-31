package plan9server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/hugelgupf/p9/linux"
	"github.com/hugelgupf/p9/p9"
)

// The macOS server runs in the test's process and needs no privileges.
func requireServerPrivileges(*testing.T) {}

// TestShareConfinement checks what the macOS server's os.Root confinement
// and flag translation must get right beyond the shared tests.
func TestShareConfinement(t *testing.T) {
	s, sock := newTestServer(t)
	parent := t.TempDir()
	share := filepath.Join(parent, "share")
	if err := os.MkdirAll(filepath.Join(share, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "outside"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../outside", filepath.Join(share, "sub", "up")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, "f"), []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(context.Background(), Share{Name: "0", Path: share}); err != nil {
		t.Fatal(err)
	}
	root := attach(t, sock, "0")

	if got, err := readFile(root, "sub", "up"); err == nil {
		t.Errorf("a relative symlink left the share: read %q", got)
	}

	// Linux O_TRUNC (0x200) is O_CREAT on macOS: it must truncate.
	_, f, err := root.Walk([]string{"f"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Open(p9.WriteOnly | 0x200); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if data, _ := os.ReadFile(filepath.Join(share, "f")); len(data) != 0 {
		t.Errorf("open with Linux O_TRUNC left %q", data)
	}

	// macOS ENOTEMPTY (66) reaches the guest as Linux's (39).
	if err := root.UnlinkAt("sub", 0); !errors.Is(err, linux.ENOTEMPTY) {
		t.Errorf("remove a non-empty directory: %v, want ENOTEMPTY", err)
	}
}
