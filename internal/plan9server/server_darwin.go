package plan9server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/hugelgupf/p9/p9"
	"github.com/sirupsen/logrus"

	hcslog "github.com/Microsoft/hcsshim/internal/log"
)

// DebugEnv, set to 1 in the shim's environment, logs every 9P message to the
// shim's log.
const DebugEnv = "HCSSHIM_PLAN9_DEBUG"

// Server serves shares to one VM's guest. On macOS each share is served in
// the shim's process, confined to its directory by an [os.Root] (see
// shareFS); the router hands each guest connection to the share it attaches
// to over an in-memory pipe.
type Server struct {
	ln net.Listener

	mu     sync.Mutex
	shares map[string]*served
	closed bool
	wg     sync.WaitGroup
}

type served struct {
	fs    *shareFS
	srv   *p9.Server
	mu    sync.Mutex
	conns map[net.Conn]struct{}
	gone  bool
}

// New serves shares on ln, which receives the guest's connections. The
// directory argument is unused on macOS.
func New(ln net.Listener, _ string) *Server {
	s := &Server{ln: ln, shares: make(map[string]*served)}
	s.wg.Add(1)
	go s.accept()
	return s
}

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go func() {
			if err := route(c, s.lookup); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
				logrus.WithError(err).Warn("plan9 connection")
			}
		}()
	}
}

func (s *Server) lookup(name string) dialer {
	s.mu.Lock()
	sh, ok := s.shares[name]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	return sh.dial
}

// dial returns the router's end of a new connection to the share's server.
func (sh *served) dial() (net.Conn, error) {
	router, server := net.Pipe()
	sh.mu.Lock()
	if sh.gone {
		sh.mu.Unlock()
		return nil, net.ErrClosed
	}
	sh.conns[server] = struct{}{}
	sh.mu.Unlock()
	go func() {
		_ = sh.srv.Handle(server, server)
		sh.mu.Lock()
		delete(sh.conns, server)
		sh.mu.Unlock()
	}()
	return router, nil
}

func (sh *served) close() {
	sh.mu.Lock()
	sh.gone = true
	for c := range sh.conns {
		_ = c.Close()
	}
	sh.mu.Unlock()
	_ = sh.fs.Close()
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.Contains(name, "/")
}

// Add starts serving a share.
func (s *Server) Add(ctx context.Context, share Share) error {
	if !validName(share.Name) {
		return fmt.Errorf("invalid share name %q", share.Name)
	}
	if !filepath.IsAbs(share.Path) {
		return fmt.Errorf("share path %q is not absolute", share.Path)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	if _, ok := s.shares[share.Name]; ok {
		return fmt.Errorf("share %q already exists", share.Name)
	}
	fs, err := newShareFS(share)
	if err != nil {
		return fmt.Errorf("plan9 share %s: %w", share.Path, err)
	}
	opts := []p9.ServerOpt{p9.WithServerLogger(log.New(logrus.StandardLogger().WriterLevel(logrus.DebugLevel), "plan9: ", 0))}
	if os.Getenv(DebugEnv) == "1" {
		p9.Debug = log.New(logrus.StandardLogger().WriterLevel(logrus.DebugLevel), "plan9: ", 0).Printf
	}
	s.shares[share.Name] = &served{fs: fs, srv: p9.NewServer(fs, opts...), conns: make(map[net.Conn]struct{})}
	hcslog.G(ctx).WithFields(logrus.Fields{
		"share":    share.Name,
		"path":     share.Path,
		"readonly": share.ReadOnly,
	}).Debug("serving plan9 share")
	return nil
}

// Remove stops serving a share. Guest connections to it are closed.
func (s *Server) Remove(name string) error {
	s.mu.Lock()
	sh, ok := s.shares[name]
	delete(s.shares, name)
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("share %q not found", name)
	}
	sh.close()
	return nil
}

// Close stops accepting connections and stops serving every share.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	shares := s.shares
	s.shares = nil
	s.mu.Unlock()
	err := s.ln.Close()
	s.wg.Wait()
	for _, sh := range shares {
		sh.close()
	}
	return err
}
