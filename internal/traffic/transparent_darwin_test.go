//go:build darwin

package traffic

import (
	"net/netip"
	"testing"
)

func TestParsePFStateIPv4(t *testing.T) {
	state := "all tcp 192.168.1.13:57474 -> 23.205.82.58:443 ESTABLISHED:ESTABLISHED\n"
	got, err := parsePFState("tcp", netip.MustParseAddrPort("192.168.1.13:57474"), state)
	if err != nil {
		t.Fatal(err)
	}
	if got != "23.205.82.58:443" {
		t.Fatalf("destination = %q, want %q", got, "23.205.82.58:443")
	}
}

func TestParsePFStateIPv6(t *testing.T) {
	state := "all udp 2a01:e35::733[58505] -> 2606:4700:30::681f:4ad0[443] 0:0\n"
	got, err := parsePFState("udp", netip.MustParseAddrPort("[2a01:e35::733]:58505"), state)
	if err != nil {
		t.Fatal(err)
	}
	if got != "[2606:4700:30::681f:4ad0]:443" {
		t.Fatalf("destination = %q, want %q", got, "[2606:4700:30::681f:4ad0]:443")
	}
}
