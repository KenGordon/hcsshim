package network

import (
	"net"
	"os"
	"reflect"
	"runtime"
	"testing"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"

	"github.com/Microsoft/hcsshim/internal/protocol/guestresource"
)

// TestTapForInterface sets up a CNI-like interface in a new network
// namespace and checks what Setup does with it on the host: the adapter it
// describes to GCS, and a tap joined to the interface by redirects.
func TestTapForInterface(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	orig, err := netns.Get()
	if err != nil {
		t.Fatal(err)
	}
	defer orig.Close()
	ns, err := netns.New()
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close()
	defer netns.Set(orig) //nolint:errcheck

	h, err := netlink.NewHandleAt(ns)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	la := netlink.NewLinkAttrs()
	la.Name = "eth0"
	la.HardwareAddr = net.HardwareAddr{0x02, 0, 0, 0, 0, 0x01}
	if err := h.LinkAdd(&netlink.Veth{LinkAttrs: la, PeerName: "peer0"}); err != nil {
		t.Fatal(err)
	}
	link, err := h.LinkByName("eth0")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.LinkSetUp(link); err != nil {
		t.Fatal(err)
	}
	addr, _ := netlink.ParseAddr("10.1.0.2/24")
	if err := h.AddrAdd(link, addr); err != nil {
		t.Fatal(err)
	}
	if err := h.RouteAdd(&netlink.Route{LinkIndex: link.Attrs().Index, Gw: net.ParseIP("10.1.0.1")}); err != nil {
		t.Fatal(err)
	}

	got, err := lcowAdapter(h, link, DNS{Servers: []string{"10.0.0.10"}, Searches: []string{"a.example", "b.example"}})
	if err != nil {
		t.Fatal(err)
	}
	want := &guestresource.LCOWNetworkAdapter{
		MacAddress:    "02-00-00-00-00-01",
		DNSServerList: "10.0.0.10",
		DNSSuffix:     "a.example,b.example",
		IPConfigs:     []guestresource.LCOWIPConfig{{IPAddress: "10.1.0.2", PrefixLength: 24}},
		Routes:        []guestresource.LCOWRoute{{DestinationPrefix: "0.0.0.0/0", NextHop: "10.1.0.1"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("adapter = %+v, want %+v", got, want)
	}

	tapFile, err := openTapIn(ns, tapPrefix+"0")
	if err != nil {
		t.Fatal(err)
	}
	defer tapFile.Close()
	if err := joinTap(h, link, tapPrefix+"0"); err != nil {
		t.Fatal(err)
	}
	tap, err := h.LinkByName(tapPrefix + "0")
	if err != nil {
		t.Fatal(err)
	}
	if tap.Attrs().MTU != link.Attrs().MTU || tap.Attrs().Flags&net.FlagUp == 0 {
		t.Errorf("tap MTU %d, flags %v: want MTU %d and up", tap.Attrs().MTU, tap.Attrs().Flags, link.Attrs().MTU)
	}
	for _, p := range [][2]netlink.Link{{link, tap}, {tap, link}} {
		filters, err := h.FilterList(p[0], netlink.MakeHandle(0xffff, 0))
		if err != nil {
			t.Fatal(err)
		}
		if len(filters) != 1 {
			t.Fatalf("%s: %d filters, want 1", p[0].Attrs().Name, len(filters))
		}
		u32, ok := filters[0].(*netlink.U32)
		if !ok || len(u32.Actions) != 1 {
			t.Fatalf("%s: filter %+v, want a u32 filter with one action", p[0].Attrs().Name, filters[0])
		}
		m, ok := u32.Actions[0].(*netlink.MirredAction)
		if !ok || m.MirredAction != netlink.TCA_EGRESS_REDIR || m.Ifindex != p[1].Attrs().Index {
			t.Errorf("%s: action %+v, want a redirect to %s", p[0].Attrs().Name, u32.Actions[0], p[1].Attrs().Name)
		}
	}
}
