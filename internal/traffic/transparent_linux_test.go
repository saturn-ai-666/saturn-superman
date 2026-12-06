//go:build linux

package traffic

import (
	"encoding/binary"
	"net/netip"
	"testing"

	"golang.org/x/sys/unix"
)

func TestParseLinuxSockaddrIPv6(t *testing.T) {
	var raw [28]byte
	binary.LittleEndian.PutUint16(raw[0:2], unix.AF_INET6)
	binary.BigEndian.PutUint16(raw[2:4], 443)
	addr := netip.MustParseAddr("2001:db8::42").As16()
	copy(raw[8:24], addr[:])
	got, err := parseLinuxSockaddr(raw[:])
	if err != nil {
		t.Fatal(err)
	}
	want := netip.MustParseAddrPort("[2001:db8::42]:443")
	if got != want {
		t.Fatalf("address = %s, want %s", got, want)
	}
}
