package traffic

import (
	"bufio"
	"bytes"
	"compress/flate"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/http2"
)

// Proxy is the HTTP proxy a phone sends its web requests through while an
// agent's task runs. Plain HTTP it passes on and keeps. HTTPS arrives as
// CONNECT: the proxy answers the TLS handshake with a certificate its CA
// signs for the host, reads the requests inside and passes them on over a
// new TLS connection that checks the server's own certificate. A phone
// that does not trust the CA, or an app that pins its certificate, refuses
// the handshake; the proxy then passes that host's connections through
// untouched for a while, as a tunnel it lists as not decrypted.
//
// It speaks HTTP/1.1 to the phone (it offers only http/1.1 in the
// handshake), and proxies WebSocket upgrades with bounded frame capture.
//
// It connects to no address on this computer (loopback, its own
// interfaces), and none that is unspecified, link-local (cloud metadata at
// 169.254.169.254 included) or multicast, whatever name led there: it
// checks the address it actually dials, so a name that resolves to such an
// address is refused too.
//
// It takes connections only from the addresses Client accepts, and serves
// the CA's certificate to them at CertPath, for the person to install, and
// a proxy auto-config file at PACPath. ListenSetup listens for those two
// files only, never proxying.
//
// Hosts Blocked names are never decrypted: their connections pass through
// as tunnels kept only as their host, marked blocked. The CONNECT host,
// the server name in the TLS handshake (SNI) and the Host of each request
// inside are all checked: an app that looks names up itself connects to an
// address and names the host only in the handshake.
type Proxy struct {
	CA    *CA
	Store *Store
	// Plugins receives mitmproxy-style lifecycle events. It is optional; a
	// nil registry keeps the proxy's hot path unchanged.
	Plugins *PluginRegistry
	// Events is an optional non-blocking live stream for local panels.
	Events *EventHub
	// Client says which phone a connection from addr comes from, and
	// whether the proxy takes it at all; setup is true for a listener that
	// serves only the setup files (ListenSetup). It is asked for each
	// connection and each request on it. nil takes none.
	Client func(addr netip.Addr, setup bool) (device string, ok bool)
	// ListenerClient, when set, replaces Client for explicit proxy listeners.
	ListenerClient func(listener string, addr netip.Addr, setup bool) (device string, ok bool)
	// AllowSetupRequest optionally restricts requests on the setup listener.
	AllowSetupRequest func(listener string, addr netip.Addr, req *http.Request) bool
	// Record says whether to keep a phone's requests now: false while the
	// person holds the phone. The requests still go through. nil keeps all.
	Record func(device string) bool
	// Now gives the time a request starts; nil is time.Now. The gateway
	// orders requests against when the person held the phone, so it
	// passes a clock that never gives the same time twice.
	Now func() time.Time
	// Transport sends requests on; nil connects directly and checks the
	// servers' certificates. When AllowInvalidTLS says so for a phone, the
	// default transport skips only the upstream hostname/chain check for that
	// phone. This is a local internal-test setting; the phone still has to
	// trust the proxy CA.
	Transport       http.RoundTripper
	AllowInvalidTLS func(device string) bool
	// TLSClientConfig supplies the client certificate/trust configuration for
	// upstream HTTPS and mTLS. The returned config is cloned before use and is
	// cached per device. A nil result uses Go's normal system roots.
	TLSClientConfig func(device string) *tls.Config
	// UpstreamProxy routes normal HTTP and HTTPS requests through a static
	// upstream HTTP proxy. HTTPS uses CONNECT; HTTP/3/QUIC remains a direct
	// transport because an HTTP proxy cannot carry QUIC datagrams.
	UpstreamProxy *url.URL
	// Dial connects the tunnels, and the requests when Transport is nil;
	// nil dials directly, refusing the addresses above. A Dial set here
	// makes no such check (tests).
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// Blocked says whether a phone's host is one Superman never decrypts or
	// records beyond its host; nil blocks only BlockedHosts.
	Blocked func(device, host string) bool
	// TransparentClient identifies a phone for raw connections redirected by
	// a packet adapter. It is separate from Client because the normal proxy's
	// listener map may be refreshed while a packet adapter is already active.
	TransparentClient func(netip.Addr) (device string, ok bool)
	Log               *slog.Logger

	trMu               sync.Mutex
	trSecure           http.RoundTripper
	trInsecure         http.RoundTripper
	trSecureByDevice   map[string]http.RoundTripper
	trInsecureByDevice map[string]http.RoundTripper

	mu        sync.Mutex
	listeners map[string]net.Listener
	// setupOnly: the listeners that serve only the setup files, to the
	// proxy address their PAC file names.
	setupOnly       map[string]string
	transparent     map[string]func(netip.AddrPort, netip.AddrPort) (string, error)
	transparentConn map[string]func(net.Conn, netip.AddrPort, netip.AddrPort) (string, error)
	conns           map[net.Conn]string // open connections, by the listener's address
	pinned          map[string]time.Time
	// via: CONNECT hosts (mostly addresses) inside whose connections an
	// app named a blocked host, to that host, for a while.
	via      map[string]viaHost
	rejected int
	loggedAt time.Time // when a refused connection was last logged
	nconns   int       // the phones' open connections

	// limits replace idleTimeout, responseTimeout and maxConns where not
	// zero; tests set them before Listen.
	limits limits

	ownMu sync.Mutex
	own   map[netip.Addr]bool // this computer's addresses
	ownAt time.Time
}

func (p *Proxy) emit(ctx context.Context, e *Event) error {
	if e.At.IsZero() {
		e.At = p.now()
	}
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

type limits struct {
	idle, response time.Duration
	conns          int
}

func (p *Proxy) idle() time.Duration {
	if p.limits.idle > 0 {
		return p.limits.idle
	}
	return idleTimeout
}

func (p *Proxy) maxConns() int {
	if p.limits.conns > 0 {
		return p.limits.conns
	}
	return maxConns
}

func (p *Proxy) responseTimeout() time.Duration {
	if p.limits.response > 0 {
		return p.limits.response
	}
	return responseTimeout
}

type viaHost struct {
	host  string
	until time.Time
}

// Paths the proxy serves itself, to a phone that opens its address in a
// browser.
const (
	CertPath = "/superman-ca.crt"
	pemPath  = "/superman-ca.pem"
	// PACPath is the proxy auto-config file: the proxy, or a direct
	// connection when the proxy does not answer.
	PACPath = "/proxy.pac"
)

// Timeouts and bounds. Tests set Proxy.limits to shorten the first three.
const (
	// idleTimeout: a phone's connection that sends nothing for this long,
	// between requests or within a body, is closed.
	idleTimeout = 2 * time.Minute
	// responseTimeout is how long a server may take to start its answer.
	responseTimeout = 2 * time.Minute
	// maxConns bounds the phones' open connections, all listeners together.
	maxConns         = 512
	handshakeTimeout = 15 * time.Second
	// headerMax bounds a request's line and headers.
	headerMax = 1 << 20
	// helloMax bounds the handshake bytes kept until the server name is
	// known.
	helloMax = 64 << 10
	// logEvery spaces the log lines about refused connections.
	logEvery = time.Minute
	// pinnedFor is how long a host whose handshake failed passes through.
	pinnedFor = 10 * time.Minute
	pinnedMax = 4096
)

// Listen starts taking connections at addr ("192.168.1.5:9277", or
// "127.0.0.1:0" for any free port) and returns the address it listens at.
// Listening there in the same mode already is not an error.
func (p *Proxy) Listen(addr string) (string, error) { return p.listen(addr, "") }

// ListenSetup starts serving only the setup files at addr: the CA's
// certificate and a PAC file that names proxy ("192.168.1.5:9277"). It
// proxies nothing and keeps nothing; it takes only the addresses Client
// accepts.
func (p *Proxy) ListenSetup(addr, proxy string) (string, error) { return p.listen(addr, proxy) }

// ListenTransparentTCP accepts raw phone TCP connections redirected by a
// privileged host adapter. Unlike Listen, clients do not send CONNECT: the
// resolver supplies the original destination and the proxy detects plain HTTP
// or terminates TLS directly.
func (p *Proxy) ListenTransparentTCP(addr string, resolve func(netip.AddrPort) (string, error)) (string, error) {
	if resolve == nil {
		return "", errors.New("traffic: transparent TCP destination resolver is nil")
	}
	return p.ListenTransparentTCPWithResolver(addr, func(_ netip.AddrPort, remote netip.AddrPort) (string, error) {
		return resolve(remote)
	})
}

// ListenTransparentTCPWithResolver is the packet-adapter form of the raw TCP
// listener. The local listener endpoint is passed as well as the phone
// endpoint so a NAT adapter can disambiguate concurrent original targets.
func (p *Proxy) ListenTransparentTCPWithResolver(addr string, resolve func(local, remote netip.AddrPort) (string, error)) (string, error) {
	if resolve == nil {
		return "", errors.New("traffic: transparent TCP destination resolver is nil")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	at := ln.Addr().String()
	p.mu.Lock()
	if p.listeners == nil {
		p.listeners = map[string]net.Listener{}
		p.setupOnly = map[string]string{}
		p.transparent = map[string]func(netip.AddrPort, netip.AddrPort) (string, error){}
		p.transparentConn = map[string]func(net.Conn, netip.AddrPort, netip.AddrPort) (string, error){}
		p.conns = map[net.Conn]string{}
	}
	if _, exists := p.listeners[at]; exists {
		p.mu.Unlock()
		_ = ln.Close()
		return "", fmt.Errorf("traffic: %s is already listening", at)
	}
	p.listeners[at] = ln
	p.transparent[at] = resolve
	p.mu.Unlock()
	go p.accept(ln, at)
	return at, nil
}

// ListenTransparentTCPWithConnResolver is the socket-option form used by
// Linux REDIRECT/TPROXY adapters. The resolver receives the accepted socket,
// allowing it to query SO_ORIGINAL_DST before the proxy starts reading bytes.
func (p *Proxy) ListenTransparentTCPWithConnResolver(addr string, resolve func(net.Conn, netip.AddrPort, netip.AddrPort) (string, error)) (string, error) {
	if resolve == nil {
		return "", errors.New("traffic: transparent TCP connection resolver is nil")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	at := ln.Addr().String()
	p.mu.Lock()
	if p.listeners == nil {
		p.listeners = map[string]net.Listener{}
		p.setupOnly = map[string]string{}
		p.transparent = map[string]func(netip.AddrPort, netip.AddrPort) (string, error){}
		p.transparentConn = map[string]func(net.Conn, netip.AddrPort, netip.AddrPort) (string, error){}
		p.conns = map[net.Conn]string{}
	}
	if _, exists := p.listeners[at]; exists {
		p.mu.Unlock()
		_ = ln.Close()
		return "", fmt.Errorf("traffic: %s is already listening", at)
	}
	p.listeners[at] = ln
	p.transparentConn[at] = resolve
	p.mu.Unlock()
	go p.accept(ln, at)
	return at, nil
}

func (p *Proxy) listen(addr, setupFor string) (string, error) {
	p.mu.Lock()
	if _, ok := p.listeners[addr]; ok {
		_, wasSetup := p.setupOnly[addr]
		p.mu.Unlock()
		if wasSetup != (setupFor != "") {
			return "", fmt.Errorf("traffic: %s is already listening in another mode", addr)
		}
		return addr, nil
	}
	p.mu.Unlock()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	at := ln.Addr().String()
	p.mu.Lock()
	if p.listeners == nil {
		p.listeners = map[string]net.Listener{}
		p.setupOnly = map[string]string{}
		p.transparent = map[string]func(netip.AddrPort, netip.AddrPort) (string, error){}
		p.transparentConn = map[string]func(net.Conn, netip.AddrPort, netip.AddrPort) (string, error){}
		p.conns = map[net.Conn]string{}
	}
	p.listeners[at] = ln
	if setupFor != "" {
		p.setupOnly[at] = setupFor
	}
	p.mu.Unlock()
	go p.accept(ln, at)
	return at, nil
}

// Stop stops listening at addr, and ends its open connections.
func (p *Proxy) Stop(addr string) {
	p.mu.Lock()
	ln := p.listeners[addr]
	delete(p.listeners, addr)
	delete(p.setupOnly, addr)
	delete(p.transparent, addr)
	delete(p.transparentConn, addr)
	var open []net.Conn
	for c, at := range p.conns {
		if at == addr {
			open = append(open, c)
		}
	}
	p.mu.Unlock()
	if ln != nil {
		ln.Close()
	}
	for _, c := range open {
		c.Close()
	}
}

// Addrs returns where the proxy listens.
func (p *Proxy) Addrs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.listeners))
	for a := range p.listeners {
		out = append(out, a)
	}
	return out
}

// Close stops listening everywhere.
func (p *Proxy) Close() {
	for _, a := range p.Addrs() {
		p.Stop(a)
	}
}

// Rejected returns how many connections came from addresses Client did not
// take.
func (p *Proxy) Rejected() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rejected
}

func (p *Proxy) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.New(slog.DiscardHandler)
}

func (p *Proxy) accept(ln net.Listener, at string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		if _, ok := p.listeners[at]; !ok {
			p.mu.Unlock()
			c.Close()
			return
		}
		if p.nconns >= p.maxConns() {
			p.mu.Unlock()
			c.Close()
			p.refusedLog("too many connections", remoteAddr(c))
			continue
		}
		p.conns[c] = at
		p.nconns++
		p.mu.Unlock()
		p.mu.Lock()
		transparent := p.transparent[at]
		transparentConn := p.transparentConn[at]
		p.mu.Unlock()
		go func() {
			defer func() {
				p.mu.Lock()
				delete(p.conns, c)
				p.nconns--
				p.mu.Unlock()
				c.Close()
			}()
			if transparentConn != nil {
				p.serveTransparentConn(c, at, transparentConn)
			} else if transparent != nil {
				p.serveTransparent(c, at, transparent)
			} else {
				p.serve(c, at)
			}
		}()
	}
}

// refusedLog logs a refused connection, at most once per logEvery.
func (p *Proxy) refusedLog(why string, from netip.Addr) {
	p.mu.Lock()
	p.rejected++
	n := p.rejected
	now := time.Now()
	due := now.Sub(p.loggedAt) >= logEvery
	if due {
		p.loggedAt = now
	}
	p.mu.Unlock()
	if due {
		p.log().Info("traffic: refused a connection", "why", why, "from", from, "refused so far", n)
	}
}

// conn is who a connection came from.
type conn struct {
	device   string
	client   netip.Addr
	listener string
	setup    bool // it came to a setup listener
	tls      *tls.ConnectionState
}

// take says whether the proxy takes a connection from addr now.
func (p *Proxy) take(addr netip.Addr, setup bool) (conn, bool) {
	return p.takeAt("", addr, setup)
}

func (p *Proxy) takeAt(listener string, addr netip.Addr, setup bool) (conn, bool) {
	var dev string
	var ok bool
	if p.ListenerClient != nil && listener != "" {
		dev, ok = p.ListenerClient(listener, addr.Unmap(), setup)
	} else if !setup && p.TransparentClient != nil {
		dev, ok = p.TransparentClient(addr.Unmap())
	} else if p.Client != nil {
		dev, ok = p.Client(addr.Unmap(), setup)
	}
	return conn{device: dev, client: addr.Unmap(), listener: listener, setup: setup}, ok
}

// idleConn closes a phone's connection that sends nothing for idleTimeout:
// each read waits that long at most. Tunnels turn it off.
type idleConn struct {
	net.Conn
	idle time.Duration
	off  bool
	wait time.Duration // instead of idle, when not 0
}

func (c *idleConn) Read(b []byte) (int, error) {
	if !c.off {
		w := c.wait
		if w == 0 {
			w = c.idle
		}
		_ = c.Conn.SetReadDeadline(time.Now().Add(w))
	}
	return c.Conn.Read(b)
}

func (c *idleConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

// headerLimit lets at most n bytes through until it is reset; it bounds a
// request's line and headers, and is lifted for the body.
type headerLimit struct {
	r io.Reader
	n int64 // < 0: no limit
}

func (l *headerLimit) Read(b []byte) (int, error) {
	if l.n < 0 {
		return l.r.Read(b)
	}
	if l.n == 0 {
		return 0, errHeaderTooLarge
	}
	if int64(len(b)) > l.n {
		b = b[:l.n]
	}
	n, err := l.r.Read(b)
	l.n -= int64(n)
	return n, err
}

var errHeaderTooLarge = errors.New("traffic: request headers too large")

// readRequest reads one request whose line and headers are at most
// headerMax bytes, and lifts the limit for its body.
func readRequest(br *bufio.Reader, lim *headerLimit) (*http.Request, error) {
	lim.n = headerMax
	req, err := http.ReadRequest(br)
	lim.n = -1
	return req, err
}

func remoteAddr(c net.Conn) netip.Addr {
	if ap, err := netip.ParseAddrPort(c.RemoteAddr().String()); err == nil {
		return ap.Addr().Unmap()
	}
	return netip.Addr{}
}

func (p *Proxy) serve(c net.Conn, at string) {
	p.mu.Lock()
	setupFor, setupOnly := p.setupOnly[at]
	p.mu.Unlock()
	pac := at
	if setupOnly {
		pac = setupFor
	}
	cx, ok := p.takeAt(at, remoteAddr(c), setupOnly)
	if !ok {
		p.refusedLog("not a phone Superman captures now", remoteAddr(c))
		return
	}
	ic := &idleConn{Conn: c, idle: p.idle()}
	lim := &headerLimit{r: ic, n: -1}
	br := bufio.NewReader(lim)
	for {
		req, err := readRequest(br, lim)
		if err != nil {
			if errors.Is(err, errHeaderTooLarge) {
				writeError(c, http.StatusRequestHeaderFieldsTooLarge, "The request's headers are too large for Superman's proxy.")
			}
			return
		}
		if current, ok := p.takeAt(cx.listener, cx.client, setupOnly); !ok || current.device != cx.device {
			return
		}
		switch {
		case setupOnly && (req.Method == http.MethodConnect || (req.URL.IsAbs() && !p.isSelf(hostPort(req.URL.Host, "80")))):
			// Outside a task this address hands out the setup files only.
			writeError(c, http.StatusForbidden, "Superman's proxy runs only during an agent's task; this address serves only Superman's setup files.")
			return
		case setupOnly && p.AllowSetupRequest != nil && !p.AllowSetupRequest(at, cx.client, req):
			p.refusedLog("setup request not authorized", cx.client)
			writeError(c, http.StatusForbidden, "Open the certificate link shown in Superman's phone settings.")
			return
		case req.Method == http.MethodConnect:
			p.connect(ic, br, req, cx)
			return
		case !req.URL.IsAbs() || p.isSelf(req.URL.Host):
			if !p.page(c, req, pac) {
				return
			}
		default:
			if req.URL.Host == "" {
				req.URL.Host = req.Host
			}
			if p.isSelf(hostPort(req.URL.Host, "80")) {
				if !p.page(c, req, pac) {
					return
				}
				continue
			}
			if !p.forward(c, br, req, cx, "", false) {
				return
			}
		}
	}
}

// hostPort adds port to a host without one.
func hostPort(hp, port string) string {
	if _, _, err := net.SplitHostPort(hp); err == nil {
		return hp
	}
	return net.JoinHostPort(strings.Trim(hp, "[]"), port)
}

// isSelf reports whether host:port is where the proxy listens, which it
// never passes requests on to.
func (p *Proxy) isSelf(hp string) bool {
	if hp == "" {
		return false
	}
	host, port, err := net.SplitHostPort(hp)
	if err != nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for a := range p.listeners {
		lh, lp, _ := net.SplitHostPort(a)
		if lp != port {
			continue
		}
		if lh == host || host == "localhost" || host == "127.0.0.1" || host == "::1" {
			return true
		}
	}
	return false
}

// page answers a request to the proxy itself: the CA's certificate, the
// PAC file naming the proxy at pac, or a page that links to the
// certificate. It returns whether the connection goes on.
func (p *Proxy) page(w io.Writer, req *http.Request, pac string) bool {
	if req.Body != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(req.Body, 1<<16))
	}
	status, ctype, body := http.StatusOK, "text/html; charset=utf-8", []byte(nil)
	header := http.Header{}
	switch req.URL.Path {
	case CertPath:
		ctype, body = "application/x-x509-ca-cert", p.CA.CertDER()
		header.Set("Content-Disposition", `attachment; filename="superman-ca.crt"`)
		// The person is installing the certificate: hosts that refused the
		// old trust get another chance.
		p.mu.Lock()
		p.pinned = nil
		p.mu.Unlock()
	case PACPath:
		ctype, body = "application/x-ns-proxy-autoconfig", []byte(PAC(pac))
	case pemPath:
		ctype, body = "application/x-pem-file", p.CA.CertPEM()
		header.Set("Content-Disposition", `attachment; filename="superman-ca.pem"`)
	case "/", "":
		body = []byte(fmt.Sprintf(caPage, html.EscapeString(p.CA.Name()), CertPath, html.EscapeString(p.CA.Fingerprint())))
	default:
		status, ctype, body = http.StatusNotFound, "text/plain; charset=utf-8", []byte("Not found\n")
	}
	header.Set("Content-Type", ctype)
	header.Set("Cache-Control", "no-store")
	resp := &http.Response{StatusCode: status, ProtoMajor: 1, ProtoMinor: 1, Header: header,
		ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body)), Close: req.Close, Request: req}
	if req.Method == http.MethodHead {
		resp.Body = http.NoBody
	}
	return resp.Write(w) == nil && !req.Close
}

// PAC returns a proxy auto-config file that sends the phone's web
// requests to proxy, and connects directly when the proxy does not answer
// (outside an agent's task, or with Superman not running). Names without a
// dot and .local ones always go directly.
func PAC(proxy string) string {
	return `function FindProxyForURL(url, host) {
  if (isPlainHostName(host) || dnsDomainIs(host, ".local")) {
    return "DIRECT";
  }
  return "PROXY ` + proxy + `; DIRECT";
}
`
}

const caPage = `<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Superman</title>
<style>body{font:17px -apple-system,system-ui,sans-serif;margin:2em auto;max-width:34em;padding:0 1em;line-height:1.5}a.b{display:inline-block;padding:.7em 1.2em;border-radius:.6em;background:#e8457a;color:#fff;text-decoration:none}code{word-break:break-all;font-size:13px}</style>
</head><body>
<h1>Superman</h1>
<p>Install this certificate so that Superman can read the web requests this phone makes during an agent's task. Superman's window on the computer shows the steps.</p>
<p><a class="b" href="%[2]s">Download “%[1]s”</a></p>
<p>SHA-256: <code>%[3]s</code></p>
</body></html>
`

// forward passes one request on and its response back, and keeps both.
// target is where a decrypted request goes ("host:443"); "" for plain
// HTTP. It returns whether the connection goes on.
func (p *Proxy) forward(w io.Writer, clientReader io.Reader, req *http.Request, cx conn, target string, decrypted bool) bool {
	start := p.now()
	gen := p.gen(cx.device)
	keep := p.Record == nil || p.Record(cx.device)
	req.RequestURI = ""
	if decrypted {
		req.URL.Scheme, req.URL.Host = "https", target
	}
	host := req.URL.Hostname()
	if decrypted && req.Host != "" {
		host = hostOnly(req.Host)
	}
	if p.blocked(cx.device, host) {
		// Passed on, kept only as its host.
		if keep {
			scheme := "http://"
			if decrypted {
				scheme = "https://"
			}
			p.keep(true, gen, blockedRequest(cx, start, scheme+host, host), Bodies{})
		}
		keep = false
	}
	r := Request{Device: cx.device, Client: cx.client, Start: start, Method: req.Method, Protocol: req.Proto,
		Host: host, Decrypted: true, TLS: tlsInfo(cx.tls)}
	r.URL = displayURL(req, decrypted)
	if err := p.emit(context.Background(), &Event{Kind: EventRequestHeaders, Request: &r, HTTPRequest: req}); err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected request: "+shortErr(err)
		p.keep(keep, gen, r, Bodies{})
		writeError(w, http.StatusForbidden, "Superman's traffic plugin rejected this request.")
		return false
	}
	// A plugin may have changed the request before it is sent upstream.
	host = req.URL.Hostname()
	if host == "" {
		host = hostOnly(req.Host)
	}
	r.Method, r.Host, r.URL, r.Headers = req.Method, host, displayURL(req, decrypted), headerList(req.Header)
	requestBody, _ := materializeSmallRequestBody(req)
	// requestheaders is the early hook; request is the mitmproxy-style flow
	// hook after Superman has normalized the request metadata and before it is
	// sent upstream.
	if err := p.emit(context.Background(), &Event{Kind: EventRequest, Request: &r, HTTPRequest: req, RequestBody: requestBody}); err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected request: "+shortErr(err)
		p.keep(keep, gen, r, Bodies{})
		writeError(w, http.StatusForbidden, "Superman's traffic plugin rejected this request.")
		return false
	}
	if websocketRequest(req) {
		r.WebSocket = true
		return p.forwardWebSocket(w, clientReader, req, cx, target, decrypted, r, keep, gen)
	}
	if req.Header.Get("Upgrade") != "" {
		r.End, r.Failed, r.Note = time.Now(), true, "an HTTP upgrade Superman's proxy does not support"
		writeError(w, http.StatusNotImplemented, "Superman's proxy does not support this HTTP upgrade.")
		p.keep(keep, gen, r, Bodies{})
		return false
	}
	if strings.EqualFold(req.Header.Get("Expect"), "100-continue") {
		// The app waits for this before it sends the body.
		if _, err := io.WriteString(w, "HTTP/1.1 100 Continue\r\n\r\n"); err != nil {
			return false
		}
		req.Header.Del("Expect")
	}
	clientClose := req.Close
	removeHop(req.Header)
	reqBody := &capture{}
	if req.Body != nil && req.Body != http.NoBody {
		if p.Plugins != nil {
			req.ContentLength = -1
			req.Header.Del("Content-Length")
		}
		req.Body = &teeBody{ReadCloser: req.Body, c: reqBody, onRead: func(payload []byte) ([]byte, bool, error) {
			chunk := StreamChunk{At: time.Now(), FromClient: true, Payload: payload}
			if err := p.emit(context.Background(), &Event{Kind: EventRequestBodyChunk, Request: &r, Chunk: &chunk}); err != nil {
				return nil, false, err
			}
			return chunk.Payload, !chunk.Drop, nil
		}}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resp, err := p.transport(cx.device).RoundTrip(req.WithContext(ctx))
	if err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, shortErr(err)
		r.Sent = reqBody.n
		_ = p.emit(context.Background(), &Event{Kind: EventError, Request: &r, HTTPRequest: req, Err: err})
		writeError(w, http.StatusBadGateway, "Superman's proxy could not reach the server: "+shortErr(err))
		p.keep(keep, gen, r, Bodies{Request: reqBody.bytes(), RequestCut: reqBody.cut(), RequestType: req.Header.Get("Content-Type"),
			RequestEncoding: req.Header.Get("Content-Encoding")})
		return false
	}
	defer resp.Body.Close()
	responseProtocol := resp.Proto
	removeHop(resp.Header)
	r.Status = resp.StatusCode
	r.ResponseHeaders = headerList(resp.Header)
	if err := p.emit(context.Background(), &Event{Kind: EventResponseHeaders, Request: &r, HTTPRequest: req, HTTPResponse: resp}); err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected response: "+shortErr(err)
		p.keep(keep, gen, r, Bodies{Request: reqBody.bytes(), RequestCut: reqBody.cut(), RequestType: req.Header.Get("Content-Type"), RequestEncoding: req.Header.Get("Content-Encoding")})
		writeError(w, http.StatusBadGateway, "Superman's traffic plugin rejected this response.")
		return false
	}
	responseHooked := false
	if p.Plugins != nil {
		if body, ok := materializeSmallResponseBody(resp); ok {
			if err := p.emit(context.Background(), &Event{Kind: EventResponse, Request: &r, HTTPRequest: req, HTTPResponse: resp, RequestBody: reqBody.bytes(), ResponseBody: body}); err != nil {
				r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected response: "+shortErr(err)
				p.keep(keep, gen, r, Bodies{Request: reqBody.bytes(), Response: body, RequestType: req.Header.Get("Content-Type"), ResponseType: resp.Header.Get("Content-Type")})
				writeError(w, http.StatusBadGateway, "Superman's traffic plugin rejected this response.")
				return false
			}
			responseHooked = true
			r.Status, r.ResponseHeaders = resp.StatusCode, headerList(resp.Header)
		}
	}
	if p.Plugins != nil {
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
	}
	r.ResponseHeaders = headerList(resp.Header)
	respBody := &capture{}
	resp.Body = &teeBody{ReadCloser: resp.Body, c: respBody, onRead: func(payload []byte) ([]byte, bool, error) {
		chunk := StreamChunk{At: time.Now(), FromClient: false, Payload: payload}
		if err := p.emit(context.Background(), &Event{Kind: EventResponseBodyChunk, Request: &r, Chunk: &chunk}); err != nil {
			return nil, false, err
		}
		return chunk.Payload, !chunk.Drop, nil
	}}
	resp.Proto, resp.ProtoMajor, resp.ProtoMinor = "HTTP/1.1", 1, 1
	resp.TransferEncoding = nil
	if resp.ContentLength < 0 && bodyAllowed(req.Method, resp.StatusCode) {
		resp.TransferEncoding = []string{"chunked"}
	}
	resp.Close = clientClose
	werr := resp.Write(w)
	r.End, r.Sent, r.Received = time.Now(), reqBody.n, respBody.n
	r.RequestTrailers = headerList(req.Trailer)
	r.ResponseTrailers = headerList(resp.Trailer)
	if r.Protocol == "" {
		r.Protocol = responseProtocol
	}
	if werr != nil {
		r.Failed, r.Note = true, "the connection to the phone broke: "+shortErr(werr)
		_ = p.emit(context.Background(), &Event{Kind: EventError, Request: &r, HTTPRequest: req, HTTPResponse: resp, Err: werr})
	}
	p.keep(keep, gen, r, Bodies{
		Request: reqBody.bytes(), RequestCut: reqBody.cut(), RequestType: req.Header.Get("Content-Type"), RequestEncoding: req.Header.Get("Content-Encoding"),
		Response: respBody.bytes(), ResponseCut: respBody.cut(), ResponseType: resp.Header.Get("Content-Type"), ResponseEncoding: resp.Header.Get("Content-Encoding"),
	})
	if !responseHooked {
		_ = p.emit(context.Background(), &Event{Kind: EventResponse, Request: &r, HTTPRequest: req, HTTPResponse: resp, RequestBody: reqBody.bytes(), ResponseBody: respBody.bytes()})
	}
	_ = p.emit(context.Background(), &Event{Kind: EventFlowEnd, Request: &r})
	return werr == nil && !clientClose
}

func websocketRequest(req *http.Request) bool {
	return strings.EqualFold(req.Header.Get("Upgrade"), "websocket")
}

// forwardWebSocket proxies the HTTP upgrade and then relays WebSocket frames
// in both directions while recording bounded text/binary payloads. The
// initial request is stored before the relay starts so the desktop can show a
// live connection even when the socket remains open for minutes.
func (p *Proxy) forwardWebSocket(w io.Writer, clientReader io.Reader, req *http.Request, cx conn, target string, decrypted bool, r Request, keep bool, gen int) bool {
	out := new(http.Request)
	*out = *req
	out.Header = req.Header.Clone()
	if req.URL != nil {
		u := *req.URL
		u.Scheme, u.Host = "", ""
		out.URL = &u
	}
	out.RequestURI = ""
	out.Header.Del("Proxy-Connection")
	out.Header.Del("Proxy-Authorization")
	serverName := req.URL.Hostname()
	if serverName == "" {
		serverName = hostOnly(req.Host)
	}
	dialTarget := target
	if dialTarget == "" {
		dialTarget = hostPort(req.Host, "80")
	}
	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	up, err := p.dial(ctx, "tcp", dialTarget)
	if err != nil {
		cancel()
		r.End, r.Failed, r.Note = time.Now(), true, shortErr(err)
		_ = p.emit(context.Background(), &Event{Kind: EventError, Request: &r, HTTPRequest: req, Err: err})
		p.keep(keep, gen, r, Bodies{})
		return false
	}
	defer up.Close()
	if decrypted {
		cfg := &tls.Config{ServerName: serverName, NextProtos: []string{"http/1.1"}}
		if p.AllowInvalidTLS != nil && p.AllowInvalidTLS(cx.device) {
			cfg.InsecureSkipVerify = true // explicit local internal-test mode
		}
		tlsUp := tls.Client(up, cfg)
		if err := tlsUp.HandshakeContext(ctx); err != nil {
			cancel()
			r.End, r.Failed, r.Note = time.Now(), true, shortErr(err)
			p.keep(keep, gen, r, Bodies{})
			return false
		}
		up = tlsUp
	}
	cancel()
	if err := out.Write(up); err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, shortErr(err)
		_ = p.emit(context.Background(), &Event{Kind: EventError, Request: &r, HTTPRequest: req, Err: err})
		p.keep(keep, gen, r, Bodies{})
		return false
	}
	upReader := bufio.NewReader(up)
	resp, err := http.ReadResponse(upReader, out)
	if err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, shortErr(err)
		_ = p.emit(context.Background(), &Event{Kind: EventError, Request: &r, HTTPRequest: req, Err: err})
		p.keep(keep, gen, r, Bodies{})
		return false
	}
	removeHopForWebSocket(resp.Header)
	r.Status, r.ResponseHeaders = resp.StatusCode, headerList(resp.Header)
	if resp.StatusCode != http.StatusSwitchingProtocols || !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
		_ = resp.Write(w)
		r.End = time.Now()
		p.keep(keep, gen, r, Bodies{})
		return false
	}
	if err := resp.Write(w); err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, shortErr(err)
		_ = p.emit(context.Background(), &Event{Kind: EventError, Request: &r, HTTPRequest: req, HTTPResponse: resp, Err: err})
		p.keep(keep, gen, r, Bodies{})
		return false
	}
	_ = p.emit(context.Background(), &Event{Kind: EventWebSocketStart, Request: &r, HTTPRequest: req, HTTPResponse: resp})
	clientConn, _ := w.(net.Conn)
	var id string
	stored := false
	if keep && p.Store != nil {
		id, stored = p.Store.AddSince(gen, r, Bodies{})
	}
	appendFrame := func(f *WebSocketFrame) error {
		snapshot := *f
		snapshot.Payload = append([]byte(nil), f.Payload...)
		event := &Event{Kind: EventWebSocketFrame, Request: &r, Frame: &snapshot}
		if err := p.emit(context.Background(), event); err != nil {
			return err
		}
		if event.Drop {
			snapshot.Drop = true
		}
		*f = snapshot
		if stored {
			p.Store.AppendWebSocketFrame(cx.device, id, snapshot)
		}
		return nil
	}
	appendMessage := func(m *WebSocketMessage) error {
		snapshot := *m
		snapshot.Payload = append([]byte(nil), m.Payload...)
		if err := p.emit(context.Background(), &Event{Kind: EventWebSocketMessage, Request: &r, Message: &snapshot}); err != nil {
			return err
		}
		*m = snapshot
		if stored {
			p.Store.AppendWebSocketMessage(cx.device, id, snapshot)
		}
		return nil
	}
	deflate := strings.Contains(strings.ToLower(resp.Header.Get("Sec-WebSocket-Extensions")), "permessage-deflate")
	left, right := relayWebSocket(w, clientConn, clientReader, upReader, up, deflate, appendFrame, appendMessage)
	if stored {
		p.Store.FinishWebSocket(cx.device, id, http.StatusSwitchingProtocols, r.ResponseHeaders, time.Now(), left.err != nil && right.err != nil, "")
	} else {
		r.End, r.Sent, r.Received = time.Now(), left.n, right.n
	}
	_ = p.emit(context.Background(), &Event{Kind: EventWebSocketEnd, Request: &r, HTTPRequest: req, HTTPResponse: resp})
	_ = p.emit(context.Background(), &Event{Kind: EventFlowEnd, Request: &r})
	return false
}

func removeHopForWebSocket(h http.Header) {
	h.Del("Proxy-Connection")
	h.Del("Proxy-Authenticate")
	h.Del("Proxy-Authorization")
	h.Del("Keep-Alive")
	h.Del("Trailer")
	h.Del("Transfer-Encoding")
}

type websocketRelayResult struct {
	n   int64
	err error
}

func relayWebSocket(clientWriter io.Writer, clientConn net.Conn, clientReader io.Reader, upstreamReader io.Reader, upstream net.Conn, deflate bool, appendFrame func(*WebSocketFrame) error, appendMessage func(*WebSocketMessage) error) (websocketRelayResult, websocketRelayResult) {
	results := make(chan websocketRelayResult, 2)
	go func() {
		results <- copyWebSocketFrames(upstream, clientReader, true, deflate, appendFrame, appendMessage)
	}()
	go func() {
		results <- copyWebSocketFrames(clientWriter, upstreamReader, false, deflate, appendFrame, appendMessage)
	}()
	first := <-results
	if clientConn != nil {
		closeWrite(clientConn)
	}
	closeWrite(upstream)
	second := <-results
	return first, second
}

func copyWebSocketFrames(dst io.Writer, src io.Reader, fromClient, deflate bool, appendFrame func(*WebSocketFrame) error, appendMessage func(*WebSocketMessage) error) websocketRelayResult {
	var total int64
	assembler := websocketMessageAssembler{deflate: deflate}
	for {
		raw, frame, err := readWebSocketFrame(src, fromClient)
		if err != nil {
			return websocketRelayResult{n: total, err: err}
		}
		original := frame
		if err := appendFrame(&frame); err != nil {
			return websocketRelayResult{n: total, err: err}
		}
		if frame.Drop {
			if frame.Opcode == 8 {
				return websocketRelayResult{n: total}
			}
			continue
		}
		if websocketFrameChanged(original, frame) {
			if frame.Cut {
				return websocketRelayResult{n: total, err: errors.New("traffic: addon cannot mutate a truncated WebSocket frame")}
			}
			raw, err = encodeWebSocketFrame(frame, fromClient)
			if err != nil {
				return websocketRelayResult{n: total, err: err}
			}
		}
		if err := writeAll(dst, raw); err != nil {
			return websocketRelayResult{n: total, err: err}
		}
		total += int64(len(raw))
		if message, ok := assembler.add(frame); ok {
			if err := appendMessage(&message); err != nil {
				return websocketRelayResult{n: total, err: err}
			}
		}
		if frame.Opcode == 8 {
			return websocketRelayResult{n: total}
		}
	}
}

func websocketFrameChanged(before, after WebSocketFrame) bool {
	return before.Opcode != after.Opcode || before.Fin != after.Fin || before.RSV1 != after.RSV1 || !bytes.Equal(before.Payload, after.Payload)
}

// encodeWebSocketFrame creates a valid wire frame from the bounded frame
// model. Client-to-server frames are masked as required by RFC 6455; the
// payload is the unmasked representation exposed to addons.
func encodeWebSocketFrame(frame WebSocketFrame, fromClient bool) ([]byte, error) {
	payload := frame.Payload
	if len(payload) > 0x7fffffff {
		return nil, errors.New("traffic: WebSocket addon payload is too large")
	}
	first := byte(frame.Opcode & 0x0f)
	if frame.Fin {
		first |= 0x80
	}
	if frame.RSV1 {
		first |= 0x40
	}
	out := []byte{first, 0}
	masked := fromClient
	length := len(payload)
	if length < 126 {
		out[1] = byte(length)
	} else if uint64(length) <= 0xffff {
		out[1] = 126
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(length))
		out = append(out, b[:]...)
	} else {
		out[1] = 127
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(length))
		out = append(out, b[:]...)
	}
	if masked {
		out[1] |= 0x80
		var mask [4]byte
		if _, err := rand.Read(mask[:]); err != nil {
			return nil, err
		}
		out = append(out, mask[:]...)
		for i, value := range payload {
			out = append(out, value^mask[i%4])
		}
		return out, nil
	}
	return append(out, payload...), nil
}

func readWebSocketFrame(src io.Reader, fromClient bool) ([]byte, WebSocketFrame, error) {
	var first [2]byte
	if _, err := io.ReadFull(src, first[:]); err != nil {
		return nil, WebSocketFrame{}, err
	}
	length := uint64(first[1] & 0x7f)
	headerLen := 2
	if length == 126 {
		var b [2]byte
		if _, err := io.ReadFull(src, b[:]); err != nil {
			return nil, WebSocketFrame{}, err
		}
		length, headerLen = uint64(binary.BigEndian.Uint16(b[:])), 4
	} else if length == 127 {
		var b [8]byte
		if _, err := io.ReadFull(src, b[:]); err != nil {
			return nil, WebSocketFrame{}, err
		}
		length, headerLen = binary.BigEndian.Uint64(b[:]), 10
	}
	if length > 16<<20 {
		return nil, WebSocketFrame{}, errors.New("websocket frame is too large")
	}
	masked := first[1]&0x80 != 0
	if masked {
		headerLen += 4
	}
	raw := make([]byte, headerLen+int(length))
	raw[0], raw[1] = first[0], first[1]
	if _, err := io.ReadFull(src, raw[2:headerLen]); err != nil {
		return nil, WebSocketFrame{}, err
	}
	if _, err := io.ReadFull(src, raw[headerLen:]); err != nil {
		return nil, WebSocketFrame{}, err
	}
	captureLen := min(int(length), WebSocketFrameMax)
	payload := append([]byte(nil), raw[headerLen:headerLen+captureLen]...)
	if masked {
		mask := raw[headerLen-4 : headerLen]
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return raw, WebSocketFrame{At: time.Now(), FromClient: fromClient, Opcode: first[0] & 0x0f,
		Fin: first[0]&0x80 != 0, RSV1: first[0]&0x40 != 0, Payload: payload, Cut: uint64(captureLen) < length}, nil
}

type websocketMessageAssembler struct {
	deflate    bool
	active     bool
	fromClient bool
	opcode     byte
	started    time.Time
	payload    []byte
	frames     int
	compressed bool
	cut        bool
}

func (a *websocketMessageAssembler) add(frame WebSocketFrame) (WebSocketMessage, bool) {
	// Control frames never become semantic messages.
	if frame.Opcode >= 8 {
		return WebSocketMessage{}, false
	}
	switch frame.Opcode {
	case 1, 2:
		if a.active {
			return WebSocketMessage{}, false
		}
		a.active, a.fromClient, a.opcode, a.started = true, frame.FromClient, frame.Opcode, frame.At
		a.payload = a.payload[:0]
		a.frames, a.compressed, a.cut = 0, frame.RSV1 && a.deflate, false
	case 0:
		if !a.active || frame.FromClient != a.fromClient {
			return WebSocketMessage{}, false
		}
	default:
		return WebSocketMessage{}, false
	}
	a.frames++
	if len(a.payload) < WebSocketFrameMax {
		room := WebSocketFrameMax - len(a.payload)
		if len(frame.Payload) > room {
			a.payload = append(a.payload, frame.Payload[:room]...)
			a.cut = true
		} else {
			a.payload = append(a.payload, frame.Payload...)
		}
	}
	a.cut = a.cut || frame.Cut
	if !frame.Fin {
		return WebSocketMessage{}, false
	}
	payload := append([]byte(nil), a.payload...)
	compressed := a.compressed
	cut := a.cut
	if compressed && !cut {
		if decoded, ok := decodeWebSocketDeflate(payload); ok {
			payload = decoded
		} else {
			cut = true
		}
	}
	m := WebSocketMessage{At: a.started, FromClient: a.fromClient, Opcode: a.opcode,
		Payload: payload, FrameCount: a.frames, Compressed: compressed, Cut: cut}
	a.active, a.payload, a.frames, a.compressed, a.cut = false, nil, 0, false, false
	return m, true
}

func decodeWebSocketDeflate(payload []byte) ([]byte, bool) {
	// RFC 7692 removes the DEFLATE tail from each message; add it back for
	// Go's raw flate reader. Capture remains bounded even for hostile input.
	data := append(append([]byte(nil), payload...), 0x00, 0x00, 0xff, 0xff)
	r := flate.NewReader(bytes.NewReader(data))
	defer r.Close()
	decoded, err := io.ReadAll(io.LimitReader(r, WebSocketFrameMax+1))
	if err != nil || len(decoded) > WebSocketFrameMax {
		return nil, false
	}
	return decoded, true
}

func writeAll(dst io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := dst.Write(b)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

// blocked reports whether Superman never decrypts or records a phone's host.
func (p *Proxy) blocked(device, host string) bool {
	if p.Blocked != nil {
		return p.Blocked(device, host)
	}
	return Blocked(host, nil)
}

// BlockedNote is the note of a blocked host's request.
const BlockedNote = "blocked: Superman never decrypts or records this host"

// blockedRequest is all Superman keeps of a request to a blocked host. It is
// kept as the connection opens, not as it ends, so that it shows at once
// and in order: a blocked tunnel can stay open for minutes. Its End is
// that moment too; the store keeps repeated ones as one row
// (Request.Count).
func blockedRequest(cx conn, start time.Time, url, host string) Request {
	return Request{Device: cx.device, Client: cx.client, Start: start, End: start, Method: http.MethodConnect,
		URL: url, Host: host, Blocked: true, Note: BlockedNote}
}

// keep stores a request that started when the phone's store was at
// generation gen: one that ends after the phone's requests were dropped
// (its task ended meanwhile) is not kept.
func (p *Proxy) keep(keep bool, gen int, r Request, b Bodies) {
	if keep && p.Store != nil {
		p.Store.AddSince(gen, r, b)
	}
}

// now is Now, or time.Now.
func (p *Proxy) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// gen is a phone's store generation now.
func (p *Proxy) gen(device string) int {
	if p.Store == nil {
		return 0
	}
	return p.Store.Gen(device)
}

// displayURL is the URL as the app asked for it: the Host header's name,
// without the default port.
func displayURL(req *http.Request, decrypted bool) string {
	u := *req.URL
	if decrypted && req.Host != "" {
		h, port, err := net.SplitHostPort(req.Host)
		if err != nil {
			h, port = req.Host, ""
		}
		if port == "" || port == "443" {
			u.Host = h
		} else {
			u.Host = req.Host
		}
	}
	if u.Scheme == "https" {
		u.Host = strings.TrimSuffix(u.Host, ":443")
	} else {
		u.Host = strings.TrimSuffix(u.Host, ":80")
	}
	return u.String()
}

func hostOnly(hp string) string {
	if h, _, err := net.SplitHostPort(hp); err == nil {
		return h
	}
	return strings.Trim(hp, "[]")
}

func tlsInfo(state *tls.ConnectionState) *TLSInfo {
	if state == nil {
		return nil
	}
	return &TLSInfo{
		Version:    tls.VersionName(state.Version),
		Cipher:     tls.CipherSuiteName(state.CipherSuite),
		ALPN:       state.NegotiatedProtocol,
		ServerName: state.ServerName,
	}
}

func bodyAllowed(method string, status int) bool {
	return method != http.MethodHead && status >= 200 && status != http.StatusNoContent && status != http.StatusNotModified
}

func writeError(w io.Writer, status int, msg string) {
	msg += "\n"
	fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, http.StatusText(status), len(msg), msg)
}

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 200 {
		s = strings.ToValidUTF8(s[:200], "") + "…"
	}
	return s
}

// Hop-by-hop headers, which a proxy does not pass on.
var hopHeaders = []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
	"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

func removeHop(h http.Header) {
	for _, f := range h.Values("Connection") {
		for _, name := range strings.Split(f, ",") {
			if name = strings.TrimSpace(name); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range hopHeaders {
		h.Del(name)
	}
}

func headerList(h http.Header) []Header {
	var out []Header
	for name, vs := range h {
		for _, v := range vs {
			out = append(out, Header{Name: name, Value: v})
		}
	}
	sortHeaders(out)
	return out
}

func sortHeaders(hs []Header) {
	for i := 1; i < len(hs); i++ {
		for j := i; j > 0 && hs[j].Name < hs[j-1].Name; j-- {
			hs[j], hs[j-1] = hs[j-1], hs[j]
		}
	}
}

// capture keeps the first BodyMax bytes of a body, and counts them all.
type capture struct {
	buf bytes.Buffer
	n   int64
}

func (c *capture) Write(b []byte) {
	c.n += int64(len(b))
	if room := BodyMax + 1 - c.buf.Len(); room > 0 {
		if len(b) > room {
			b = b[:room]
		}
		c.buf.Write(b)
	}
}

func (c *capture) bytes() []byte {
	b := c.buf.Bytes()
	if len(b) > BodyMax {
		b = b[:BodyMax]
	}
	return bytes.Clone(b)
}

func (c *capture) cut() bool { return c.buf.Len() > BodyMax }

type teeBody struct {
	io.ReadCloser
	c          *capture
	onRead     func([]byte) ([]byte, bool, error)
	pending    []byte
	pendingErr error
}

func (t *teeBody) Read(b []byte) (int, error) {
	if len(t.pending) > 0 {
		n := copy(b, t.pending)
		t.pending = t.pending[n:]
		return n, nil
	}
	if t.pendingErr != nil {
		err := t.pendingErr
		t.pendingErr = nil
		return 0, err
	}
	for {
		n, err := t.ReadCloser.Read(b)
		if n <= 0 {
			return n, err
		}
		payload := bytes.Clone(b[:n])
		forward := true
		if t.onRead != nil {
			var transformErr error
			payload, forward, transformErr = t.onRead(payload)
			if transformErr != nil {
				return 0, transformErr
			}
		}
		if !forward || len(payload) == 0 {
			if err != nil {
				return 0, err
			}
			continue
		}
		if t.c != nil {
			t.c.Write(payload)
		}
		if len(payload) > len(b) {
			t.pending = append(t.pending[:0], payload[len(b):]...)
			t.pendingErr = err
			payload = payload[:len(b)]
		}
		copy(b, payload)
		if t.pendingErr != nil {
			return len(payload), nil
		}
		return len(payload), err
	}
}

// materializeSmallRequestBody makes the common mitmproxy request-flow body
// available to addons without turning large or unknown-length uploads into an
// unbounded memory allocation. The original body is restored for forwarding.
func materializeSmallRequestBody(req *http.Request) ([]byte, bool) {
	if req == nil || req.Body == nil || req.Body == http.NoBody || req.ContentLength < 0 || req.ContentLength > BodyMax {
		return nil, false
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		req.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), req.Body))
		return nil, false
	}
	_ = req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(body))
	return bytes.Clone(body), true
}

// materializeSmallResponseBody lets the response hook edit normal bounded
// responses before the first byte reaches the phone. Unknown-length and large
// responses remain streaming and are observed after forwarding.
func materializeSmallResponseBody(resp *http.Response) ([]byte, bool) {
	if resp == nil || resp.Body == nil || resp.Body == http.NoBody || resp.ContentLength < 0 || resp.ContentLength > BodyMax {
		return nil, false
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), resp.Body))
		return nil, false
	}
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return bytes.Clone(body), true
}

func (p *Proxy) transport(device string) http.RoundTripper {
	if p.Transport != nil {
		return p.Transport
	}
	insecure := p.AllowInvalidTLS != nil && p.AllowInvalidTLS(device)
	p.trMu.Lock()
	defer p.trMu.Unlock()
	if p.TLSClientConfig != nil {
		cache := p.trSecureByDevice
		if insecure {
			cache = p.trInsecureByDevice
		}
		if cache == nil {
			cache = map[string]http.RoundTripper{}
			if insecure {
				p.trInsecureByDevice = cache
			} else {
				p.trSecureByDevice = cache
			}
		}
		if tr := cache[device]; tr != nil {
			return tr
		}
		var cfg *tls.Config
		if supplied := p.TLSClientConfig(device); supplied != nil {
			cfg = supplied.Clone()
		} else {
			cfg = &tls.Config{}
		}
		if insecure {
			cfg.InsecureSkipVerify = true // explicit local internal-test mode
		}
		tr := p.newHTTPTransport(cfg)
		cache[device] = tr
		return tr
	}
	if insecure && p.trInsecure != nil {
		return p.trInsecure
	}
	if !insecure && p.trSecure != nil {
		return p.trSecure
	}
	var cfg *tls.Config
	if insecure {
		cfg = &tls.Config{InsecureSkipVerify: true} // explicit local internal-test mode
	}
	tr := p.newHTTPTransport(cfg)
	if insecure {
		p.trInsecure = tr
	} else {
		p.trSecure = tr
	}
	return tr
}

func (p *Proxy) newHTTPTransport(tlsConfig *tls.Config) *http.Transport {
	var upstream func(*http.Request) (*url.URL, error)
	if p.UpstreamProxy != nil {
		upstream = http.ProxyURL(p.UpstreamProxy)
	}
	tr := &http.Transport{
		Proxy:                  upstream,
		DialContext:            p.dial,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           100,
		IdleConnTimeout:        90 * time.Second,
		TLSHandshakeTimeout:    handshakeTimeout,
		ResponseHeaderTimeout:  p.responseTimeout(),
		MaxResponseHeaderBytes: headerMax,
		// Pass the app's own Accept-Encoding on, and the body as the
		// server sent it.
		DisableCompression: true,
	}
	if tlsConfig != nil {
		tr.TLSClientConfig = tlsConfig
	}
	return tr
}

// errRefusedAddr: the proxy does not connect there.
var errRefusedAddr = errors.New("Superman's proxy does not connect to this computer, or to link-local or multicast addresses")

func (p *Proxy) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if p.isSelf(addr) {
		return nil, errors.New("the request points back at Superman's proxy")
	}
	if p.Dial != nil {
		return p.Dial(ctx, network, addr)
	}
	// The address is checked as dialled, after the name is looked up, so
	// that no name (localhost., 127.1, one that resolves to this computer
	// or changes its answer) reaches it.
	d := net.Dialer{Timeout: handshakeTimeout, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if p.refusedAddr(ap.Addr()) {
			return errRefusedAddr
		}
		return nil
	}}
	return d.DialContext(ctx, network, addr)
}

// refusedAddr reports whether the proxy never connects to ip: this
// computer (loopback, unspecified, the addresses of its interfaces),
// link-local (cloud metadata at 169.254.169.254 included), multicast and
// broadcast. Other addresses on the phone's network stay reachable: the
// phone reaches them by itself anyway, and apps use them (a printer, a
// NAS, a TV).
func (p *Proxy) refusedAddr(ip netip.Addr) bool {
	ip = ip.WithZone("").Unmap()
	switch {
	case !ip.IsValid(), ip.IsLoopback(), ip.IsUnspecified(), ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(),
		ip.IsInterfaceLocalMulticast(), ip.IsMulticast():
		return true
	case ip.Is4() && (ip.As4()[0] == 0 || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255})):
		return true
	}
	return p.ownAddr(ip)
}

// ownAddr reports whether ip is one of this computer's addresses, read
// again every few seconds.
func (p *Proxy) ownAddr(ip netip.Addr) bool {
	p.ownMu.Lock()
	defer p.ownMu.Unlock()
	if p.own == nil || time.Since(p.ownAt) > 10*time.Second {
		own := map[netip.Addr]bool{}
		if addrs, err := net.InterfaceAddrs(); err == nil {
			for _, a := range addrs {
				if n, ok := a.(*net.IPNet); ok {
					if x, ok := netip.AddrFromSlice(n.IP); ok {
						own[x.Unmap()] = true
					}
				}
			}
		}
		p.own, p.ownAt = own, time.Now()
	}
	return p.own[ip]
}

// connect answers CONNECT: it decrypts the connection when the phone
// accepts the CA's certificate for the host, and passes it through
// untouched otherwise. A blocked host, whether the CONNECT, the TLS server
// name or a request inside names it, is not decrypted.
func (p *Proxy) connect(c *idleConn, br *bufio.Reader, req *http.Request, cx conn) {
	target := hostPort(req.Host, "443")
	host, port, _ := net.SplitHostPort(target)
	if p.isSelf(target) {
		writeError(c, http.StatusForbidden, "That is Superman's proxy itself.")
		return
	}
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	start := p.now()
	gen := p.gen(cx.device)
	keep := p.Record == nil || p.Record(cx.device)
	if name := p.blockedName(cx.device, host); name != "" {
		p.keep(keep, gen, blockedRequest(cx, start, "https://"+name, name), Bodies{})
		p.tunnel(c, br, target, name, cx, start, false, "", gen)
		return
	}
	if p.isPinned(host) {
		p.tunnel(c, br, target, host, cx, start, keep, "passed through: this host refused Superman's certificate earlier", gen)
		return
	}
	c.wait = handshakeTimeout
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	if first[0] != 0x16 { // not a TLS handshake
		c.wait = 0
		p.tunnel(c, br, target, host, cx, start, keep, "passed through: not TLS", gen)
		return
	}
	// The handshake's bytes are kept until its server name is known, so
	// that a blocked one still passes through untouched: nothing has been
	// answered yet, and they are sent on as they came.
	hc := &helloConn{Conn: c, r: br, keeping: true}
	var sni, why string
	tc := tls.Server(hc, &tls.Config{
		GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			sni = strings.ToLower(strings.TrimSuffix(h.ServerName, "."))
			switch {
			case sni != "" && p.blocked(cx.device, sni):
				why = "blocked"
				hc.muted = true
				return nil, errBlockedName
			case sni != "" && net.ParseIP(host) == nil && sni != strings.ToLower(strings.TrimSuffix(host, ".")):
				why = "mismatch"
				return nil, errOtherName
			}
			hc.keeping = false
			hc.kept = nil
			return nil, nil
		},
		GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			name := sni
			if name == "" {
				name = host
			}
			return p.CA.Leaf(name)
		},
		NextProtos: []string{"h2", "http/1.1"},
		MinVersion: tls.VersionTLS12,
	})
	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	err = tc.HandshakeContext(ctx)
	cancel()
	switch why {
	case "blocked":
		c.wait = 0
		if hc.over {
			return // too much to send on as it came
		}
		p.keep(keep, gen, blockedRequest(cx, start, "https://"+sni, sni), Bodies{})
		p.tunnel(c, io.MultiReader(bytes.NewReader(hc.kept), br), target, sni, cx, start, false, "", gen)
		return
	case "mismatch":
		p.keep(keep, gen, Request{Device: cx.device, Client: cx.client, Start: start, End: time.Now(), Method: http.MethodConnect,
			URL: "https://" + target, Host: host, Failed: true,
			Note: "refused: the app's handshake named another host (" + sni + ") than the one it connected to"}, Bodies{})
		return
	}
	c.wait = 0
	refused := func(why string) {
		p.pin(host)
		p.keep(keep, gen, Request{Device: cx.device, Client: cx.client, Start: start, End: time.Now(), Method: http.MethodConnect,
			URL: "https://" + target, Host: host, Failed: true, Note: why}, Bodies{})
	}
	if err != nil {
		refused("the phone refused Superman's certificate (it is not trusted there, or the app pins its own); this host passes through without decryption for a while")
		return
	}
	state := tc.ConnectionState()
	cx.tls = &state
	name := host
	if sni != "" {
		name = sni
	}
	upstream := net.JoinHostPort(name, port)
	if state.NegotiatedProtocol == "h2" {
		p.serveHTTP2(tc, cx, upstream)
		return
	}
	lim := &headerLimit{r: tc, n: -1}
	tbr := bufio.NewReader(lim)
	served := 0
	for {
		r, err := readRequest(tbr, lim)
		if err != nil {
			if errors.Is(err, errHeaderTooLarge) {
				writeError(tc, http.StatusRequestHeaderFieldsTooLarge, "The request's headers are too large for Superman's proxy.")
			} else if served == 0 && !errors.Is(err, net.ErrClosed) && !isTimeout(err) {
				// An app that checks the certificate itself after the
				// handshake hangs up without a request.
				refused("the app hung up after the handshake, as one that pins its certificate does; this host passes through without decryption for a while")
			}
			return
		}
		if current, ok := p.takeAt(cx.listener, cx.client, cx.setup); !ok || current.device != cx.device {
			return
		}
		served++
		if h := hostOnly(r.Host); h != "" && p.blocked(cx.device, h) {
			// Only inside did the app name a blocked host: this request
			// is passed on and kept as its host only, the connection
			// ends, and the next ones to this address pass through
			// untouched.
			p.blockVia(host, h)
			p.forward(tc, tbr, r, cx, upstream, true)
			return
		}
		if !p.forward(tc, tbr, r, cx, upstream, true) {
			return
		}
	}
}

// serveHTTP2 owns a TLS connection after CONNECT negotiated h2. The HTTP/2
// server translates each stream into the same bounded Request/Bodies record
// used by the HTTP/1 path. This keeps the capture model protocol-neutral while
// preserving HTTP/2 multiplexing on the phone side.
func (p *Proxy) serveHTTP2(c net.Conn, cx conn, target string) {
	server := &http2.Server{}
	server.ServeConn(c, &http2.ServeConnOpts{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		p.forwardHTTP2(w, req, cx, target)
	})})
}

func (p *Proxy) forwardHTTP2(w http.ResponseWriter, req *http.Request, cx conn, target string) {
	start := p.now()
	gen := p.gen(cx.device)
	keep := p.Record == nil || p.Record(cx.device)
	if req.URL.Scheme == "" {
		req.URL.Scheme = "https"
	}
	if req.URL.Host == "" {
		req.URL.Host = target
	}
	req.RequestURI = ""
	host := hostOnly(req.Host)
	if host == "" {
		host = req.URL.Hostname()
	}
	r := Request{Device: cx.device, Client: cx.client, Start: start, Method: req.Method,
		Protocol: req.Proto, URL: displayURL(req, true), Host: host, Decrypted: true,
		TLS: tlsInfo(cx.tls), Headers: headerList(req.Header)}
	if err := p.emit(req.Context(), &Event{Kind: EventRequestHeaders, Request: &r, HTTPRequest: req}); err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected request: "+shortErr(err)
		p.keep(keep, gen, r, Bodies{})
		http.Error(w, "Superman's traffic plugin rejected this request.", http.StatusForbidden)
		return
	}
	r.Method, r.Host, r.URL, r.Headers = req.Method, hostOnly(req.Host), displayURL(req, true), headerList(req.Header)
	requestBody, _ := materializeSmallRequestBody(req)
	if err := p.emit(req.Context(), &Event{Kind: EventRequest, Request: &r, HTTPRequest: req, RequestBody: requestBody}); err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected request: "+shortErr(err)
		p.keep(keep, gen, r, Bodies{})
		http.Error(w, "Superman's traffic plugin rejected this request.", http.StatusForbidden)
		return
	}
	if p.blocked(cx.device, host) {
		keep = false
	}

	removeHop(req.Header)
	reqBody := &capture{}
	if req.Body != nil && req.Body != http.NoBody {
		if p.Plugins != nil {
			req.ContentLength = -1
			req.Header.Del("Content-Length")
		}
		req.Body = &teeBody{ReadCloser: req.Body, c: reqBody, onRead: func(payload []byte) ([]byte, bool, error) {
			chunk := StreamChunk{At: time.Now(), FromClient: true, Payload: payload}
			if err := p.emit(req.Context(), &Event{Kind: EventRequestBodyChunk, Request: &r, Chunk: &chunk}); err != nil {
				return nil, false, err
			}
			return chunk.Payload, !chunk.Drop, nil
		}}
	}
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	resp, err := p.transport(cx.device).RoundTrip(req.WithContext(ctx))
	if err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, shortErr(err)
		r.Sent = reqBody.n
		_ = p.emit(req.Context(), &Event{Kind: EventError, Request: &r, HTTPRequest: req, Err: err})
		http.Error(w, "Superman's proxy could not reach the server: "+shortErr(err), http.StatusBadGateway)
		p.keep(keep, gen, r, Bodies{Request: reqBody.bytes(), RequestCut: reqBody.cut(), RequestType: req.Header.Get("Content-Type"), RequestEncoding: req.Header.Get("Content-Encoding")})
		return
	}
	defer resp.Body.Close()
	r.Status, r.ResponseHeaders = resp.StatusCode, headerList(resp.Header)
	if err := p.emit(req.Context(), &Event{Kind: EventResponseHeaders, Request: &r, HTTPRequest: req, HTTPResponse: resp}); err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected response: "+shortErr(err)
		p.keep(keep, gen, r, Bodies{Request: reqBody.bytes(), RequestCut: reqBody.cut(), RequestType: req.Header.Get("Content-Type"), RequestEncoding: req.Header.Get("Content-Encoding")})
		http.Error(w, "Superman's traffic plugin rejected this response.", http.StatusBadGateway)
		return
	}
	responseHooked := false
	if p.Plugins != nil {
		if body, ok := materializeSmallResponseBody(resp); ok {
			if err := p.emit(req.Context(), &Event{Kind: EventResponse, Request: &r, HTTPRequest: req, HTTPResponse: resp, RequestBody: reqBody.bytes(), ResponseBody: body}); err != nil {
				r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected response: "+shortErr(err)
				p.keep(keep, gen, r, Bodies{Request: reqBody.bytes(), Response: body, RequestType: req.Header.Get("Content-Type"), ResponseType: resp.Header.Get("Content-Type")})
				http.Error(w, "Superman's traffic plugin rejected this response.", http.StatusBadGateway)
				return
			}
			responseHooked = true
			r.Status, r.ResponseHeaders = resp.StatusCode, headerList(resp.Header)
		}
	}
	r.ResponseHeaders = headerList(resp.Header)
	if p.Plugins != nil {
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
	}
	for name, values := range resp.Header {
		if strings.EqualFold(name, "Connection") || strings.EqualFold(name, "Transfer-Encoding") || strings.EqualFold(name, "Upgrade") {
			continue
		}
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	for name := range resp.Trailer {
		w.Header().Add("Trailer", name)
	}
	w.WriteHeader(resp.StatusCode)
	respBody := &capture{}
	_, copyErr := io.Copy(w, &teeBody{ReadCloser: resp.Body, c: respBody, onRead: func(payload []byte) ([]byte, bool, error) {
		chunk := StreamChunk{At: time.Now(), FromClient: false, Payload: payload}
		if err := p.emit(req.Context(), &Event{Kind: EventResponseBodyChunk, Request: &r, Chunk: &chunk}); err != nil {
			return nil, false, err
		}
		return chunk.Payload, !chunk.Drop, nil
	}})
	r.End, r.Sent, r.Received = time.Now(), reqBody.n, respBody.n
	r.RequestTrailers, r.ResponseTrailers = headerList(req.Trailer), headerList(resp.Trailer)
	for name, values := range resp.Trailer {
		w.Header()[http.TrailerPrefix+name] = append([]string(nil), values...)
	}
	if copyErr != nil {
		r.Failed, r.Note = true, "the connection to the phone broke: "+shortErr(copyErr)
	}
	p.keep(keep, gen, r, Bodies{
		Request: reqBody.bytes(), RequestCut: reqBody.cut(), RequestType: req.Header.Get("Content-Type"), RequestEncoding: req.Header.Get("Content-Encoding"),
		Response: respBody.bytes(), ResponseCut: respBody.cut(), ResponseType: resp.Header.Get("Content-Type"), ResponseEncoding: resp.Header.Get("Content-Encoding"),
	})
	if !responseHooked {
		_ = p.emit(req.Context(), &Event{Kind: EventResponse, Request: &r, HTTPRequest: req, HTTPResponse: resp, RequestBody: reqBody.bytes(), ResponseBody: respBody.bytes()})
	}
	_ = p.emit(req.Context(), &Event{Kind: EventFlowEnd, Request: &r})
}

var (
	errBlockedName = errors.New("traffic: the handshake names a blocked host")
	errOtherName   = errors.New("traffic: the handshake names another host than the CONNECT")
)

// helloConn keeps the bytes the TLS handshake reads, up to helloMax, and
// sends nothing to the phone while muted.
type helloConn struct {
	net.Conn
	r       io.Reader
	keeping bool
	over    bool // more than helloMax came
	kept    []byte
	muted   bool
}

func (h *helloConn) Read(b []byte) (int, error) {
	n, err := h.r.Read(b)
	if h.keeping && n > 0 {
		if len(h.kept)+n > helloMax {
			h.over, h.keeping, h.kept = true, false, nil
		} else {
			h.kept = append(h.kept, b[:n]...)
		}
	}
	return n, err
}

func (h *helloConn) Write(b []byte) (int, error) {
	if h.muted {
		return len(b), nil
	}
	return h.Conn.Write(b)
}

// blockedName returns the blocked host a CONNECT host stands for: itself
// when it is blocked, or the blocked host an app named inside an earlier
// connection to it (blockVia); "" when none.
func (p *Proxy) blockedName(device, host string) string {
	if p.blocked(device, host) {
		return host
	}
	p.mu.Lock()
	v, ok := p.via[strings.ToLower(host)]
	p.mu.Unlock()
	if ok && time.Now().Before(v.until) && p.blocked(device, v.host) {
		return v.host
	}
	return ""
}

// blockVia notes that connections to the CONNECT host addr carry the
// blocked host, for pinnedFor.
func (p *Proxy) blockVia(addr, host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.via == nil || len(p.via) >= pinnedMax {
		p.via = map[string]viaHost{}
	}
	p.via[strings.ToLower(addr)] = viaHost{host: strings.ToLower(host), until: time.Now().Add(pinnedFor)}
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func (p *Proxy) pin(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pinned == nil || len(p.pinned) >= pinnedMax {
		p.pinned = map[string]time.Time{}
	}
	p.pinned[strings.ToLower(host)] = time.Now().Add(pinnedFor)
}

func (p *Proxy) isPinned(host string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	until, ok := p.pinned[strings.ToLower(host)]
	return ok && time.Now().Before(until)
}

// Pinned lists the hosts that pass through now.
func (p *Proxy) Pinned() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for h, until := range p.pinned {
		if time.Now().Before(until) {
			out = append(out, h)
		}
	}
	return out
}

// tunnel passes a connection through untouched, and keeps it as one
// request that was not decrypted.
func (p *Proxy) tunnel(c net.Conn, br io.Reader, target, host string, cx conn, start time.Time, keep bool, note string, gen int) {
	if ic, ok := c.(*idleConn); ok {
		// A tunnel may rightly stay quiet for long (a push connection).
		ic.off = true
		_ = ic.SetReadDeadline(time.Time{})
	}
	r := Request{Device: cx.device, Client: cx.client, Start: start, Method: http.MethodConnect,
		URL: "https://" + target, Host: host, Note: note}
	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	up, err := p.dial(ctx, "tcp", target)
	cancel()
	if err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, shortErr(err)
		p.keep(keep, gen, r, Bodies{})
		return
	}
	defer up.Close()
	var sent, recv int64
	done := make(chan struct{}, 2)
	go func() {
		sent, _ = io.Copy(up, br)
		closeWrite(up)
		done <- struct{}{}
	}()
	go func() {
		recv, _ = io.Copy(c, up)
		closeWrite(c)
		done <- struct{}{}
	}()
	<-done
	// One side is done; give the other a moment to finish.
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_ = up.SetDeadline(time.Now().Add(5 * time.Second))
	<-done
	r.End, r.Sent, r.Received = time.Now(), sent, recv
	p.keep(keep, gen, r, Bodies{})
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// Port returns the port of an address Listen returned.
func Port(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}
