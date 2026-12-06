package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/saturn-ai-666/saturn-superman/internal/api"
	"github.com/saturn-ai-666/saturn-superman/internal/awake"
	"github.com/saturn-ai-666/saturn-superman/internal/demo"
	"github.com/saturn-ai-666/saturn-superman/internal/driver"
	"github.com/saturn-ai-666/saturn-superman/internal/gateway"
	"github.com/saturn-ai-666/saturn-superman/internal/mcp"
	"github.com/saturn-ai-666/saturn-superman/internal/policy"
	"github.com/saturn-ai-666/saturn-superman/internal/secret"
	"github.com/saturn-ai-666/saturn-superman/internal/tailnet"
	"github.com/saturn-ai-666/saturn-superman/internal/telemetry"
	"github.com/saturn-ai-666/saturn-superman/internal/traffic"
	"github.com/saturn-ai-666/saturn-superman/internal/update"
	"github.com/saturn-ai-666/saturn-superman/internal/webmirror"
	"github.com/saturn-ai-666/saturn-superman/ui"
)

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("superman daemon", flag.ContinueOnError)
	var c gatewayConfig
	c.flags(fs)
	verbose := fs.Bool("v", false, "log debug messages")
	noUpdates := fs.Bool("no-update-check", false, "do not look for new versions of Superman")
	httpAddr := fs.String("http", "", `also serve MCP over Streamable HTTP at this address, such as "`+ui.DefaultRemoteAddr+`"; each request needs the agent token (`+"`superman token`"+`)`)
	mirror := fs.Bool("mirror", false, "also show the phones in a web browser at "+webmirror.URL()+"; its secret link is printed to a terminal only")
	mirrorControl := fs.Bool("mirror-control", false, "with --mirror, also let the browser use the phones; the control link is printed to a terminal only")
	if err := fs.Parse(args); err != nil {
		return flagError(err)
	}
	if err := wordsUsageError(fs); err != nil {
		return err
	}
	c.Log = newLogger(os.Stderr, *verbose)
	if dirs, err := api.DefaultDirs(); err == nil && dirs.Ensure() == nil {
		crashes := captureCrashes(dirs, "daemon", c.Log)
		// Not a plain Stop: a panic runs deferred calls, and a Stop removed the
		// crash file before the runtime wrote the panic to it.
		defer func() { crashes.Exit(recover()) }()
		c.Crashes = crashes
	}

	rg, err := startGateway(c)
	if err != nil {
		return err
	}
	// Once the gateway has closed, as the app's settings say then.
	var restarting bool
	defer func() {
		s := loadSettings(filepath.Join(rg.Dirs.Config, "settings.json"), c.Log)
		stopADBAtQuit(s.StopADBOnQuit, c.Fake, restarting, c.Log)
	}()
	defer rg.Close()
	// Agents' copies of Superman's skill follow this version.
	go refreshSkills(c.Log)
	// Recording and its folder, retention, iPhones over Wi-Fi and usage statistics follow
	// the app's settings, when there are any.
	s := loadSettings(filepath.Join(rg.Dirs.Config, "settings.json"), c.Log)
	if err := rg.G.SetRecordingsDir(s.RecordingsDir); err != nil {
		c.Log.Warn("settings: recordings folder", "err", err)
	}
	rg.G.SetRecording(s.Record)
	rg.G.SetSmallerRecordings(s.SmallerRecordings)
	rg.G.SetRetention(s.KeepDays)
	rg.G.SetWiFi(s.IOSWiFi)
	tctx, tstop := context.WithCancel(context.Background())
	defer tstop()
	tel := startTelemetry(tctx, rg, c.Crashes, s, "daemon", c.Fake, c.Log)
	defer tel.Close()
	if !c.Fake {
		// The computer stays awake as for the app (awake.go); fake phones
		// need none of that.
		actx, astop := context.WithCancel(context.Background())
		adone := make(chan struct{})
		go func() {
			defer close(adone)
			keepDaemonAwake(actx, rg.G, s.KeepAwakeAway, awake.Hold, c.Log)
		}()
		defer func() { astop(); <-adone }()
	}
	if *httpAddr != "" {
		if err := rg.Remote.Set(true, *httpAddr); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "MCP over HTTP at %s\n", rg.Remote.URL())
	}
	if *mirror {
		if err := rg.Mirror.Set(true); err != nil {
			return err
		}
		rg.Mirror.SetControl(*mirrorControl)
		printMirrorLinks(os.Stderr, rg.Mirror.Server)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rg.srv.Quit = stop
	// The app takes over from a daemon when the person opens it.
	rg.srv.Kind = api.KindDaemon
	upd := newUpdater(rg.Dirs, c.Log)
	if err := startedUpdate(upd, c.Log).Confirm(); err != nil {
		c.Log.Warn("update: confirm", "err", err)
	}
	if !*noUpdates {
		go daemonUpdates(ctx, upd, c.Log)
	}
	err = rg.Serve(ctx)
	restarting = update.Restarting(rg.Dirs.Config)
	c.Log.Info("gateway stopping")
	return err
}

// gatewayConfig is what the daemon and the app share.
type gatewayConfig struct {
	Fake                        bool
	ApprovalTimeout             time.Duration
	IdleTimeout                 time.Duration
	NoScreenshots               bool
	TrafficTransparent          bool
	TrafficTransparentIP        string
	TrafficTransparentFilter    string
	TrafficTransparentTCPPort   int
	TrafficTransparentUDPPort   int
	TrafficTransparentHTTP3Port int
	TrafficUpstreamProxy        string
	TrafficPlugins              []string
	Log                         *slog.Logger
	// PIN hands out a phone's saved PIN for unlocking from the computer;
	// nil turns that off (the daemon has no one to confirm it).
	PIN func(ctx context.Context, deviceID string) (string, error)
	// UnlockWindowPIN hands out a phone's saved PIN for unlocking it without
	// asking for a while (gateway.Options.UnlockWindowPIN); nil turns that
	// off, as for PIN.
	UnlockWindowPIN func(ctx context.Context, deviceID string, length time.Duration) (string, error)
	// Crashes is the process's crash capture, for usage statistics.
	Crashes *telemetry.Crashes
}

func (c *gatewayConfig) flags(fs *flag.FlagSet) {
	fs.BoolVar(&c.Fake, "fake", false, "use scripted fake phones; their history goes to a separate folder")
	fs.DurationVar(&c.ApprovalTimeout, "approval-timeout", 60*time.Second, "how long the person has to answer an approval")
	fs.DurationVar(&c.IdleTimeout, "idle-timeout", 10*time.Minute, "end a lease after this long without calls")
	fs.BoolVar(&c.NoScreenshots, "no-screenshots", false, "do not store before and after screenshots of each step")
	fs.BoolVar(&c.TrafficTransparent, "traffic-transparent", false, "enable privileged transparent TCP/UDP/QUIC capture (WinDivert on Windows, REDIRECT/TPROXY on Linux, PF on macOS)")
	fs.StringVar(&c.TrafficTransparentIP, "traffic-transparent-ip", "", "local interface IP for transparent capture (optional)")
	fs.StringVar(&c.TrafficTransparentFilter, "traffic-transparent-filter", "", "WinDivert filter override on Windows; ignored by Linux/macOS PF")
	fs.IntVar(&c.TrafficTransparentTCPPort, "traffic-transparent-tcp-port", 0, "Linux/macOS transparent TCP listener port (optional)")
	fs.IntVar(&c.TrafficTransparentUDPPort, "traffic-transparent-udp-port", 0, "Linux/macOS transparent UDP listener port (optional)")
	fs.IntVar(&c.TrafficTransparentHTTP3Port, "traffic-transparent-http3-port", 0, "Linux/macOS transparent HTTP/3 listener port (optional)")
	fs.StringVar(&c.TrafficUpstreamProxy, "traffic-upstream-proxy", "", "HTTP upstream proxy URL for HTTP/HTTPS traffic (for example http://127.0.0.1:8080)")
	fs.Var((*stringList)(&c.TrafficPlugins), "traffic-plugin", "load a Python mitmproxy-style addon (.py); repeat for multiple addons")
}

type stringList []string

func (s *stringList) String() string {
	if s == nil {
		return ""
	}
	return strings.Join(*s, ",")
}

func (s *stringList) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("traffic-plugin path is empty")
	}
	*s = append(*s, value)
	return nil
}

func newLogger(w *os.File, verbose bool) *slog.Logger {
	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level}))
}

// runningGateway is a gateway with its socket, ready to serve agents and
// clients.
type runningGateway struct {
	Dirs    api.Dirs
	DataDir string
	Policy  *policy.Engine
	G       *gateway.Gateway
	// Remote serves MCP over HTTP while remote agents are on.
	Remote *remoteAgents
	// MCP serves agents, over the socket and HTTP.
	MCP *mcp.Server
	// Mirror shows the phones in a web browser while the web mirror is on.
	Mirror *webMirror

	ln  net.Listener
	srv *api.Server
	log *slog.Logger
}

// startGateway takes the per-user socket, loads the rules and starts the
// gateway with real or fake phones.
func startGateway(c gatewayConfig) (*runningGateway, error) {
	log := c.Log
	var transparentIP netip.Addr
	if c.TrafficTransparentIP != "" {
		var err error
		transparentIP, err = netip.ParseAddr(c.TrafficTransparentIP)
		if err != nil {
			return nil, fmt.Errorf("traffic-transparent-ip: %w", err)
		}
	}
	var upstreamProxy *url.URL
	if c.TrafficUpstreamProxy != "" {
		parsed, err := url.Parse(c.TrafficUpstreamProxy)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			if err == nil {
				err = fmt.Errorf("expected http:// or https:// URL with host")
			}
			return nil, fmt.Errorf("traffic-upstream-proxy: %w", err)
		}
		upstreamProxy = parsed
	}
	dirs, err := api.DefaultDirs()
	if err != nil {
		return nil, err
	}
	ln, err := api.Listen(dirs)
	if err != nil {
		var running *api.RunningError
		if errors.As(err, &running) {
			return nil, err
		}
		return nil, fmt.Errorf("listen on %s: %w", dirs.Socket(), err)
	}
	pol, err := policy.Load(dirs.Rules(), dirs.Apps())
	if err != nil {
		ln.Close()
		return nil, fmt.Errorf("rules: %w", err)
	}
	var providers []driver.Provider
	dataDir := dirs.Data
	if c.Fake {
		providers, _ = demo.World()
		for cat, e := range demo.PolicyApps() {
			pol.AddApps(cat, e)
		}
		dataDir = filepath.Join(dirs.Data, "fake")
	} else {
		providers = realProviders(log)
		if len(providers) == 0 {
			log.Warn("no device provider could start (adb server, usbmuxd); start an iOS Simulator or Android emulator from the app's Add phone, or use --fake to try Superman with fake phones")
		}
	}

	g, err := gateway.New(gateway.Options{
		Providers: providers, DataDir: dataDir, Policy: pol, Logger: log,
		ApprovalTimeout: c.ApprovalTimeout, IdleTimeout: c.IdleTimeout, NoScreenshots: c.NoScreenshots,
		// Fake phones cannot hurt anything, so agents need no first approval
		// and socket clients may answer approvals (for scripted tests).
		TrustNewAgents:     c.Fake,
		PIN:                c.PIN,
		UnlockWindowPIN:    c.UnlockWindowPIN,
		TrafficKeys:        trafficKeys(c.Fake),
		TrafficTailnet:     trafficTailnet(c.Fake),
		TrafficTransparent: c.TrafficTransparent, TrafficTransparentIP: transparentIP,
		TrafficTransparentFilter:    c.TrafficTransparentFilter,
		TrafficTransparentTCPPort:   c.TrafficTransparentTCPPort,
		TrafficTransparentUDPPort:   c.TrafficTransparentUDPPort,
		TrafficTransparentHTTP3Port: c.TrafficTransparentHTTP3Port,
		TrafficUpstreamProxy:        upstreamProxy,
	})
	if err != nil {
		ln.Close()
		return nil, err
	}
	if err := startConfiguredTrafficPlugins(g, c.TrafficPlugins); err != nil {
		g.Close()
		ln.Close()
		return nil, err
	}
	tok, err := api.EnsureToken(dirs.TokenFile())
	if err != nil {
		g.Close()
		ln.Close()
		return nil, fmt.Errorf("agent token: %w", err)
	}
	m := mcp.New(g, version)
	srv := &api.Server{Gateway: g, MCP: m, Token: tok, Trusted: c.Fake, Version: version, Log: log}
	log.Info("gateway ready", "socket", dirs.Socket(), "data", dataDir, "devices", len(g.Devices()), "fake", c.Fake, "pid", os.Getpid())
	// Superman runs again, however it started (quitmark.go).
	gatewayUp(dirs, c.Fake, log)
	return &runningGateway{Dirs: dirs, DataDir: dataDir, Policy: pol, G: g, Remote: newRemoteAgents(m, tok, log), MCP: m,
		Mirror: newWebMirror(g, log), ln: ln, srv: srv, log: log}, nil
}

func startConfiguredTrafficPlugins(g *gateway.Gateway, addons []string) error {
	if len(addons) == 0 {
		return nil
	}
	runner, err := findTrafficPluginRunner()
	if err != nil {
		return err
	}
	python, err := findPython()
	if err != nil {
		return err
	}
	for i, addon := range addons {
		path, err := filepath.Abs(strings.TrimSpace(addon))
		if err != nil {
			return fmt.Errorf("traffic-plugin %q: %w", addon, err)
		}
		info, statErr := os.Stat(path)
		if statErr != nil {
			return fmt.Errorf("traffic-plugin %q: %w", addon, statErr)
		}
		if info.IsDir() {
			return fmt.Errorf("traffic-plugin %q: path is a directory", addon)
		}
		name := fmt.Sprintf("python-addon-%d-%s", i+1, filepath.Base(path))
		if _, err := g.StartTrafficProcessPlugin(context.Background(), name, traffic.ProcessPluginOptions{
			Command: python,
			Args:    []string{runner, "--addon", path},
			Dir:     filepath.Dir(path),
		}); err != nil {
			return fmt.Errorf("traffic-plugin %q: %w", addon, err)
		}
	}
	return nil
}

func findPython() (string, error) {
	for _, name := range []string{"python", "python3", "py"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errors.New("traffic-plugin: Python was not found; install Python or omit --traffic-plugin")
}

func findTrafficPluginRunner() (string, error) {
	var candidates []string
	if executable, err := os.Executable(); err == nil {
		dir := filepath.Dir(executable)
		candidates = append(candidates, filepath.Join(dir, "superman_mitmproxy_runner.py"), filepath.Join(dir, "scripts", "superman_mitmproxy_runner.py"))
	}
	if working, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(working, "scripts", "superman_mitmproxy_runner.py"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("traffic-plugin: superman_mitmproxy_runner.py was not found next to Superman or in scripts")
}

// Serve answers agents and clients on the socket until ctx ends.
func (r *runningGateway) Serve(ctx context.Context) error {
	return r.srv.Serve(ctx, r.ln)
}

// Close stops the gateway and releases the socket.
func (r *runningGateway) Close() {
	if r.Remote != nil {
		r.Remote.Close()
	}
	if r.Mirror != nil {
		r.Mirror.Close()
	}
	r.G.Close()
	r.ln.Close()
}

// trafficKeys is where Superman keeps its traffic certificate's private key:
// the keychain on macOS; elsewhere, and for fake phones, a file in the
// data folder that only this user reads (docs/notes/traffic-capture.md).
// trafficTailnet reads Tailscale on this computer, so the traffic proxy
// takes a phone at a Tailscale address only when it is a peer; fake
// phones have none.
func trafficTailnet(fake bool) func(context.Context) (tailnet.Status, error) {
	if fake {
		return nil
	}
	return tailnet.Read
}

func trafficKeys(fake bool) secret.Store {
	if fake || runtime.GOOS != "darwin" || !secret.Supported(secret.System()) {
		return nil
	}
	return secret.System()
}
