package network

import (
	"context"
	"fmt"
	"sync"

	"github.com/containerd/errdefs"
)

// Controller sets up a pod's network on a macOS host. Darwin CRI gives pods
// no network namespace (it treats every pod as host-network), so there are no
// CNI interfaces to carry into the utility VM, and the pod gets no NICs.
type Controller struct {
	mu sync.Mutex
	// namespaceID is the pod's network namespace path; always "" from
	// darwin CRI.
	namespaceID  string
	netState     State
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

// Setup configures the pod's network: nothing, for a pod without a network
// namespace.
func (c *Controller) Setup(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.netState != StateNotConfigured {
		return fmt.Errorf("cannot set up network in state %s", c.netState)
	}
	if c.namespaceID != "" {
		c.netState = StateInvalid
		return fmt.Errorf("pod network namespace %s on macOS: %w", c.namespaceID, errdefs.ErrNotImplemented)
	}
	c.netState = StateConfigured
	return nil
}

// Teardown releases the pod's network.
func (c *Controller) Teardown(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.netState = StateTornDown
	return nil
}
