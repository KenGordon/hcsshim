package main

import (
	"bufio"
	"crypto/rand"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// stagePrefix marks a boot-progress line written by the test startup script
// (hack/linux-port/startup_2056.sh), for example "STAGE init".
const stagePrefix = "STAGE "

const entropyBytes = 512

type portList []uint32

func (p *portList) String() string { return fmt.Sprint(*p) }

func (p *portList) Set(s string) error {
	v, err := strconv.ParseUint(s, 0, 32)
	if err != nil || v == 0 {
		return fmt.Errorf("invalid vsock port %q", s)
	}
	*p = append(*p, uint32(v))
	return nil
}

// sidePorts serves the guest's non-bridge vsock ports: entropy seeding for
// init's -e option, and text streams from vsockexec (GCS stdio on 109,
// startup-script progress on 2056). Each text port is appended to
// <dir>/vsock-<port>.log; STAGE lines are also logged as they arrive.
type sidePorts struct {
	listeners []*net.UnixListener
	mu        sync.Mutex
	stages    []string
	stageCh   chan string
}

func listenHybrid(prefix string, port uint32) (*net.UnixListener, error) {
	path := prefix + "_" + hvsockServiceID(port)
	_ = os.Remove(path)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// OpenVMM runs as root; the socket only needs to be reachable by it.
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func serveSidePorts(prefix, dir string, logPorts []uint32, entropyPort uint32) (*sidePorts, error) {
	s := &sidePorts{stageCh: make(chan string, 256)}
	if entropyPort != 0 {
		l, err := listenHybrid(prefix, entropyPort)
		if err != nil {
			return nil, err
		}
		s.listeners = append(s.listeners, l)
		s.serve(l, func(c net.Conn) {
			if _, err := io.CopyN(c, rand.Reader, entropyBytes); err != nil {
				log.Printf("entropy port %d: %v", entropyPort, err)
				return
			}
			log.Printf("entropy port %d: sent %d bytes", entropyPort, entropyBytes)
		})
	}
	for _, port := range logPorts {
		f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("vsock-%d.log", port)), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			s.close()
			return nil, err
		}
		l, err := listenHybrid(prefix, port)
		if err != nil {
			f.Close()
			s.close()
			return nil, err
		}
		s.listeners = append(s.listeners, l)
		port := port
		s.serve(l, func(c net.Conn) { s.copyLines(port, c, f) })
	}
	return s, nil
}

func (s *sidePorts) serve(l *net.UnixListener, handle func(net.Conn)) {
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				handle(c)
			}()
		}
	}()
}

func (s *sidePorts) copyLines(port uint32, r io.Reader, f *os.File) {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadString('\n')
		if line != "" {
			s.mu.Lock()
			_, _ = f.WriteString(line)
			if t := strings.TrimSpace(line); strings.HasPrefix(t, stagePrefix) {
				stage := strings.TrimPrefix(t, stagePrefix)
				s.stages = append(s.stages, stage)
				select {
				case s.stageCh <- stage:
				default:
				}
				log.Printf("port %d stage: %s", port, stage)
			}
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// waitStage waits for a stage that starts with prefix and contains want,
// skipping other stages.
func (s *sidePorts) waitStage(prefix, want string, timeout time.Duration) (string, error) {
	deadline := time.After(timeout)
	for {
		select {
		case st := <-s.stageCh:
			if strings.HasPrefix(st, prefix) && strings.Contains(st, want) {
				return st, nil
			}
		case <-deadline:
			return "", fmt.Errorf("timed out after %s waiting for stage %q containing %q", timeout, prefix, want)
		}
	}
}

// close stops accepting and returns the stages seen so far. Connections that
// are still open (for example GCS's stdio) are not waited for.
func (s *sidePorts) close() []string {
	for _, l := range s.listeners {
		l.Close()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.stages...)
}
