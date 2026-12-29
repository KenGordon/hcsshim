package network

import (
	"context"
	"fmt"
	"sync"

	"github.com/containerd/errdefs"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/Microsoft/hcsshim/internal/protocol/guestresource"
	"github.com/Microsoft/hcsshim/internal/vm/guestmanager"
	"github.com/Microsoft/hcsshim/internal/vm/vmmanager"
)

// guestNetwork exposes linux guest network operations.
// Implemented by guestmanager.Guest.
type guestNetwork interface {
	// AddNetworkInterface adds a network interface to the LCOW guest.
	AddNetworkInterface(ctx context.Context, settings *guestresource.LCOWNetworkAdapter) error
	// RemoveNetworkInterface removes a network interface from the LCOW guest.
	RemoveNetworkInterface(ctx context.Context, settings *guestresource.LCOWNetworkAdapter) error
}

// Controller sets up a pod's network on a Linux host. There is no HNS:
// pods without a network namespace (host network) need nothing, and
// network namespaces are not supported yet.
type Controller struct {
	mu          sync.Mutex
	namespaceID string
	netState    State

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

// Setup configures the pod's network.
func (c *Controller) Setup(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.netState != StateNotConfigured {
		return fmt.Errorf("cannot set up network in state %s", c.netState)
	}
	if c.namespaceID != "" {
		c.netState = StateInvalid
		return fmt.Errorf("network namespace %q on a Linux host: %w", c.namespaceID, errdefs.ErrNotImplemented)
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

func migrationNotImplemented() error {
	return fmt.Errorf("network migration on a Linux host: %w", errdefs.ErrNotImplemented)
}

// Save is part of live migration, which is not supported on Linux hosts.
func (c *Controller) Save(context.Context) (*anypb.Any, error) {
	return nil, migrationNotImplemented()
}

// Import is part of live migration, which is not supported on Linux hosts.
func Import(context.Context, *anypb.Any) (*Controller, error) {
	return nil, migrationNotImplemented()
}

// Patch is part of live migration, which is not supported on Linux hosts.
func (c *Controller) Patch(context.Context, string) error { return migrationNotImplemented() }

// Resume is part of live migration, which is not supported on Linux hosts.
func (c *Controller) Resume(context.Context, *vmmanager.UtilityVM, *guestmanager.Guest) error {
	return migrationNotImplemented()
}

// ResetAfterMigration is part of live migration, which is not supported on
// Linux hosts.
func (c *Controller) ResetAfterMigration(context.Context) error { return migrationNotImplemented() }
