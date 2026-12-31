package plan9server

import (
	"context"
	"fmt"
	"net"

	"github.com/containerd/errdefs"
)

// Server is not implemented on macOS yet: the Linux server confines each
// share with a mount namespace and chroot, which macOS doesn't have (macOS
// port milestone MAC7).
type Server struct {
	ln net.Listener
}

// New returns a server that refuses every share.
func New(ln net.Listener, _ string) *Server { return &Server{ln: ln} }

// Add fails: Plan9 shares are not implemented on macOS yet.
func (s *Server) Add(_ context.Context, share Share) error {
	return fmt.Errorf("Plan9 share %s on macOS: %w", share.Name, errdefs.ErrNotImplemented)
}

// Remove fails: there are no shares.
func (s *Server) Remove(name string) error {
	return fmt.Errorf("Plan9 share %s: %w", name, errdefs.ErrNotFound)
}

// Close closes the listener.
func (s *Server) Close() error { return s.ln.Close() }
