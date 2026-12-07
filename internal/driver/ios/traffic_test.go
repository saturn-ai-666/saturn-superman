package ios

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"
	"time"

	goios "github.com/danielpaulus/go-ios/ios"
	"github.com/saturn-ai-666/saturn-superman/internal/driver/android/mdns"
	"github.com/saturn-ai-666/saturn-superman/internal/driver/ios/netmux"
	"howett.net/plist"
)

type trafficAddressSource struct {
	services []mdns.Service
}

func (s *trafficAddressSource) Services() []mdns.Service { return s.services }
func (*trafficAddressSource) Err() error                 { return nil }
func (*trafficAddressSource) Close() error               { return nil }

func TestMuxAddrs(t *testing.T) {
	type props struct {
		SerialNumber   string
		ConnectionType string
		NetworkAddress []byte `plist:",omitempty"`
	}
	type entry struct{ Properties props }
	v4 := []byte{16, 2, 0, 0, 192, 168, 1, 23, 0, 0, 0, 0, 0, 0, 0, 0}
	v6 := make([]byte, 28)
	v6[0], v6[1] = 28, 30
	copy(v6[8:24], netip.MustParseAddr("fd7a:115c:a1e0::5").AsSlice())
	raw, err := plist.Marshal(map[string]any{"DeviceList": []entry{
		{props{SerialNumber: "00008110-AAA", ConnectionType: "USB"}},
		{props{SerialNumber: "00008110-AAA", ConnectionType: "Network", NetworkAddress: v4}},
		{props{SerialNumber: "00008110-AAA", ConnectionType: "Network", NetworkAddress: v6}},
		{props{SerialNumber: "00008110-BBB", ConnectionType: "Network", NetworkAddress: []byte{16, 2, 0, 0, 10, 0, 0, 9, 0, 0, 0, 0, 0, 0, 0, 0}}},
	}}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	got, err := muxAddrs(raw, "00008110-AAA")
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Addr{netip.MustParseAddr("192.168.1.23"), netip.MustParseAddr("fd7a:115c:a1e0::5")}
	if !slices.Equal(got, want) {
		t.Fatalf("addresses %v", got)
	}
	if got, _ := muxAddrs(raw, "00008110-CCC"); len(got) != 0 {
		t.Errorf("a phone not listed has %v", got)
	}
	if _, ok := sockaddrAddr([]byte{16, 2, 0}); ok {
		t.Error("a short sockaddr read")
	}
}

func TestDiscoverTrafficAddrs(t *testing.T) {
	oldWait, oldBrowse, oldPair, oldProbe := trafficAddressWait, browseTrafficAddresses, readTrafficPair, probeTrafficAddress
	trafficAddressWait = 20 * time.Millisecond
	browseTrafficAddresses = func() (netmux.Source, error) {
		return &trafficAddressSource{services: []mdns.Service{
			{Instance: "08:87:c7:2a:8a:db@phone", Addrs: []netip.Addr{netip.MustParseAddr("192.168.1.23")}},
			{Instance: "other@phone", Addrs: []netip.Addr{netip.MustParseAddr("192.168.1.24")}},
		}}, nil
	}
	readTrafficPair = func(string) (goios.PairRecord, error) {
		return goios.PairRecord{HostID: "HOST-1", WiFiMACAddress: "08:87:c7:2a:8a:db"}, nil
	}
	probeTrafficAddress = func(_ context.Context, addr netip.Addr) bool {
		return addr == netip.MustParseAddr("192.168.1.23")
	}
	t.Cleanup(func() {
		trafficAddressWait, browseTrafficAddresses, readTrafficPair, probeTrafficAddress = oldWait, oldBrowse, oldPair, oldProbe
	})

	got, err := discoverTrafficAddrs(context.Background(), "phone-id")
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Addr{netip.MustParseAddr("192.168.1.23")}
	if !slices.Equal(got, want) {
		t.Fatalf("addresses %v, want %v", got, want)
	}
}

func TestDiscoverTrafficAddrsPropagatesPairError(t *testing.T) {
	oldPair := readTrafficPair
	wantErr := errors.New("pair unavailable")
	readTrafficPair = func(string) (goios.PairRecord, error) { return goios.PairRecord{}, wantErr }
	t.Cleanup(func() { readTrafficPair = oldPair })

	if _, err := discoverTrafficAddrs(context.Background(), "phone-id"); !errors.Is(err, wantErr) {
		t.Fatalf("error %v, want %v", err, wantErr)
	}
}
