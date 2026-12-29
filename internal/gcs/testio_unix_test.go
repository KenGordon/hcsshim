//go:build !windows

package gcs

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// testIoDir holds the Unix sockets standing in for the guest's stdio vsock
// ports, as hybrid vsock relays (OpenVMM --vmbus-vsock-path) use on Linux.
var testIoDir = func() string {
	d, err := os.MkdirTemp("", "gctest")
	if err != nil {
		panic(err)
	}
	return d
}()

func testIoPath(port uint32) string {
	return filepath.Join(testIoDir, fmt.Sprintf("port-%d", port))
}

func npipeIoListen(port uint32) (net.Listener, error) {
	_ = os.Remove(testIoPath(port))
	return net.Listen("unix", testIoPath(port))
}

func dialPort(port uint32) (net.Conn, error) {
	return net.Dial("unix", testIoPath(port))
}
