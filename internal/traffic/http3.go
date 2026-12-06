package traffic

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/quic-go/quic-go/http3"
)

// HTTP3Proxy terminates HTTP/3 on a UDP listener and forwards requests over
// HTTP/3 by default. A transparent/WireGuard adapter can redirect UDP/443 to
// this listener; explicit HTTP proxy clients continue to use Proxy.
type HTTP3Proxy struct {
	CA              *CA
	Store           *Store
	Client          func(netip.Addr) (device string, ok bool)
	Record          func(string) bool
	Plugins         *PluginRegistry
	Events          *EventHub
	RoundTripper    http.RoundTripper
	AllowInvalidTLS func(string) bool
	// TLSClientConfig supplies upstream HTTP/3 client certificates or custom
	// roots for mTLS. It is cloned before Superman adds per-device settings.
	TLSClientConfig func(device, host string) *tls.Config

	server *http3.Server
	conn   net.PacketConn
}

func (p *HTTP3Proxy) ListenAndServe(addr string) (string, error) {
	if p.CA == nil {
		return "", errorsHTTP3("missing CA")
	}
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return "", err
	}
	pc, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return "", err
	}
	server := &http3.Server{Addr: pc.LocalAddr().String(), TLSConfig: p.tlsConfig(), Handler: http.HandlerFunc(p.handle)}
	p.conn, p.server = pc, server
	go func() { _ = server.Serve(pc) }()
	return pc.LocalAddr().String(), nil
}

func (p *HTTP3Proxy) tlsConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"h3"}, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		name := strings.TrimSuffix(hello.ServerName, ".")
		if name == "" {
			name = "localhost"
		}
		return p.CA.Leaf(name)
	}}
}

func (p *HTTP3Proxy) handle(w http.ResponseWriter, req *http.Request) {
	remote := netip.Addr{}
	if addr := req.RemoteAddr; addr != "" {
		if ap, err := netip.ParseAddrPort(addr); err == nil {
			remote = ap.Addr()
		}
	}
	device, ok := "", true
	if p.Client != nil {
		device, ok = p.Client(remote)
	}
	if !ok {
		http.Error(w, "Superman's HTTP/3 listener does not accept this client.", http.StatusForbidden)
		return
	}
	keep := p.Record == nil || p.Record(device)
	gen := 0
	if p.Store != nil {
		gen = p.Store.Gen(device)
	}
	start := time.Now()
	req.RequestURI = ""
	host := req.URL.Hostname()
	if host == "" {
		host = hostOnly(req.Host)
	}
	r := Request{Device: device, Client: remote, Start: start, Method: req.Method, Protocol: "HTTP/3.0", URL: displayURL(req, true), Host: host, Decrypted: true, Headers: headerList(req.Header)}
	if err := p.emit(context.Background(), &Event{Kind: EventRequestHeaders, Request: &r, HTTPRequest: req}); err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected request: "+shortErr(err)
		p.keep(gen, keep, r, Bodies{})
		http.Error(w, "Superman's traffic plugin rejected this request.", http.StatusForbidden)
		return
	}
	requestBody, _ := materializeSmallRequestBody(req)
	if err := p.emit(context.Background(), &Event{Kind: EventRequest, Request: &r, HTTPRequest: req, RequestBody: requestBody}); err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected request: "+shortErr(err)
		p.keep(gen, keep, r, Bodies{})
		http.Error(w, "Superman's traffic plugin rejected this request.", http.StatusForbidden)
		return
	}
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
	tripper := p.RoundTripper
	if tripper == nil {
		var cfg *tls.Config
		if p.TLSClientConfig != nil {
			if supplied := p.TLSClientConfig(device, host); supplied != nil {
				cfg = supplied.Clone()
			}
		}
		if cfg == nil {
			cfg = &tls.Config{}
		}
		cfg.MinVersion = tls.VersionTLS13
		cfg.ServerName = host
		if p.AllowInvalidTLS != nil && p.AllowInvalidTLS(device) {
			cfg.InsecureSkipVerify = true
		}
		tripper = &http3.Transport{TLSClientConfig: cfg}
	}
	resp, err := tripper.RoundTrip(req.WithContext(req.Context()))
	if err != nil {
		r.End, r.Failed, r.Note, r.Sent = time.Now(), true, shortErr(err), reqBody.n
		_ = p.emit(context.Background(), &Event{Kind: EventError, Request: &r, HTTPRequest: req, Err: err})
		p.keep(gen, keep, r, Bodies{Request: reqBody.bytes(), RequestCut: reqBody.cut(), RequestType: req.Header.Get("Content-Type"), RequestEncoding: req.Header.Get("Content-Encoding")})
		http.Error(w, "Superman's HTTP/3 proxy could not reach the server: "+shortErr(err), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	r.Status, r.ResponseHeaders = resp.StatusCode, headerList(resp.Header)
	if err := p.emit(context.Background(), &Event{Kind: EventResponseHeaders, Request: &r, HTTPRequest: req, HTTPResponse: resp}); err != nil {
		r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected response: "+shortErr(err)
		p.keep(gen, keep, r, Bodies{Request: reqBody.bytes(), RequestCut: reqBody.cut(), RequestType: req.Header.Get("Content-Type"), RequestEncoding: req.Header.Get("Content-Encoding")})
		http.Error(w, "Superman's traffic plugin rejected this response.", http.StatusBadGateway)
		return
	}
	responseHooked := false
	if p.Plugins != nil {
		if body, ok := materializeSmallResponseBody(resp); ok {
			if err := p.emit(context.Background(), &Event{Kind: EventResponse, Request: &r, HTTPRequest: req, HTTPResponse: resp, RequestBody: reqBody.bytes(), ResponseBody: body}); err != nil {
				r.End, r.Failed, r.Note = time.Now(), true, "plugin rejected response: "+shortErr(err)
				p.keep(gen, keep, r, Bodies{Request: reqBody.bytes(), Response: body, RequestType: req.Header.Get("Content-Type"), ResponseType: resp.Header.Get("Content-Type")})
				http.Error(w, "Superman's traffic plugin rejected this response.", http.StatusBadGateway)
				return
			}
			responseHooked = true
			r.Status, r.ResponseHeaders = resp.StatusCode, headerList(resp.Header)
		}
	}
	removeHop(resp.Header)
	if p.Plugins != nil {
		resp.Header.Del("Content-Length")
	}
	for name, values := range resp.Header {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	respBody := &capture{}
	_, copyErr := io.Copy(w, &teeBody{ReadCloser: resp.Body, c: respBody, onRead: func(payload []byte) ([]byte, bool, error) {
		chunk := StreamChunk{At: time.Now(), FromClient: false, Payload: payload}
		if err := p.emit(context.Background(), &Event{Kind: EventResponseBodyChunk, Request: &r, Chunk: &chunk}); err != nil {
			return nil, false, err
		}
		return chunk.Payload, !chunk.Drop, nil
	}})
	r.End, r.Sent, r.Received = time.Now(), reqBody.n, respBody.n
	r.RequestTrailers, r.ResponseTrailers = headerList(req.Trailer), headerList(resp.Trailer)
	if copyErr != nil {
		r.Failed, r.Note = true, shortErr(copyErr)
		_ = p.emit(context.Background(), &Event{Kind: EventError, Request: &r, HTTPRequest: req, HTTPResponse: resp, Err: copyErr})
	}
	p.keep(gen, keep, r, Bodies{Request: reqBody.bytes(), RequestCut: reqBody.cut(), RequestType: req.Header.Get("Content-Type"), RequestEncoding: req.Header.Get("Content-Encoding"), Response: respBody.bytes(), ResponseCut: respBody.cut(), ResponseType: resp.Header.Get("Content-Type"), ResponseEncoding: resp.Header.Get("Content-Encoding")})
	if !responseHooked {
		_ = p.emit(context.Background(), &Event{Kind: EventResponse, Request: &r, HTTPRequest: req, HTTPResponse: resp, RequestBody: reqBody.bytes(), ResponseBody: respBody.bytes()})
	}
	_ = p.emit(context.Background(), &Event{Kind: EventFlowEnd, Request: &r})
}

func (p *HTTP3Proxy) keep(gen int, keep bool, r Request, b Bodies) {
	if keep && p.Store != nil {
		p.Store.AddSince(gen, r, b)
	}
}

func (p *HTTP3Proxy) emit(ctx context.Context, e *Event) error {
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

func (p *HTTP3Proxy) Close() error {
	if p.server != nil {
		_ = p.server.Close()
	}
	if p.conn != nil {
		return p.conn.Close()
	}
	return nil
}

type http3Error string

func (e http3Error) Error() string { return "traffic: " + string(e) }
func errorsHTTP3(s string) error   { return http3Error(s) }
