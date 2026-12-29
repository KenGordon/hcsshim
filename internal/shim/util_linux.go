/*
   Copyright The containerd Authors.

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
*/

// Adapted from containerd v2 pkg/shim/util_unix.go; vsock dialers omitted.

package shim

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/containerd/containerd/v2/pkg/namespaces"
)

const (
	shimBinaryFormat = "containerd-shim-%s-%s"
	socketPathLimit  = 106

	// DefaultSocketRoot is where containerd's own shims place their sockets.
	DefaultSocketRoot = "/run/containerd/s"
)

func getSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Setpgid: true,
	}
}

// SocketAddress returns a unix:// shim socket address under socketRoot that is
// unique to the namespace and id.
func SocketAddress(ctx context.Context, socketRoot, id string) (string, error) {
	ns, err := namespaces.NamespaceRequired(ctx)
	if err != nil {
		return "", err
	}
	d := sha256.Sum256([]byte(filepath.Join(ns, id)))
	return fmt.Sprintf("unix://%s/%x", socketRoot, d), nil
}

// SocketPath returns the filesystem path of a unix:// address.
func SocketPath(address string) string {
	return strings.TrimPrefix(address, "unix://")
}

// AnonDialer returns a dialer for a unix socket.
func AnonDialer(address string, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout("unix", SocketPath(address), timeout)
}

// AnonReconnectDialer returns a dialer for an existing socket on reconnection.
func AnonReconnectDialer(address string, timeout time.Duration) (net.Conn, error) {
	return AnonDialer(address, timeout)
}

func cleanupSockets(context.Context) {
	if socketFlag != "" {
		_ = os.Remove(socketFlag)
	}
	if debugSocketFlag != "" {
		_ = os.Remove(debugSocketFlag)
	}
}
