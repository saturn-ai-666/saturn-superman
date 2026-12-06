package traffic

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// HAR is the interoperable HTTP Archive representation used by Proxyman,
// Chrome DevTools and mitmproxy integrations. It intentionally contains HTTP
// flows only; WebSocket and raw stream evidence remains in FlowBundle.
type HAR struct {
	Log HARLog `json:"log"`
}
type HARLog struct {
	Version string     `json:"version"`
	Creator HARCreator `json:"creator"`
	Entries []HAREntry `json:"entries"`
}
type HARCreator struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}
type HAREntry struct {
	StartedDateTime time.Time          `json:"startedDateTime"`
	Time            float64            `json:"time"`
	Request         HARRequest         `json:"request"`
	Response        HARResponse        `json:"response"`
	Timings         map[string]float64 `json:"timings"`
}
type HARRequest struct {
	Method      string       `json:"method"`
	URL         string       `json:"url"`
	HTTPVersion string       `json:"httpVersion"`
	Headers     []HARHeader  `json:"headers"`
	BodySize    int64        `json:"bodySize"`
	PostData    *HARPostData `json:"postData,omitempty"`
}
type HARResponse struct {
	Status      int         `json:"status"`
	StatusText  string      `json:"statusText"`
	HTTPVersion string      `json:"httpVersion"`
	Headers     []HARHeader `json:"headers"`
	Content     HARContent  `json:"content"`
	BodySize    int64       `json:"bodySize"`
}
type HARHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}
type HARPostData struct {
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text"`
	Encoding string `json:"encoding,omitempty"`
}
type HARContent struct {
	Size     int64  `json:"size"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Encoding string `json:"encoding,omitempty"`
}

func (s *Store) ExportHAR(w io.Writer, q Query, bodies, redact bool) error {
	flows := s.Requests(q)
	har := HAR{Log: HARLog{Version: "1.2", Creator: HARCreator{Name: "Superman", Version: "native"}, Entries: make([]HAREntry, 0, len(flows))}}
	for _, r := range flows {
		if r.Method == "" || r.URL == "" || r.WebSocket {
			continue
		}
		headers, responseHeaders := r.Headers, r.ResponseHeaders
		url := r.URL
		if redact {
			headers, responseHeaders, url = RedactHeaders(headers), RedactHeaders(responseHeaders), RedactURL(url)
		}
		entry := HAREntry{StartedDateTime: r.Start, Time: float64(r.End.Sub(r.Start).Microseconds()) / 1000, Request: HARRequest{Method: r.Method, URL: url, HTTPVersion: r.Protocol, Headers: harHeaders(headers), BodySize: r.Sent}, Response: HARResponse{Status: r.Status, HTTPVersion: r.Protocol, Headers: harHeaders(responseHeaders), BodySize: r.Received}, Timings: map[string]float64{"send": 0, "wait": 0, "receive": 0}}
		if entry.Time < 0 {
			entry.Time = 0
		}
		if bodies {
			if b, err := s.Bodies(r.Device, r.ID, BodyMax); err == nil {
				entry.Request.PostData = harPostData(b.RequestType, b.Request, redact)
				entry.Response.Content = harContent(b.ResponseType, b.Response, redact)
			}
		}
		har.Log.Entries = append(har.Log.Entries, entry)
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(har)
}

func harHeaders(in []Header) []HARHeader {
	out := make([]HARHeader, len(in))
	for i, h := range in {
		out[i] = HARHeader{Name: h.Name, Value: h.Value}
	}
	return out
}

func harPostData(mime string, body []byte, redact bool) *HARPostData {
	if len(body) == 0 {
		return nil
	}
	if redact {
		if text, binary := RedactBody(mime, body); !binary {
			body = []byte(text)
		}
	}
	p := &HARPostData{MimeType: mime}
	if utf8.Valid(body) {
		p.Text = string(body)
	} else {
		p.Text, p.Encoding = base64.StdEncoding.EncodeToString(body), "base64"
	}
	return p
}

func harContent(mime string, body []byte, redact bool) HARContent {
	if redact {
		if text, binary := RedactBody(mime, body); !binary {
			body = []byte(text)
		}
	}
	c := HARContent{Size: int64(len(body)), MimeType: mime}
	if utf8.Valid(body) {
		c.Text = string(body)
	} else {
		c.Text, c.Encoding = base64.StdEncoding.EncodeToString(body), "base64"
	}
	return c
}

func DecodeHAR(r io.Reader) (HAR, error) {
	var har HAR
	err := json.NewDecoder(r).Decode(&har)
	return har, err
}

// HARToFlowBundle imports an HTTP archive into Superman's replay/evidence
// format. It does not execute requests or trust data from the archive.
func HARToFlowBundle(har HAR) FlowBundle {
	bundle := FlowBundle{Schema: "superman.flow.v1", CreatedAt: time.Now(), Flows: make([]ExportedFlow, 0, len(har.Log.Entries))}
	for i, e := range har.Log.Entries {
		r := Request{ID: "har-" + strconv.Itoa(i+1), Start: e.StartedDateTime, End: e.StartedDateTime.Add(time.Duration(e.Time * float64(time.Millisecond))), Method: e.Request.Method, Protocol: e.Request.HTTPVersion, URL: e.Request.URL, Status: e.Response.Status, Decrypted: true, Headers: fromHARHeaders(e.Request.Headers), ResponseHeaders: fromHARHeaders(e.Response.Headers)}
		b := Bodies{}
		if e.Request.PostData != nil {
			b.Request = harBody(e.Request.PostData.Text, e.Request.PostData.Encoding)
			b.RequestType = e.Request.PostData.MimeType
		}
		b.Response = harBody(e.Response.Content.Text, e.Response.Content.Encoding)
		b.ResponseType = e.Response.Content.MimeType
		bundle.Flows = append(bundle.Flows, ExportedFlow{Request: r, Bodies: b})
	}
	return bundle
}

func fromHARHeaders(in []HARHeader) []Header {
	out := make([]Header, len(in))
	for i, h := range in {
		out[i] = Header{Name: h.Name, Value: h.Value}
	}
	return out
}
func harBody(text, encoding string) []byte {
	if strings.EqualFold(encoding, "base64") {
		b, _ := base64.StdEncoding.DecodeString(text)
		return b
	}
	return []byte(text)
}
