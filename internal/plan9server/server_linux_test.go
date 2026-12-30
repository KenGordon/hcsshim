//go:build linux

package plan9server

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/hugelgupf/p9/p9"
)

// The server runs helpers by re-executing /proc/self/exe, which is the test
// binary here.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == HelperCommand {
		os.Exit(HelperMain(os.Args[2:]))
	}
	os.Exit(m.Run())
}

func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("requires root (mount namespaces)")
	}
	dir := t.TempDir()
	sock := filepath.Join(dir, "guest.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	s := New(ln, filepath.Join(dir, "plan9"))
	t.Cleanup(func() { _ = s.Close() })
	return s, sock
}

func attach(t *testing.T, sock, name string) p9.File {
	t.Helper()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	client, err := p9.NewClient(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	root, err := client.Attach(name)
	if err != nil {
		t.Fatalf("attach %s: %v", name, err)
	}
	return root
}

func readFile(root p9.File, names ...string) (string, error) {
	_, f, err := root.Walk(names)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, _, err := f.Open(p9.ReadOnly); err != nil {
		return "", err
	}
	buf := make([]byte, 4096)
	n, err := f.ReadAt(buf, 0)
	if n > 0 {
		err = nil
	}
	return string(buf[:n]), err
}

func TestServerShares(t *testing.T) {
	s, sock := newTestServer(t)
	ctx := context.Background()

	share := t.TempDir()
	for name, data := range map[string]string{"a": "file a", "b": "file b"} {
		if err := os.WriteFile(filepath.Join(share, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/etc", filepath.Join(share, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(ctx, Share{Name: "0", Path: share}); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(ctx, Share{Name: "1", Path: share, ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(ctx, Share{Name: "2", Path: share, AllowedFiles: []string{"a"}}); err != nil {
		t.Fatal(err)
	}

	rw := attach(t, sock, "0")
	if got, err := readFile(rw, "b"); err != nil || got != "file b" {
		t.Errorf("read b = %q, %v", got, err)
	}
	if _, err := readFile(rw, "escape", "hostname"); err == nil {
		t.Error("a symlink in the share reached the host's /etc")
	}
	if _, _, _, err := rw.Create("new", p9.WriteOnly, 0o644, 0, 0); err != nil {
		t.Errorf("create in a writable share: %v", err)
	}

	ro := attach(t, sock, "1")
	if _, _, _, err := ro.Create("new2", p9.WriteOnly, 0o644, 0, 0); err == nil {
		t.Error("create in a read-only share succeeded")
	}

	restricted := attach(t, sock, "2")
	if got, err := readFile(restricted, "a"); err != nil || got != "file a" {
		t.Errorf("read allowed file = %q, %v", got, err)
	}
	if _, err := readFile(restricted, "b"); err == nil {
		t.Error("read a file the share does not allow")
	}

	if err := s.Remove("0"); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	client, err := p9.NewClient(c)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Attach("0"); err == nil {
		t.Error("attach to a removed share succeeded")
	}
}
