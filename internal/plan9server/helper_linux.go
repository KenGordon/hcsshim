//go:build linux

package plan9server

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/hugelgupf/p9/fsimpl/localfs"
	"github.com/hugelgupf/p9/p9"
	"golang.org/x/sys/unix"
)

// DebugEnv, set to 1 in the shim's environment, makes the helpers log every
// 9P message to the shim's log.
const DebugEnv = "HCSSHIM_PLAN9_DEBUG"

// HelperCommand is the first argument that runs an executable as a share
// helper; executables that use [Server] must call [HelperMain] when they see
// it (the server re-executes /proc/self/exe).
const HelperCommand = "plan9-share-helper"

// HelperMain serves one share and returns the exit code. It runs in its own
// mount namespace (the server starts it with CLONE_NEWNS): it mounts the
// share on an empty directory there, chroots into it and serves it on the
// listener passed as fd 3, so that nothing the guest does through 9P can
// reach host paths outside the share, symlinks included. It exits when its
// stdin, a pipe from the server, closes.
func HelperMain(args []string) int {
	fs := flag.NewFlagSet(HelperCommand, flag.ContinueOnError)
	name := fs.String("name", "", "share (attach) name")
	root := fs.String("root", "", "host directory to share")
	mnt := fs.String("mnt", "", "empty directory to build the served tree on")
	ro := fs.Bool("ro", false, "share read-only")
	allow := fs.String("allow", "", "comma-separated names in root to share instead of all of it")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := serveShare(*name, *root, *mnt, *ro, *allow); err != nil {
		fmt.Fprintf(os.Stderr, "plan9 share %s: %v\n", *root, err)
		return 1
	}
	return 0
}

func serveShare(name, root, mnt string, ro bool, allow string) error {
	if !validName(name) || root == "" || mnt == "" {
		return errors.New("-name, -root and -mnt are required")
	}
	var names []string
	if allow != "" {
		names = strings.Split(allow, ",")
	}
	if err := mountShare(name, root, mnt, ro, names); err != nil {
		return err
	}
	if err := unix.Chroot(mnt); err != nil {
		return fmt.Errorf("chroot: %w", err)
	}
	if err := os.Chdir("/"); err != nil {
		return err
	}
	ln, err := net.FileListener(os.NewFile(3, "listener"))
	if err != nil {
		return fmt.Errorf("listener: %w", err)
	}
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}()
	if _, err := os.Stdout.WriteString("ready\n"); err != nil {
		return err
	}
	if os.Getenv(DebugEnv) == "1" {
		p9.Debug = log.New(os.Stderr, "", 0).Printf
	}
	return p9.NewServer(localfs.Attacher("/"), p9.WithServerLogger(log.New(os.Stderr, "", 0))).Serve(ln)
}

// mountShare builds the served tree on mnt: a read-only tmpfs holding only
// the share, under its name, as attach names are walked from the root.
func mountShare(name, root, mnt string, ro bool, names []string) error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make mounts private: %w", err)
	}
	if err := mountTmpfs(mnt); err != nil {
		return err
	}
	share := filepath.Join(mnt, name)
	if err := os.Mkdir(share, 0o755); err != nil {
		return err
	}
	if err := mountEntries(root, share, ro, names); err != nil {
		return err
	}
	return remount(mnt, unix.MS_NOSUID|unix.MS_NODEV|unix.MS_RDONLY)
}

func mountTmpfs(dst string) error {
	if err := unix.Mount("tmpfs", dst, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0755"); err != nil {
		return fmt.Errorf("mount tmpfs: %w", err)
	}
	return nil
}

// mountEntries mounts root on mnt, or if names is set, only those entries
// of root, on a tmpfs.
func mountEntries(root, mnt string, ro bool, names []string) error {
	flags := uintptr(unix.MS_NOSUID | unix.MS_NODEV)
	if ro {
		flags |= unix.MS_RDONLY
	}
	if names == nil {
		return bind(root, mnt, flags)
	}
	if err := mountTmpfs(mnt); err != nil {
		return err
	}
	for _, name := range names {
		if !validName(name) {
			return fmt.Errorf("invalid file name %q", name)
		}
		src := filepath.Join(root, name)
		dst := filepath.Join(mnt, name)
		fi, err := os.Stat(src)
		if err != nil {
			return err
		}
		if fi.IsDir() {
			err = os.Mkdir(dst, 0o755)
		} else {
			var f *os.File
			if f, err = os.OpenFile(dst, os.O_CREATE|os.O_EXCL, 0o644); err == nil {
				err = f.Close()
			}
		}
		if err != nil {
			return err
		}
		if err := bind(src, dst, flags); err != nil {
			return err
		}
	}
	return remount(mnt, unix.MS_NOSUID|unix.MS_NODEV|unix.MS_RDONLY)
}

func bind(src, dst string, flags uintptr) error {
	if err := unix.Mount(src, dst, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("bind %s: %w", src, err)
	}
	return remount(dst, flags|unix.MS_BIND)
}

func remount(dst string, flags uintptr) error {
	if err := unix.Mount("", dst, "", flags|unix.MS_REMOUNT, ""); err != nil {
		return fmt.Errorf("remount %s: %w", dst, err)
	}
	return nil
}

// readReady waits for the helper's ready line.
func readReady(r io.Reader) error {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil {
		return err
	}
	if line != "ready\n" {
		return fmt.Errorf("unexpected helper output %q", line)
	}
	return nil
}
