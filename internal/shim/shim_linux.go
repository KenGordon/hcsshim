package shim

import (
	"github.com/containerd/containerd/v2/pkg/sys/reaper"
	"github.com/containerd/ttrpc"
)

func newServer(opts ...ttrpc.ServerOpt) (*ttrpc.Server, error) {
	opts = append(opts, ttrpc.WithServerHandshaker(ttrpc.UnixSocketRequireSameUser()))
	return ttrpc.NewServer(opts...)
}

// subreaper makes the shim the reaper of orphaned descendants, as
// containerd's runc shim does.
func subreaper() error {
	return reaper.SetSubreaper(1)
}
