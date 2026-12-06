package traffic

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"
)

func (p *Proxy) serveTransparent(c net.Conn, at string, resolve func(netip.AddrPort, netip.AddrPort) (string, error)) {
	p.serveTransparentConn(c, at, func(_ net.Conn, local, remote netip.AddrPort) (string, error) {
		return resolve(local, remote)
	})
}

func (p *Proxy) serveTransparentConn(c net.Conn, at string, resolve func(net.Conn, netip.AddrPort, netip.AddrPort) (string, error)) {
	remote := c.RemoteAddr().String()
	peer, err := netip.ParseAddrPort(remote)
	if err != nil {
		return
	}
	local, err := netip.ParseAddrPort(c.LocalAddr().String())
	if err != nil {
		return
	}
	cx, ok := p.take(peer.Addr(), false)
	if !ok {
		p.refusedLog("not a phone Superman captures now", peer.Addr())
		return
	}
	target, err := resolve(c, local, peer)
	if err != nil || target == "" {
		p.recordTransparentError(cx, target, "transparent destination: "+shortErrOr(err, "empty destination"))
		return
	}
	if p.isSelf(target) {
		p.recordTransparentError(cx, target, "transparent destination is Superman's listener")
		return
	}
	br := bufio.NewReader(&idleConn{Conn: c, idle: p.idle()})
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	if first[0] != 0x16 {
		p.serveTransparentHTTP(br, c, cx, target)
		return
	}
	p.serveTransparentTLS(br, c, cx, target)
	_ = at // listener address is retained by the connection registry
}

func (p *Proxy) serveTransparentHTTP(br *bufio.Reader, w net.Conn, cx conn, target string) {
	lim := &headerLimit{r: br, n: -1}
	req, err := readRequest(br, lim)
	if err != nil {
		p.recordTransparentError(cx, target, "plain HTTP request: "+shortErr(err))
		return
	}
	if req.URL.Scheme == "" {
		req.URL.Scheme = "http"
	}
	if req.URL.Host == "" {
		if req.Host != "" {
			req.URL.Host = req.Host
		} else {
			req.URL.Host = target
		}
	}
	_ = p.forward(w, br, req, cx, "", false)
}

func (p *Proxy) serveTransparentTLS(br *bufio.Reader, client net.Conn, cx conn, target string) {
	start := p.now()
	gen := p.gen(cx.device)
	keep := p.Record == nil || p.Record(cx.device)
	server := tls.Server(&helloConn{Conn: client, r: br}, &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"h2", "http/1.1"},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			name := strings.TrimSuffix(hello.ServerName, ".")
			if name == "" {
				name = hostOnly(target)
			}
			return p.CA.Leaf(name)
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	err := server.HandshakeContext(ctx)
	cancel()
	if err != nil {
		p.keep(keep, gen, Request{Device: cx.device, Client: cx.client, Start: start, End: time.Now(), Method: "TLS", Protocol: "TLS", URL: "https://" + target, Host: hostOnly(target), Failed: true, Note: "transparent TLS handshake: " + shortErr(err)}, Bodies{})
		return
	}
	state := server.ConnectionState()
	cx.tls = &state
	port := "443"
	if _, candidate, splitErr := net.SplitHostPort(target); splitErr == nil {
		port = candidate
	}
	name := state.ServerName
	if name == "" {
		name = hostOnly(target)
	}
	upstream := net.JoinHostPort(name, port)
	if state.NegotiatedProtocol == "h2" {
		p.serveHTTP2(server, cx, upstream)
		return
	}
	lim := &headerLimit{r: server, n: -1}
	br2 := bufio.NewReader(lim)
	for {
		req, readErr := readRequest(br2, lim)
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) && !isTimeout(readErr) {
				p.recordTransparentError(cx, upstream, "transparent TLS HTTP: "+shortErr(readErr))
			}
			return
		}
		if h := hostOnly(req.Host); h != "" && p.blocked(cx.device, h) {
			p.blockVia(hostOnly(target), h)
		}
		if !p.forward(server, br2, req, cx, upstream, true) {
			return
		}
	}
}

func (p *Proxy) recordTransparentError(cx conn, target, note string) {
	if p.Store == nil {
		return
	}
	start := p.now()
	gen := p.gen(cx.device)
	keep := p.Record == nil || p.Record(cx.device)
	p.keep(keep, gen, Request{Device: cx.device, Client: cx.client, Start: start, End: time.Now(), Method: "TCP", Protocol: "TCP", URL: "tcp://" + target, Host: hostOnly(target), Failed: true, Note: note}, Bodies{})
}

func shortErrOr(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	return err.Error()
}
