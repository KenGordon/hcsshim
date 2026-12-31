package vmmanager

import (
	"context"
	"os"

	"github.com/Microsoft/hcsshim/internal/openvmm"
	"github.com/Microsoft/hcsshim/internal/openvmm/vmservice"
)

// AddTapNIC hot-adds a VMBus NIC with instance ID nicID and MAC address mac
// ("12-34-56-78-9A-BC"), backed by the tap device open on tap.
func (uvm *UtilityVM) AddTapNIC(ctx context.Context, nicID, mac string, tap *os.File) error {
	return uvm.vm.AddTapNIC(ctx, nicID, mac, tap)
}

// createTimeNIC adds no NIC at creation: on Linux the network controller
// hot-adds a tap-backed NIC for each interface in the pod's network namespace.
func createTimeNIC(*vmservice.CreateVMRequest) (*openvmm.ConsommeNIC, error) {
	return nil, nil
}
