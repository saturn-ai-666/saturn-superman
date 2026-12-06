package traffic

import (
	"net/netip"
	"testing"
)

func TestParseFilterMitmproxyExpressions(t *testing.T) {
	f, err := ParseFilter(`~m POST & (~s 2xx | ~websocket) & ~d api\.example`)
	if err != nil {
		t.Fatal(err)
	}
	r := Request{Method: "POST", Host: "api.example", URL: "https://api.example/v1", Status: 200}
	if !f(r) {
		t.Fatal("expected matching flow")
	}
	r.Status = 500
	if f(r) {
		t.Fatal("unexpected match")
	}
	r.Status = 0
	r.WebSocket = true
	if !f(r) {
		t.Fatal("expected websocket alternative")
	}
}

func TestParseFilterImplicitAndAndHeader(t *testing.T) {
	f, err := ParseFilter(`~u query & ~h x-trace:abc & !~s 404`)
	if err != nil {
		t.Fatal(err)
	}
	r := Request{Method: "GET", URL: "https://example.test/query", Host: "example.test", Status: 200,
		Client: netip.MustParseAddr("10.0.0.5"), Headers: []Header{{Name: "X-Trace", Value: "abc-123"}}}
	if !f(r) {
		t.Fatal("expected match")
	}
	r.Status = 404
	if f(r) {
		t.Fatal("expected negated status to fail")
	}
}

func TestParseFilterProtocolAndMetadataTerms(t *testing.T) {
	r := Request{Protocol: "HTTP/3.0", URL: "https://example.test/app.js", RequestType: "application/json", ResponseType: "text/plain", Failed: true, Note: "marked", TLS: &TLSInfo{}}
	for _, expression := range []string{"~http", "~http3", "~tls", "~e", "~marked", "~a", "~t json"} {
		f, err := ParseFilter(expression)
		if err != nil {
			t.Fatalf("%s: %v", expression, err)
		}
		if !f(r) {
			t.Fatalf("%s did not match %+v", expression, r)
		}
	}
	if f, err := ParseFilter("~http2"); err != nil || f(r) {
		t.Fatalf("HTTP/2 filter matched HTTP/3: %v", err)
	}
}

func TestParseFilterCanonicalMitmproxyTerms(t *testing.T) {
	r := WithFilterBodies(Request{
		Method: "POST", Protocol: "HTTP/2.0", URL: "https://api.example.test/quote", Host: "api.example.test",
		Status: 201, RequestType: "application/json", ResponseType: "application/json",
		Headers:         []Header{{Name: "X-Request", Value: "one"}},
		ResponseHeaders: []Header{{Name: "X-Response", Value: "two"}},
	}, []byte(`{"request":"one"}`), []byte(`{"response":"two"}`))
	for _, expression := range []string{
		"~s", "~c 2xx", "~m ^POST$", "~u /quote$", `~hq "x-request: one"`,
		`~hs "x-response: two"`, "~b request", "~bq request", "~bs response",
		"~tq json", "~ts json", "~dst example\\.test", "~src 127\\.0\\.0\\.1",
	} {
		f, err := ParseFilter(expression)
		if err != nil {
			t.Fatalf("%s: %v", expression, err)
		}
		if expression == "~src 127\\.0\\.0\\.1" {
			if f(r) {
				t.Fatalf("%s unexpectedly matched an unspecified source", expression)
			}
			continue
		}
		if !f(r) {
			t.Fatalf("%s did not match", expression)
		}
	}

	noResponse := r
	noResponse.Status = 0
	if f, err := ParseFilter("~q"); err != nil || !f(noResponse) {
		t.Fatalf("~q did not match no-response flow: %v", err)
	}
	if f, err := ParseFilter("~s"); err != nil || f(noResponse) {
		t.Fatalf("~s matched no-response flow: %v", err)
	}
}

func TestParseFilterPlainTextMatchesURLOnly(t *testing.T) {
	r := Request{URL: "https://example.test/health", Host: "example.test", Method: "GET"}
	f, err := ParseFilter("GET")
	if err != nil {
		t.Fatal(err)
	}
	if f(r) {
		t.Fatal("plain text filter matched method instead of URL")
	}
}

func TestParseStreamFilterSelectors(t *testing.T) {
	flow := StreamFlow{
		Network: "udp", Destination: "quote.example.test:443",
		Client: netip.MustParseAddr("10.0.0.5"), Received: 12,
	}
	for _, expression := range []string{"~udp", `~dst "quote\.example"`, `~src 10\.0\.0\.5`, "~r", "quote"} {
		f, err := ParseStreamFilter(expression)
		if err != nil {
			t.Fatalf("%s: %v", expression, err)
		}
		if !f(flow) {
			t.Fatalf("%s did not match", expression)
		}
	}
	if f, err := ParseStreamFilter("~tcp"); err != nil || f(flow) {
		t.Fatalf("~tcp matched UDP flow: %v", err)
	}
	if f, err := ParseStreamFilter("~m GET"); err == nil || f != nil {
		t.Fatal("HTTP-only stream predicate was accepted")
	}
}
