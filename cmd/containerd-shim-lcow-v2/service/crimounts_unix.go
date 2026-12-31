//go:build linux || darwin

package service

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/containerd/log"
	"github.com/opencontainers/runtime-spec/specs-go"

	"github.com/Microsoft/hcsshim/internal/controller/network"
	"github.com/Microsoft/hcsshim/internal/oci"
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

// prepareCRISpec adapts a spec from containerd's CRI plugin on a Linux host to
// what the shim gets on a Windows host:
//   - a sandbox in a network namespace names the guest network namespace in
//     Windows.Network.NetworkNamespace, as CRI does with the HNS namespace,
//     and asks for a new network namespace instead of the host path;
//   - the pod's DNS configuration, from the resolv.conf CRI generated for the
//     sandbox, is returned in the context for the network controller;
//   - CRI's host-file mounts are rewritten (rewriteCRIHostMounts).
func prepareCRISpec(ctx context.Context, spec *specs.Spec) context.Context {
	if ct, _, err := oci.GetSandboxTypeAndID(spec.Annotations); err == nil && ct == oci.KubernetesContainerTypeSandbox {
		if netNS, _ := podNetworkNamespace(spec); netNS != "" {
			if spec.Windows == nil {
				spec.Windows = &specs.Windows{}
			}
			if spec.Windows.Network == nil {
				spec.Windows.Network = &specs.WindowsNetwork{}
			}
			if spec.Windows.Network.NetworkNamespace == "" {
				spec.Windows.Network.NetworkNamespace = network.GuestNamespaceID(netNS)
			}
			// The path is the host's; in the guest the sandbox gets a new
			// network namespace, into which GCS moves the pod's NICs.
			for i := range spec.Linux.Namespaces {
				if spec.Linux.Namespaces[i].Type == specs.NetworkNamespace {
					spec.Linux.Namespaces[i].Path = ""
				}
			}
		}
		for _, m := range spec.Mounts {
			if isCRIHostMount(m) && m.Destination == "/etc/resolv.conf" {
				dns, err := readResolvConf(m.Source)
				if err != nil {
					log.G(ctx).WithError(err).Warn("read the pod's resolv.conf")
					break
				}
				ctx = network.WithDNS(ctx, dns)
			}
		}
	}
	rewriteCRIHostMounts(ctx, spec)
	return ctx
}

// readResolvConf reads the name servers and search domains in a resolv.conf.
func readResolvConf(path string) (network.DNS, error) {
	var dns network.DNS
	f, err := os.Open(path)
	if err != nil {
		return dns, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "nameserver":
			dns.Servers = append(dns.Servers, fields[1])
		case "search":
			dns.Searches = fields[1:]
		}
	}
	return dns, sc.Err()
}

func isCRIHostMount(m specs.Mount) bool {
	return m.Type == "bind" && filepath.IsAbs(m.Source) && strings.Contains(m.Source, criStateDir)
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
		if !isCRIHostMount(m) {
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
