package network

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/containerd/errdefs"
	"github.com/containerd/log"

	"github.com/Microsoft/hcsshim/internal/gcs"
	"github.com/Microsoft/hcsshim/internal/openvmm"
	"github.com/Microsoft/hcsshim/internal/protocol/guestresource"
	"github.com/Microsoft/hcsshim/internal/vm/guestmanager"
)

// consommeNICProvider returns the VM's Consomme NIC, which OpenVMM adds when
// it creates the VM. Implemented by vmmanager.UtilityVM on macOS hosts.
type consommeNICProvider interface {
	ConsommeNIC() *openvmm.ConsommeNIC
}

// Controller sets up a pod's network on a macOS host. Darwin CRI gives pods
// no network namespace and runs no CNI, so the shim names the pod's network
// itself (see podNetworkNamespace in the shim) and the utility VM's Consomme
// NIC, OpenVMM's user-mode NAT, is the pod's interface: GCS configures it in
// the guest network namespace for the pod with Consomme's addresses, a
// default route through its gateway, and the gateway as name server. Every
// pod has its own VM, so it has the NIC to itself.
//
// A pod without a network name (skip-pod-networking) gets no NIC.
type Controller struct {
	mu sync.Mutex
	// namespaceID names the pod's network (it is not a path on macOS), or "".
	namespaceID  string
	netState     State
	nic          *openvmm.ConsommeNIC // added to the guest
	vmNetwork    vmNetworkManager
	guestNetwork guestNetwork
}

// New creates a ready-to-use Controller in [StateNotConfigured].
func New(opts *Options, vmNetManager vmNetworkManager, guestNetwork guestNetwork, _ capabilitiesProvider) *Controller {
	return &Controller{
		namespaceID:  opts.NetworkNamespace,
		netState:     StateNotConfigured,
		vmNetwork:    vmNetManager,
		guestNetwork: guestNetwork,
	}
}

// Setup adds the VM's Consomme NIC to the guest network namespace for the
// pod. The pod's DNS name servers and search domains come from [WithDNS];
// without name servers the pod uses Consomme's, on the gateway.
func (c *Controller) Setup(ctx context.Context) (err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.netState != StateNotConfigured {
		return fmt.Errorf("cannot set up network in state %s", c.netState)
	}
	defer func() {
		if err != nil {
			c.netState = StateInvalid
		}
	}()
	if c.namespaceID == "" {
		c.netState = StateConfigured
		return nil
	}
	p, ok := c.vmNetwork.(consommeNICProvider)
	if !ok || p.ConsommeNIC() == nil {
		return fmt.Errorf("pod network %s: the VM has no Consomme NIC: %w", c.namespaceID, errdefs.ErrNotImplemented)
	}
	nic := p.ConsommeNIC()
	adapter := consommeAdapter(nic, GuestNamespaceID(c.namespaceID), DNSFrom(ctx))
	if err := c.guestNetwork.AddNetworkInterface(ctx, adapter); err != nil {
		return fmt.Errorf("add NIC %s to guest: %w", nic.ID, err)
	}
	c.nic = nic
	log.G(ctx).WithField("adapter", fmt.Sprintf("%+v", *adapter)).Info("added Consomme NIC to guest")
	c.netState = StateConfigured
	return nil
}

// consommeAdapter describes nic to GCS for the guest network namespace ns.
func consommeAdapter(nic *openvmm.ConsommeNIC, ns string, dns DNS) *guestresource.LCOWNetworkAdapter {
	dnsServers := nic.GatewayIP
	if len(dns.Servers) > 0 {
		dnsServers = strings.Join(dns.Servers, ",")
	}
	return &guestresource.LCOWNetworkAdapter{
		NamespaceID:   ns,
		ID:            nic.ID,
		MacAddress:    nic.MAC,
		IPConfigs:     []guestresource.LCOWIPConfig{{IPAddress: nic.ClientIP, PrefixLength: nic.PrefixLength}},
		Routes:        []guestresource.LCOWRoute{{DestinationPrefix: "0.0.0.0/0", NextHop: nic.GatewayIP}},
		DNSServerList: dnsServers,
		DNSSuffix:     strings.Join(dns.Searches, ","),
	}
}

// Teardown removes the pod's NIC from the guest. It is best effort: the VM
// may be gone. The NIC itself goes away with the VM.
func (c *Controller) Teardown(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.netState == StateTornDown {
		return nil
	}
	if c.nic != nil {
		err := c.guestNetwork.RemoveNetworkInterface(ctx, &guestresource.LCOWNetworkAdapter{NamespaceID: GuestNamespaceID(c.namespaceID), ID: c.nic.ID})
		if err != nil && !errors.Is(err, gcs.ErrBridgeClosed) && !errors.Is(err, guestmanager.ErrGuestConnectionUnavailable) {
			log.G(ctx).WithError(err).WithField("nic", c.nic.ID).Warn("remove NIC from guest")
		}
		c.nic = nil
	}
	c.netState = StateTornDown
	return nil
}
