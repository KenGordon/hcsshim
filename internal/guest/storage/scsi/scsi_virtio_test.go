//go:build linux && virtioguest
// +build linux,virtioguest

package scsi

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type fakeLoops struct {
	attached map[string]string // dev -> backing
	readOnly map[string]bool
	next     int
}

func setupShare(t *testing.T) (string, *fakeLoops) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"ro", "rw"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeLoops{attached: map[string]string{}, readOnly: map[string]bool{}}
	oldRoot, oldAttach, oldDetach, oldStat, oldCheck, oldBackend := shareDiskRoot, loopAttach, loopDetach, osStat, AttachCheck, diskBackend
	shareDiskRoot = root
	diskBackend = shareBackend{}
	osStat = os.Stat
	loopAttach = func(backing string, ro bool) (string, error) {
		dev := fmt.Sprintf("/dev/loop%d", f.next)
		f.next++
		f.attached[dev] = backing
		f.readOnly[dev] = ro
		return dev, nil
	}
	loopDetach = func(dev string) error {
		if _, ok := f.attached[dev]; !ok {
			return fmt.Errorf("%s not attached", dev)
		}
		delete(f.attached, dev)
		return nil
	}
	virtioDisks = map[virtioSlot]string{}
	t.Cleanup(func() {
		shareDiskRoot, loopAttach, loopDetach, osStat, AttachCheck, diskBackend = oldRoot, oldAttach, oldDetach, oldStat, oldCheck, oldBackend
		virtioDisks = map[virtioSlot]string{}
	})
	return root, f
}

func touch(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func Test_Virtio_GetDevicePath_ReadOnlyLayer_IsCachedAndUnplugged(t *testing.T) {
	root, f := setupShare(t)
	touch(t, filepath.Join(root, "ro", "c0_l2"))
	ctx := context.Background()

	dev, err := GetDevicePath(ctx, 0, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !f.readOnly[dev] || f.attached[dev] != filepath.Join(root, "ro", "c0_l2") {
		t.Fatalf("unexpected attach: dev=%s backing=%s ro=%v", dev, f.attached[dev], f.readOnly[dev])
	}
	// hcsv2 and scsi.Mount both resolve the device; the second call must not
	// create another loop device.
	dev2, err := GetDevicePath(ctx, 0, 2, 0)
	if err != nil || dev2 != dev || len(f.attached) != 1 {
		t.Fatalf("second lookup: dev=%s err=%v attached=%d", dev2, err, len(f.attached))
	}

	if err := UnplugDevice(ctx, 0, 2); err != nil {
		t.Fatal(err)
	}
	if len(f.attached) != 0 {
		t.Fatal("loop device still attached after unplug")
	}
	if err := UnplugDevice(ctx, 0, 2); err != nil {
		t.Fatalf("unplug of detached slot should be a no-op: %v", err)
	}
}

func Test_Virtio_GetDevicePath_ReadWriteScratch(t *testing.T) {
	root, f := setupShare(t)
	touch(t, filepath.Join(root, "rw", "c1_l0"))
	dev, err := GetDevicePath(context.Background(), 1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if f.readOnly[dev] {
		t.Fatal("scratch from rw share attached read-only")
	}
}

func Test_Virtio_GetDevicePath_WaitsForFile(t *testing.T) {
	root, _ := setupShare(t)
	go func() {
		time.Sleep(50 * time.Millisecond)
		touch(t, filepath.Join(root, "ro", "c0_l5"))
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := GetDevicePath(ctx, 0, 5, 0); err != nil {
		t.Fatal(err)
	}
}

func Test_Virtio_GetDevicePath_ContextTimeout(t *testing.T) {
	setupShare(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := GetDevicePath(ctx, 0, 9, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}

func Test_Virtio_GetDevicePath_Rejects(t *testing.T) {
	root, f := setupShare(t)
	ctx := context.Background()
	if _, err := GetDevicePath(ctx, 0, 0, 1); err == nil {
		t.Fatal("expected error for partition")
	}
	touch(t, filepath.Join(root, "ro", "c0_l1"))
	touch(t, filepath.Join(root, "rw", "c0_l1"))
	if _, err := GetDevicePath(ctx, 0, 1, 0); err == nil {
		t.Fatal("expected error for disk in both shares")
	}
	if err := os.Mkdir(filepath.Join(root, "ro", "c0_l3"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := GetDevicePath(ctx, 0, 3, 0); err == nil {
		t.Fatal("expected error for non-regular file")
	}
	if len(f.attached) != 0 {
		t.Fatal("rejected disks must not leave loop devices attached")
	}
}

func Test_Virtio_AttachCheck_RejectionDetaches(t *testing.T) {
	root, f := setupShare(t)
	touch(t, filepath.Join(root, "rw", "c0_l4"))
	denied := errors.New("denied by policy")
	var seen string
	AttachCheck = func(_ context.Context, backing, dev string, ro bool) error {
		seen = backing
		return denied
	}
	if _, err := GetDevicePath(context.Background(), 0, 4, 0); !errors.Is(err, denied) {
		t.Fatalf("expected policy error, got %v", err)
	}
	if seen != filepath.Join(root, "rw", "c0_l4") {
		t.Fatalf("AttachCheck saw %q", seen)
	}
	if len(f.attached) != 0 {
		t.Fatal("loop device left attached after AttachCheck rejection")
	}
}

func Test_Virtio_SelectDiskBackend(t *testing.T) {
	old := diskBackend
	t.Cleanup(func() { diskBackend = old })
	if err := SelectDiskBackend("share"); err != nil {
		t.Fatal(err)
	}
	if err := SelectDiskBackend("nvme"); err == nil {
		t.Fatal("expected error for unknown backend")
	}
}

func Test_Virtio_ActualControllerNumber_Identity(t *testing.T) {
	for _, c := range []uint8{0, 1, 3} {
		if n, err := ActualControllerNumber(context.Background(), c); err != nil || n != c {
			t.Fatalf("controller %d -> %d, %v", c, n, err)
		}
	}
}

// Exercises the real loop ioctls. Needs root and /dev/loop-control, so it is
// skipped in unprivileged environments.
func Test_Virtio_RealLoopAttachDetach(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root")
	}
	if _, err := os.Stat("/dev/loop-control"); err != nil {
		t.Skip("no /dev/loop-control")
	}
	backingDir := os.Getenv("LOOP_TEST_DIR") // e.g. a virtio-fs mount
	if backingDir == "" {
		backingDir = t.TempDir()
	}
	backing := filepath.Join(backingDir, "loop-test-disk")
	if err := os.WriteFile(backing, make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(backing) })
	for _, ro := range []bool{true, false} {
		dev, err := attachLoop(backing, ro)
		if err != nil {
			t.Fatal(err)
		}
		fd, err := unix.Open(dev, unix.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		info, err := unix.IoctlLoopGetStatus64(fd)
		unix.Close(fd)
		if err != nil {
			t.Fatal(err)
		}
		if gotRO := info.Flags&unix.LO_FLAGS_READ_ONLY != 0; gotRO != ro {
			t.Fatalf("%s read-only=%v, want %v", dev, gotRO, ro)
		}
		t.Logf("%s backing=%s read-only=%v direct-io=%v", dev, backing, ro, info.Flags&unix.LO_FLAGS_DIRECT_IO != 0)
		if err := detachLoop(dev); err != nil {
			t.Fatal(err)
		}
	}
}
