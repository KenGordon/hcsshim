package service

import (
	"context"
	"reflect"
	"testing"

	"github.com/opencontainers/runtime-spec/specs-go"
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
