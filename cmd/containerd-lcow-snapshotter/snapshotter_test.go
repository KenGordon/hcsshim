//go:build linux || darwin

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/containerd/containerd/v2/core/mount"
	"github.com/containerd/containerd/v2/core/snapshots"
	"github.com/containerd/errdefs"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/Microsoft/hcsshim/internal/layers"
)

func newTestSnapshotter(t *testing.T) *snapshotter {
	t.Helper()
	mkfs, err := exec.LookPath("mkfs.ext4")
	if err != nil {
		t.Skip("mkfs.ext4 not found")
	}
	sn, err := newSnapshotter(t.TempDir(), scratchConfig{sizeGB: 1, mkfs: mkfs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sn.Close() })
	return sn
}

// TestMountsParseAsLCOWLayers checks that the shim's parser accepts the
// snapshotter's mounts: layers from extract snapshots, in top-most-first
// order, and a sparse ext4 scratch with a VHD footer for the container.
func TestMountsParseAsLCOWLayers(t *testing.T) {
	ctx := context.Background()
	sn := newTestSnapshotter(t)

	// Unpack two layers as the unpacker does: Prepare an extract- key,
	// write layer.vhd, Commit.
	parent := ""
	var layerDirs []string
	for _, name := range []string{"layer0", "layer1"} {
		key := snapshots.UnpackKeyPrefix + "-" + name
		mounts, err := sn.Prepare(ctx, key, parent)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(mounts[0].Source, scratchFile)); !os.IsNotExist(err) {
			t.Fatalf("extract snapshot has a scratch (stat: %v)", err)
		}
		if err := os.WriteFile(filepath.Join(mounts[0].Source, layerFile), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := sn.Commit(ctx, name, key); err != nil {
			t.Fatal(err)
		}
		layerDirs = append(layerDirs, mounts[0].Source)
		parent = name
	}

	mounts, err := sn.Prepare(ctx, "container", parent)
	if err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(mounts[0].Source, scratchFile)
	var st syscall.Stat_t
	if err := syscall.Stat(scratch, &st); err != nil {
		t.Fatal(err)
	}
	// 1 GiB of ext4 plus the 512-byte VHD footer.
	if st.Size != 1<<30+512 || st.Blocks*512 >= st.Size/4 {
		t.Errorf("scratch size %d, allocated %d: want 1 GiB + footer, sparse", st.Size, st.Blocks*512)
	}
	if out, err := exec.Command("dumpe2fs", "-h", scratch).CombinedOutput(); err == nil {
		t.Logf("scratch is ext4:\n%.200s", out)
	}

	parsed, err := layers.ParseLCOWLayers(mount.ToProto(mounts), nil)
	if err != nil {
		t.Fatal(err)
	}
	if layers.LCOWScratchFile != scratchFile {
		t.Errorf("hcsshim expects scratch %q, snapshotter makes %q", layers.LCOWScratchFile, scratchFile)
	}
	if parsed.ScratchVHDPath != scratch {
		t.Errorf("scratch %q, want %q", parsed.ScratchVHDPath, scratch)
	}
	want := []string{
		filepath.Join(layerDirs[1], layerFile),
		filepath.Join(layerDirs[0], layerFile),
	}
	if len(parsed.Layers) != len(want) {
		t.Fatalf("got %d layers, want %d", len(parsed.Layers), len(want))
	}
	for i, l := range parsed.Layers {
		if l.VHDPath != want[i] {
			t.Errorf("layer %d: %q, want %q", i, l.VHDPath, want[i])
		}
	}

	if err := sn.Remove(ctx, "container"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Errorf("scratch left after Remove (stat: %v)", err)
	}
}

func TestApplyRejectsOtherMounts(t *testing.T) {
	_, err := lcowDiff{}.Apply(context.Background(), ocispec.Descriptor{}, []mount.Mount{{Type: "overlay"}})
	if err == nil || !errdefs.IsNotImplemented(err) {
		t.Fatalf("got %v, want ErrNotImplemented so containerd tries its next differ", err)
	}
}
