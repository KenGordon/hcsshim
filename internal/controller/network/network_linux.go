package network

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/Microsoft/go-winio/pkg/guid"
	"github.com/containerd/errdefs"
	"github.com/containerd/log"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/Microsoft/hcsshim/internal/gcs"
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

// tapNICManager hot-adds tap-backed NICs to the Utility VM.
// Implemented by vmmanager.UtilityVM on Linux hosts.
type tapNICManager interface {
	AddTapNIC(ctx context.Context, nicID, mac string, tap *os.File) error
}

// tapPrefix names the tap devices the controller creates in a pod's network
// namespace: tapPrefix + the index of the interface it carries.
const tapPrefix = "lcowtap"

// Controller sets up a pod's network on a Linux host, where the pod's
// network namespace is a Linux network namespace that CRI has set up with
// CNI. Each CNI interface in it (normally a veth) is carried into the
// utility VM the way Kata Containers does it: a tap device in the same
// namespace, joined to the interface by tc redirects in both directions, backs
// a VMBus NIC with the interface's MAC address, and GCS configures the
// interface's addresses and routes on that NIC in the guest's network
// namespace for the pod.
//
// A pod without a network namespace (host network) gets no NICs.
type Controller struct {
	mu sync.Mutex
	// namespaceID is the path of the pod's network namespace, or "".
	namespaceID string
	netState    State
	nics        []nic

	vmNetwork    vmNetworkManager
	guestNetwork guestNetwork
}

// nic is a NIC added for one interface in the pod's network namespace.
type nic struct {
	id    string
	link  string // the CNI interface
	tap   string
	guest bool // added to the guest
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
// On Windows hosts it comes from the HNS endpoint; on Linux hosts, from the
// resolv.conf CRI generated for the pod.
func WithDNS(ctx context.Context, dns DNS) context.Context {
	return context.WithValue(ctx, dnsKey{}, dns)
}

// DNSFrom returns the DNS configuration in ctx from [WithDNS].
func DNSFrom(ctx context.Context) DNS {
	dns, _ := ctx.Value(dnsKey{}).(DNS)
	return dns
}

// Setup adds a NIC to the VM and the guest for each interface in the pod's
// network namespace. The pod's DNS configuration comes from [WithDNS].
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
	tapNICs, ok := c.vmNetwork.(tapNICManager)
	if !ok {
		return fmt.Errorf("tap NICs: %w", errdefs.ErrNotImplemented)
	}
	dns := DNSFrom(ctx)

	ns, err := netns.GetFromPath(c.namespaceID)
	if err != nil {
		return fmt.Errorf("open network namespace %s: %w", c.namespaceID, err)
	}
	defer ns.Close()
	h, err := netlink.NewHandleAt(ns)
	if err != nil {
		return fmt.Errorf("netlink in %s: %w", c.namespaceID, err)
	}
	defer h.Close()

	links, err := h.LinkList()
	if err != nil {
		return fmt.Errorf("list links in %s: %w", c.namespaceID, err)
	}
	guestNS := GuestNamespaceID(c.namespaceID)
	for _, link := range links {
		attrs := link.Attrs()
		if attrs.Flags&net.FlagLoopback != 0 || link.Type() == "tuntap" || len(attrs.HardwareAddr) != 6 {
			continue
		}
		adapter, err := lcowAdapter(h, link, dns)
		if err != nil {
			return err
		}
		nicGUID, err := guid.NewV4()
		if err != nil {
			return err
		}
		n := nic{id: nicGUID.String(), link: attrs.Name, tap: fmt.Sprintf("%s%d", tapPrefix, len(c.nics))}
		ctx := log.WithLogger(ctx, log.G(ctx).WithField("nic", n.id).WithField("link", n.link).WithField("tap", n.tap))

		tap, err := openTapIn(ns, n.tap)
		if err != nil {
			return fmt.Errorf("create tap %s in %s: %w", n.tap, c.namespaceID, err)
		}
		c.nics = append(c.nics, n)
		err = func() error {
			defer tap.Close()
			if err := joinTap(h, link, n.tap); err != nil {
				return err
			}
			return tapNICs.AddTapNIC(ctx, n.id, adapter.MacAddress, tap)
		}()
		if err != nil {
			return fmt.Errorf("add NIC for %s: %w", n.link, err)
		}
		log.G(ctx).Debug("added NIC to VM")

		adapter.NamespaceID = guestNS
		adapter.ID = n.id
		if err := c.guestNetwork.AddNetworkInterface(ctx, adapter); err != nil {
			return fmt.Errorf("add NIC %s for %s to guest: %w", n.id, n.link, err)
		}
		c.nics[len(c.nics)-1].guest = true
		log.G(ctx).WithField("adapter", fmt.Sprintf("%+v", *adapter)).Info("added NIC to guest")
	}
	if len(c.nics) == 0 {
		return fmt.Errorf("no network interface in %s", c.namespaceID)
	}
	c.netState = StateConfigured
	return nil
}

// lcowAdapter describes link to GCS: its MAC address, addresses (without
// IPv6 link-local ones), the routes through it that have a gateway, and the
// pod's DNS configuration.
func lcowAdapter(h *netlink.Handle, link netlink.Link, dns DNS) (*guestresource.LCOWNetworkAdapter, error) {
	a := &guestresource.LCOWNetworkAdapter{
		MacAddress:    strings.ToUpper(strings.ReplaceAll(link.Attrs().HardwareAddr.String(), ":", "-")),
		DNSServerList: strings.Join(dns.Servers, ","),
		DNSSuffix:     strings.Join(dns.Searches, ","),
	}
	addrs, err := h.AddrList(link, netlink.FAMILY_ALL)
	if err != nil {
		return nil, fmt.Errorf("list addresses of %s: %w", link.Attrs().Name, err)
	}
	for _, addr := range addrs {
		if addr.IP.IsLinkLocalUnicast() {
			continue
		}
		ones, _ := addr.Mask.Size()
		a.IPConfigs = append(a.IPConfigs, guestresource.LCOWIPConfig{IPAddress: addr.IP.String(), PrefixLength: uint8(ones)})
	}
	routes, err := h.RouteList(link, netlink.FAMILY_ALL)
	if err != nil {
		return nil, fmt.Errorf("list routes of %s: %w", link.Attrs().Name, err)
	}
	for _, r := range routes {
		if r.Gw == nil {
			continue
		}
		dst := "0.0.0.0/0"
		if r.Gw.To4() == nil {
			dst = "::/0"
		}
		if r.Dst != nil {
			dst = r.Dst.String()
		}
		a.Routes = append(a.Routes, guestresource.LCOWRoute{DestinationPrefix: dst, NextHop: r.Gw.String(), Metric: uint16(r.Priority)})
	}
	return a, nil
}

// openTapIn creates the tap device name in network namespace ns, opened the
// way OpenVMM's tap backend requires (IFF_TAP|IFF_NO_PI|IFF_VNET_HDR).
func openTapIn(ns netns.NsHandle, name string) (*os.File, error) {
	type result struct {
		f   *os.File
		err error
	}
	ch := make(chan result, 1)
	// A goroutine of its own: if the thread's network namespace cannot be
	// restored, the goroutine exits still locked and the thread is discarded.
	go func() {
		runtime.LockOSThread()
		orig, err := netns.Get()
		if err != nil {
			ch <- result{err: err}
			return
		}
		defer orig.Close()
		if err := netns.Set(ns); err != nil {
			ch <- result{err: err}
			return
		}
		f, err := openTap(name)
		if rerr := netns.Set(orig); rerr != nil {
			if f != nil {
				f.Close()
			}
			ch <- result{err: fmt.Errorf("restore network namespace: %w", rerr)}
			return
		}
		runtime.UnlockOSThread()
		ch <- result{f, err}
	}()
	r := <-ch
	return r.f, r.err
}

func openTap(name string) (*os.File, error) {
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	ifr, err := unix.NewIfreq(name)
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	ifr.SetUint16(unix.IFF_TAP | unix.IFF_NO_PI | unix.IFF_VNET_HDR)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, ifr); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("TUNSETIFF: %w", err)
	}
	return os.NewFile(uintptr(fd), "/dev/net/tun"), nil
}

// joinTap brings the tap up with link's MTU and redirects everything that
// arrives on either device to the other.
func joinTap(h *netlink.Handle, link netlink.Link, tapName string) error {
	tap, err := h.LinkByName(tapName)
	if err != nil {
		return err
	}
	if err := h.LinkSetMTU(tap, link.Attrs().MTU); err != nil {
		return fmt.Errorf("set %s MTU: %w", tapName, err)
	}
	if err := h.LinkSetUp(tap); err != nil {
		return fmt.Errorf("set %s up: %w", tapName, err)
	}
	if err := redirect(h, link, tap); err != nil {
		return err
	}
	return redirect(h, tap, link)
}

func redirect(h *netlink.Handle, from, to netlink.Link) error {
	idx := from.Attrs().Index
	qdisc := &netlink.Ingress{QdiscAttrs: netlink.QdiscAttrs{
		LinkIndex: idx,
		Handle:    netlink.MakeHandle(0xffff, 0),
		Parent:    netlink.HANDLE_INGRESS,
	}}
	if err := h.QdiscAdd(qdisc); err != nil && !errors.Is(err, unix.EEXIST) {
		return fmt.Errorf("add ingress qdisc to %s: %w", from.Attrs().Name, err)
	}
	filter := &netlink.U32{
		FilterAttrs: netlink.FilterAttrs{
			LinkIndex: idx,
			Parent:    netlink.MakeHandle(0xffff, 0),
			Priority:  1,
			Protocol:  unix.ETH_P_ALL,
		},
		Actions: []netlink.Action{&netlink.MirredAction{
			ActionAttrs:  netlink.ActionAttrs{Action: netlink.TC_ACT_STOLEN},
			MirredAction: netlink.TCA_EGRESS_REDIR,
			Ifindex:      to.Attrs().Index,
		}},
	}
	if err := h.FilterAdd(filter); err != nil {
		return fmt.Errorf("redirect %s to %s: %w", from.Attrs().Name, to.Attrs().Name, err)
	}
	return nil
}

// Teardown removes the pod's NICs from the guest and the taps and redirects
// from the pod's network namespace. It is best effort: by the time it runs,
// CRI may have removed the namespace and the VM may be gone. OpenVMM cannot
// hot-remove the NICs; they go away with the VM.
func (c *Controller) Teardown(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.netState == StateTornDown {
		return nil
	}
	guestNS := GuestNamespaceID(c.namespaceID)
	for _, n := range c.nics {
		if !n.guest {
			continue
		}
		err := c.guestNetwork.RemoveNetworkInterface(ctx, &guestresource.LCOWNetworkAdapter{NamespaceID: guestNS, ID: n.id})
		if err != nil && !errors.Is(err, gcs.ErrBridgeClosed) && !errors.Is(err, guestmanager.ErrGuestConnectionUnavailable) {
			log.G(ctx).WithError(err).WithField("nic", n.id).Warn("remove NIC from guest")
		}
	}
	if len(c.nics) > 0 {
		c.removeTaps(ctx)
	}
	c.nics = nil
	c.netState = StateTornDown
	return nil
}

func (c *Controller) removeTaps(ctx context.Context) {
	ns, err := netns.GetFromPath(c.namespaceID)
	if err != nil {
		log.G(ctx).WithError(err).Debug("network namespace gone; nothing to clean up")
		return
	}
	defer ns.Close()
	h, err := netlink.NewHandleAt(ns)
	if err != nil {
		log.G(ctx).WithError(err).Warn("netlink in pod network namespace")
		return
	}
	defer h.Close()
	for _, n := range c.nics {
		if link, err := h.LinkByName(n.link); err == nil {
			_ = h.QdiscDel(&netlink.Ingress{QdiscAttrs: netlink.QdiscAttrs{
				LinkIndex: link.Attrs().Index,
				Handle:    netlink.MakeHandle(0xffff, 0),
				Parent:    netlink.HANDLE_INGRESS,
			}})
		}
		if tap, err := h.LinkByName(n.tap); err == nil {
			if err := h.LinkDel(tap); err != nil {
				log.G(ctx).WithError(err).WithField("tap", n.tap).Warn("delete tap")
			}
		}
	}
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
