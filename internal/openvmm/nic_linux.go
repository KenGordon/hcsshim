package openvmm

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Microsoft/hcsshim/internal/openvmm/vmservice"
)

// fdPassingMagic is the client handshake of OpenVMM's resource-passing
// protocol, fd-passing transport, revision 1 (openvmm_ttrpc_vmservice's
// resource_passing.md): magic FD 46 44 01, then features = 0.
var fdPassingMagic = [4]byte{0xfd, 'F', 'D', 0x01}

const resourceRegister = 1

// AddTapNIC hot-adds a VMBus synthetic NIC with instance ID nicID and MAC
// address mac ("12-34-56-78-9A-BC"), backed by tap: an open /dev/net/tun fd
// set up with IFF_TAP|IFF_NO_PI|IFF_VNET_HDR. The tap may live in another
// network namespace; OpenVMM only uses the fd. OpenVMM keeps its own copy of
// the fd, so the caller can close tap afterwards.
func (vm *VM) AddTapNIC(ctx context.Context, nicID, mac string, tap *os.File) error {
	name := "tap-" + nicID
	conn, err := vm.registerFD(ctx, name, tap)
	if err != nil {
		return fmt.Errorf("pass tap fd for NIC %s to OpenVMM: %w", nicID, err)
	}
	// Closing the registering connection drops the name, not the fd that the
	// NIC resolved from it.
	defer conn.Close()
	_, err = vm.svc.ModifyResource(ctx, &vmservice.ModifyResourceRequest{
		Type: vmservice.ModifyType_ADD,
		Resource: &vmservice.ModifyResourceRequest_NicConfig{NicConfig: &vmservice.NICConfig{
			NicId:      nicID,
			MacAddress: mac,
			Backend: &vmservice.NICConfig_Tap{Tap: &vmservice.TapBackend{
				Source: &vmservice.TapBackend_FdName{FdName: name},
			}},
			Frontend: vmservice.NicFrontend_NIC_FRONTEND_VMBUS,
		}},
	})
	if err != nil {
		return fmt.Errorf("OpenVMM add NIC %s: %w", nicID, err)
	}
	return nil
}

// registerFD registers f under name with OpenVMM's resource-passing
// protocol, on a new connection to the VM service socket. The name stays
// registered until the returned connection is closed.
func (vm *VM) registerFD(ctx context.Context, name string, f *os.File) (_ *net.UnixConn, err error) {
	if name == "" || len(name) > 255 {
		return nil, fmt.Errorf("invalid resource name %q", name)
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", filepath.Join(vm.stateDir, "vm.sock"))
	if err != nil {
		return nil, err
	}
	conn := c.(*net.UnixConn)
	defer func() {
		if err != nil {
			conn.Close()
		}
	}()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	}

	var hs [8]byte
	copy(hs[:], fdPassingMagic[:])
	if _, err := conn.Write(hs[:]); err != nil {
		return nil, fmt.Errorf("send handshake: %w", err)
	}
	if _, err := io.ReadFull(conn, hs[:]); err != nil {
		return nil, fmt.Errorf("read handshake (resource passing not supported?): %w", err)
	}
	if [4]byte(hs[:4]) != fdPassingMagic {
		return nil, fmt.Errorf("unexpected handshake %x", hs[:4])
	}

	req := append([]byte{resourceRegister, byte(len(name))}, name...)
	oob := unix.UnixRights(int(f.Fd()))
	if _, _, err := conn.WriteMsgUnix(req, oob, nil); err != nil {
		return nil, fmt.Errorf("send register: %w", err)
	}
	if err := readResourceResponse(conn); err != nil {
		return nil, fmt.Errorf("register %q: %w", name, err)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

// readResourceResponse reads one response: status u8, msg_len u16 (LE), msg.
func readResourceResponse(r io.Reader) error {
	var hdr [3]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	msg := make([]byte, binary.LittleEndian.Uint16(hdr[1:]))
	if _, err := io.ReadFull(r, msg); err != nil {
		return err
	}
	if hdr[0] != 0 {
		return errors.New(strings.TrimSpace(string(msg)))
	}
	return nil
}
