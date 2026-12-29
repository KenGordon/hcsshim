//go:build !windows

package cmd

import (
	"context"
	"fmt"
	"net/url"

	"github.com/containerd/errdefs"
)

// NewBinaryIO would run a binary logging driver for the container's output;
// it is not implemented on this platform yet.
func NewBinaryIO(context.Context, string, *url.URL) (UpstreamIO, error) {
	return nil, fmt.Errorf("binary logging driver: %w", errdefs.ErrNotImplemented)
}
