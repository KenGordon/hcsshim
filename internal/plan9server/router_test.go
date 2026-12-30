//go:build !windows

package plan9server

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/hugelgupf/p9/fsimpl/localfs"
	"github.com/hugelgupf/p9/p9"
)

// startRouter routes connections on a fresh socket to a p9 server that
// serves a share under the attach name "0", as a helper does. It returns the
// socket path and the share's directory.
func startRouter(t *testing.T) (string, string) {
	t.Helper()
	tree := t.TempDir()
	dir := filepath.Join(tree, "0")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Short, for the unix socket path limit.
	sockDir, err := os.MkdirTemp("", "p9")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	shareSock := filepath.Join(sockDir, "share.sock")
	sl, err := net.Listen("unix", shareSock)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = p9.NewServer(localfs.Attacher(tree)).Serve(sl) }()
	routerSock := filepath.Join(sockDir, "router.sock")
	rl, err := net.Listen("unix", routerSock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sl.Close(); rl.Close() })
	lookup := func(name string) dialer {
		if name != "0" {
			return nil
		}
		return func() (net.Conn, error) { return net.Dial("unix", shareSock) }
	}
	go func() {
		for {
			c, err := rl.Accept()
			if err != nil {
				return
			}
			go func() { _ = route(c, lookup) }()
		}
	}()
	return routerSock, dir
}

func TestRouteAttachesToNamedShare(t *testing.T) {
	sock, dir := startRouter(t)
	if err := os.WriteFile(filepath.Join(dir, "hello"), []byte("hi there"), 0o644); err != nil {
		t.Fatal(err)
	}

	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	client, err := p9.NewClient(c, p9.WithMessageSize(65536))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	root, err := client.Attach("/0")
	if err != nil {
		t.Fatal(err)
	}
	_, f, err := root.Walk([]string{"hello"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Open(p9.ReadOnly); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := f.ReadAt(buf, 0)
	if err != nil && n == 0 {
		t.Fatal(err)
	}
	if got := string(buf[:n]); got != "hi there" {
		t.Errorf("read %q, want %q", got, "hi there")
	}
	// Linux attaches again on the same connection for each user.
	again, err := client.Attach("/0")
	if err != nil {
		t.Fatalf("second attach: %v", err)
	}
	if _, _, err := again.Walk([]string{"hello"}); err != nil {
		t.Errorf("walk after second attach: %v", err)
	}
}

func TestRouteRejectsUnknownShare(t *testing.T) {
	sock, _ := startRouter(t)
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	client, err := p9.NewClient(c)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Attach("1"); err == nil {
		t.Fatal("attach to an unknown share succeeded")
	}
	// The connection stays usable for a correct attach.
	if _, err := client.Attach("0"); err != nil {
		t.Fatalf("attach after a failed attach: %v", err)
	}
}
