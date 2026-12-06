//go:build windows

package traffic

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/one-api/godivert"
)

const defaultWinDivertFilter = "!impostor and !loopback and (ip or ipv6) and (tcp or udp)"

// WinDivertTransparent is the Windows packet interception adapter. It is
// optional and requires an elevated process because WinDivert installs and
// opens a kernel driver. The adapter is intentionally narrow: only packets
// whose endpoint is accepted by Device are redirected.
type WinDivertTransparent struct {
	options                            WinDivertTransparentOptions
	divert                             *godivert.Divert
	tcp                                *Proxy
	udp                                *StreamProxy
	h3                                 *HTTP3Proxy
	tcpAt                              string
	udpAt                              string
	h3At                               string
	tcpPort                            uint16
	udpPort                            uint16
	h3Port                             uint16
	local                              netip.Addr
	table                              *divertFlowTable
	setTCPClient, setTransparentClient bool

	mu     sync.RWMutex
	closed atomic.Bool
	stats  WinDivertStats
	done   chan struct{}
	close  sync.Once
}

type divertFlowKey struct {
	protocol byte
	client   netip.AddrPort
	target   netip.AddrPort
}

type divertReverseKey struct {
	protocol  byte
	client    netip.AddrPort
	localPort uint16
}

type divertFlow struct {
	device    string
	protocol  byte
	client    netip.AddrPort
	target    netip.AddrPort
	localPort uint16
	lastSeen  time.Time
}

type divertFlowTable struct {
	mu       sync.Mutex
	ttl      time.Duration
	outbound map[divertFlowKey]*divertFlow
	reverse  map[divertReverseKey]*divertFlow
}

func newDivertFlowTable(ttl time.Duration) *divertFlowTable {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &divertFlowTable{ttl: ttl, outbound: map[divertFlowKey]*divertFlow{}, reverse: map[divertReverseKey]*divertFlow{}}
}

func (t *divertFlowTable) sweepLocked(now time.Time) {
	for k, f := range t.outbound {
		if now.Sub(f.lastSeen) <= t.ttl {
			continue
		}
		delete(t.outbound, k)
		rk := divertReverseKey{protocol: f.protocol, client: f.client, localPort: f.localPort}
		if t.reverse[rk] == f {
			delete(t.reverse, rk)
		}
	}
}

func (t *divertFlowTable) ensure(protocol byte, device string, client, target netip.AddrPort, localPort uint16, now time.Time) *divertFlow {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sweepLocked(now)
	key := divertFlowKey{protocol: protocol, client: client, target: target}
	if f := t.outbound[key]; f != nil {
		f.lastSeen = now
		return f
	}
	f := &divertFlow{device: device, protocol: protocol, client: client, target: target, localPort: localPort, lastSeen: now}
	t.outbound[key] = f
	t.reverse[divertReverseKey{protocol: protocol, client: client, localPort: localPort}] = f
	return f
}

func (t *divertFlowTable) reverseLookup(protocol byte, client netip.AddrPort, localPort uint16, now time.Time) *divertFlow {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sweepLocked(now)
	f := t.reverse[divertReverseKey{protocol: protocol, client: client, localPort: localPort}]
	if f != nil {
		f.lastSeen = now
	}
	return f
}

// StartWinDivertTransparent opens local protocol listeners and the WinDivert
// network-layer handle. It returns before the receive loop begins processing
// packets. Call Close to remove the adapter and listeners.
func StartWinDivertTransparent(options WinDivertTransparentOptions) (*WinDivertTransparent, error) {
	if !options.LocalIP.IsValid() || options.LocalIP.IsUnspecified() || options.LocalIP.IsLoopback() {
		return nil, errors.New("traffic: WinDivert LocalIP must be a non-loopback local address")
	}
	if options.Device == nil {
		return nil, errors.New("traffic: WinDivert Device resolver is required")
	}
	if options.TCP == nil && options.UDP == nil && options.HTTP3 == nil {
		return nil, errors.New("traffic: WinDivert needs a TCP proxy or UDP stream proxy")
	}
	options.LocalIP = options.LocalIP.Unmap()
	local := options.LocalIP
	a := &WinDivertTransparent{options: options, local: local, tcp: options.TCP, udp: options.UDP, h3: options.HTTP3, table: newDivertFlowTable(options.FlowTTL), done: make(chan struct{})}

	if a.tcp != nil {
		if a.tcp.Client == nil {
			a.tcp.Client = func(addr netip.Addr, _ bool) (string, bool) { return options.Device(addr) }
			a.setTCPClient = true
		}
		if a.tcp.TransparentClient == nil {
			a.tcp.TransparentClient = options.Device
			a.setTransparentClient = true
		}
		at := options.TCPAddress
		if at == "" {
			at = net.JoinHostPort(local.String(), "0")
		}
		var err error
		a.tcpAt, err = a.tcp.ListenTransparentTCPWithResolver(at, a.resolveTCP)
		if err != nil {
			return nil, fmt.Errorf("traffic: WinDivert TCP listener: %w", err)
		}
		if _, port, err := net.SplitHostPort(a.tcpAt); err != nil {
			a.closeListeners()
			return nil, fmt.Errorf("traffic: WinDivert TCP listener address: %w", err)
		} else {
			a.tcpPort = parsePort(port)
		}
	}
	if a.h3 != nil {
		a.h3.Client = func(addr netip.Addr) (string, bool) { return options.Device(addr) }
		var err error
		a.h3At, err = a.h3.ListenAndServe(net.JoinHostPort(local.String(), "0"))
		if err != nil {
			a.closeListeners()
			return nil, fmt.Errorf("traffic: WinDivert HTTP/3 listener: %w", err)
		}
		if _, port, err := net.SplitHostPort(a.h3At); err != nil {
			a.closeListeners()
			return nil, fmt.Errorf("traffic: WinDivert HTTP/3 listener address: %w", err)
		} else {
			a.h3Port = parsePort(port)
		}
	}
	if a.udp != nil {
		a.udp.Client = options.Device
		a.udp.ResolvePacket = a.resolveUDP
		at := options.UDPAddress
		if at == "" {
			at = net.JoinHostPort(local.String(), "0")
		}
		var err error
		a.udpAt, err = a.udp.ListenUDP(at, "")
		if err != nil {
			a.closeListeners()
			return nil, fmt.Errorf("traffic: WinDivert UDP listener: %w", err)
		}
		if _, port, err := net.SplitHostPort(a.udpAt); err != nil {
			a.closeListeners()
			return nil, fmt.Errorf("traffic: WinDivert UDP listener address: %w", err)
		} else {
			a.udpPort = parsePort(port)
		}
	}

	filter := strings.TrimSpace(options.Filter)
	if filter == "" {
		filter = defaultWinDivertFilter
	}
	d, err := godivert.New(filter, godivert.LayerNetwork, options.Priority, 0)
	if err != nil {
		a.closeListeners()
		return nil, fmt.Errorf("traffic: open WinDivert: %w (run Superman elevated and allow the bundled driver)", err)
	}
	a.divert = d
	go a.receiveLoop()
	return a, nil
}

func parsePort(s string) uint16 {
	var n uint64
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + uint64(r-'0')
		if n > 65535 {
			return 0
		}
	}
	return uint16(n)
}

func (a *WinDivertTransparent) resolveTCP(local, remote netip.AddrPort) (string, error) {
	f := a.table.reverseLookup(6, normalizeAddrPort(remote), local.Port(), time.Now())
	if f == nil {
		return "", fmt.Errorf("traffic: no original TCP destination for %s", remote)
	}
	return f.target.String(), nil
}

func (a *WinDivertTransparent) resolveUDP(_ string, _ string, local, remote netip.AddrPort) (string, error) {
	f := a.table.reverseLookup(17, normalizeAddrPort(remote), local.Port(), time.Now())
	if f == nil {
		return "", fmt.Errorf("traffic: no original UDP destination for %s", remote)
	}
	return f.target.String(), nil
}

func normalizeAddrPort(ap netip.AddrPort) netip.AddrPort {
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

func (a *WinDivertTransparent) receiveLoop() {
	defer close(a.done)
	buffer := make([]byte, 0x10000)
	var address godivert.Address
	for !a.closed.Load() {
		n, err := a.divert.Recv(buffer, &address)
		if err != nil {
			if !a.closed.Load() {
				a.incErrors()
			}
			return
		}
		if n == 0 {
			continue
		}
		a.incPackets()
		packet := buffer[:n]
		if !a.redirect(packet) {
			a.incIgnored()
		}
		// Packets reinjected by this handle must be marked impostor or the
		// !impostor filter can observe its own redirected copy again. This is
		// especially important for the local listener's response leg.
		address.SetImpostor(true)
		if _, err := a.divert.Send(packet, &address); err != nil && !a.closed.Load() {
			a.incErrors()
		}
	}
}

func (a *WinDivertTransparent) redirect(packet []byte) bool {
	p, ok := parseDivertedPacket(packet)
	if !ok || (p.version == 4) != a.local.Is4() {
		return false
	}
	now := time.Now()
	protocol := p.protocol
	localPort := a.tcpPort
	if protocol == 17 {
		if p.src == a.local && p.srcPort == a.h3Port && a.h3Port != 0 {
			localPort = a.h3Port
		} else if p.dstPort == 443 && a.h3Port != 0 {
			localPort = a.h3Port
		} else {
			localPort = a.udpPort
		}
	}
	if localPort == 0 {
		return false
	}

	// A packet emitted by the local transparent listener is the reverse leg:
	// restore its source from LocalIP:listenerPort to the original server.
	if p.src == a.local && p.srcPort == localPort {
		_, ok := a.options.Device(p.dst)
		if !ok {
			return false
		}
		f := a.table.reverseLookup(protocol, netip.AddrPortFrom(p.dst.Unmap(), p.dstPort), localPort, now)
		if f == nil || f.target.Addr().Is4() != a.local.Is4() {
			return false
		}
		if !rewriteDivertedPacket(packet, p, f.target.Addr(), p.dst.Unmap(), f.target.Port(), f.client.Port()) {
			return false
		}
		if protocol == 6 {
			a.mu.Lock()
			a.stats.RestoredTCP++
			a.mu.Unlock()
		} else {
			a.mu.Lock()
			a.stats.RestoredUDP++
			a.mu.Unlock()
		}
		return true
	}

	// Redirect only a packet whose source is one of the accepted phones. A
	// locally generated upstream connection therefore cannot be re-captured.
	device, ok := a.options.Device(p.src)
	if !ok || p.dst == a.local || p.dst.IsLoopback() {
		return false
	}
	client := netip.AddrPortFrom(p.src.Unmap(), p.srcPort)
	target := netip.AddrPortFrom(p.dst.Unmap(), p.dstPort)
	a.table.ensure(protocol, device, client, target, localPort, now)
	if !rewriteDivertedPacket(packet, p, p.src, a.local, client.Port(), localPort) {
		return false
	}
	if protocol == 6 {
		a.mu.Lock()
		a.stats.RedirectedTCP++
		a.mu.Unlock()
	} else {
		a.mu.Lock()
		a.stats.RedirectedUDP++
		a.mu.Unlock()
	}
	return true
}

func (a *WinDivertTransparent) incPackets() { a.mu.Lock(); a.stats.Packets++; a.mu.Unlock() }
func (a *WinDivertTransparent) incIgnored() { a.mu.Lock(); a.stats.Ignored++; a.mu.Unlock() }
func (a *WinDivertTransparent) incErrors()  { a.mu.Lock(); a.stats.Errors++; a.mu.Unlock() }

// Stats returns a point-in-time copy of packet adapter counters.
func (a *WinDivertTransparent) Stats() WinDivertStats {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.stats
}

// ListenerAddresses returns the local TCP, UDP and HTTP/3 endpoints owned by
// the adapter. Empty entries mean that protocol was not configured.
func (a *WinDivertTransparent) ListenerAddresses() (tcp, udp, http3 string) {
	if a == nil {
		return "", "", ""
	}
	return a.tcpAt, a.udpAt, a.h3At
}

func (a *WinDivertTransparent) closeListeners() {
	if a.tcp != nil && a.tcpAt != "" {
		if a.setTransparentClient {
			a.tcp.TransparentClient = nil
		}
		if a.setTCPClient {
			a.tcp.Client = nil
		}
		a.tcp.Stop(a.tcpAt)
	}
	if a.udp != nil && a.udpAt != "" {
		// StreamProxy owns the UDP socket and currently exposes a whole-proxy
		// close. The adapter is the owner of this optional transparent proxy.
		a.udp.Close()
	}
	if a.h3 != nil {
		_ = a.h3.Close()
	}
}

// Close stops packet interception and the two local transparent listeners.
func (a *WinDivertTransparent) Close() error {
	if a == nil {
		return nil
	}
	a.close.Do(func() {
		a.closed.Store(true)
		if a.divert != nil {
			_ = a.divert.Close()
		}
		a.closeListeners()
		<-a.done
	})
	return nil
}

func winDivertTransparentAvailable() bool { return true }

func StartTransparent(options WinDivertTransparentOptions) (TransparentAdapter, error) {
	return StartWinDivertTransparent(options)
}
