package traffic

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func TestDivertedIPv4TCPRewriteUpdatesEndpointsAndChecksums(t *testing.T) {
	packet := make([]byte, 20+20+5)
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	packet[8], packet[9] = 64, 6
	copy(packet[12:16], netip.MustParseAddr("192.0.2.10").AsSlice())
	copy(packet[16:20], netip.MustParseAddr("198.51.100.20").AsSlice())
	transport := packet[20:]
	binary.BigEndian.PutUint16(transport[0:2], 45678)
	binary.BigEndian.PutUint16(transport[2:4], 443)
	transport[12] = 0x50
	copy(transport[20:], []byte("hello"))
	p, ok := parseDivertedPacket(packet)
	if !ok || p.protocol != 6 {
		t.Fatalf("parse failed: %+v", p)
	}
	if !rewriteDivertedPacket(packet, p, netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.1"), 45678, 9277) {
		t.Fatal("rewrite failed")
	}
	got, ok := parseDivertedPacket(packet)
	if !ok || got.dst != netip.MustParseAddr("192.0.2.1") || got.dstPort != 9277 {
		t.Fatalf("rewritten packet: %+v", got)
	}
	if binary.BigEndian.Uint16(packet[10:12]) == 0 || binary.BigEndian.Uint16(packet[36:38]) == 0 {
		t.Fatal("checksums were not recalculated")
	}
	if want := internetChecksum(packet[:20]); want != 0 {
		t.Fatalf("invalid IPv4 checksum: %04x", want)
	}
}

func TestDivertedIPv6UDPWithExtensionHeaderRewrite(t *testing.T) {
	packet := make([]byte, 40+8+8)
	packet[0] = 0x60
	binary.BigEndian.PutUint16(packet[4:6], uint16(len(packet)-40))
	packet[6] = 0
	packet[7] = 64
	srcAddr := netip.MustParseAddr("2001:db8::10")
	dstAddr := netip.MustParseAddr("2001:db8::20")
	src := srcAddr.As16()
	dst := dstAddr.As16()
	copy(packet[8:24], src[:])
	copy(packet[24:40], dst[:])
	packet[40] = 17
	packet[41] = 0
	transport := packet[48:]
	binary.BigEndian.PutUint16(transport[0:2], 12345)
	binary.BigEndian.PutUint16(transport[2:4], 443)
	binary.BigEndian.PutUint16(transport[4:6], uint16(len(transport)))
	copy(transport[8:], []byte("payload"))
	p, ok := parseDivertedPacket(packet)
	if !ok || p.transportOff != 48 {
		t.Fatalf("parse extension header failed: %+v", p)
	}
	if !rewriteDivertedPacket(packet, p, srcAddr, netip.MustParseAddr("2001:db8::1"), 12345, 9277) {
		t.Fatal("rewrite failed")
	}
	got, ok := parseDivertedPacket(packet)
	if !ok || got.dst != netip.MustParseAddr("2001:db8::1") || got.dstPort != 9277 {
		t.Fatalf("rewritten IPv6 packet: %+v", got)
	}
	if binary.BigEndian.Uint16(packet[54:56]) == 0 {
		t.Fatal("IPv6 UDP checksum was not recalculated")
	}
}
