package traffic

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ReplayOptions controls a local-owner replay of one retained HTTP flow.
// Stored bodies are bounded by BodyMax, so a replay is explicitly marked
// truncated when the original request or response was larger.
type ReplayOptions struct {
	Transport http.RoundTripper
	Timeout   time.Duration
}

type ReplayResult struct {
	RequestID                 string
	Started                   time.Time
	Ended                     time.Time
	Method                    string
	URL                       string
	Status                    int
	Headers                   []Header
	ResponseHeaders           []Header
	RequestBody, ResponseBody []byte
	RequestCut, ResponseCut   bool
	Err                       error
}

// ResponseReplayTransport serves one retained response without contacting
// the network. It is local-owner plumbing for deterministic UI/test replay.
// The incoming method and absolute URL must match the retained request.
type ResponseReplayTransport struct {
	Store  *Store
	Device string
	ID     string
}

func (t ResponseReplayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.Store == nil {
		return nil, errors.New("traffic: nil store")
	}
	return t.Store.ReplayResponse(t.Device, t.ID, req)
}

// WebSocketReplayOptions controls a local replay of one retained WebSocket
// flow. The replay uses semantic client messages rather than copying masked
// wire frames, then records the bounded server frames and assembled messages.
type WebSocketReplayOptions struct {
	Dial            func(context.Context, string, string) (net.Conn, error)
	TLSClientConfig func(string) *tls.Config
	Timeout         time.Duration
	ReadTimeout     time.Duration
	MaxFrames       int
}

type WebSocketReplayResult struct {
	RequestID string
	Started   time.Time
	Ended     time.Time
	Status    int
	Headers   []Header
	Frames    []WebSocketFrame
	Messages  []WebSocketMessage
	Err       error
}

// ReplayWebSocket replays the client messages of a retained WebSocket flow.
// It is deliberately local-owner functionality: no MCP method exposes raw
// replay credentials or starts this operation on behalf of an agent.
func (s *Store) ReplayWebSocket(ctx context.Context, device, id string, opt WebSocketReplayOptions) WebSocketReplayResult {
	result := WebSocketReplayResult{RequestID: id, Started: time.Now()}
	if s == nil {
		result.Err = errors.New("traffic: nil store")
		result.Ended = time.Now()
		return result
	}
	var request Request
	found := false
	s.mu.Lock()
	for _, entry := range s.list {
		if entry.r.Device == device && entry.r.ID == id {
			request = entry.r
			request.Headers = append([]Header(nil), entry.r.Headers...)
			request.Messages = cloneWebSocketMessages(entry.r.Messages)
			request.Frames = cloneWebSocketFrames(entry.r.Frames)
			found = true
			break
		}
	}
	s.mu.Unlock()
	if !found {
		result.Err, result.Ended = ErrGone, time.Now()
		return result
	}
	if !request.WebSocket {
		result.Err, result.Ended = errors.New("traffic: flow is not a WebSocket"), time.Now()
		return result
	}
	u, err := url.Parse(request.URL)
	if err != nil || u.Host == "" {
		result.Err, result.Ended = errors.New("traffic: WebSocket flow has no replayable URL"), time.Now()
		return result
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 10 * time.Second
	}
	if opt.ReadTimeout <= 0 {
		opt.ReadTimeout = 750 * time.Millisecond
	}
	if opt.MaxFrames <= 0 {
		opt.MaxFrames = WebSocketFramesMax
	}
	replayCtx, cancel := context.WithTimeout(ctx, opt.Timeout)
	defer cancel()
	dial := opt.Dial
	if dial == nil {
		dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, address)
		}
	}
	network := "tcp"
	target := u.Host
	if !strings.Contains(target, ":") {
		if strings.EqualFold(u.Scheme, "https") || strings.EqualFold(u.Scheme, "wss") {
			target += ":443"
		} else {
			target += ":80"
		}
	}
	conn, err := dial(replayCtx, network, target)
	if err != nil {
		result.Err, result.Ended = err, time.Now()
		return result
	}
	defer conn.Close()
	secure := strings.EqualFold(u.Scheme, "https") || strings.EqualFold(u.Scheme, "wss")
	if secure {
		cfg := &tls.Config{ServerName: u.Hostname()}
		if opt.TLSClientConfig != nil {
			if supplied := opt.TLSClientConfig(u.Hostname()); supplied != nil {
				cfg = supplied.Clone()
				if cfg.ServerName == "" {
					cfg.ServerName = u.Hostname()
				}
			}
		}
		tlsConn := tls.Client(conn, cfg)
		if err := tlsConn.HandshakeContext(replayCtx); err != nil {
			result.Err, result.Ended = err, time.Now()
			return result
		}
		conn = tlsConn
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	req := &http.Request{Method: http.MethodGet, URL: &url.URL{Path: path}, Host: u.Host, Header: make(http.Header)}
	for _, header := range request.Headers {
		if isHopHeader(header.Name) || strings.EqualFold(header.Name, "Sec-WebSocket-Key") || strings.EqualFold(header.Name, "Sec-WebSocket-Version") {
			continue
		}
		req.Header.Add(header.Name, header.Value)
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		result.Err, result.Ended = err, time.Now()
		return result
	}
	req.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString(key))
	if err := req.Write(conn); err != nil {
		result.Err, result.Ended = err, time.Now()
		return result
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		result.Err, result.Ended = err, time.Now()
		return result
	}
	result.Status, result.Headers = resp.StatusCode, headerList(resp.Header)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		result.Err, result.Ended = errors.New("traffic: WebSocket replay did not receive 101 Switching Protocols"), time.Now()
		return result
	}
	for _, message := range request.Messages {
		frame := WebSocketFrame{FromClient: true, Opcode: message.Opcode, Fin: true, Payload: append([]byte(nil), message.Payload...)}
		wire, err := encodeWebSocketFrame(frame, true)
		if err != nil {
			result.Err, result.Ended = err, time.Now()
			return result
		}
		if err := writeAll(conn, wire); err != nil {
			result.Err, result.Ended = err, time.Now()
			return result
		}
	}
	assembler := websocketMessageAssembler{}
	_ = conn.SetReadDeadline(time.Now().Add(opt.ReadTimeout))
	for len(result.Frames) < opt.MaxFrames {
		_, frame, readErr := readWebSocketFrame(reader, false)
		if readErr != nil {
			if netErr, ok := readErr.(net.Error); ok && netErr.Timeout() {
				break
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
			result.Err = readErr
			break
		}
		result.Frames = append(result.Frames, frame)
		if message, ok := assembler.add(frame); ok {
			result.Messages = append(result.Messages, message)
		}
		if frame.Opcode == 8 {
			break
		}
	}
	result.Ended = time.Now()
	return result
}

// Replay sends one retained request through the supplied transport. It never
// replays WebSocket frames or raw TCP/UDP streams; those need a protocol
// specific client and remain available in the flow file for that purpose.
func (s *Store) Replay(ctx context.Context, device, id string, opt ReplayOptions) ReplayResult {
	result := ReplayResult{RequestID: id, Started: time.Now()}
	if s == nil {
		result.Err = errors.New("traffic: nil store")
		return result
	}
	var r Request
	var b Bodies
	found := false
	s.mu.Lock()
	for _, e := range s.list {
		if e.r.Device == device && e.r.ID == id {
			r = e.r
			b = e.bodies
			b.Request = append([]byte(nil), b.Request...)
			b.Response = append([]byte(nil), b.Response...)
			found = true
			break
		}
	}
	s.mu.Unlock()
	if !found {
		result.Err = ErrGone
		return result
	}
	result.Method, result.URL, result.Headers = r.Method, r.URL, append([]Header(nil), r.Headers...)
	if r.WebSocket {
		result.Err = errors.New("traffic: WebSocket flow replay is not supported by HTTP replay")
		return result
	}
	if strings.HasPrefix(r.URL, "https://") == false && strings.HasPrefix(r.URL, "http://") == false {
		result.Err = errors.New("traffic: flow has no replayable HTTP URL")
		return result
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if opt.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opt.Timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, io.NopCloser(bytes.NewReader(b.Request)))
	if err != nil {
		result.Err = err
		return result
	}
	for _, h := range r.Headers {
		if isHopHeader(h.Name) {
			continue
		}
		req.Header.Add(h.Name, h.Value)
	}
	tr := opt.Transport
	if tr == nil {
		tr = http.DefaultTransport
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		result.Err = err
		result.Ended = time.Now()
		return result
	}
	defer resp.Body.Close()
	result.Status, result.ResponseHeaders = resp.StatusCode, headerList(resp.Header)
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, BodyMax+1))
	if len(data) > BodyMax {
		result.ResponseCut = true
		data = data[:BodyMax]
	}
	result.RequestBody, result.RequestCut = b.Request, b.RequestCut
	result.ResponseBody = data
	result.Ended = time.Now()
	result.Err = readErr
	return result
}

// ReplayResponse returns the retained server response for an exactly matching
// request. It never dials the network and preserves the stored response
// headers/body, including the original content encoding.
func (s *Store) ReplayResponse(device, id string, req *http.Request) (*http.Response, error) {
	if s == nil {
		return nil, errors.New("traffic: nil store")
	}
	if req == nil || req.URL == nil {
		return nil, errors.New("traffic: replay request is nil")
	}
	var recorded Request
	var bodies Bodies
	found := false
	s.mu.Lock()
	for _, entry := range s.list {
		if entry.r.Device == device && entry.r.ID == id {
			recorded = entry.r
			bodies = entry.bodies
			bodies.Response = append([]byte(nil), bodies.Response...)
			found = true
			break
		}
	}
	s.mu.Unlock()
	if !found {
		return nil, ErrGone
	}
	if !strings.EqualFold(req.Method, recorded.Method) || req.URL.String() != recorded.URL {
		return nil, fmt.Errorf("traffic: replay request does not match retained flow")
	}
	if recorded.Status == 0 {
		return nil, errors.New("traffic: retained flow has no response")
	}
	header := make(http.Header, len(recorded.ResponseHeaders)+1)
	for _, item := range recorded.ResponseHeaders {
		header.Add(item.Name, item.Value)
	}
	body := append([]byte(nil), bodies.Response...)
	header.Set("Content-Length", strconv.Itoa(len(body)))
	if bodies.ResponseCut {
		header.Set("X-Superman-Replay-Truncated", "true")
	}
	return &http.Response{
		StatusCode:    recorded.Status,
		Status:        fmt.Sprintf("%d %s", recorded.Status, http.StatusText(recorded.Status)),
		Proto:         recorded.Protocol,
		ProtoMajor:    protocolMajor(recorded.Protocol),
		ProtoMinor:    protocolMinor(recorded.Protocol),
		Header:        header,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}, nil
}

func protocolMajor(protocol string) int {
	if strings.Contains(protocol, "3") {
		return 3
	}
	if strings.Contains(protocol, "2") {
		return 2
	}
	return 1
}

func protocolMinor(protocol string) int {
	if strings.HasSuffix(protocol, ".0") || strings.HasSuffix(protocol, "/0") {
		return 0
	}
	return 1
}

func isHopHeader(name string) bool {
	switch strings.ToLower(name) {
	case "connection", "proxy-connection", "proxy-authorization", "proxy-authenticate", "keep-alive", "transfer-encoding", "upgrade", "te", "trailer":
		return true
	default:
		return false
	}
}
