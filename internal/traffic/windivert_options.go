package traffic

import (
	"net/netip"
	"time"
)

// WinDivertTransparentOptions configures the optional Windows packet adapter.
// It is deliberately separate from Gateway's normal Wi-Fi HTTP proxy: the
// adapter receives raw packets, remembers their original destination, and
// redirects them into the protocol-aware listeners.
//
// LocalIP must be an address assigned to this computer and reachable by the
// phone. Device identifies a phone by its source address. Both callbacks are
// required so Superman never becomes an accidental open proxy for unrelated
// desktop traffic.
type WinDivertTransparentOptions struct {
	LocalIP netip.Addr
	Device  func(netip.Addr) (device string, ok bool)

	TCP   *Proxy
	UDP   *StreamProxy
	HTTP3 *HTTP3Proxy

	// TCPAddress and UDPAddress default to LocalIP:0 on packet adapters that
	// can redirect to dynamically selected listeners. macOS PF rules need
	// stable explicit addresses for all redirected protocols.
	TCPAddress   string
	UDPAddress   string
	HTTP3Address string
	Filter       string
	Priority     int16

	// FlowTTL bounds the in-memory original-destination table. Zero uses five
	// minutes, which is long enough for mobile keep-alive flows while still
	// allowing stale NAT entries to disappear.
	FlowTTL time.Duration
}

// WinDivertStats are adapter counters suitable for the live traffic panel.
type WinDivertStats struct {
	Packets       uint64
	RedirectedTCP uint64
	RedirectedUDP uint64
	RestoredTCP   uint64
	RestoredUDP   uint64
	Ignored       uint64
	Errors        uint64
}
