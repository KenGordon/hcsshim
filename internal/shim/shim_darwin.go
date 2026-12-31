package shim

import (
	"context"
	"fmt"
	"net"
	"os"

	"github.com/containerd/ttrpc"
	"golang.org/x/sys/unix"
)

// subreaper is a no-op: macOS has no child subreaper. The shim's only
// long-lived child is the VMM process, which it waits for itself.
func subreaper() error {
	return nil
}

func newServer(opts ...ttrpc.ServerOpt) (*ttrpc.Server, error) {
	opts = append(opts, ttrpc.WithServerHandshaker(sameUserHandshaker{}))
	return ttrpc.NewServer(opts...)
}

// sameUserHandshaker accepts only connections from processes of the shim's
// own user, as ttrpc.UnixSocketRequireSameUser does on Linux (which needs
// SO_PEERCRED; macOS has LOCAL_PEERCRED).
type sameUserHandshaker struct{}

func (sameUserHandshaker) Handshake(_ context.Context, conn net.Conn) (net.Conn, interface{}, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, nil, fmt.Errorf("unexpected connection type %T", conn)
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return nil, nil, err
	}
	var cred *unix.Xucred
	var credErr error
	if err := rc.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	}); err != nil {
		return nil, nil, err
	}
	if credErr != nil {
		return nil, nil, fmt.Errorf("get peer credentials: %w", credErr)
	}
	if int(cred.Uid) != os.Geteuid() {
		return nil, nil, fmt.Errorf("peer uid %d is not the shim's uid %d", cred.Uid, os.Geteuid())
	}
	return conn, cred, nil
}
