package gateway

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/saturn-ai-666/saturn-superman/internal/driver"
	"github.com/saturn-ai-666/saturn-superman/internal/history"
	"github.com/saturn-ai-666/saturn-superman/internal/traffic"
)

// Superman's own traffic capture (docs/notes/traffic-capture.md): one HTTP
// proxy on the computer (traffic.Proxy), only on the address a phone whose
// Read network traffic switch is on reaches, and taking connections only
// from that phone's own addresses. A single iPhone without a reachable
// address can register its source address by opening its certificate link.
// The registration is reused on the same desktop interface after a restart.
// It listens at two ports:
//
//   - The setup port (TrafficPort+1), whenever the switch is on: it hands
//     out the certificate and a PAC file naming the proxy port, and
//     proxies nothing.
//   - The proxy port (TrafficPort), whenever an iPhone has capture enabled
//     and is connected, or when another phone has a task or local monitor.
//
// What it sees stays in memory (traffic.Store) and is dropped when the task
// ends unless the local monitor is on. Hosts on the blocklist (traffic.BlockedHosts and the
// person's own, SetTrafficBlocklist) pass through undecrypted.
//
// The phone reaches it in one of two ways:
//
//   - The person sets the phone's Wi-Fi proxy to Automatic with the PAC
//     URL Superman shows (iPhone, Android). Superman learns the phone's address
//     from its connection (driver.NetAddresser) and listens on this
//     computer's address on the same network.
//   - Android only, when the person turns on Route through Superman during
//     tasks: Superman has the phone's 127.0.0.1:port reach the computer over
//     adb (adb reverse) and sets the phone's global HTTP proxy to it for
//     the task (driver.ProxyRouter). The port is the proxy's, or any free
//     one on this computer's loopback when another program holds that
//     there. It notes the setting it found first
//     (history traffic_routes) and puts it back when the task ends, the
//     switch goes off, the phone is removed, Superman stops, and at the next
//     start after a crash. Never through an agent tool.

// TrafficPort is the port Superman's proxy listens at, unless
// Options.TrafficPort says another.
const TrafficPort = 9277

// Why a phone's traffic is not being captured (TrafficSetup.Problem).
const (
	// TrafficNoAddress: Superman knows no address of the phone on a network
	// this computer is on (an iPhone on its cable only, a phone on mobile
	// data), and the phone is not routed over its cable.
	TrafficNoAddress = "no_address"
	// TrafficListenFailed: another program holds the setup or proxy port
	// at the address the phone reaches (TrafficSetup.ProblemAddr), so the
	// phone's Wi-Fi proxy cannot reach Superman. The cable route is not
	// affected.
	TrafficListenFailed = "listen_failed"
	// TrafficRouteListenFailed: Superman could not listen on this computer's
	// loopback for the cable route, at its port or any other. The Wi-Fi
	// proxy is not affected.
	TrafficRouteListenFailed = "route_listen_failed"
	// TrafficNoCA: the certificate authority could not be read or made.
	TrafficNoCA = "no_ca"
	// TrafficRouteFailed: setting the Android phone's proxy failed.
	TrafficRouteFailed = "route_failed"
	// TrafficRouteBusy: another phone is routed through its cable already;
	// one at a time.
	TrafficRouteBusy = "route_busy"
)

// captureState is the gateway's capture. Its lock is taken after g.mu,
// never before.
type captureState struct {
	store          *traffic.Store
	streams        *traffic.StreamStore
	plugins        *traffic.PluginRegistry
	events         *traffic.EventHub
	managedPlugins []*traffic.ProcessPlugin
	kick           chan struct{}
	// syncMu makes sync passes take turns.
	syncMu sync.Mutex

	mu            sync.Mutex
	ca            *traffic.CA
	proxy         *traffic.Proxy
	http3         *traffic.HTTP3Proxy
	transparent   traffic.TransparentAdapter
	caErr         error
	clients       map[netip.Addr]string // the switched-on phones' addresses, to their ids: for the setup files
	tasks         map[netip.Addr]string // those of the phones whose task runs: for the proxy
	manual        *manualProxy
	manualClients map[string]history.TrafficManualClient
	routed        string                  // the phone that reaches the proxy over adb reverse, at 127.0.0.1
	listen        map[string][]string     // by phone: the proxy's addresses it uses during tasks
	setupAt       map[string][]string     // by phone: the setup listeners' addresses
	certAt        map[string]netip.Prefix // setup listeners and their optional iPhone certificate-link subnet
	certKey       string
	problem       map[string]string    // by phone: why nothing listens for it
	failAt        map[string]string    // by phone: the address it could not listen at, for TrafficListenFailed
	hidden        map[string]int       // by phone: requests left out while the person held it
	blocked       map[string][]string  // by phone: the hosts the person blocked
	routes        map[string]liveRoute // routes made in this run
	pending       []history.TrafficRoute
	addrs         map[string]addrSeen
}

type manualProxy struct {
	device               string
	prefix               netip.Prefix
	setupAddr, proxyAddr string
}

type liveRoute struct {
	history.TrafficRoute
	router driver.ProxyRouter
}

type addrSeen struct {
	addrs []netip.Addr
	at    time.Time
}

// addrFresh is how long a phone's addresses are taken as they were read.
const addrFresh = 30 * time.Second

func (g *Gateway) initCapture() {
	g.cap.store = traffic.NewStore(0, 0)
	g.cap.streams = traffic.NewStreamStore(0, 0)
	g.cap.plugins = traffic.NewPluginRegistry()
	g.cap.events = traffic.NewEventHub()
	g.cap.managedPlugins = nil
	g.cap.kick = make(chan struct{}, 1)
	g.cap.clients = map[netip.Addr]string{}
	g.cap.tasks = map[netip.Addr]string{}
	g.cap.listen = map[string][]string{}
	g.cap.setupAt = map[string][]string{}
	g.cap.manualClients = map[string]history.TrafficManualClient{}
	g.cap.certKey = rand.Text()
	g.cap.problem = map[string]string{}
	g.cap.failAt = map[string]string{}
	g.cap.hidden = map[string]int{}
	g.cap.blocked = map[string][]string{}
	g.cap.routes = map[string]liveRoute{}
	g.cap.addrs = map[string]addrSeen{}
	if g.store != nil {
		// Settings a Superman that crashed left on phones, to put back.
		if rs, err := g.store.TrafficRoutes(context.Background()); err == nil {
			g.cap.pending = rs
		} else {
			g.log.Warn("history: traffic routes", "err", err)
		}
		if bl, err := g.store.TrafficBlocklists(context.Background()); err == nil {
			g.cap.blocked = bl
		} else {
			g.log.Warn("history: traffic blocklists", "err", err)
		}
		if clients, err := g.store.TrafficManualClients(context.Background()); err == nil {
			g.cap.manualClients = clients
		} else {
			g.log.Warn("history: manual proxy clients", "err", err)
		}
	}
}

func (g *Gateway) trafficPort() int {
	if g.opt.TrafficPort > 0 {
		return g.opt.TrafficPort
	}
	return TrafficPort
}

func (g *Gateway) trafficSetupPort() int {
	if g.opt.TrafficSetupPort > 0 {
		return g.opt.TrafficSetupPort
	}
	return g.trafficPort() + 1
}

func (g *Gateway) trafficHTTP3Port() int {
	if g.opt.TrafficHTTP3Port > 0 {
		return g.opt.TrafficHTTP3Port
	}
	return g.trafficPort()
}

// captureSoon asks the capture loop to look again now.
func (g *Gateway) captureSoon() {
	select {
	case g.cap.kick <- struct{}{}:
	default:
	}
}

func (g *Gateway) captureLoop() {
	defer g.wg.Done()
	every := 5 * g.opt.DiscoverEvery
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-g.ctx.Done():
			return
		case <-t.C:
		case <-g.cap.kick:
		}
		ctx, cancel := context.WithTimeout(g.ctx, 20*time.Second)
		g.syncCapture(ctx)
		cancel()
	}
}

// proxyLocked returns the proxy, making it and loading the certificate
// authority the first time, and again when the authority is due for
// renewal (traffic.LoadCA makes the new one). The caller holds g.cap.mu.
func (g *Gateway) proxyLocked() (*traffic.Proxy, error) {
	c := &g.cap
	if c.proxy != nil && g.opt.TrafficCA == nil && c.ca.NeedsRenewal(time.Now()) {
		g.log.Info("traffic: renewing the certificate authority", "expires", c.ca.Expires())
		if c.transparent != nil {
			_ = c.transparent.Close()
			c.transparent = nil
		}
		c.proxy.Close()
		if c.http3 != nil {
			_ = c.http3.Close()
		}
		c.proxy, c.http3, c.ca = nil, nil, nil
	}
	if c.proxy != nil {
		return c.proxy, nil
	}
	if c.ca == nil {
		ca := g.opt.TrafficCA
		var err error
		switch {
		case ca != nil:
		case g.opt.DataDir != "":
			ca, err = traffic.LoadCA(filepath.Clean(g.opt.DataDir), g.opt.TrafficKeys)
		default:
			ca, err = traffic.NewCA()
		}
		if err != nil {
			c.caErr = err
			return nil, err
		}
		c.ca, c.caErr = ca, nil
	}
	c.proxy = &traffic.Proxy{CA: c.ca, Store: c.store, Plugins: c.plugins, Events: c.events, Client: g.trafficClient, ListenerClient: g.trafficListenerClient,
		AllowSetupRequest: g.allowTrafficSetupRequest, Record: g.recordTraffic, Now: stamp,
		Blocked: g.trafficBlocked, AllowInvalidTLS: g.TrafficAllowInvalidTLS,
		TLSClientConfig: g.opt.TrafficTLSClientConfig,
		UpstreamProxy:   g.opt.TrafficUpstreamProxy,
		Transport:       g.opt.TrafficTransport, Dial: g.opt.TrafficDial, Log: g.log}
	return c.proxy, nil
}

func (g *Gateway) TrafficCertificateProfile() ([]byte, error) {
	g.cap.syncMu.Lock()
	defer g.cap.syncMu.Unlock()
	g.cap.mu.Lock()
	proxy, err := g.proxyLocked()
	g.cap.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return proxy.CA.IOSProfile()
}

// trafficBlocked is the proxy's Blocked: the built-in list and the hosts
// the person blocked for the phone.
func (g *Gateway) trafficBlocked(id, host string) bool {
	g.cap.mu.Lock()
	extra := g.cap.blocked[id]
	g.cap.mu.Unlock()
	return traffic.Blocked(host, extra)
}

// trafficClient is the proxy's Client: setup files go to any phone whose
// switch is on; the proxy takes a task or monitored phone, and at 127.0.0.1
// it is the one routed over its cable.
func (g *Gateway) trafficClient(addr netip.Addr, setup bool) (string, bool) {
	g.cap.mu.Lock()
	defer g.cap.mu.Unlock()
	if setup {
		id, ok := g.cap.clients[addr]
		return id, ok
	}
	if id, ok := g.cap.tasks[addr]; ok {
		return id, true
	}
	if addr.IsLoopback() && g.cap.routed != "" {
		return g.cap.routed, true
	}
	return "", false
}

func (g *Gateway) trafficListenerClient(listener string, addr netip.Addr, setup bool) (string, bool) {
	g.cap.mu.Lock()
	manual := g.cap.manual
	if manual != nil {
		id := manual.device
		switch {
		case setup && listener == manual.setupAddr:
			ok := addr.Is4() && addr.IsPrivate()
			g.cap.mu.Unlock()
			return id, ok
		case !setup && listener == manual.proxyAddr:
			client := g.cap.manualClients[id]
			ok := client.LAN == manual.prefix && addr.IsValid() && addr == client.Addr
			g.cap.mu.Unlock()
			return id, ok
		}
	}
	if setup {
		if id, ok := g.cap.clients[addr]; ok {
			g.cap.mu.Unlock()
			return id, true
		}
		prefix, active := g.cap.certAt[listener]
		g.cap.mu.Unlock()
		return "", active && addr.IsValid() && (addr == listenerAddr(listener) || prefix.Contains(addr))
	}
	g.cap.mu.Unlock()
	return g.trafficClient(addr, setup)
}

func listenerAddr(listener string) netip.Addr {
	host, _, err := net.SplitHostPort(listener)
	if err != nil {
		return netip.Addr{}
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return addr.Unmap()
}

func (g *Gateway) allowTrafficSetupRequest(listener string, addr netip.Addr, req *http.Request) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cap.mu.Lock()
	defer g.cap.mu.Unlock()
	cert := req.Method == http.MethodGet && req.URL.Path == traffic.CertPath
	local := addr.IsValid() && addr == listenerAddr(listener)
	manual := g.cap.manual
	if manual != nil && listener == manual.setupAddr {
		if local {
			return cert
		}
		if !cert || !addr.Is4() || !addr.IsPrivate() || req.URL.Query().Get("key") != g.cap.certKey {
			return false
		}
		id := manual.device
		if dev := g.devices[id]; g.closed || dev == nil || dev.dev == nil || !g.trafficOn[id] {
			return false
		}
		client := history.TrafficManualClient{LAN: manual.prefix, Addr: addr}
		if g.cap.manualClients[id] != client {
			g.cap.manualClients[id] = client
			if g.store != nil {
				g.rec.do(func(ctx context.Context) error { return g.store.SetTrafficManualClient(ctx, id, client) })
			}
		}
		return true
	}
	if _, ok := g.cap.clients[addr]; ok {
		return true
	}
	prefix, active := g.cap.certAt[listener]
	return active && cert && (local || prefix.Contains(addr) && req.URL.Query().Get("key") == g.cap.certKey)
}

func (g *Gateway) forgetTrafficManualClient(id string) {
	g.cap.mu.Lock()
	delete(g.cap.manualClients, id)
	g.cap.mu.Unlock()
}

func (g *Gateway) locallyCapturingLocked(d *device) bool {
	return g.trafficMonitor[d.id] || d.provider.Platform() == driver.IOS
}

// recordTraffic is the proxy's Record: requests are kept during capture,
// except while the person holds the phone in an agent handoff.
func (g *Gateway) recordTraffic(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.devices[id]
	if d == nil || d.dev == nil || !g.trafficOn[id] || (d.lease == nil && !g.locallyCapturingLocked(d)) {
		return false
	}
	if d.quietWhy != 0 {
		g.cap.mu.Lock()
		g.cap.hidden[id]++
		g.cap.mu.Unlock()
		return false
	}
	return true
}

// dropTraffic forgets what was captured of a phone. Callers may hold g.mu.
func (g *Gateway) dropTraffic(id string) {
	// Keep the bounded in-memory capture for the local monitor. SetTraffic
	// false removes trafficOn before calling this function, and task teardown
	// clears it when no monitor is active.
	if d := g.devices[id]; d != nil && g.trafficOn[id] && g.locallyCapturingLocked(d) {
		return
	}
	g.cap.store.Drop(id)
	g.cap.mu.Lock()
	delete(g.cap.hidden, id)
	g.cap.mu.Unlock()
}

// captureWant is one phone the capture is for.
type captureWant struct {
	id       string
	provider driver.Provider
	running  bool // the proxy listens for this phone
	route    bool // through its cable, by the person's switch
}

// syncCapture opens and closes the proxy's listeners and the Android
// routes for what runs now: the setup listener for every switched-on phone,
// and the proxy for iPhones and phones with a task or local monitor.
func (g *Gateway) syncCapture(ctx context.Context) {
	g.cap.syncMu.Lock()
	defer g.cap.syncMu.Unlock()
	var want []captureWant
	g.mu.Lock()
	if !g.closed {
		for id, d := range g.devices {
			if !g.trafficOn[id] || d.dev == nil {
				continue
			}
			running := d.lease != nil && !d.lease.ended || g.locallyCapturingLocked(d)
			want = append(want, captureWant{id: id, provider: d.provider, running: running, route: running && g.trafficRoute[id]})
		}
	}
	g.mu.Unlock()
	slices.SortFunc(want, func(a, b captureWant) int {
		switch {
		case a.id < b.id:
			return -1
		case a.id > b.id:
			return 1
		}
		return 0
	})

	g.restorePending(ctx)
	port, setupPort := g.trafficPort(), g.trafficSetupPort()

	// Routes no longer wanted go back first.
	g.cap.mu.Lock()
	var undo []liveRoute
	for id, r := range g.cap.routes {
		if !slices.ContainsFunc(want, func(w captureWant) bool { return w.id == id && w.route }) {
			undo = append(undo, r)
		}
	}
	g.cap.mu.Unlock()
	for _, r := range undo {
		g.unroute(ctx, r)
	}

	if len(want) == 0 {
		g.cap.mu.Lock()
		if t := g.cap.transparent; t != nil {
			_ = t.Close()
			g.cap.transparent = nil
		}
		g.cap.streams = traffic.NewStreamStore(0, 0)
		if p := g.cap.proxy; p != nil {
			p.Close()
		}
		if h3 := g.cap.http3; h3 != nil {
			_ = h3.Close()
		}
		g.cap.http3 = nil
		clear(g.cap.clients)
		clear(g.cap.tasks)
		g.cap.manual = nil
		clear(g.cap.listen)
		clear(g.cap.setupAt)
		clear(g.cap.certAt)
		clear(g.cap.problem)
		clear(g.cap.failAt)
		g.cap.routed = ""
		g.cap.mu.Unlock()
		return
	}

	g.cap.mu.Lock()
	p, err := g.proxyLocked()
	g.cap.mu.Unlock()
	if err != nil {
		g.log.Warn("traffic: certificate authority", "err", err)
		g.cap.mu.Lock()
		for _, w := range want {
			g.cap.problem[w.id] = TrafficNoCA
		}
		g.cap.mu.Unlock()
		return
	}
	// HTTP/3 uses UDP and is independent of the explicit HTTP proxy's TCP
	// listener. It is available to a transparent/TUN route; phones that only
	// use the Wi-Fi HTTP proxy continue to use the HTTP/1.1/2 path.
	g.cap.mu.Lock()
	if g.cap.http3 == nil {
		g.cap.http3 = &traffic.HTTP3Proxy{CA: g.cap.ca, Store: g.cap.store, Plugins: g.cap.plugins, Events: g.cap.events, Client: func(addr netip.Addr) (string, bool) {
			return g.trafficClient(addr, false)
		},
			Record: g.recordTraffic, AllowInvalidTLS: g.TrafficAllowInvalidTLS,
			TLSClientConfig: func(device, host string) *tls.Config {
				if g.opt.TrafficTLSClientConfig == nil {
					return nil
				}
				return g.opt.TrafficTLSClientConfig(device)
			}}
		if _, h3err := g.cap.http3.ListenAndServe(net.JoinHostPort("0.0.0.0", strconv.Itoa(g.trafficHTTP3Port()))); h3err != nil {
			g.log.Warn("traffic: HTTP/3 listen", "err", h3err)
			_ = g.cap.http3.Close()
			g.cap.http3 = nil
		}
	}
	g.cap.mu.Unlock()

	locals, err := g.localPrefixes()
	if err != nil {
		g.log.Warn("traffic: this computer's addresses", "err", err)
	}
	clients := map[netip.Addr]string{}
	tasks := map[netip.Addr]string{}
	listen := map[string][]string{}
	peers := g.tailnetPeers(ctx, locals)
	setupAt := map[string][]string{}
	certAt := map[string]netip.Prefix{}
	problem := map[string]string{}
	failAt := map[string]string{}
	var manual *manualProxy
	keep := map[string]bool{}
	if at := g.syncTransparent(ctx, want, locals, peers, p); at != "" {
		keep[at] = true
	}
	for _, w := range want {
		phoneAddrs := g.phoneAddrs(ctx, w)
		for _, a := range phoneAddrs {
			ip, ok := listenAddr(a, locals, peers)
			if !ok {
				continue
			}
			at := net.JoinHostPort(ip.String(), strconv.Itoa(port))
			sat := net.JoinHostPort(ip.String(), strconv.Itoa(setupPort))
			if _, err := p.ListenSetup(sat, at); err != nil {
				g.log.Warn("traffic: listen", "addr", sat, "err", err)
				problem[w.id], failAt[w.id] = TrafficListenFailed, sat
				continue
			}
			keep[sat] = true
			clients[a] = w.id
			if _, ok := certAt[sat]; !ok {
				certAt[sat] = netip.Prefix{}
			}
			if w.provider.Platform() == driver.IOS {
				for _, local := range locals {
					if local.Addr() == ip && !ip.IsLoopback() {
						certAt[sat] = local
						break
					}
				}
			}
			if !slices.Contains(setupAt[w.id], sat) {
				setupAt[w.id] = append(setupAt[w.id], sat)
			}
			if !w.running {
				continue
			}
			if _, err := p.Listen(at); err != nil {
				g.log.Warn("traffic: listen", "addr", at, "err", err)
				problem[w.id], failAt[w.id] = TrafficListenFailed, at
				continue
			}
			tasks[a] = w.id
			keep[at] = true
			if !slices.Contains(listen[w.id], at) {
				listen[w.id] = append(listen[w.id], at)
			}
		}
		if len(setupAt[w.id]) == 0 && problem[w.id] == "" && len(want) == 1 && !w.route && w.provider.Platform() == driver.IOS {
			g.cap.mu.Lock()
			savedLAN := g.cap.manualClients[w.id].LAN
			g.cap.mu.Unlock()
			if prefix := manualProxyPrefix(locals, savedLAN); prefix.IsValid() {
				proxyAddr := net.JoinHostPort(prefix.Addr().String(), strconv.Itoa(port))
				setupAddr := net.JoinHostPort(prefix.Addr().String(), strconv.Itoa(setupPort))
				if _, err := p.ListenSetup(setupAddr, proxyAddr); err != nil {
					g.log.Warn("traffic: listen for manual proxy setup", "addr", setupAddr, "err", err)
					problem[w.id], failAt[w.id] = TrafficListenFailed, setupAddr
				} else {
					keep[setupAddr] = true
					setupAt[w.id] = []string{setupAddr}
					manual = &manualProxy{device: w.id, prefix: prefix, setupAddr: setupAddr, proxyAddr: proxyAddr}
					if _, err := p.Listen(proxyAddr); err != nil {
						g.log.Warn("traffic: listen for manual phone proxy", "addr", proxyAddr, "err", err)
						problem[w.id], failAt[w.id] = TrafficListenFailed, proxyAddr
					} else {
						keep[proxyAddr] = true
						listen[w.id] = []string{proxyAddr}
					}
				}
			}
		}
		if w.route {
			if at, why := g.route(ctx, p, w, port); why != "" {
				problem[w.id] = why
				delete(failAt, w.id)
			} else {
				keep[at] = true
			}
		}
		if len(setupAt[w.id]) == 0 && problem[w.id] == "" && !w.route {
			problem[w.id] = TrafficNoAddress
		}
	}
	for _, at := range p.Addrs() {
		if !keep[at] {
			p.Stop(at)
		}
	}
	g.cap.mu.Lock()
	g.cap.clients, g.cap.tasks, g.cap.manual, g.cap.listen, g.cap.setupAt, g.cap.problem, g.cap.failAt = clients, tasks, manual, listen, setupAt, problem, failAt
	g.cap.certAt = certAt
	g.cap.mu.Unlock()
}

func manualProxyPrefix(locals []netip.Prefix, savedLAN netip.Prefix) netip.Prefix {
	var first netip.Prefix
	for _, local := range locals {
		addr := local.Addr()
		if addr.Is4() && addr.IsPrivate() && local.Bits() >= 8 && local.Bits() < 32 {
			if local == savedLAN {
				return local
			}
			if !first.IsValid() {
				first = local
			}
		}
	}
	return first
}

// syncTransparent enables the privileged Windows packet adapter only when
// explicitly requested. The normal Wi-Fi proxy remains independent, so a
// missing elevation/driver never prevents ordinary HTTP capture.
func (g *Gateway) syncTransparent(ctx context.Context, want []captureWant, locals []netip.Prefix, peers map[netip.Addr]bool, p *traffic.Proxy) string {
	wanted := slices.ContainsFunc(want, func(w captureWant) bool { return w.running })
	g.cap.mu.Lock()
	existing := g.cap.transparent
	g.cap.mu.Unlock()
	if !g.opt.TrafficTransparent || !wanted {
		if existing != nil {
			_ = existing.Close()
			g.cap.mu.Lock()
			if g.cap.transparent == existing {
				g.cap.transparent = nil
			}
			g.cap.mu.Unlock()
		}
		return ""
	}
	if existing != nil {
		tcp, _, _ := existing.ListenerAddresses()
		return tcp
	}

	devices := map[netip.Addr]string{}
	var selected netip.Addr
	for _, w := range want {
		if !w.running {
			continue
		}
		for _, phone := range g.phoneAddrs(ctx, w) {
			phone = phone.Unmap()
			devices[phone] = w.id
			if !selected.IsValid() {
				if at, ok := listenAddr(phone, locals, peers); ok {
					selected = at
				}
			}
		}
	}
	if g.opt.TrafficTransparentIP.IsValid() {
		selected = g.opt.TrafficTransparentIP.Unmap()
	}
	if !selected.IsValid() || selected.IsLoopback() || selected.IsUnspecified() {
		g.log.Warn("traffic: transparent adapter has no usable local interface address")
		return ""
	}
	deviceFor := func(addr netip.Addr) (string, bool) {
		id, ok := devices[addr.Unmap()]
		return id, ok
	}
	g.cap.mu.Lock()
	ca, store, plugins, events := g.cap.ca, g.cap.store, g.cap.plugins, g.cap.events
	streamStore := g.cap.streams
	if streamStore == nil {
		streamStore = traffic.NewStreamStore(512, 16<<20)
		g.cap.streams = streamStore
	}
	g.cap.mu.Unlock()
	stream := &traffic.StreamProxy{Store: streamStore, Plugins: plugins, Events: events}
	h3 := &traffic.HTTP3Proxy{CA: ca, Store: store, Plugins: plugins, Events: events, Record: g.recordTraffic,
		TLSClientConfig: func(device, _ string) *tls.Config {
			if g.opt.TrafficTLSClientConfig == nil {
				return nil
			}
			return g.opt.TrafficTLSClientConfig(device)
		}}
	transparentOptions := traffic.WinDivertTransparentOptions{
		LocalIP: selected, Device: deviceFor, TCP: p, UDP: stream, HTTP3: h3,
		Filter: g.opt.TrafficTransparentFilter,
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		tcpPort := g.opt.TrafficTransparentTCPPort
		if tcpPort <= 0 {
			tcpPort = g.trafficPort() + 2
		}
		udpPort := g.opt.TrafficTransparentUDPPort
		if udpPort <= 0 {
			udpPort = g.trafficPort() + 3
		}
		h3Port := g.opt.TrafficTransparentHTTP3Port
		if h3Port <= 0 {
			h3Port = g.trafficHTTP3Port() + 4
		}
		transparentOptions.TCPAddress = net.JoinHostPort(selected.String(), strconv.Itoa(tcpPort))
		transparentOptions.UDPAddress = net.JoinHostPort(selected.String(), strconv.Itoa(udpPort))
		transparentOptions.HTTP3Address = net.JoinHostPort(selected.String(), strconv.Itoa(h3Port))
	}
	adapter, err := traffic.StartTransparent(transparentOptions)
	if err != nil {
		g.log.Warn("traffic: transparent adapter", "err", err)
		return ""
	}
	g.cap.mu.Lock()
	if g.cap.transparent == nil {
		g.cap.transparent = adapter
		g.cap.mu.Unlock()
		tcp, udp, h3 := adapter.ListenerAddresses()
		g.log.Info("traffic: transparent listeners", "tcp", tcp, "udp", udp, "http3", h3)
		return tcp
	}
	other := g.cap.transparent
	g.cap.mu.Unlock()
	_ = adapter.Close()
	tcp, _, _ := other.ListenerAddresses()
	return tcp
}

// phoneAddrs returns a phone's addresses, read again when they are old.
func (g *Gateway) phoneAddrs(ctx context.Context, w captureWant) []netip.Addr {
	na, ok := w.provider.(driver.NetAddresser)
	if !ok {
		return nil
	}
	g.cap.mu.Lock()
	seen, ok := g.cap.addrs[w.id]
	g.cap.mu.Unlock()
	if ok && time.Since(seen.at) < addrFresh {
		return seen.addrs
	}
	addrs, err := na.PhoneAddrs(ctx, w.id)
	if err != nil {
		g.log.Debug("traffic: the phone's addresses", "device", w.id, "err", err)
	}
	g.cap.mu.Lock()
	g.cap.addrs[w.id] = addrSeen{addrs: addrs, at: time.Now()}
	g.cap.mu.Unlock()
	return addrs
}

// route points an Android phone's proxy at Superman over its cable, once
// per task. It returns the loopback address the proxy listens at for it,
// or why it could not.
//
// The port is the proxy's when it is free on this computer's loopback.
// When another program holds it there (Warp does, at 127.0.0.1:9277), any
// free port serves: adb reverse maps the same port on the phone to it, and
// the phone's proxy is set to that port. The route notes the port, so
// putting the setting back looks for that one.
func (g *Gateway) route(ctx context.Context, p *traffic.Proxy, w captureWant, port int) (string, string) {
	pr, ok := w.provider.(driver.ProxyRouter)
	if !ok {
		return "", TrafficRouteFailed
	}
	g.cap.mu.Lock()
	r, done := g.cap.routes[w.id]
	other := g.cap.routed != "" && g.cap.routed != w.id
	g.cap.mu.Unlock()
	if done {
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(r.Port)), ""
	}
	if other {
		return "", TrafficRouteBusy
	}
	want := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	at, err := p.Listen(want)
	if err != nil {
		g.log.Info("traffic: the proxy's port is taken on this computer's loopback; the cable route takes another", "addr", want, "err", err)
		if at, err = p.Listen("127.0.0.1:0"); err != nil {
			g.log.Warn("traffic: listen", "addr", "127.0.0.1:0", "err", err)
			return "", TrafficRouteListenFailed
		}
	}
	if _, ps, err := net.SplitHostPort(at); err == nil {
		port, _ = strconv.Atoi(ps)
	}
	prev, err := pr.ProxySetting(ctx, w.id)
	if err != nil {
		g.log.Warn("traffic: read the phone's proxy", "device", w.id, "err", err)
		return "", TrafficRouteFailed
	}
	prev = g.settingToRestore(w.id, prev)
	tr := history.TrafficRoute{DeviceID: w.id, Prev: prev, Port: port}
	// Noted before the phone changes, so that a crash in between still
	// puts it back.
	if g.store != nil {
		if err := g.store.SaveTrafficRoute(ctx, tr); err != nil {
			g.log.Warn("history: traffic route", "err", err)
			return "", TrafficRouteFailed
		}
	}
	if err := pr.RouteProxy(ctx, w.id, port); err != nil {
		g.log.Warn("traffic: route the phone", "device", w.id, "err", err)
		g.unroute(ctx, liveRoute{TrafficRoute: tr, router: pr})
		return "", TrafficRouteFailed
	}
	g.log.Info("traffic: routed the phone through Superman", "device", w.id, "port", port)
	g.cap.mu.Lock()
	g.cap.routes[w.id] = liveRoute{TrafficRoute: tr, router: pr}
	g.cap.routed = w.id
	g.cap.mu.Unlock()
	return at, ""
}

// settingToRestore is the proxy setting to put back on a phone that has
// cur now. When cur is Superman's own (an earlier route was never undone:
// the cable came out, or Superman crashed, and putting it back failed), the
// setting noted then is the one, and that note now belongs to the new
// route; without one, no proxy. Superman's own is never the one to put
// back.
func (g *Gateway) settingToRestore(id, cur string) string {
	g.cap.mu.Lock()
	defer g.cap.mu.Unlock()
	noted := ""
	if i := slices.IndexFunc(g.cap.pending, func(r history.TrafficRoute) bool { return r.DeviceID == id }); i >= 0 {
		noted = g.cap.pending[i].Prev
		g.cap.pending = slices.Delete(slices.Clone(g.cap.pending), i, i+1)
	}
	switch {
	case !supermanSetting(cur):
		return cur
	case !supermanSetting(noted):
		return noted
	}
	return ""
}

// supermanSetting reports whether an Android proxy setting points at Superman
// over the phone's cable (127.0.0.1 or localhost, any port).
func supermanSetting(s string) bool {
	host, _, err := net.SplitHostPort(s)
	return err == nil && (host == "127.0.0.1" || host == "localhost" || host == "::1")
}

// unroute puts a phone's proxy setting back. When the phone cannot be
// reached the route stays saved, and the next pass (or start) tries again.
func (g *Gateway) unroute(ctx context.Context, r liveRoute) {
	err := r.router.UnrouteProxy(ctx, r.DeviceID, r.Port, r.Prev)
	g.cap.mu.Lock()
	delete(g.cap.routes, r.DeviceID)
	if g.cap.routed == r.DeviceID {
		g.cap.routed = ""
	}
	if err != nil {
		g.cap.pending = append(g.cap.pending, r.TrafficRoute)
	}
	g.cap.mu.Unlock()
	if err != nil {
		g.log.Warn("traffic: put the phone's proxy back", "device", r.DeviceID, "err", err)
		return
	}
	g.log.Info("traffic: put the phone's proxy back", "device", r.DeviceID)
	if g.store != nil {
		if err := g.store.DeleteTrafficRoute(ctx, r.DeviceID); err != nil {
			g.log.Warn("history: traffic route", "err", err)
		}
	}
}

// restorePending puts back the settings of routes an earlier run (or a
// phone that was away) left, through whichever provider reaches the phone.
func (g *Gateway) restorePending(ctx context.Context) {
	g.cap.mu.Lock()
	pending := g.cap.pending
	g.cap.pending = nil
	g.cap.mu.Unlock()
	var left []history.TrafficRoute
	for _, r := range pending {
		done := false
		for _, p := range g.opt.Providers {
			pr, ok := p.(driver.ProxyRouter)
			if !ok {
				continue
			}
			if err := pr.UnrouteProxy(ctx, r.DeviceID, r.Port, r.Prev); err == nil {
				done = true
				break
			}
		}
		if !done {
			left = append(left, r)
			continue
		}
		g.log.Info("traffic: put back a phone's proxy from before", "device", r.DeviceID)
		if g.store != nil {
			if err := g.store.DeleteTrafficRoute(ctx, r.DeviceID); err != nil {
				g.log.Warn("history: traffic route", "err", err)
			}
		}
	}
	g.cap.mu.Lock()
	g.cap.pending = append(left, g.cap.pending...)
	g.cap.mu.Unlock()
}

// stopCapture ends the capture as Superman stops: listeners close and the
// phones' settings go back.
func (g *Gateway) stopCapture() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	g.syncCapture(ctx)
	g.cap.mu.Lock()
	managed := append([]*traffic.ProcessPlugin(nil), g.cap.managedPlugins...)
	g.cap.managedPlugins = nil
	plugins := g.cap.plugins
	g.cap.mu.Unlock()
	if plugins != nil {
		if err := plugins.Done(ctx); err != nil {
			g.log.Warn("traffic: plugin done", "err", err)
		}
	}
	for _, plugin := range managed {
		if err := plugin.Close(); err != nil {
			g.log.Warn("traffic: close process plugin", "err", err)
		}
	}
}

// localPrefixes returns this computer's addresses with their networks.
func (g *Gateway) localPrefixes() ([]netip.Prefix, error) {
	if g.opt.TrafficInterfaces != nil {
		return g.opt.TrafficInterfaces()
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var out []netip.Prefix
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(n.IP)
		if !ok {
			continue
		}
		ones, _ := n.Mask.Size()
		out = append(out, netip.PrefixFrom(ip.Unmap(), ones))
	}
	return out, nil
}

// Tailscale's ranges: a computer's own Tailscale address is a /32 (or
// /128), so a phone on the tailnet is matched by the range. Carriers use
// 100.64.0.0/10 too (CGNAT), so an address there counts as the tailnet's
// only when Tailscale lists it as a peer.
var tailnets = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// tailnetPeers returns the addresses of this computer's Tailscale peers,
// read only when this computer has a Tailscale address; nil without
// Options.TrafficTailnet.
func (g *Gateway) tailnetPeers(ctx context.Context, locals []netip.Prefix) map[netip.Addr]bool {
	if g.opt.TrafficTailnet == nil || !slices.ContainsFunc(locals, func(l netip.Prefix) bool {
		return slices.ContainsFunc(tailnets, func(t netip.Prefix) bool { return t.Contains(l.Addr()) })
	}) {
		return nil
	}
	st, err := g.opt.TrafficTailnet(ctx)
	if err != nil || !st.Running() {
		return nil
	}
	peers := map[netip.Addr]bool{}
	for _, d := range st.Peers {
		for _, a := range d.Addrs {
			peers[a.Unmap()] = true
		}
	}
	return peers
}

// listenAddr picks this computer's address on the network a phone at a is
// on: the one whose network holds a, or for a phone on Tailscale (one of
// peers) this computer's Tailscale address. Never a link-local address.
func listenAddr(a netip.Addr, locals []netip.Prefix, peers map[netip.Addr]bool) (netip.Addr, bool) {
	a = a.Unmap()
	if a.IsLinkLocalUnicast() || a.IsUnspecified() {
		return netip.Addr{}, false
	}
	for _, t := range tailnets {
		if !t.Contains(a) {
			continue
		}
		if !peers[a] {
			return netip.Addr{}, false
		}
		for _, l := range locals {
			if t.Contains(l.Addr()) && l.Addr().Is4() == a.Is4() {
				return l.Addr(), true
			}
		}
		return netip.Addr{}, false
	}
	for _, l := range locals {
		if l.Addr().IsLinkLocalUnicast() || l.Addr().IsLoopback() != a.IsLoopback() {
			continue
		}
		if l.Masked().Contains(a) {
			return l.Addr(), true
		}
	}
	return netip.Addr{}, false
}

// TrafficSetup is what the person needs to point a phone at Superman's proxy
// and trust its certificate, for Settings › Phones.
type TrafficSetup struct {
	// PACURL is the proxy auto-config file the phone's Wi-Fi proxy is set
	// to (Automatic): "http://192.168.1.5:9278/proxy.pac". It sends the
	// phone to the proxy while the task or local monitor is active and
	// directly otherwise. Empty in manual mode or when setup is unavailable.
	PACURL string
	// ManualProxy uses the desktop's LAN address and a certificate download
	// link that registers the phone's source address across restarts.
	ManualProxy            bool
	ManualClientRegistered bool
	ProxyServer            string
	ProxyPort              int
	// CertURL is where the phone's browser downloads the certificate.
	CertURL string
	// Proxies are the proxy's addresses ("192.168.1.5:9277") while the
	// phone's task runs; empty otherwise.
	Proxies     []string
	CAName      string
	Fingerprint string
	// CAExpires is when the certificate ends; Superman makes a new one
	// traffic.RenewBefore that, and CARenewed says it did in this run: the
	// phone has to install it again.
	CAExpires time.Time
	CARenewed bool
	// KeyPlace is where the certificate's private key is kept
	// (traffic.KeyInKeychain, KeyInFile, KeyInMemory).
	KeyPlace string
	// Blocklist is the hosts the person blocked for the phone, on top of
	// traffic.BlockedHosts.
	Blocklist []string
	// AllowInvalidTLS is an explicit local-only test setting. When true,
	// Superman accepts an upstream certificate whose hostname does not match
	// the address used by the app, so the request can still be inspected.
	// The phone still needs to trust Superman's own CA.
	AllowInvalidTLS bool
	// CanRoute: an Android phone Superman can route through its cable.
	CanRoute bool
	// Route is the person's switch, Routed whether the phone's proxy is set
	// to Superman now.
	Route, Routed bool
	// RoutePort is the port the phone's proxy is set to while Routed: the
	// proxy's, or another when that one is taken on this computer's
	// loopback.
	RoutePort int
	// Problem is why nothing listens for it, one of the Traffic*
	// constants; "" when all is well or nothing should listen.
	Problem string
	// ProblemAddr is the address another program holds, for
	// TrafficListenFailed: "192.168.1.5:9278".
	ProblemAddr string
}

// TrafficSetup returns how a phone reaches Superman's proxy now.
func (g *Gateway) TrafficSetup(deviceID string) (TrafficSetup, error) {
	d, err := g.device(deviceID)
	if err != nil {
		return TrafficSetup{}, err
	}
	g.mu.Lock()
	_, can := d.provider.(driver.ProxyRouter)
	s := TrafficSetup{CanRoute: can, Route: g.trafficRoute[d.id], AllowInvalidTLS: g.trafficInsecureTLS[d.id]}
	g.mu.Unlock()
	g.cap.mu.Lock()
	defer g.cap.mu.Unlock()
	s.Proxies = slices.Clone(g.cap.listen[d.id])
	s.Problem, s.ProblemAddr = g.cap.problem[d.id], g.cap.failAt[d.id]
	if r, ok := g.cap.routes[d.id]; ok {
		s.Routed, s.RoutePort = true, r.Port
	}
	s.Blocklist = slices.Clone(g.cap.blocked[d.id])
	if s.Problem == "" && g.cap.caErr != nil {
		s.Problem = TrafficNoCA
	}
	if ca := g.cap.ca; ca != nil {
		s.CAName, s.Fingerprint = ca.Name(), ca.Fingerprint()
		s.CAExpires, s.CARenewed, s.KeyPlace = ca.Expires(), ca.Renewed, ca.KeyPlace
	}
	if at := g.cap.setupAt[d.id]; len(at) > 0 {
		s.CertURL = "http://" + at[0] + traffic.CertPath
		if manual := g.cap.manual; manual != nil && manual.device == d.id {
			s.ManualProxy = true
			s.ManualClientRegistered = g.cap.manualClients[d.id].LAN == manual.prefix
			s.ProxyServer = manual.prefix.Addr().String()
			s.ProxyPort = g.trafficPort()
			s.CertURL += "?key=" + g.cap.certKey
		} else {
			s.PACURL = "http://" + at[0] + traffic.PACPath
			if g.cap.certAt[at[0]].IsValid() {
				s.CertURL += "?key=" + g.cap.certKey
			}
		}
	}
	return s, nil
}

// MaxTrafficBlocklist bounds the hosts a person blocks for one phone.
const MaxTrafficBlocklist = 200

// SetTrafficBlocklist sets the hosts Superman never decrypts or records for a
// phone, on top of traffic.BlockedHosts: each is a domain, and its
// subdomains match too. What the person typed is cleaned
// (traffic.CleanHosts); the list is saved per phone and applies to new
// connections at once.
func (g *Gateway) SetTrafficBlocklist(deviceID string, hosts []string) ([]string, error) {
	d, err := g.device(deviceID)
	if err != nil {
		return nil, err
	}
	hosts = traffic.CleanHosts(hosts)
	slices.Sort(hosts)
	if len(hosts) > MaxTrafficBlocklist {
		return nil, fmt.Errorf("at most %d hosts", MaxTrafficBlocklist)
	}
	g.cap.mu.Lock()
	if len(hosts) == 0 {
		delete(g.cap.blocked, d.id)
	} else {
		g.cap.blocked[d.id] = hosts
	}
	if g.store != nil {
		// Queued under the lock, so saves keep the order of the changes.
		id, hs := d.id, slices.Clone(hosts)
		g.rec.do(func(ctx context.Context) error { return g.store.SetTrafficBlocklist(ctx, id, hs) })
	}
	g.cap.mu.Unlock()
	g.emit(Event{Kind: EventDevices, DeviceID: d.id})
	return hosts, nil
}

// ErrTrafficOff is returned when a phone's traffic switch is off.
var ErrTrafficOff = errors.New("reading this phone's network traffic is off")

// SetTrafficRoute sets whether Superman points an Android phone's HTTP proxy
// at itself during tasks, over its cable. Only the person turns it on, in
// Settings › Phones; it needs Read network traffic on, and is saved per
// phone. Turning it off puts the phone's setting back now.
func (g *Gateway) SetTrafficRoute(deviceID string, on bool) error {
	d, err := g.device(deviceID)
	if err != nil {
		return err
	}
	g.mu.Lock()
	if _, ok := d.provider.(driver.ProxyRouter); !ok && on {
		g.mu.Unlock()
		return driver.ErrUnsupported
	}
	if on && !g.trafficOn[d.id] {
		g.mu.Unlock()
		return ErrTrafficOff
	}
	if on {
		g.trafficRoute[d.id] = true
	} else {
		delete(g.trafficRoute, d.id)
	}
	if g.store != nil {
		id := d.id
		g.rec.do(func(ctx context.Context) error { return g.store.SetDeviceTrafficRoute(ctx, id, on) })
	}
	g.mu.Unlock()
	g.captureSoon()
	g.emit(Event{Kind: EventDevices, DeviceID: d.id})
	return nil
}

// TrafficRoute reports the person's route switch for a phone.
func (g *Gateway) TrafficRoute(deviceID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.trafficRoute[deviceID]
}

// trafficListening says where the proxy listens for a phone, and why not:
// the problem and, for TrafficListenFailed, the address it could not
// listen at.
func (g *Gateway) trafficListening(id string) (addrs []string, routed bool, problem, failAt string) {
	g.cap.mu.Lock()
	defer g.cap.mu.Unlock()
	_, routed = g.cap.routes[id]
	return slices.Clone(g.cap.listen[id]), routed, g.cap.problem[id], g.cap.failAt[id]
}
