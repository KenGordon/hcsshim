//go:build linux || darwin

// containerd-lcow-snapshotter serves the "lcow" snapshotter and differ to
// containerd as proxy plugins on Linux hosts, so that images are unpacked in
// the layout the hcsshim LCOW shim expects: each layer a tar2ext4 layer.vhd,
// each container a raw ext4 scratch, presented as one "lcow-layer" mount.
//
// containerd's own lcow snapshotter and differ are Windows-only; this is a
// port of them for Linux hosts. Configure containerd with, for example:
//
//	[proxy_plugins.lcow]
//	  type = "snapshot"
//	  address = "/run/containerd-lcow-snapshotter/lcow.sock"
//	[proxy_plugins.lcow-diff]
//	  type = "diff"
//	  address = "/run/containerd-lcow-snapshotter/lcow.sock"
//	[plugins."io.containerd.service.v1.diff-service"]
//	  default = ["lcow-diff", "walking"]
//
// and snapshotter = "lcow" on the CRI runtime handler.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"

	contentapi "github.com/containerd/containerd/api/services/content/v1"
	diffapi "github.com/containerd/containerd/api/services/diff/v1"
	snapshotsapi "github.com/containerd/containerd/api/services/snapshots/v1"
	"github.com/containerd/containerd/v2/contrib/snapshotservice"
	"github.com/containerd/containerd/v2/core/content/proxy"
	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/containerd/log"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func main() {
	var (
		address    = flag.String("address", "/run/containerd-lcow-snapshotter/lcow.sock", "socket to serve the snapshotter and differ on")
		root       = flag.String("root", "/var/lib/containerd-lcow-snapshotter", "directory for snapshots and metadata")
		containerd = flag.String("containerd-address", "/run/containerd/containerd.sock", "containerd's gRPC socket, for the differ to read layer content")
		sizeGB     = flag.Int("scratch-size-gb", 20, "default size of a container's scratch disk")
		mkfs       = flag.String("mkfs", "mkfs.ext4", "mkfs.ext4 binary for scratch disks")
		logLevel   = flag.String("log-level", "info", "log level")
	)
	flag.Parse()

	if err := log.SetLevel(*logLevel); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := run(*address, *root, *containerd, scratchConfig{sizeGB: *sizeGB, mkfs: *mkfs}); err != nil {
		log.L.WithError(err).Fatal("containerd-lcow-snapshotter")
	}
}

func run(address, root, containerdAddress string, scratch scratchConfig) error {
	sn, err := newSnapshotter(root, scratch)
	if err != nil {
		return err
	}
	defer sn.Close()

	conn, err := grpc.NewClient("unix://"+containerdAddress,
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("connect to containerd: %w", err)
	}
	defer conn.Close()
	differ := lcowDiff{store: proxy.NewContentStore(contentapi.NewContentClient(conn))}

	srv := grpc.NewServer(grpc.UnaryInterceptor(forwardNamespace))
	snapshotsapi.RegisterSnapshotsServer(srv, snapshotservice.FromSnapshotter(sn))
	diffapi.RegisterDiffServer(srv, &diffService{differ: differ})

	if err := os.MkdirAll(filepath.Dir(address), 0o700); err != nil {
		return err
	}
	if err := os.Remove(address); err != nil && !os.IsNotExist(err) {
		return err
	}
	l, err := net.Listen("unix", address)
	if err != nil {
		return err
	}
	defer os.Remove(address)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, unix.SIGINT, unix.SIGTERM)
	go func() {
		<-sig
		srv.GracefulStop()
	}()

	log.L.WithField("address", address).WithField("root", root).Info("serving lcow snapshotter and differ")
	return srv.Serve(l)
}

// forwardNamespace passes the containerd namespace of an incoming request on
// to the differ's content store calls back to containerd.
func forwardNamespace(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if ns, ok := namespaces.Namespace(ctx); ok {
		ctx = namespaces.WithNamespace(ctx, ns)
	}
	return handler(ctx, req)
}
