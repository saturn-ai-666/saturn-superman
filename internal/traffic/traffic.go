// Package traffic is Superman's own capture of a phone's web requests and
// WebSocket frames (docs/notes/traffic-capture.md): an HTTP proxy on the computer (Proxy)
// that the phone sends its HTTP and HTTPS through, which decrypts HTTPS
// with a certificate authority Superman makes for this computer (CA), and
// keeps what it saw in memory (Store) for the gateway's phone_traffic
// tool.
//
// Nothing here changes the phone. Everything captured is untrusted data,
// as screen text is, and passes through Redact* before it reaches an
// agent.
package traffic

import (
	"errors"
	"net/netip"
	"time"
)

// Header is one header line.
type Header struct {
	Name, Value string
}

// Request is one HTTP request the proxy passed on.
type Request struct {
	ID       string // the store's id, stable while the store holds it
	Device   string // the phone it came from
	Client   netip.Addr
	Start    time.Time
	End      time.Time
	Method   string
	Protocol string // HTTP/1.1, HTTP/2.0, HTTP/3, or the tunnel protocol
	// URL is the full URL of a request the proxy read (plain HTTP, or HTTPS
	// it decrypted). For a connection it passed through without reading it
	// is only "https://host:port", with Decrypted false.
	URL       string
	Host      string
	Decrypted bool
	// Blocked: a host Superman never decrypts or records beyond its host
	// (Blocked); such a request has only its host, start and end.
	Blocked bool
	Status  int // the response's status code; 0 without a response
	Headers []Header
	// ResponseHeaders are the response's headers.
	ResponseHeaders  []Header
	RequestTrailers  []Header
	ResponseTrailers []Header
	RequestType      string // Content-Type of the retained request body
	ResponseType     string // Content-Type of the retained response body
	TLS              *TLSInfo
	Sent, Received   int64 // body bytes, or a tunnel's bytes each way
	Failed           bool
	Note             string // why it failed, or why it was not decrypted
	WebSocket        bool   // the request upgraded to a WebSocket connection
	Replayed         bool   // the flow was produced by a local replay operation
	Frames           []WebSocketFrame
	Messages         []WebSocketMessage
	// Count is how many connections a blocked row stands for: the store
	// keeps blocked connections to one host that follow each other within
	// BlockedGap as one row (an app that keeps reconnecting to a blocked
	// host), from Start to Last. 0 and 1 both mean one.
	Count int
	// Last is when the latest of a blocked row's connections started;
	// zero for a single one.
	Last time.Time

	// filterRequestBody and filterResponseBody are bounded raw body previews
	// used by ParseFilter's ~b/~bq/~bs predicates. They remain private so a
	// Request JSON export does not duplicate body data.
	filterRequestBody  []byte
	filterResponseBody []byte
}

// WithFilterBodies attaches bounded body previews to a request for a local
// filter evaluation. The previews are not serialized as part of Request.
func WithFilterBodies(r Request, requestBody, responseBody []byte) Request {
	r.filterRequestBody = append([]byte(nil), requestBody...)
	r.filterResponseBody = append([]byte(nil), responseBody...)
	return r
}

// TLSInfo is the negotiated client-side TLS metadata for a decrypted flow.
// It is diagnostic evidence only; private keys are never retained here.
type TLSInfo struct {
	Version    string
	Cipher     string
	ALPN       string
	ServerName string
}

// WebSocketFrame is one WebSocket wire frame after client masking has been
// removed. Payload is bounded by the proxy before it reaches the store.
type WebSocketFrame struct {
	At         time.Time
	FromClient bool
	Opcode     byte
	Fin        bool
	RSV1       bool
	Payload    []byte
	Cut        bool
	Drop       bool // set by an addon when the frame must not be forwarded
}

// WebSocketMessage is the semantic message assembled from one or more wire
// frames. Control frames are intentionally kept only in Frames; Messages are
// text/binary data messages like mitmproxy's WebSocketMessage model.
type WebSocketMessage struct {
	At         time.Time
	FromClient bool
	Opcode     byte
	Payload    []byte
	FrameCount int
	Compressed bool
	Cut        bool
}

// StreamFlow is the bounded evidence model for generic TCP and UDP relay
// traffic. It is separate from Request because a raw stream has no HTTP
// headers or URL, but it still participates in the same plugin lifecycle.
type StreamFlow struct {
	ID          string
	Device      string
	Client      netip.Addr
	Start, End  time.Time
	Network     string // tcp or udp
	Destination string
	Sent        int64
	Received    int64
	Failed      bool
	Note        string
	Chunks      []StreamChunk
}

type StreamChunk struct {
	At         time.Time
	FromClient bool
	Payload    []byte
	Cut        bool
	Drop       bool // set by an addon when the chunk must not be forwarded
}

const (
	StreamChunkMax  = 16 << 10
	StreamChunksMax = 256
)

// Connections returns how many connections or requests r stands for.
func (r Request) Connections() int { return max(r.Count, 1) }

// Latest returns when the latest of r's connections started: Last, or
// Start for a single one.
func (r Request) Latest() time.Time {
	if r.Last.After(r.Start) {
		return r.Last
	}
	return r.Start
}

// Bodies are one request's bodies as the store kept them: the first
// BodyMax bytes of each, as they went over the wire (compressed when the
// app asked for it).
type Bodies struct {
	Request, Response         []byte
	RequestCut, ResponseCut   bool
	RequestType, ResponseType string // Content-Type
	// RequestEncoding and ResponseEncoding are the Content-Encoding. From
	// Store.Bodies, which decodes gzip and deflate, they are empty for a
	// body that is no longer encoded.
	RequestEncoding, ResponseEncoding string
}

// ErrGone is returned for a request the store no longer holds.
var ErrGone = errors.New("Superman no longer holds this request")

const (
	WebSocketFrameMax  = 16 << 10
	WebSocketFramesMax = 256
)

// Query selects a phone's requests.
type Query struct {
	Device string
	// From and To bound when a request started; zero means unbounded.
	From, To time.Time
	// Filter is an optional compiled mitmproxy-style expression matcher.
	Filter Filter
}

// Wanted reports whether r matches q. A blocked row that stands for
// several connections matches when one of them may have started between
// From and To: its span from Start to Last meets them.
func (q Query) Wanted(r Request) bool {
	if r.Device != q.Device {
		return false
	}
	if !q.From.IsZero() && r.Latest().Before(q.From) {
		return false
	}
	if !q.To.IsZero() && r.Start.After(q.To) {
		return false
	}
	if q.Filter != nil && !q.Filter(r) {
		return false
	}
	return true
}
