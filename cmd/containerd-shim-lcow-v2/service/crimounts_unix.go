//go:build linux || darwin

package service

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/containerd/log"
	"github.com/opencontainers/runtime-spec/specs-go"

	"github.com/Microsoft/hcsshim/internal/controller/network"
	"github.com/Microsoft/hcsshim/internal/oci"
	"github.com/Microsoft/hcsshim/pkg/securitypolicy"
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
//   - CRI's host-file mounts are rewritten (rewriteCRIHostMounts);
//   - a sandbox spec without a Linux section is completed (completeSandboxSpec);
//   - bind mounts get the bind option runc needs (completeBindMounts).
func prepareCRISpec(ctx context.Context, spec *specs.Spec) context.Context {
	if ct, _, err := oci.GetSandboxTypeAndID(spec.Annotations); err == nil && ct == oci.KubernetesContainerTypeSandbox {
		completeSandboxSpec(ctx, spec)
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
	completeBindMounts(spec)
	return ctx
}

// criSandboxName is the annotation in which CRI passes the pod's name.
const criSandboxName = "io.kubernetes.cri.sandbox-name"

// pauseCommand is the pause image's entrypoint (registry.k8s.io/pause).
var pauseCommand = []string{"/pause"}

// completeSandboxSpec gives a sandbox (pause) container spec without a Linux
// section the Linux defaults that CRI uses on a Linux host. containerd's CRI
// on macOS builds the sandbox spec for darwin whatever the runtime handler:
// no Linux section, and the handler's base_runtime_spec is not applied to it.
// Unpatched, it also has no process arguments, hostname or pod annotations
// (hack/macos-port/containerd-patches/0004 adds them).
// Ordinary containers get the base spec, which deploy-shim.sh makes a Linux
// one, so only the sandbox needs this.
func completeSandboxSpec(ctx context.Context, spec *specs.Spec) {
	if spec.Linux != nil {
		return
	}
	log.G(ctx).Debug("completing a sandbox spec without a Linux section (containerd CRI on macOS)")
	// As containerd's default Linux spec (pkg/oci), with a cgroup namespace
	// as CRI adds on a cgroup v2 host, which the guest is.
	spec.Linux = &specs.Linux{
		Namespaces: []specs.LinuxNamespace{
			{Type: specs.PIDNamespace},
			{Type: specs.IPCNamespace},
			{Type: specs.UTSNamespace},
			{Type: specs.MountNamespace},
			{Type: specs.NetworkNamespace},
			{Type: specs.CgroupNamespace},
		},
		MaskedPaths: []string{
			"/proc/acpi", "/proc/asound", "/proc/interrupts", "/proc/kcore", "/proc/keys",
			"/proc/latency_stats", "/proc/timer_list", "/proc/timer_stats", "/proc/sched_debug",
			"/sys/firmware", "/sys/devices/virtual/powercap", "/proc/scsi",
		},
		ReadonlyPaths: []string{"/proc/bus", "/proc/fs", "/proc/irq", "/proc/sys", "/proc/sysrq-trigger"},
	}
	if spec.Process == nil {
		spec.Process = &specs.Process{}
	}
	if len(spec.Process.Args) == 0 {
		spec.Process.Args = pauseCommand
	}
	if spec.Process.Cwd == "" {
		spec.Process.Cwd = "/"
	}
	if len(spec.Process.Env) == 0 {
		spec.Process.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}
	}
	if spec.Root == nil {
		spec.Root = &specs.Root{Path: "rootfs"}
	}
	// The pod's hostname is not passed either; Kubernetes' default is the pod
	// name, truncated as kubelet does to the 63 characters a hostname allows.
	if spec.Hostname == "" {
		h := spec.Annotations[criSandboxName]
		if len(h) > 63 {
			h = strings.TrimRight(h[:63], "-.")
		}
		spec.Hostname = h
	}
	if len(spec.Mounts) == 0 {
		// The policy defaults list /sys/fs/cgroup as both cgroup and cgroup2,
		// to match either; a spec has only CRI's "cgroup" mount, which runc
		// mounts as cgroup2 on a cgroup v2 host.
		for _, m := range securitypolicy.DefaultCRIMounts() {
			if m.Type != "cgroup2" {
				spec.Mounts = append(spec.Mounts, m)
			}
		}
	}
}

// completeBindMounts adds "rbind", and "rprivate" as CRI does on Linux, to
// bind mounts without a bind option. Unpatched containerd CRI on macOS builds
// container specs for darwin, which mark a bind mount by its type alone, with
// only "ro" or "rw", which runc would take for a mount of a "bind" file
// system (hack/macos-port/containerd-patches/0002 builds Linux specs).
func completeBindMounts(spec *specs.Spec) {
	for i, m := range spec.Mounts {
		if m.Type != "bind" || slices.Contains(m.Options, "bind") || slices.Contains(m.Options, "rbind") {
			continue
		}
		spec.Mounts[i].Options = append([]string{"rbind", "rprivate"}, m.Options...)
	}
}

// joinSandboxNamespaces puts a workload container in its pod's network, IPC
// and UTS namespaces in the guest, those of the sandbox (pause) container's
// init process, sandboxPid, as CRI does on a Linux host. Unpatched containerd
// CRI on macOS builds container specs for darwin, which name no namespace
// paths (hack/macos-port/containerd-patches/0002 builds Linux specs).
// Namespaces that already have a path are left alone.
func joinSandboxNamespaces(ctx context.Context, spec *specs.Spec, sandboxPid int) {
	if spec.Linux == nil || sandboxPid <= 0 {
		return
	}
	for i, ns := range spec.Linux.Namespaces {
		var name string
		switch ns.Type {
		case specs.NetworkNamespace:
			name = "net"
		case specs.IPCNamespace:
			name = "ipc"
		case specs.UTSNamespace:
			name = "uts"
		default:
			continue
		}
		if ns.Path == "" {
			spec.Linux.Namespaces[i].Path = fmt.Sprintf("/proc/%d/ns/%s", sandboxPid, name)
			log.G(ctx).WithField("namespace", spec.Linux.Namespaces[i].Path).Debug("joining the sandbox's namespace")
		}
	}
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
