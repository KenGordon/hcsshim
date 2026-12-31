//go:build linux || darwin

package network

import (
	"context"
	"fmt"

	"github.com/Microsoft/go-winio/pkg/guid"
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

// guestNamespaceSpace is the UUID namespace for GuestNamespaceID.
var guestNamespaceSpace = guid.GUID{Data1: 0x8b1b4c3e, Data2: 0x5f6a, Data3: 0x4b8e, Data4: [8]byte{0x9d, 0x2c, 0x6e, 0x1f, 0x3a, 0x7b, 0x50, 0x14}}

// GuestNamespaceID returns the ID of the guest network namespace for a pod
// whose Linux network namespace is at netnsPath. On Windows hosts this is the
// HNS namespace ID; the sandbox container's spec carries it in
// Windows.Network.NetworkNamespace.
func GuestNamespaceID(netnsPath string) string {
	g, err := guid.NewV5(guestNamespaceSpace, []byte(netnsPath))
	if err != nil {
		// NewV5 only fails if hashing fails.
		panic(err)
	}
	return g.String()
}

type dnsKey struct{}

// DNS is the pod's DNS configuration, which the guest writes to the pod's
// resolv.conf.
type DNS struct {
	Servers  []string
	Searches []string
}

// WithDNS returns a context carrying the pod's DNS configuration for Setup.
// On Windows hosts it comes from the HNS endpoint; on Linux and macOS hosts,
// from the resolv.conf CRI generated for the pod.
func WithDNS(ctx context.Context, dns DNS) context.Context {
	return context.WithValue(ctx, dnsKey{}, dns)
}

// DNSFrom returns the DNS configuration in ctx from [WithDNS].
func DNSFrom(ctx context.Context) DNS {
	dns, _ := ctx.Value(dnsKey{}).(DNS)
	return dns
}

func migrationNotImplemented() error {
	return fmt.Errorf("network migration with OpenVMM: %w", errdefs.ErrNotImplemented)
}

// Save is part of live migration, which is not supported on OpenVMM hosts.
func (c *Controller) Save(context.Context) (*anypb.Any, error) {
	return nil, migrationNotImplemented()
}

// Import is part of live migration, which is not supported on OpenVMM hosts.
func Import(context.Context, *anypb.Any) (*Controller, error) {
	return nil, migrationNotImplemented()
}

// Patch is part of live migration, which is not supported on OpenVMM hosts.
func (c *Controller) Patch(context.Context, string) error { return migrationNotImplemented() }

// Resume is part of live migration, which is not supported on OpenVMM hosts.
func (c *Controller) Resume(context.Context, *vmmanager.UtilityVM, *guestmanager.Guest) error {
	return migrationNotImplemented()
}

// ResetAfterMigration is part of live migration, which is not supported on
// OpenVMM hosts.
func (c *Controller) ResetAfterMigration(context.Context) error { return migrationNotImplemented() }
