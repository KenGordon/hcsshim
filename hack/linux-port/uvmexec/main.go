//go:build linux

// uvmexec runs a command in the utility VM of a running
// containerd-shim-lcow-v2 on a Linux host, through the shim's DiagExecInHost
// call. It is the Linux-host counterpart of `shimdiag exec` (Windows only),
// without terminal support: stdout and stderr are relayed through FIFOs,
// which is how the shim takes upstream IO on Unix.
//
// Usage: uvmexec <shim address or bundle dir> <command> [args...]
//
// The address is the shim's ttrpc socket (unix:///path or /path); given a
// bundle directory, uvmexec reads the address from its "address" file.
package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/containerd/ttrpc"

	"github.com/Microsoft/hcsshim/internal/shimdiag"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: uvmexec <shim address or bundle dir> <command> [args...]")
		os.Exit(2)
	}
	code, err := run(os.Args[1], os.Args[2:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "uvmexec:", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func shimSocket(arg string) (string, error) {
	if fi, err := os.Stat(arg); err == nil && fi.IsDir() {
		b, err := os.ReadFile(filepath.Join(arg, "address"))
		if err != nil {
			return "", err
		}
		arg = strings.TrimSpace(string(b))
	}
	return strings.TrimPrefix(arg, "unix://"), nil
}

func run(target string, args []string) (int, error) {
	sock, err := shimSocket(target)
	if err != nil {
		return 0, err
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return 0, err
	}
	client := ttrpc.NewClient(conn)
	defer client.Close()

	dir, err := os.MkdirTemp("", "uvmexec")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)

	var wg sync.WaitGroup
	relay := func(name string, w io.Writer) (string, error) {
		p := filepath.Join(dir, name)
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			return "", err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Blocks until the shim opens the write end.
			f, err := os.OpenFile(p, os.O_RDONLY, 0)
			if err != nil {
				return
			}
			defer f.Close()
			_, _ = io.Copy(w, f)
		}()
		return p, nil
	}
	stdout, err := relay("stdout", os.Stdout)
	if err != nil {
		return 0, err
	}
	stderr, err := relay("stderr", os.Stderr)
	if err != nil {
		return 0, err
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	resp, err := shimdiag.NewShimDiagClient(client).DiagExecInHost(ctx, &shimdiag.ExecProcessRequest{
		Args:   args,
		Stdout: stdout,
		Stderr: stderr,
	})
	if err != nil {
		// Unblock relays whose FIFO the shim never opened.
		for _, p := range []string{stdout, stderr} {
			if f, e := os.OpenFile(p, os.O_WRONLY|syscall.O_NONBLOCK, 0); e == nil {
				f.Close()
			}
		}
		wg.Wait()
		return 0, err
	}
	wg.Wait()
	return int(resp.ExitCode), nil
}
