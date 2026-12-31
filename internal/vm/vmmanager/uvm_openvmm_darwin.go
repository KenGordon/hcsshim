package vmmanager

import (
	"github.com/Microsoft/hcsshim/internal/openvmm"
	"github.com/Microsoft/hcsshim/internal/openvmm/vmservice"
)

// createTimeNIC adds a Consomme NIC to the VM. Pods on macOS have no network
// namespace whose interfaces could be carried into the VM, and OpenVMM can
// only add a Consomme NIC when the VM is created; the network controller
// configures it in the guest for the pod.
func createTimeNIC(req *vmservice.CreateVMRequest) (*openvmm.ConsommeNIC, error) {
	nic, err := openvmm.NewConsommeNIC()
	if err != nil {
		return nil, err
	}
	openvmm.AddNIC(req, nic.Config())
	return nic, nil
}

// ConsommeNIC returns the VM's Consomme NIC.
func (uvm *UtilityVM) ConsommeNIC() *openvmm.ConsommeNIC {
	return uvm.consomme
}
