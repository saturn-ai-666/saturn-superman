package traffic

import (
	"encoding/binary"
	"net/netip"
)

// divertedPacket is the small, byte-order independent view used by the
// Windows transparent adapter.  We intentionally do not use a Go overlay for
// packet headers here: WinDivert packets are network-order bytes and an
// overlay makes IPv4/IPv6 address and checksum rewrites easy to get wrong on
// little-endian Windows.
type divertedPacket struct {
	version       byte
	protocol      byte
	transportOff  int
	srcOffset     int
	dstOffset     int
	srcPortOffset int
	dstPortOffset int
	checksumOff   int
	src           netip.Addr
	dst           netip.Addr
	srcPort       uint16
	dstPort       uint16
}

func parseDivertedPacket(b []byte) (divertedPacket, bool) {
	var p divertedPacket
	if len(b) < 20 {
		return p, false
	}
	switch b[0] >> 4 {
	case 4:
		ihl := int(b[0]&0x0f) * 4
		if ihl < 20 || len(b) < ihl {
			return p, false
		}
		p.version, p.protocol = 4, b[9]
		p.transportOff, p.srcOffset, p.dstOffset = ihl, 12, 16
		p.src = netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
		p.dst = netip.AddrFrom4([4]byte{b[16], b[17], b[18], b[19]})
	case 6:
		if len(b) < 40 {
			return p, false
		}
		p.version, p.protocol = 6, b[6]
		p.transportOff, p.srcOffset, p.dstOffset = 40, 8, 24
		var src, dst [16]byte
		copy(src[:], b[8:24])
		copy(dst[:], b[24:40])
		var ok bool
		p.src, ok = netip.AddrFromSlice(src[:])
		if !ok {
			return p, false
		}
		p.dst, ok = netip.AddrFromSlice(dst[:])
		if !ok {
			return p, false
		}
		var err bool
		p.transportOff, p.protocol, err = ipv6TransportOffset(b, p.transportOff, p.protocol)
		if err {
			return p, false
		}
	default:
		return p, false
	}
	if p.protocol != 6 && p.protocol != 17 {
		return p, false
	}
	if len(b) < p.transportOff+8 {
		return p, false
	}
	p.srcPortOffset, p.dstPortOffset = p.transportOff, p.transportOff+2
	p.srcPort = binary.BigEndian.Uint16(b[p.srcPortOffset : p.srcPortOffset+2])
	p.dstPort = binary.BigEndian.Uint16(b[p.dstPortOffset : p.dstPortOffset+2])
	if p.protocol == 6 {
		if len(b) < p.transportOff+20 {
			return p, false
		}
		dataOffset := int(b[p.transportOff+12]>>4) * 4
		if dataOffset < 20 || len(b) < p.transportOff+dataOffset {
			return p, false
		}
		p.checksumOff = p.transportOff + 16
	} else {
		p.checksumOff = p.transportOff + 6
	}
	return p, true
}

// ipv6TransportOffset walks the extension headers that are legal before TCP
// or UDP.  ESP is encrypted and has no parseable next-header chain, so a
// packet containing it is deliberately left untouched by the adapter.
func ipv6TransportOffset(b []byte, off int, next byte) (int, byte, bool) {
	for i := 0; i < 16; i++ {
		switch next {
		case 6, 17:
			return off, next, false
		case 0, 43, 60: // Hop-by-hop, routing, destination options.
			if len(b) < off+2 {
				return 0, 0, true
			}
			n := b[off]
			length := (int(b[off+1]) + 1) * 8
			if length < 8 || len(b) < off+length {
				return 0, 0, true
			}
			off, next = off+length, n
		case 44: // Fragment. Non-first fragments have no ports.
			if len(b) < off+8 {
				return 0, 0, true
			}
			fragment := binary.BigEndian.Uint16(b[off+2:off+4]) >> 3
			if fragment != 0 {
				return 0, 0, true
			}
			n := b[off]
			off, next = off+8, n
		case 51: // Authentication header.
			if len(b) < off+2 {
				return 0, 0, true
			}
			n := b[off]
			length := (int(b[off+1]) + 2) * 4
			if length < 12 || len(b) < off+length {
				return 0, 0, true
			}
			off, next = off+length, n
		default:
			return 0, 0, true
		}
	}
	return 0, 0, true
}

func rewriteDivertedPacket(b []byte, p divertedPacket, src, dst netip.Addr, srcPort, dstPort uint16) bool {
	if p.version == 4 {
		if !src.Is4() || !dst.Is4() {
			return false
		}
		s4, d4 := src.As4(), dst.As4()
		copy(b[p.srcOffset:p.srcOffset+4], s4[:])
		copy(b[p.dstOffset:p.dstOffset+4], d4[:])
	} else {
		if src.Is4() || dst.Is4() {
			return false
		}
		s16, d16 := src.As16(), dst.As16()
		copy(b[p.srcOffset:p.srcOffset+16], s16[:])
		copy(b[p.dstOffset:p.dstOffset+16], d16[:])
	}
	binary.BigEndian.PutUint16(b[p.srcPortOffset:p.srcPortOffset+2], srcPort)
	binary.BigEndian.PutUint16(b[p.dstPortOffset:p.dstPortOffset+2], dstPort)
	recalculateDivertedChecksums(b, p)
	return true
}

func recalculateDivertedChecksums(b []byte, p divertedPacket) {
	if p.version == 4 {
		ihl := p.transportOff
		binary.BigEndian.PutUint16(b[10:12], 0)
		binary.BigEndian.PutUint16(b[10:12], internetChecksum(b[:ihl]))
	}
	old := binary.BigEndian.Uint16(b[p.checksumOff : p.checksumOff+2])
	if p.protocol == 17 && old == 0 && p.version == 4 {
		// Zero is the legal "checksum disabled" value for IPv4 UDP.
		return
	}
	binary.BigEndian.PutUint16(b[p.checksumOff:p.checksumOff+2], 0)
	payload := b[p.transportOff:]
	var pseudo []byte
	if p.version == 4 {
		pseudo = make([]byte, 12)
		copy(pseudo[0:4], b[12:16])
		copy(pseudo[4:8], b[16:20])
		pseudo[9] = p.protocol
		binary.BigEndian.PutUint16(pseudo[10:12], uint16(len(payload)))
	} else {
		pseudo = make([]byte, 40)
		copy(pseudo[0:16], b[8:24])
		copy(pseudo[16:32], b[24:40])
		binary.BigEndian.PutUint32(pseudo[32:36], uint32(len(payload)))
		pseudo[39] = p.protocol
	}
	checksum := internetChecksumAppend(pseudo, payload)
	if checksum == 0 && p.protocol == 17 && p.version == 6 {
		checksum = 0xffff
	}
	binary.BigEndian.PutUint16(b[p.checksumOff:p.checksumOff+2], checksum)
}

func internetChecksum(b []byte) uint16 { return internetChecksumAppend(nil, b) }

func internetChecksumAppend(a, b []byte) uint16 {
	var sum uint32
	add := func(data []byte) {
		for len(data) >= 2 {
			sum += uint32(binary.BigEndian.Uint16(data[:2]))
			data = data[2:]
		}
		if len(data) == 1 {
			sum += uint32(data[0]) << 8
		}
	}
	add(a)
	add(b)
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}
