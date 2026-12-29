package service

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/containerd/log"
	"github.com/opencontainers/runtime-spec/specs-go"
)

// criStateDir is the path element of the directories that containerd's CRI
// plugin keeps per-sandbox host files in.
const criStateDir = "/io.containerd.grpc.v1.cri/"

// devShmMount is the /dev/shm mount in containerd's default spec on Windows
// hosts, which is what the guest gets when containerd runs on Windows.
var devShmMount = specs.Mount{
	Destination: "/dev/shm",
	Type:        "tmpfs",
	Source:      "shm",
	Options:     []string{"nosuid", "noexec", "nodev", "mode=1777", "size=65536k"},
}

// rewriteCRIHostMounts replaces the mounts that containerd's CRI plugin adds
// on Linux hosts for host files it prepares for each sandbox: /dev/shm, and
// /etc/hosts, /etc/hostname and /etc/resolv.conf. Those are host directories
// and files for runc containers on the host; a container in the utility VM
// gets them from the guest instead, as it does when containerd runs on
// Windows, where CRI adds none of these mounts. The guest writes the pod's
// hosts, hostname and resolv.conf, and /dev/shm becomes a tmpfs in the guest.
// Other bind mounts are left alone.
func rewriteCRIHostMounts(ctx context.Context, spec *specs.Spec) {
	mounts := spec.Mounts[:0]
	for _, m := range spec.Mounts {
		if m.Type != "bind" || !filepath.IsAbs(m.Source) || !strings.Contains(m.Source, criStateDir) {
			mounts = append(mounts, m)
			continue
		}
		switch m.Destination {
		case "/dev/shm":
			log.G(ctx).WithField("source", m.Source).Debug("replacing CRI /dev/shm bind mount with a guest tmpfs")
			mounts = append(mounts, devShmMount)
		case "/etc/hosts", "/etc/hostname", "/etc/resolv.conf":
			log.G(ctx).WithField("source", m.Source).WithField("destination", m.Destination).Debug("dropping CRI host file mount")
		default:
			mounts = append(mounts, m)
		}
	}
	spec.Mounts = mounts
}
