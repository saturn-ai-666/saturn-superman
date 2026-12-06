//go:build linux

package traffic

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// LinuxTransparent is the Linux REDIRECT/TPROXY adapter. It owns local
// protocol listeners and reads the original destination from the redirected
// socket (SO_ORIGINAL_DST) or UDP ancillary data (IP_ORIGDSTADDR). Firewall
// rules are intentionally managed by the operator, so Superman never changes
// a host's routing policy without an explicit administrator action.
type LinuxTransparent struct {
	tcp                *Proxy
	udp                *StreamProxy
	h3                 *HTTP3Proxy
	tcpAt, udpAt, h3At string
	closeOnce          sync.Once
	oldTCPClient       func(netip.Addr) (string, bool)
	oldUDPClient       func(netip.Addr) (string, bool)
	oldH3Client        func(netip.Addr) (string, bool)
}

func StartTransparent(options WinDivertTransparentOptions) (TransparentAdapter, error) {
	if !options.LocalIP.IsValid() || options.LocalIP.IsUnspecified() || options.LocalIP.IsLoopback() {
		return nil, errors.New("traffic: Linux transparent LocalIP must be a non-loopback local address")
	}
	if options.Device == nil {
		return nil, errors.New("traffic: Linux transparent Device resolver is required")
	}
	if options.TCP == nil && options.UDP == nil && options.HTTP3 == nil {
		return nil, errors.New("traffic: Linux transparent needs a TCP proxy or UDP stream proxy")
	}
	a := &LinuxTransparent{tcp: options.TCP, udp: options.UDP, h3: options.HTTP3}
	local := options.LocalIP.Unmap()
	if a.tcp != nil {
		a.oldTCPClient = a.tcp.TransparentClient
		a.tcp.TransparentClient = options.Device
		at := options.TCPAddress
		if at == "" {
			at = net.JoinHostPort(local.String(), "0")
		}
		var err error
		a.tcpAt, err = a.tcp.ListenTransparentTCPWithConnResolver(at, func(conn net.Conn, _, _ netip.AddrPort) (string, error) {
			return linuxOriginalDestination(conn)
		})
		if err != nil {
			a.Close()
			return nil, fmt.Errorf("traffic: Linux transparent TCP listener: %w", err)
		}
	}
	if a.h3 != nil {
		var err error
		a.oldH3Client = a.h3.Client
		a.h3.Client = func(addr netip.Addr) (string, bool) { return options.Device(addr) }
		at := options.HTTP3Address
		if at == "" {
			at = net.JoinHostPort(local.String(), "0")
		}
		a.h3At, err = a.h3.ListenAndServe(at)
		if err != nil {
			a.Close()
			return nil, fmt.Errorf("traffic: Linux transparent HTTP/3 listener: %w", err)
		}
	}
	if a.udp != nil {
		a.oldUDPClient = a.udp.Client
		a.udp.Client = options.Device
		at := options.UDPAddress
		if at == "" {
			at = net.JoinHostPort(local.String(), "0")
		}
		var err error
		a.udpAt, err = a.udp.ListenUDPWithPacketResolver(at, "", linuxUDPControl, func(_ netip.AddrPort, _ netip.AddrPort, oob []byte) (string, error) {
			return linuxOriginalUDPDestination(oob)
		})
		if err != nil {
			a.Close()
			return nil, fmt.Errorf("traffic: Linux transparent UDP listener: %w", err)
		}
	}
	return a, nil
}

func linuxOriginalDestination(conn net.Conn) (string, error) {
	tcp, ok := conn.(*net.TCPConn)
	if !ok {
		return "", errors.New("traffic: Linux transparent connection is not TCP")
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return "", err
	}
	var destination netip.AddrPort
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		var storage [128]byte
		length := uint32(len(storage))
		levels := []uintptr{uintptr(unix.SOL_IP), uintptr(unix.SOL_IPV6)}
		for _, level := range levels {
			length = uint32(len(storage))
			_, _, errno := unix.Syscall6(unix.SYS_GETSOCKOPT, fd, level, uintptr(unix.SO_ORIGINAL_DST), uintptr(unsafe.Pointer(&storage[0])), uintptr(unsafe.Pointer(&length)), 0)
			if errno == 0 {
				destination, controlErr = parseLinuxSockaddr(storage[:length])
				if controlErr == nil && destination.IsValid() {
					return
				}
				continue
			}
			controlErr = errno
		}
	}); err != nil {
		return "", err
	}
	if controlErr != nil {
		return "", fmt.Errorf("SO_ORIGINAL_DST: %w", controlErr)
	}
	if !destination.IsValid() {
		return "", errors.New("SO_ORIGINAL_DST returned an invalid address")
	}
	return destination.String(), nil
}

func parseLinuxSockaddr(storage []byte) (netip.AddrPort, error) {
	if len(storage) < 8 {
		return netip.AddrPort{}, errors.New("short sockaddr")
	}
	family := binary.LittleEndian.Uint16(storage[:2])
	port := binary.BigEndian.Uint16(storage[2:4])
	switch family {
	case unix.AF_INET:
		if len(storage) < 8 {
			return netip.AddrPort{}, errors.New("short IPv4 sockaddr")
		}
		var addr [4]byte
		copy(addr[:], storage[4:8])
		return netip.AddrPortFrom(netip.AddrFrom4(addr), port), nil
	case unix.AF_INET6:
		if len(storage) < 24 {
			return netip.AddrPort{}, errors.New("short IPv6 sockaddr")
		}
		var addr [16]byte
		copy(addr[:], storage[8:24])
		return netip.AddrPortFrom(netip.AddrFrom16(addr), port), nil
	default:
		return netip.AddrPort{}, fmt.Errorf("unsupported sockaddr family %d", family)
	}
}

func linuxUDPControl(_ string, _ string, raw syscall.RawConn) error {
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		if err := unix.SetsockoptInt(int(fd), unix.SOL_IP, unix.IP_RECVORIGDSTADDR, 1); err != nil {
			controlErr = err
			return
		}
		// IPv6 listeners may also receive IPv6 original-destination cmsgs.
		_ = unix.SetsockoptInt(int(fd), unix.SOL_IPV6, unix.IPV6_RECVORIGDSTADDR, 1)
	}); err != nil {
		return err
	}
	return controlErr
}

func linuxOriginalUDPDestination(oob []byte) (string, error) {
	messages, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return "", err
	}
	for i := range messages {
		sa, parseErr := unix.ParseOrigDstAddr(&messages[i])
		if parseErr != nil {
			continue
		}
		if addr := unixSockaddrAddrPort(sa); addr.IsValid() {
			return addr.String(), nil
		}
	}
	return "", errors.New("IP_ORIGDSTADDR was not present")
}

func unixSockaddrAddrPort(sa unix.Sockaddr) netip.AddrPort {
	switch value := sa.(type) {
	case *unix.SockaddrInet4:
		return netip.AddrPortFrom(netip.AddrFrom4(value.Addr), uint16(value.Port))
	case *unix.SockaddrInet6:
		return netip.AddrPortFrom(netip.AddrFrom16(value.Addr), uint16(value.Port))
	default:
		return netip.AddrPort{}
	}
}

func (a *LinuxTransparent) ListenerAddresses() (tcp, udp, h3 string) {
	if a == nil {
		return "", "", ""
	}
	return a.tcpAt, a.udpAt, a.h3At
}

func (a *LinuxTransparent) Close() error {
	if a == nil {
		return nil
	}
	a.closeOnce.Do(func() {
		if a.tcp != nil && a.tcpAt != "" {
			a.tcp.Stop(a.tcpAt)
		}
		if a.udp != nil {
			a.udp.Close()
		}
		if a.h3 != nil {
			_ = a.h3.Close()
		}
		if a.tcp != nil {
			a.tcp.TransparentClient = a.oldTCPClient
		}
		if a.udp != nil {
			a.udp.Client = a.oldUDPClient
		}
		if a.h3 != nil {
			a.h3.Client = a.oldH3Client
		}
	})
	return nil
}

var _ TransparentAdapter = (*LinuxTransparent)(nil)
