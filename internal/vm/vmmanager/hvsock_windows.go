//go:build windows && (lcow || wcow)

package vmmanager

import (
	"net"

	"github.com/Microsoft/go-winio"
	"github.com/Microsoft/go-winio/pkg/guid"
)

// ListenHvsock listens for guest hvsocket connections to serviceID on this
// VM.
func (uvm *UtilityVM) ListenHvsock(serviceID guid.GUID) (net.Listener, error) {
	return winio.ListenHvsock(&winio.HvsockAddr{
		VMID:      uvm.vmID,
		ServiceID: serviceID,
	})
}
