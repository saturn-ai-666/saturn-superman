package traffic

import (
	"fmt"
	"runtime"
)

// TransparentSupport describes the host-side capability required to route a
// phone's original TCP/UDP destination into StreamProxy and HTTP3Proxy. The
// forwarding engines are platform-neutral; installing routes and recovering
// the original destination are deliberately delegated to a privileged host
// adapter (for example WinDivert/Wintun on Windows or a TUN/WireGuard mode on
// Linux/macOS).
type TransparentSupport struct {
	GOOS              string
	NeedsPrivilegedOS bool
	TCPUDPForwarder   bool
	HTTP3Endpoint     bool
	OriginalDestHook  bool
	Message           string
}

// TransparentAdapter is the small lifecycle surface shared by host packet
// adapters. The protocol engines remain platform-neutral; each OS adapter
// only supplies original-destination recovery and packet redirection.
type TransparentAdapter interface {
	Close() error
	ListenerAddresses() (tcp, udp, http3 string)
}

func CurrentTransparentSupport() TransparentSupport {
	s := TransparentSupport{GOOS: runtime.GOOS, TCPUDPForwarder: true, HTTP3Endpoint: true}
	s.NeedsPrivilegedOS = runtime.GOOS == "windows" || runtime.GOOS == "linux" || runtime.GOOS == "darwin"
	s.OriginalDestHook = winDivertTransparentAvailable() || runtime.GOOS == "linux" || runtime.GOOS == "darwin"
	if s.OriginalDestHook {
		if runtime.GOOS == "linux" {
			s.Message = "Linux transparent TCP/UDP interception is available through REDIRECT/TPROXY original-destination sockets; configure firewall rules and run with the required privileges."
		} else if runtime.GOOS == "darwin" {
			s.Message = "macOS transparent TCP/UDP interception is available through PF state lookup; configure PF rdr rules and passwordless sudo pfctl access."
		} else {
			s.Message = "WinDivert transparent TCP/UDP interception is available; configure a local interface address and phone-address resolver, then run elevated."
		}
	} else {
		s.Message = "StreamProxy/HTTP3Proxy are ready; install a host TUN/WireGuard or packet interception adapter to feed original destinations."
	}
	return s
}

// ValidateTransparentResolver makes a transparent configuration fail loudly
// instead of silently falling back to a fixed destination.
func ValidateTransparentResolver(p *StreamProxy) error {
	if p == nil {
		return fmt.Errorf("traffic: nil transparent stream proxy")
	}
	if p.Resolve == nil {
		return fmt.Errorf("traffic: transparent destination resolver is not configured")
	}
	return nil
}
