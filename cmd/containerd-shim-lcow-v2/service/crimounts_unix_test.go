//go:build linux || darwin

package service

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/opencontainers/runtime-spec/specs-go"

	"github.com/Microsoft/hcsshim/internal/controller/network"
	"github.com/Microsoft/hcsshim/pkg/annotations"
)

func TestRewriteCRIHostMounts(t *testing.T) {
	const cri = "/var/lib/containerd/io.containerd.grpc.v1.cri/sandboxes/abc/"
	user := specs.Mount{Destination: "/etc/hosts", Type: "bind", Source: "/data/hosts"}
	proc := specs.Mount{Destination: "/proc", Type: "proc", Source: "proc"}
	spec := &specs.Spec{Mounts: []specs.Mount{
		proc,
		{Destination: "/dev/shm", Type: "bind", Source: "/run/containerd/io.containerd.grpc.v1.cri/sandboxes/abc/shm"},
		{Destination: "/etc/hostname", Type: "bind", Source: cri + "hostname"},
		{Destination: "/etc/hosts", Type: "bind", Source: cri + "hosts"},
		{Destination: "/etc/resolv.conf", Type: "bind", Source: cri + "resolv.conf"},
		user,
	}}
	rewriteCRIHostMounts(context.Background(), spec)
	want := []specs.Mount{proc, devShmMount, user}
	if !reflect.DeepEqual(spec.Mounts, want) {
		t.Errorf("mounts = %+v, want %+v", spec.Mounts, want)
	}
}

func TestPrepareCRISpec_Sandbox(t *testing.T) {
	dir := t.TempDir() + "/io.containerd.grpc.v1.cri/sandboxes/abc"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	resolv := dir + "/resolv.conf"
	if err := os.WriteFile(resolv, []byte("search a.example b.example\nnameserver 10.0.0.10\nnameserver 10.0.0.11\noptions ndots:5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := &specs.Spec{
		Annotations: map[string]string{
			annotations.KubernetesContainerType: "sandbox",
			annotations.KubernetesSandboxID:     "abc",
		},
		Linux:  &specs.Linux{Namespaces: []specs.LinuxNamespace{{Type: specs.NetworkNamespace, Path: "/var/run/netns/cni-1"}}},
		Mounts: []specs.Mount{{Destination: "/etc/resolv.conf", Type: "bind", Source: resolv}},
	}
	// The netns path on Linux; on macOS a name for the sandbox's network.
	netNS, err := podNetworkNamespace(spec)
	if err != nil || netNS == "" {
		t.Fatalf("podNetworkNamespace = %q, %v", netNS, err)
	}
	ctx := prepareCRISpec(context.Background(), spec)
	if got, want := spec.Windows.Network.NetworkNamespace, network.GuestNamespaceID(netNS); got != want {
		t.Errorf("NetworkNamespace = %q, want %q", got, want)
	}
	if p := spec.Linux.Namespaces[0].Path; p != "" {
		t.Errorf("network namespace path = %q, want none", p)
	}
	if len(spec.Mounts) != 0 {
		t.Errorf("mounts = %+v, want none", spec.Mounts)
	}
	got := network.DNSFrom(ctx)
	want := network.DNS{Servers: []string{"10.0.0.10", "10.0.0.11"}, Searches: []string{"a.example", "b.example"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DNS = %+v, want %+v", got, want)
	}
}

func TestCompleteSandboxSpec(t *testing.T) {
	// As containerd's CRI on macOS builds it: annotations only.
	spec := &specs.Spec{Annotations: map[string]string{"io.kubernetes.cri.container-type": "sandbox", criSandboxName: "web"}}
	completeSandboxSpec(context.Background(), spec)
	if spec.Hostname != "web" {
		t.Errorf("hostname %q, want the pod name", spec.Hostname)
	}
	if spec.Linux == nil {
		t.Fatal("no Linux section")
	}
	if !reflect.DeepEqual(spec.Process.Args, pauseCommand) {
		t.Errorf("args %v, want %v", spec.Process.Args, pauseCommand)
	}
	cgroupNS := false
	for _, ns := range spec.Linux.Namespaces {
		cgroupNS = cgroupNS || ns.Type == specs.CgroupNamespace
	}
	if !cgroupNS {
		t.Error("no cgroup namespace")
	}
	cgroupMounts := 0
	for _, m := range spec.Mounts {
		if m.Destination == "/sys/fs/cgroup" {
			cgroupMounts++
		}
	}
	if cgroupMounts != 1 {
		t.Errorf("%d mounts at /sys/fs/cgroup, want 1", cgroupMounts)
	}

	long := &specs.Spec{Annotations: map[string]string{criSandboxName: strings.Repeat("a", 62) + "-b"}}
	completeSandboxSpec(context.Background(), long)
	if long.Hostname != strings.Repeat("a", 62) {
		t.Errorf("hostname %q, want the pod name truncated to a valid hostname", long.Hostname)
	}

	// A spec with a Linux section, as from CRI on Linux, is left alone.
	linux := &specs.Spec{Linux: &specs.Linux{}, Process: &specs.Process{Args: []string{"/pause"}}}
	completeSandboxSpec(context.Background(), linux)
	if linux.Mounts != nil || linux.Annotations != nil {
		t.Errorf("spec with a Linux section changed: %+v", linux)
	}
}

func TestCompleteBindMounts(t *testing.T) {
	spec := &specs.Spec{Mounts: []specs.Mount{
		{Destination: "/a", Type: "bind", Source: "/x", Options: []string{"ro"}},          // CRI on macOS
		{Destination: "/b", Type: "bind", Source: "/y", Options: []string{"rbind", "rw"}}, // CRI on Linux
	}}
	completeBindMounts(spec)
	if got, want := spec.Mounts[0].Options, []string{"rbind", "rprivate", "ro"}; !reflect.DeepEqual(got, want) {
		t.Errorf("options %v, want %v", got, want)
	}
	if got, want := spec.Mounts[1].Options, []string{"rbind", "rw"}; !reflect.DeepEqual(got, want) {
		t.Errorf("options %v, want %v", got, want)
	}
}
