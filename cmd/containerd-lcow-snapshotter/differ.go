//go:build linux || darwin

/*
   Copyright The containerd Authors.

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
*/

// Adapted from containerd v2.3.7 plugins/diff/lcow/lcow.go (Windows only)
// for Linux hosts, served over the proxy diff API.

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	diffapi "github.com/containerd/containerd/api/services/diff/v1"
	"github.com/containerd/containerd/v2/core/content"
	"github.com/containerd/containerd/v2/core/diff"
	"github.com/containerd/containerd/v2/core/mount"
	"github.com/containerd/containerd/v2/pkg/oci"
	"github.com/containerd/errdefs"
	"github.com/containerd/errdefs/pkg/errgrpc"
	"github.com/containerd/log"
	"github.com/containerd/typeurl/v2"
	digest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/Microsoft/hcsshim/ext4/tar2ext4"
)

const (
	// maxLcowVhdSizeGB is the max size in bytes of any layer.
	maxLcowVhdSizeGB = 128 * 1024 * 1024 * 1024

	// layerFile is the layer image in a committed snapshot, a fixed VHD
	// (ext4 with a VHD footer) that the shim attaches read-only.
	layerFile = "layer.vhd"
)

// lcowDiff applies image layers to "lcow-layer" snapshots as tar2ext4 VHDs.
type lcowDiff struct {
	store content.Store
}

// Apply applies the content associated with the provided digests onto the
// provided mounts. Mounts other than a single "lcow-layer" get
// ErrNotImplemented, so that containerd tries its next differ.
func (s lcowDiff) Apply(ctx context.Context, desc ocispec.Descriptor, mounts []mount.Mount, opts ...diff.ApplyOpt) (d ocispec.Descriptor, err error) {
	t1 := time.Now()
	defer func() {
		if err == nil {
			log.G(ctx).WithFields(log.Fields{
				"d":      time.Since(t1),
				"digest": desc.Digest,
				"size":   desc.Size,
				"media":  desc.MediaType,
			}).Debugf("diff applied")
		}
	}()

	var config diff.ApplyConfig
	for _, o := range opts {
		if err := o(ctx, desc, &config); err != nil {
			return ocispec.Descriptor{}, fmt.Errorf("failed to apply config opt: %w", err)
		}
	}

	layer, err := lcowLayerDir(mounts)
	if err != nil {
		return ocispec.Descriptor{}, err
	}

	ra, err := s.store.ReaderAt(ctx, desc)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to get reader from content store: %w", err)
	}
	defer ra.Close()

	processor := diff.NewProcessorChain(desc.MediaType, content.NewReader(ra))
	for {
		if processor, err = diff.GetProcessor(ctx, processor, config.ProcessorPayloads); err != nil {
			return ocispec.Descriptor{}, fmt.Errorf("failed to get stream processor for %s: %w", desc.MediaType, err)
		}
		if processor.MediaType() == ocispec.MediaTypeImageLayer {
			break
		}
	}
	defer processor.Close()

	// Calculate the Digest as we go
	digester := digest.Canonical.Digester()
	rc := &readCounter{
		r: io.TeeReader(processor, digester.Hash()),
	}

	layerPath := filepath.Join(layer, layerFile)
	outFile, err := os.Create(layerPath)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	defer func() {
		if err != nil {
			outFile.Close()
			os.Remove(layerPath)
		}
	}()

	err = tar2ext4.Convert(rc, outFile, tar2ext4.ConvertWhiteout, tar2ext4.AppendVhdFooter, tar2ext4.MaximumDiskSize(maxLcowVhdSizeGB))
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to convert tar2ext4 vhd: %w", err)
	}
	if err = outFile.Sync(); err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to sync tar2ext4 vhd to disk: %w", err)
	}
	outFile.Close()

	// Read any trailing data
	if _, err := io.Copy(io.Discard, rc); err != nil {
		return ocispec.Descriptor{}, err
	}

	return ocispec.Descriptor{
		MediaType: ocispec.MediaTypeImageLayer,
		Size:      rc.c,
		Digest:    digester.Digest(),
	}, nil
}

type readCounter struct {
	r io.Reader
	c int64
}

func (rc *readCounter) Read(p []byte) (n int, err error) {
	n, err = rc.r.Read(p)
	rc.c += int64(n)
	return
}

func lcowLayerDir(mounts []mount.Mount) (string, error) {
	if len(mounts) != 1 || mounts[0].Type != "lcow-layer" {
		return "", fmt.Errorf("lcow differ only applies to a single lcow-layer mount: %w", errdefs.ErrNotImplemented)
	}
	return mounts[0].Source, nil
}

// diffService serves lcowDiff over containerd's diff API.
type diffService struct {
	diffapi.UnimplementedDiffServer
	differ lcowDiff
}

func (s *diffService) Apply(ctx context.Context, er *diffapi.ApplyRequest) (*diffapi.ApplyResponse, error) {
	var opts []diff.ApplyOpt
	if er.Payloads != nil {
		payloads := make(map[string]typeurl.Any)
		for k, v := range er.Payloads {
			payloads[k] = v
		}
		opts = append(opts, diff.WithPayloads(payloads))
	}
	opts = append(opts, diff.WithSyncFs(er.SyncFs))

	desc, err := s.differ.Apply(ctx, oci.DescriptorFromProto(er.Diff), mount.FromProto(er.Mounts), opts...)
	if err != nil {
		return nil, errgrpc.ToGRPC(err)
	}
	return &diffapi.ApplyResponse{Applied: oci.DescriptorToProto(desc)}, nil
}

func (s *diffService) Diff(context.Context, *diffapi.DiffRequest) (*diffapi.DiffResponse, error) {
	return nil, errgrpc.ToGRPC(fmt.Errorf("lcow differ does not implement Compare: %w", errdefs.ErrNotImplemented))
}
