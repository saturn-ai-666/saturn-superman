//go:build darwin

package traffic

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// DarwinTransparent is the macOS PF adapter. PF rdr rules send redirected
// sockets to Superman; this adapter only resolves the original destination
// from pfctl state and never changes the host firewall by itself.
//
// mitmproxy uses the same safe fallback instead of DIOCNATLOOK because Apple
// has changed the PF userspace structures across macOS releases.
type DarwinTransparent struct {
	tcp       *Proxy
	udp       *StreamProxy
	h3        *HTTP3Proxy
	tcpAt     string
	udpAt     string
	h3At      string
	oldTCP    func(netip.Addr) (string, bool)
	oldUDP    func(netip.Addr) (string, bool)
	oldH3     func(netip.Addr) (string, bool)
	pf        *pfStateResolver
	closeOnce sync.Once
}

func StartTransparent(options WinDivertTransparentOptions) (TransparentAdapter, error) {
	if !options.LocalIP.IsValid() || options.LocalIP.IsUnspecified() || options.LocalIP.IsLoopback() {
		return nil, errors.New("traffic: macOS transparent LocalIP must be a non-loopback local address")
	}
	if options.Device == nil {
		return nil, errors.New("traffic: macOS transparent Device resolver is required")
	}
	if options.TCP == nil && options.UDP == nil && options.HTTP3 == nil {
		return nil, errors.New("traffic: macOS transparent needs a TCP proxy or UDP stream proxy")
	}

	a := &DarwinTransparent{tcp: options.TCP, udp: options.UDP, h3: options.HTTP3, pf: &pfStateResolver{command: []string{"sudo", "-n", "/sbin/pfctl", "-s", "state"}}}
	if a.tcp != nil {
		a.oldTCP = a.tcp.TransparentClient
		a.tcp.TransparentClient = options.Device
		at := options.TCPAddress
		if at == "" {
			return nil, errors.New("traffic: macOS transparent TCPAddress is required so PF rdr rules can target a stable port")
		}
		var err error
		a.tcpAt, err = a.tcp.ListenTransparentTCPWithResolver(at, func(local, remote netip.AddrPort) (string, error) {
			return a.pf.lookup(context.Background(), "tcp", local, remote)
		})
		if err != nil {
			a.Close()
			return nil, fmt.Errorf("traffic: macOS transparent TCP listener: %w", err)
		}
	}
	if a.h3 != nil {
		if options.HTTP3Address == "" {
			a.Close()
			return nil, errors.New("traffic: macOS transparent HTTP3Address is required so PF rdr rules can target a stable port")
		}
		var err error
		a.oldH3 = a.h3.Client
		a.h3.Client = func(addr netip.Addr) (string, bool) { return options.Device(addr) }
		a.h3At, err = a.h3.ListenAndServe(options.HTTP3Address)
		if err != nil {
			a.Close()
			return nil, fmt.Errorf("traffic: macOS transparent HTTP/3 listener: %w", err)
		}
	}
	if a.udp != nil {
		if options.UDPAddress == "" {
			a.Close()
			return nil, errors.New("traffic: macOS transparent UDPAddress is required so PF rdr rules can target a stable port")
		}
		a.oldUDP = a.udp.Client
		a.udp.Client = options.Device
		a.udp.ResolvePacket = func(network, device string, local, remote netip.AddrPort) (string, error) {
			return a.pf.lookup(context.Background(), network, local, remote)
		}
		var err error
		a.udpAt, err = a.udp.ListenUDP(options.UDPAddress, "")
		if err != nil {
			a.Close()
			return nil, fmt.Errorf("traffic: macOS transparent UDP listener: %w", err)
		}
	}
	return a, nil
}

func (a *DarwinTransparent) ListenerAddresses() (tcp, udp, h3 string) {
	if a == nil {
		return "", "", ""
	}
	return a.tcpAt, a.udpAt, a.h3At
}

func (a *DarwinTransparent) Close() error {
	if a == nil {
		return nil
	}
	a.closeOnce.Do(func() {
		if a.tcp != nil {
			if a.tcpAt != "" {
				a.tcp.Stop(a.tcpAt)
			}
			a.tcp.TransparentClient = a.oldTCP
		}
		if a.udp != nil {
			a.udp.Close()
			a.udp.Client = a.oldUDP
			a.udp.ResolvePacket = nil
		}
		if a.h3 != nil {
			_ = a.h3.Close()
			a.h3.Client = a.oldH3
		}
	})
	return nil
}

type pfStateResolver struct {
	mu      sync.Mutex
	command []string
	text    string
	at      time.Time
	window  time.Duration
}

func (r *pfStateResolver) lookup(ctx context.Context, network string, local, remote netip.AddrPort) (string, error) {
	if r == nil {
		return "", errors.New("traffic: macOS PF resolver is nil")
	}
	text, err := r.snapshot(ctx)
	if err != nil {
		return "", err
	}
	return parsePFState(network, remote, text)
}

func (r *pfStateResolver) snapshot(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.window <= 0 {
		r.window = 200 * time.Millisecond
	}
	if r.text != "" && time.Since(r.at) < r.window {
		return r.text, nil
	}
	if len(r.command) == 0 {
		return "", errors.New("traffic: macOS PF command is empty")
	}
	cmd := exec.CommandContext(ctx, r.command[0], r.command[1:]...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(out))
		if message == "" {
			message = err.Error()
		}
		if strings.Contains(strings.ToLower(message), "password is required") {
			return "", errors.New("traffic: macOS PF lookup requires passwordless sudo for pfctl -s state")
		}
		return "", fmt.Errorf("traffic: pfctl state: %s", message)
	}
	r.text, r.at = string(out), time.Now()
	return r.text, nil
}

func parsePFState(network string, remote netip.AddrPort, state string) (string, error) {
	want := remote.String()
	if remote.Addr().Is6() {
		want = remote.Addr().String() + "[" + fmt.Sprint(remote.Port()) + "]"
	}
	for _, line := range strings.Split(state, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(strings.ToLower(line), strings.ToLower(network)) {
			continue
		}
		fields := strings.Fields(line)
		arrow := -1
		for i, field := range fields {
			if field == "->" {
				arrow = i
				break
			}
		}
		if arrow < 1 || arrow+1 >= len(fields) {
			continue
		}
		matched := false
		for _, field := range fields[1:arrow] {
			if normalizePFEndpoint(field) == want || normalizePFEndpoint(field) == remote.String() {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		target, ok := parsePFEndpoint(fields[arrow+1])
		if ok && target.IsValid() {
			return target.String(), nil
		}
	}
	return "", fmt.Errorf("traffic: PF state has no original %s destination for %s", network, remote)
}

func normalizePFEndpoint(value string) string {
	value = strings.Trim(value, "()[]")
	if ap, ok := parsePFEndpoint(value); ok {
		if ap.Addr().Is6() {
			return ap.Addr().String() + "[" + fmt.Sprint(ap.Port()) + "]"
		}
		return ap.String()
	}
	return value
}

func parsePFEndpoint(value string) (netip.AddrPort, bool) {
	value = strings.Trim(value, "()")
	if ap, err := netip.ParseAddrPort(value); err == nil {
		return ap, true
	}
	if i := strings.LastIndex(value, "["); i > 0 && strings.HasSuffix(value, "]") {
		portText := strings.TrimSuffix(value[i+1:], "]")
		var port uint64
		if _, err := fmt.Sscan(portText, &port); err == nil && port <= 65535 {
			if addr, err := netip.ParseAddr(value[:i]); err == nil {
				return netip.AddrPortFrom(addr, uint16(port)), true
			}
		}
	}
	return netip.AddrPort{}, false
}

var _ TransparentAdapter = (*DarwinTransparent)(nil)
