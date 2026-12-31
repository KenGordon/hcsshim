//go:build linux || darwin

package service

import (
	"context"
	"os"
	"reflect"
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
	ctx := prepareCRISpec(context.Background(), spec)
	if got, want := spec.Windows.Network.NetworkNamespace, network.GuestNamespaceID("/var/run/netns/cni-1"); got != want {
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
