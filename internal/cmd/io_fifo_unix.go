//go:build !windows

package cmd

import (
	"context"
	"io"
	"sync"
	"syscall"
	"time"

	"github.com/containerd/fifo"
	"github.com/sirupsen/logrus"

	"github.com/Microsoft/hcsshim/internal/log"
)

// newPathIO opens upstream IO given as paths, which on Unix are the FIFOs
// containerd creates for a task's stdio.
func newPathIO(ctx context.Context, stdin, stdout, stderr string, terminal bool, retryTimeout time.Duration) (UpstreamIO, error) {
	return NewFifoIO(ctx, stdin, stdout, stderr, terminal, retryTimeout)
}

// NewFifoIO opens upstream IO on FIFOs, as containerd's runc shim does: stdin
// is opened non-blocking for reading, stdout and stderr block until
// containerd has opened their read ends (it does so before creating the
// task). retryTimeout is unused: a FIFO cannot be reconnected.
func NewFifoIO(ctx context.Context, stdin, stdout, stderr string, terminal bool, _ time.Duration) (_ UpstreamIO, err error) {
	log.G(ctx).WithFields(logrus.Fields{
		"stdin":    stdin,
		"stdout":   stdout,
		"stderr":   stderr,
		"terminal": terminal,
	}).Debug("NewFifoIO")

	fio := &fifoio{
		stdin:    stdin,
		stdout:   stdout,
		stderr:   stderr,
		terminal: terminal,
	}
	defer func() {
		if err != nil {
			fio.Close(ctx)
		}
	}()
	if stdin != "" {
		if fio.sin, err = fifo.OpenFifo(ctx, stdin, syscall.O_RDONLY|syscall.O_NONBLOCK, 0); err != nil {
			return nil, err
		}
	}
	if stdout != "" {
		if fio.sout, err = fifo.OpenFifo(ctx, stdout, syscall.O_WRONLY, 0); err != nil {
			return nil, err
		}
	}
	if stderr != "" {
		if fio.serr, err = fifo.OpenFifo(ctx, stderr, syscall.O_WRONLY, 0); err != nil {
			return nil, err
		}
	}
	return fio, nil
}

type fifoio struct {
	// stdin, stdout, stderr are the original paths, read-only after open.
	stdin, stdout, stderr string
	terminal              bool

	sin       io.ReadCloser
	sinCloser sync.Once

	sout, serr   io.WriteCloser
	outErrCloser sync.Once
}

func (f *fifoio) Close(ctx context.Context) {
	f.CloseStdin(ctx)
	f.outErrCloser.Do(func() {
		if f.sout != nil {
			f.sout.Close()
		}
		if f.serr != nil {
			f.serr.Close()
		}
	})
}

func (f *fifoio) CloseStdin(context.Context) {
	f.sinCloser.Do(func() {
		if f.sin != nil {
			f.sin.Close()
		}
	})
}

func (f *fifoio) Stdin() io.Reader {
	if f.sin == nil {
		return nil
	}
	return f.sin
}

func (f *fifoio) StdinPath() string { return f.stdin }

func (f *fifoio) Stdout() io.Writer {
	if f.sout == nil {
		return nil
	}
	return f.sout
}

func (f *fifoio) StdoutPath() string { return f.stdout }

func (f *fifoio) Stderr() io.Writer {
	if f.serr == nil {
		return nil
	}
	return f.serr
}

func (f *fifoio) StderrPath() string { return f.stderr }

func (f *fifoio) Terminal() bool { return f.terminal }
