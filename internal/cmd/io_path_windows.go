package cmd

import (
	"context"
	"time"
)

// newPathIO opens upstream IO given as paths, which on Windows are named
// pipes.
func newPathIO(ctx context.Context, stdin, stdout, stderr string, terminal bool, retryTimeout time.Duration) (UpstreamIO, error) {
	return NewNpipeIO(ctx, stdin, stdout, stderr, terminal, retryTimeout)
}
