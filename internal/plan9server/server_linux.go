//go:build linux

package plan9server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/Microsoft/hcsshim/internal/log"
)

// Share is a host directory served to the guest under Name, the attach name
// (HCS's AccessName). If AllowedFiles is set, only those entries of Path are
// visible (HCS's RestrictFileAccess).
type Share struct {
	Name         string
	Path         string
	ReadOnly     bool
	AllowedFiles []string
}

// Server serves shares to one VM's guest. Each share has a helper process;
// the server routes guest connections to them by attach name.
type Server struct {
	ln  net.Listener
	dir string

	mu      sync.Mutex
	helpers map[string]*helper
	closed  bool
	wg      sync.WaitGroup
}

type helper struct {
	cmd   *exec.Cmd
	stdin io.Closer
	sock  string
	mnt   string
}

// New serves shares on ln, which receives the guest's connections. dir holds
// the helpers' sockets and mount points.
func New(ln net.Listener, dir string) *Server {
	s := &Server{ln: ln, dir: dir, helpers: make(map[string]*helper)}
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
			if err := route(c, s.lookup); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				logrus.WithError(err).Warn("plan9 connection")
			}
		}()
	}
}

func (s *Server) lookup(name string) dialer {
	s.mu.Lock()
	h, ok := s.helpers[name]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	return func() (net.Conn, error) { return net.Dial("unix", h.sock) }
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.Contains(name, "/")
}

// Add starts serving a share.
func (s *Server) Add(ctx context.Context, share Share) (err error) {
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
	if _, ok := s.helpers[share.Name]; ok {
		return fmt.Errorf("share %q already exists", share.Name)
	}

	h := &helper{
		mnt:  filepath.Join(s.dir, share.Name),
		sock: filepath.Join(s.dir, share.Name+".sock"),
	}
	if err := os.MkdirAll(h.mnt, 0o700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			h.cleanup()
		}
	}()
	_ = os.Remove(h.sock)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: h.sock, Net: "unix"})
	if err != nil {
		return err
	}
	l.SetUnlinkOnClose(false)
	lf, err := l.File()
	_ = l.Close()
	if err != nil {
		return err
	}
	defer lf.Close()

	args := []string{HelperCommand, "-name", share.Name, "-root", share.Path, "-mnt", h.mnt}
	if share.ReadOnly {
		args = append(args, "-ro")
	}
	if len(share.AllowedFiles) > 0 {
		args = append(args, "-allow", strings.Join(share.AllowedFiles, ","))
	}
	cmd := exec.Command("/proc/self/exe", args...)
	cmd.Args[0] = os.Args[0]
	cmd.ExtraFiles = []*os.File{lf}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWNS,
		Pdeathsig:  syscall.SIGKILL,
	}
	stderr := &helperLog{share: share.Name}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start plan9 helper: %w", err)
	}
	h.cmd, h.stdin = cmd, stdin
	ready := make(chan error, 1)
	go func() { ready <- readReady(stdout) }()
	select {
	case err = <-ready:
	case <-time.After(10 * time.Second):
		err = errors.New("timed out")
	}
	if err != nil {
		h.stop()
		return fmt.Errorf("plan9 helper for %s: %w: %s", share.Path, err, stderr.first())
	}
	s.helpers[share.Name] = h
	log.G(ctx).WithFields(logrus.Fields{
		"share": share.Name,
		"path":  share.Path,
		"pid":   cmd.Process.Pid,
	}).Debug("serving plan9 share")
	return nil
}

// Remove stops serving a share. Guest connections to it are closed.
func (s *Server) Remove(name string) error {
	s.mu.Lock()
	h, ok := s.helpers[name]
	delete(s.helpers, name)
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("share %q not found", name)
	}
	h.stop()
	return nil
}

// Close stops accepting connections and stops every helper.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	helpers := s.helpers
	s.helpers = nil
	s.mu.Unlock()
	err := s.ln.Close()
	s.wg.Wait()
	for _, h := range helpers {
		h.stop()
	}
	return err
}

// helperLog sends a helper's stderr to the shim's log, line by line, and
// keeps the first lines for errors from Add.
type helperLog struct {
	share string
	mu    sync.Mutex
	buf   []byte
	head  []string
}

func (l *helperLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		line := string(l.buf[:i])
		l.buf = l.buf[i+1:]
		if len(l.head) < 5 {
			l.head = append(l.head, line)
		}
		logrus.WithField("share", l.share).Debug("plan9: " + line)
	}
	return len(p), nil
}

func (l *helperLog) first() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(append(l.head, string(l.buf)), "; ")
}

func (h *helper) stop() {
	if h.cmd != nil {
		_ = h.stdin.Close()
		_ = h.cmd.Process.Kill()
		_ = h.cmd.Wait()
	}
	h.cleanup()
}

func (h *helper) cleanup() {
	_ = os.Remove(h.sock)
	_ = os.Remove(h.mnt)
}
