package ios

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"time"

	goios "github.com/danielpaulus/go-ios/ios"
	"github.com/saturn-ai-666/saturn-superman/internal/driver"
	"github.com/saturn-ai-666/saturn-superman/internal/driver/android/mdns"
	"github.com/saturn-ai-666/saturn-superman/internal/driver/ios/netmux"
	"howett.net/plist"
)

var trafficAddressWait = 3 * time.Second

// PhoneAddrs implements driver.NetAddresser for Superman's traffic capture
// (docs/notes/traffic-capture.md): the address usbmuxd lists an iPhone
// on Wi-Fi at (its NetworkAddress), which go-ios's list leaves out. If
// macOS lists the phone on USB only, it finds the address in Bonjour using
// this computer's pair record and confirms Lockdown answers there.
func (p *Provider) PhoneAddrs(ctx context.Context, id string) ([]netip.Addr, error) {
	raw, err := readMuxList()
	if err != nil {
		return nil, fmt.Errorf("usbmuxd: %w", err)
	}
	addrs, err := muxAddrs(raw, id)
	if err != nil || len(addrs) > 0 {
		return addrs, err
	}
	return discoverTrafficAddrs(ctx, id)
}

var _ driver.NetAddresser = (*Provider)(nil)

// readMuxList is usbmuxd's device list, as it sent it. Tests replace it.
var readMuxList = func() ([]byte, error) {
	c, err := goios.NewUsbMuxConnectionSimple()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if err := c.Send(goios.NewReadDevices()); err != nil {
		return nil, err
	}
	m, err := c.ReadMessage()
	if err != nil {
		return nil, err
	}
	return m.Payload, nil
}

var browseTrafficAddresses = func() (netmux.Source, error) {
	return mdns.Browse([]string{netmux.ServiceType}, mdns.Options{})
}

var readTrafficPair = goios.ReadPairRecord

var probeTrafficAddress = func(ctx context.Context, addr netip.Addr) bool {
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", netip.AddrPortFrom(addr, netmux.LockdownPort).String())
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func discoverTrafficAddrs(ctx context.Context, id string) ([]netip.Addr, error) {
	pair, err := readTrafficPair(id)
	if err != nil {
		return nil, fmt.Errorf("usbmuxd pair record: %w", err)
	}
	source, err := browseTrafficAddresses()
	if err != nil {
		return nil, fmt.Errorf("Bonjour: %w", err)
	}
	defer source.Close()

	deadline := time.NewTimer(trafficAddressWait)
	defer deadline.Stop()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		var candidates []netip.Addr
		for _, service := range source.Services() {
			if netmux.Match(service, map[string]netmux.PairInfo{id: {HostID: pair.HostID, WiFiMAC: pair.WiFiMACAddress}}) != id {
				continue
			}
			for _, addr := range service.Addrs {
				if addr.Is4() && mdns.Usable(addr) && !slices.Contains(candidates, addr) {
					candidates = append(candidates, addr)
				}
			}
		}
		var reachable []netip.Addr
		for _, addr := range candidates {
			if probeTrafficAddress(ctx, addr) {
				reachable = append(reachable, addr)
			}
		}
		if len(reachable) > 0 {
			return reachable, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, nil
		case <-ticker.C:
		}
	}
}

// muxAddrs reads a phone's network addresses from usbmuxd's device list.
func muxAddrs(raw []byte, udid string) ([]netip.Addr, error) {
	var list struct {
		DeviceList []struct {
			Properties struct {
				SerialNumber   string
				ConnectionType string
				NetworkAddress []byte
			}
		}
	}
	if _, err := plist.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("usbmuxd: the device list: %w", err)
	}
	var out []netip.Addr
	for _, e := range list.DeviceList {
		pr := e.Properties
		if pr.SerialNumber != udid || pr.ConnectionType != "Network" {
			continue
		}
		if a, ok := sockaddrAddr(pr.NetworkAddress); ok && !containsAddr(out, a) {
			out = append(out, a)
		}
	}
	return out, nil
}

// sockaddrAddr reads a BSD sockaddr as usbmuxd sends it: length, family,
// then the port and the address. Only IPv4 (AF_INET, 2) and IPv6
// (AF_INET6, 30 on Apple's systems, 10 on Linux, 23 on Windows).
func sockaddrAddr(b []byte) (netip.Addr, bool) {
	if len(b) < 8 {
		return netip.Addr{}, false
	}
	switch b[1] {
	case 2:
		a := netip.AddrFrom4([4]byte(b[4:8]))
		return a, a.IsValid() && !a.IsUnspecified()
	case 30, 10, 23:
		if len(b) < 24 {
			return netip.Addr{}, false
		}
		a := netip.AddrFrom16([16]byte(b[8:24]))
		return a, !a.IsUnspecified() && !a.IsLinkLocalUnicast()
	}
	return netip.Addr{}, false
}

func containsAddr(list []netip.Addr, a netip.Addr) bool {
	for _, x := range list {
		if x == a {
			return true
		}
	}
	return false
}
