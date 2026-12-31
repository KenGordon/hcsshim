package openvmm

import (
	"fmt"
	"net"

	"github.com/Microsoft/go-winio/pkg/guid"

	"github.com/Microsoft/hcsshim/internal/openvmm/vmservice"
)

// ConsommeNIC is a VMBus NIC backed by Consomme, OpenVMM's user-mode NAT:
// the guest's traffic leaves through ordinary host sockets of the OpenVMM
// process, so it needs no host network device, privilege or namespace.
// Consomme answers DHCP, ARP and DNS (on the gateway address) itself and
// forwards TCP, UDP and ICMP. OpenVMM can only add such a NIC when the VM is
// created.
type ConsommeNIC struct {
	ID           string // VMBus instance ID
	MAC          string // 12-34-56-78-9A-BC
	ClientIP     string
	GatewayIP    string
	PrefixLength uint8
}

// NewConsommeNIC returns a NIC with Consomme's default addressing: the guest
// is 10.0.0.2/24 and the gateway, which also resolves names, 10.0.0.1. Each
// VM has a network of its own, so every VM can use the same addresses.
func NewConsommeNIC() (*ConsommeNIC, error) {
	id, err := guid.NewV4()
	if err != nil {
		return nil, err
	}
	return &ConsommeNIC{
		ID:           id.String(),
		MAC:          "02-00-0A-00-00-02",
		ClientIP:     "10.0.0.2",
		GatewayIP:    "10.0.0.1",
		PrefixLength: 24,
	}, nil
}

// Config is the NIC's entry in a CreateVM request.
func (n *ConsommeNIC) Config() *vmservice.NICConfig {
	mask := net.CIDRMask(int(n.PrefixLength), 32)
	internalDNS := true
	return &vmservice.NICConfig{
		NicId:      n.ID,
		MacAddress: n.MAC,
		Backend: &vmservice.NICConfig_Consomme{Consomme: &vmservice.ConsommeBackend{
			ClientIp:    n.ClientIP,
			GatewayIp:   n.GatewayIP,
			NetMask:     fmt.Sprintf("%d.%d.%d.%d", mask[0], mask[1], mask[2], mask[3]),
			InternalDns: &internalDNS,
		}},
		Frontend: vmservice.NicFrontend_NIC_FRONTEND_VMBUS,
	}
}

// AddNIC adds nic to a CreateVM request.
func AddNIC(req *vmservice.CreateVMRequest, nic *vmservice.NICConfig) {
	if req.Config == nil {
		req.Config = &vmservice.VMConfig{}
	}
	if req.Config.DevicesConfig == nil {
		req.Config.DevicesConfig = &vmservice.DevicesConfig{}
	}
	req.Config.DevicesConfig.NicConfig = append(req.Config.DevicesConfig.NicConfig, nic)
}
