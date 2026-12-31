package vmmanager

import (
	"context"
	"os"
)

// AddTapNIC hot-adds a VMBus NIC with instance ID nicID and MAC address mac
// ("12-34-56-78-9A-BC"), backed by the tap device open on tap.
func (uvm *UtilityVM) AddTapNIC(ctx context.Context, nicID, mac string, tap *os.File) error {
	return uvm.vm.AddTapNIC(ctx, nicID, mac, tap)
}
