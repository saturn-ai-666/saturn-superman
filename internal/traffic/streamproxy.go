package traffic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"time"
)

// StreamStore keeps bounded raw TCP/UDP flow evidence. It is intentionally
// separate from Store so high-volume datagrams cannot evict HTTP evidence.
type StreamStore struct {
	mu       sync.Mutex
	max      int
	maxBytes int
	next     int
	flows    []StreamFlow
	bytes    int
}

func NewStreamStore(maxFlows, maxBytes int) *StreamStore {
	if maxFlows <= 0 {
		maxFlows = 512
	}
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	return &StreamStore{max: maxFlows, maxBytes: maxBytes}
}

func (s *StreamStore) Add(f StreamFlow) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	f.ID = fmt.Sprintf("stream-%d", s.next)
	f.Chunks = cloneStreamChunks(f.Chunks)
	s.flows = append(s.flows, f)
	s.bytes += streamFlowSize(f)
	s.trimLocked()
	return f.ID
}

func (s *StreamStore) Append(device, id string, c StreamChunk) bool {
	if s == nil {
		return false
	}
	c.Payload, c.Cut = cutStream(c.Payload, c.Cut)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.flows {
		f := &s.flows[i]
		if f.ID != id || f.Device != device {
			continue
		}
		if len(f.Chunks) < StreamChunksMax {
			f.Chunks = append(f.Chunks, c)
			s.bytes += len(c.Payload) + 48
		}
		s.trimLocked()
		return true
	}
	return false
}

func (s *StreamStore) Finish(device, id string, end time.Time, sent, received int64, failed bool, note string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.flows {
		if s.flows[i].ID == id && s.flows[i].Device == device {
			s.flows[i].End, s.flows[i].Sent, s.flows[i].Received = end, sent, received
			s.flows[i].Failed, s.flows[i].Note = failed, note
			return true
		}
	}
	return false
}

func (s *StreamStore) Flows(device string) []StreamFlow {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]StreamFlow, 0, len(s.flows))
	for _, f := range s.flows {
		if device == "" || f.Device == device {
			f.Chunks = cloneStreamChunks(f.Chunks)
			out = append(out, f)
		}
	}
	return out
}

func (s *StreamStore) trimLocked() {
	for len(s.flows) > 1 && (len(s.flows) > s.max || s.bytes > s.maxBytes) {
		s.bytes -= streamFlowSize(s.flows[0])
		s.flows = s.flows[1:]
	}
}

func streamFlowSize(f StreamFlow) int {
	n := len(f.ID) + len(f.Device) + len(f.Destination) + 128
	for _, c := range f.Chunks {
		n += len(c.Payload) + 48
	}
	return n
}

func cloneStreamChunks(in []StreamChunk) []StreamChunk {
	if len(in) == 0 {
		return nil
	}
	out := make([]StreamChunk, len(in))
	for i, c := range in {
		out[i] = c
		out[i].Payload = append([]byte(nil), c.Payload...)
	}
	return out
}

func cutStream(b []byte, cut bool) ([]byte, bool) {
	if len(b) > StreamChunkMax {
		return append([]byte(nil), b[:StreamChunkMax]...), true
	}
	return append([]byte(nil), b...), cut
}

// StreamProxy is a native TCP/UDP forwarder that shares Superman's flow
// evidence and plugin events. It is also the target used by a platform
// transparent adapter: Resolve chooses the original destination recovered by
// that adapter. A fixed target is convenient for tests and reverse routes.
type StreamProxy struct {
	Store   *StreamStore
	Client  func(netip.Addr) (device string, ok bool)
	Resolve func(network, device string, remote netip.AddrPort) (string, error)
	// ResolvePacket is the transparent-adapter form of Resolve. It includes
	// the local listener endpoint so a UDP NAT can distinguish simultaneous
	// phone flows that reuse a source port.
	ResolvePacket func(network, device string, local, remote netip.AddrPort) (string, error)
	Dial          func(context.Context, string, string) (net.Conn, error)
	Plugins       *PluginRegistry
	Events        *EventHub
	// UDPIdleTimeout bounds the lifetime of a quiet UDP conversation. A UDP
	// flow is kept open while either side is active, which matches the
	// message-oriented model used by mitmproxy instead of creating one flow
	// per datagram. Zero uses two minutes.
	UDPIdleTimeout time.Duration

	mu        sync.Mutex
	listeners []io.Closer
	udpMu     sync.Mutex
	udp       map[udpSessionKey]*udpSession
}

type udpSessionKey struct {
	device string
	client netip.AddrPort
	target string
}

type udpSession struct {
	key    udpSessionKey
	conn   *net.UDPConn
	remote *net.UDPAddr
	id     string
	flow   StreamFlow

	mu        sync.Mutex
	last      time.Time
	closed    bool
	closeOnce sync.Once
}

func (p *StreamProxy) resolve(network, device string, remote netip.AddrPort, target string) (string, error) {
	if target != "" {
		return target, nil
	}
	if p.Resolve == nil {
		return "", errors.New("traffic: no transparent destination resolver")
	}
	return p.Resolve(network, device, remote)
}

func (p *StreamProxy) resolvePacket(network, device string, local, remote netip.AddrPort, target string) (string, error) {
	if target != "" {
		return target, nil
	}
	if p.ResolvePacket != nil {
		return p.ResolvePacket(network, device, local, remote)
	}
	return p.resolve(network, device, remote, target)
}

func (p *StreamProxy) dial(ctx context.Context, network, target string) (net.Conn, error) {
	if p.Dial != nil {
		return p.Dial(ctx, network, target)
	}
	var d net.Dialer
	return d.DialContext(ctx, network, target)
}

func (p *StreamProxy) emit(ctx context.Context, e *Event) error {
	if p.Plugins != nil {
		if err := p.Plugins.Emit(ctx, e); err != nil {
			return err
		}
	}
	if p.Events != nil {
		p.Events.Publish(e)
	}
	return nil
}

func (p *StreamProxy) ListenTCP(addr, target string) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	p.listeners = append(p.listeners, ln)
	p.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.handleTCP(c, target)
		}
	}()
	return ln.Addr().String(), nil
}

func (p *StreamProxy) handleTCP(client net.Conn, fixedTarget string) {
	defer client.Close()
	remote, _ := netip.ParseAddrPort(client.RemoteAddr().String())
	device, ok := "", true
	if p.Client != nil {
		device, ok = p.Client(remote.Addr())
	}
	if !ok {
		return
	}
	target, err := p.resolve("tcp", device, remote, fixedTarget)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	up, err := p.dial(ctx, "tcp", target)
	if err != nil {
		return
	}
	defer up.Close()
	flow := StreamFlow{Device: device, Client: remote.Addr(), Start: time.Now(), Network: "tcp", Destination: target}
	id := ""
	if p.Store != nil {
		id = p.Store.Add(flow)
		flow.ID = id
	}
	p.emit(context.Background(), &Event{Kind: EventConnectionStart, Stream: &flow})
	p.emit(context.Background(), &Event{Kind: EventTCPStart, Stream: &flow})
	type result struct {
		n          int64
		err        error
		fromClient bool
	}
	results := make(chan result, 2)
	go func() {
		n, err := p.relayStream(up, client, device, id, true, &flow)
		results <- result{n: n, err: err, fromClient: true}
	}()
	go func() {
		n, err := p.relayStream(client, up, device, id, false, &flow)
		results <- result{n: n, err: err}
	}()
	a := <-results
	if a.fromClient {
		closeWrite(up)
	} else {
		closeWrite(client)
	}
	b := <-results
	if a.err != nil && !errors.Is(a.err, net.ErrClosed) && !errors.Is(a.err, io.EOF) {
		flow.Failed, flow.Note = true, a.err.Error()
		p.emit(context.Background(), &Event{Kind: EventTCPError, Stream: &flow, Err: a.err})
		p.emit(context.Background(), &Event{Kind: EventError, Stream: &flow, Err: a.err})
	}
	if b.err != nil && !errors.Is(b.err, net.ErrClosed) && !errors.Is(b.err, io.EOF) {
		flow.Failed, flow.Note = true, b.err.Error()
		p.emit(context.Background(), &Event{Kind: EventTCPError, Stream: &flow, Err: b.err})
		p.emit(context.Background(), &Event{Kind: EventError, Stream: &flow, Err: b.err})
	}
	flow.End = time.Now()
	if p.Store != nil {
		p.Store.Finish(device, id, flow.End, a.n, b.n, flow.Failed, flow.Note)
	}
	p.emit(context.Background(), &Event{Kind: EventTCPEnd, Stream: &flow})
	p.emit(context.Background(), &Event{Kind: EventConnectionEnd, Stream: &flow})
}

func (p *StreamProxy) relayStream(dst, src net.Conn, device, id string, fromClient bool, flow *StreamFlow) (int64, error) {
	buf := make([]byte, 32<<10)
	var total int64
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			chunk := StreamChunk{At: time.Now(), FromClient: fromClient, Payload: append([]byte(nil), buf[:n]...)}
			stream := StreamFlow{}
			if flow != nil {
				stream = *flow
			}
			event := &Event{Kind: EventTCPMessage, Chunk: &chunk, Stream: &stream}
			if err := p.emit(context.Background(), event); err != nil {
				return total, err
			}
			if !event.Drop {
				written, werr := dst.Write(chunk.Payload)
				if werr != nil {
					return total + int64(written), werr
				}
				total += int64(written)
			}
			if p.Store != nil {
				p.Store.Append(device, id, chunk)
			}
		}
		if rerr != nil {
			return total, rerr
		}
	}
}

// ListenUDP forwards datagrams to target. One bounded flow is kept per
// client/target conversation and remains active while datagrams arrive in
// either direction; an idle timeout closes it so a silent peer cannot leak a
// session forever.
func (p *StreamProxy) ListenUDP(addr, target string) (string, error) {
	return p.ListenUDPWithPacketResolver(addr, target, nil, nil)
}

// ListenUDPWithPacketResolver accepts a platform packet adapter's ancillary
// destination data. Linux uses this for IP_ORIGDSTADDR after iptables
// REDIRECT/TPROXY; other platforms can leave control and resolve nil.
func (p *StreamProxy) ListenUDPWithPacketResolver(addr, target string, control func(string, string, syscall.RawConn) error, resolve func(netip.AddrPort, netip.AddrPort, []byte) (string, error)) (string, error) {
	var lc net.ListenConfig
	lc.Control = control
	pc, err := lc.ListenPacket(context.Background(), "udp", addr)
	if err != nil {
		return "", err
	}
	conn, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return "", errors.New("traffic: UDP packet listener is not a net.UDPConn")
	}
	p.mu.Lock()
	p.listeners = append(p.listeners, conn)
	p.mu.Unlock()
	p.udpMu.Lock()
	if p.udp == nil {
		p.udp = map[udpSessionKey]*udpSession{}
	}
	p.udpMu.Unlock()
	go p.serveUDPWithResolver(conn, target, resolve)
	return conn.LocalAddr().String(), nil
}

func (p *StreamProxy) serveUDP(conn *net.UDPConn, fixedTarget string) {
	p.serveUDPWithResolver(conn, fixedTarget, nil)
}

func (p *StreamProxy) serveUDPWithResolver(conn *net.UDPConn, fixedTarget string, packetResolve func(netip.AddrPort, netip.AddrPort, []byte) (string, error)) {
	buf := make([]byte, 64<<10)
	oob := make([]byte, 512)
	for {
		var n, oobn int
		var remote *net.UDPAddr
		var err error
		if packetResolve != nil {
			n, oobn, _, remote, err = conn.ReadMsgUDP(buf, oob)
		} else {
			n, remote, err = conn.ReadFromUDP(buf)
		}
		if err != nil {
			return
		}
		device, ok := "", true
		if p.Client != nil {
			addr, valid := netip.AddrFromSlice(remote.IP)
			if !valid {
				continue
			}
			device, ok = p.Client(addr)
		}
		if !ok {
			continue
		}
		raddr := remote.AddrPort()
		laddr, _ := netip.ParseAddrPort(conn.LocalAddr().String())
		target := fixedTarget
		if packetResolve != nil {
			target, err = packetResolve(laddr, raddr, oob[:oobn])
		} else {
			target, err = p.resolvePacket("udp", device, laddr, raddr, fixedTarget)
		}
		if err != nil {
			continue
		}
		key := udpSessionKey{device: device, client: raddr, target: target}
		session, err := p.getOrCreateUDPSession(key, remote, target, conn)
		if err != nil {
			continue
		}
		payload := append([]byte(nil), buf[:n]...)
		if err := p.sendUDPDatagram(session, payload); err != nil {
			p.finishUDPSession(session, true, err.Error())
		}
	}
}

func (p *StreamProxy) udpIdleTimeout() time.Duration {
	if p.UDPIdleTimeout > 0 {
		return p.UDPIdleTimeout
	}
	return 2 * time.Minute
}

func (p *StreamProxy) getOrCreateUDPSession(key udpSessionKey, remote *net.UDPAddr, target string, listener *net.UDPConn) (*udpSession, error) {
	p.udpMu.Lock()
	if session := p.udp[key]; session != nil {
		session.mu.Lock()
		closed := session.closed
		session.mu.Unlock()
		p.udpMu.Unlock()
		if !closed {
			return session, nil
		}
		p.udpMu.Lock()
		delete(p.udp, key)
	}
	p.udpMu.Unlock()

	dst, err := net.ResolveUDPAddr("udp", target)
	if err != nil {
		return nil, err
	}
	up, err := net.DialUDP("udp", nil, dst)
	if err != nil {
		return nil, err
	}
	flow := StreamFlow{Device: key.device, Client: key.client.Addr(), Start: time.Now(), Network: "udp", Destination: target}
	session := &udpSession{key: key, conn: up, remote: cloneUDPAddr(remote), flow: flow, last: time.Now()}
	if p.Store != nil {
		session.id = p.Store.Add(flow)
		session.flow.ID = session.id
	}
	p.udpMu.Lock()
	if existing := p.udp[key]; existing != nil {
		p.udpMu.Unlock()
		_ = up.Close()
		return existing, nil
	}
	p.udp[key] = session
	p.udpMu.Unlock()
	p.emit(context.Background(), &Event{Kind: EventConnectionStart, Stream: &session.flow})
	p.emit(context.Background(), &Event{Kind: EventUDPStart, Stream: &session.flow})
	go p.readUDPSession(session, listener)
	return session, nil
}

func cloneUDPAddr(addr *net.UDPAddr) *net.UDPAddr {
	if addr == nil {
		return nil
	}
	return &net.UDPAddr{IP: append(net.IP(nil), addr.IP...), Port: addr.Port, Zone: addr.Zone}
}

func (p *StreamProxy) sendUDPDatagram(session *udpSession, payload []byte) error {
	chunk := StreamChunk{At: time.Now(), FromClient: true, Payload: append([]byte(nil), payload...)}
	session.mu.Lock()
	if session.closed {
		session.mu.Unlock()
		return net.ErrClosed
	}
	session.last = time.Now()
	flow := session.flow
	session.mu.Unlock()
	event := &Event{Kind: EventUDPDatagram, Chunk: &chunk, Stream: &flow}
	if err := p.emit(context.Background(), event); err != nil {
		return err
	}
	if event.Drop {
		return nil
	}
	if _, err := session.conn.Write(chunk.Payload); err != nil {
		return err
	}
	session.mu.Lock()
	session.flow.Sent += int64(len(chunk.Payload))
	session.last = time.Now()
	session.mu.Unlock()
	if p.Store != nil {
		p.Store.Append(session.key.device, session.id, chunk)
	}
	return nil
}

func (p *StreamProxy) readUDPSession(session *udpSession, listener *net.UDPConn) {
	buf := make([]byte, 64<<10)
	for {
		_ = session.conn.SetReadDeadline(time.Now().Add(p.udpIdleTimeout()))
		n, err := session.conn.Read(buf)
		if n > 0 {
			chunk := StreamChunk{At: time.Now(), FromClient: false, Payload: append([]byte(nil), buf[:n]...)}
			session.mu.Lock()
			if session.closed {
				session.mu.Unlock()
				return
			}
			flow := session.flow
			session.mu.Unlock()
			event := &Event{Kind: EventUDPDatagram, Chunk: &chunk, Stream: &flow}
			if err := p.emit(context.Background(), event); err != nil {
				p.finishUDPSession(session, true, err.Error())
				return
			}
			if event.Drop {
				continue
			}
			if _, writeErr := listener.WriteToUDP(chunk.Payload, session.remote); writeErr != nil {
				p.finishUDPSession(session, true, writeErr.Error())
				return
			}
			session.mu.Lock()
			if session.closed {
				session.mu.Unlock()
				return
			}
			session.last = time.Now()
			session.flow.Received += int64(len(chunk.Payload))
			session.mu.Unlock()
			if p.Store != nil {
				p.Store.Append(session.key.device, session.id, chunk)
			}
		}
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				p.finishUDPSession(session, false, "UDP idle timeout")
			} else if !errors.Is(err, net.ErrClosed) {
				p.finishUDPSession(session, true, err.Error())
			} else {
				p.finishUDPSession(session, false, "UDP session closed")
			}
			return
		}
	}
}

func (p *StreamProxy) finishUDPSession(session *udpSession, failed bool, note string) {
	if session == nil {
		return
	}
	session.closeOnce.Do(func() {
		session.mu.Lock()
		session.closed = true
		session.flow.End = time.Now()
		session.flow.Failed = failed
		session.flow.Note = note
		flow := session.flow
		session.mu.Unlock()
		p.udpMu.Lock()
		if p.udp[session.key] == session {
			delete(p.udp, session.key)
		}
		p.udpMu.Unlock()
		_ = session.conn.Close()
		if p.Store != nil {
			p.Store.Finish(session.key.device, session.id, flow.End, flow.Sent, flow.Received, flow.Failed, flow.Note)
		}
		if failed && note != "" {
			p.emit(context.Background(), &Event{Kind: EventUDPError, Stream: &flow, Err: errors.New(note)})
			p.emit(context.Background(), &Event{Kind: EventError, Stream: &flow, Err: errors.New(note)})
		}
		p.emit(context.Background(), &Event{Kind: EventUDPEnd, Stream: &flow})
		p.emit(context.Background(), &Event{Kind: EventConnectionEnd, Stream: &flow})
	})
}

func (p *StreamProxy) Close() {
	p.mu.Lock()
	listeners := append([]io.Closer(nil), p.listeners...)
	p.listeners = nil
	p.mu.Unlock()
	for _, l := range listeners {
		_ = l.Close()
	}
	p.udpMu.Lock()
	sessions := make([]*udpSession, 0, len(p.udp))
	for _, session := range p.udp {
		sessions = append(sessions, session)
	}
	p.udpMu.Unlock()
	for _, session := range sessions {
		p.finishUDPSession(session, false, "UDP session closed")
	}
}
