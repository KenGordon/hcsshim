package network

import (
	"context"
	"reflect"
	"testing"

	hcsschema "github.com/Microsoft/hcsshim/internal/hcs/schema2"
	"github.com/Microsoft/hcsshim/internal/openvmm"
	"github.com/Microsoft/hcsshim/internal/protocol/guestresource"
)

type fakeConsommeVM struct{ nic *openvmm.ConsommeNIC }

func (fakeConsommeVM) AddNIC(context.Context, string, *hcsschema.NetworkAdapter) error    { return nil }
func (fakeConsommeVM) RemoveNIC(context.Context, string, *hcsschema.NetworkAdapter) error { return nil }
func (v fakeConsommeVM) ConsommeNIC() *openvmm.ConsommeNIC                                { return v.nic }

type fakeGuestNetwork struct {
	added, removed []*guestresource.LCOWNetworkAdapter
}

func (g *fakeGuestNetwork) AddNetworkInterface(_ context.Context, a *guestresource.LCOWNetworkAdapter) error {
	g.added = append(g.added, a)
	return nil
}

func (g *fakeGuestNetwork) RemoveNetworkInterface(_ context.Context, a *guestresource.LCOWNetworkAdapter) error {
	g.removed = append(g.removed, a)
	return nil
}

// TestConsommeNICInGuest checks that a pod's network is the VM's Consomme
// NIC, configured in the pod's guest namespace, and that a pod without a
// network gets none.
func TestConsommeNICInGuest(t *testing.T) {
	ctx := context.Background()
	nic, err := openvmm.NewConsommeNIC()
	if err != nil {
		t.Fatal(err)
	}
	vm := fakeConsommeVM{nic: nic}

	g := &fakeGuestNetwork{}
	c := New(&Options{NetworkNamespace: "pod-abc"}, vm, g, nil)
	if err := c.Setup(WithDNS(ctx, DNS{Searches: []string{"example.com"}})); err != nil {
		t.Fatal(err)
	}
	want := &guestresource.LCOWNetworkAdapter{
		NamespaceID:   GuestNamespaceID("pod-abc"),
		ID:            nic.ID,
		MacAddress:    "02-00-0A-00-00-02",
		IPConfigs:     []guestresource.LCOWIPConfig{{IPAddress: "10.0.0.2", PrefixLength: 24}},
		Routes:        []guestresource.LCOWRoute{{DestinationPrefix: "0.0.0.0/0", NextHop: "10.0.0.1"}},
		DNSServerList: "10.0.0.1",
		DNSSuffix:     "example.com",
	}
	if len(g.added) != 1 || !reflect.DeepEqual(g.added[0], want) {
		t.Fatalf("added %+v, want %+v", g.added, want)
	}
	if err := c.Teardown(ctx); err != nil {
		t.Fatal(err)
	}

	// The pod's own name servers replace Consomme's.
	withServers := &fakeGuestNetwork{}
	c = New(&Options{NetworkNamespace: "pod-abc"}, vm, withServers, nil)
	if err := c.Setup(WithDNS(ctx, DNS{Servers: []string{"10.10.10.10", "10.10.10.11"}})); err != nil {
		t.Fatal(err)
	}
	if got := withServers.added[0].DNSServerList; got != "10.10.10.10,10.10.10.11" {
		t.Fatalf("DNSServerList %q", got)
	}
	if err := c.Teardown(ctx); err != nil {
		t.Fatal(err)
	}
	if len(g.removed) != 1 || g.removed[0].ID != nic.ID || g.removed[0].NamespaceID != want.NamespaceID {
		t.Fatalf("removed %+v", g.removed)
	}

	g = &fakeGuestNetwork{}
	c = New(&Options{}, vm, g, nil)
	if err := c.Setup(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Teardown(ctx); err != nil {
		t.Fatal(err)
	}
	if len(g.added)+len(g.removed) != 0 {
		t.Fatalf("pod without a network: added %+v, removed %+v", g.added, g.removed)
	}
}
