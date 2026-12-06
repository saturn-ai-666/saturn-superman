package traffic

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestFlowBundleRoundTripAndRedaction(t *testing.T) {
	s := NewStore(0, 0)
	id := s.Add(Request{Device: "pixel", Start: time.Now(), Method: "POST", URL: "https://example.test/login?token=secret", Headers: []Header{{Name: "Authorization", Value: "Bearer secret-token"}}}, Bodies{
		Request: []byte(`{"password":"hunter2","name":"amy"}`), RequestType: "application/json",
	})
	var out bytes.Buffer
	if err := s.ExportJSON(&out, Query{Device: "pixel"}, true, true); err != nil {
		t.Fatal(err)
	}
	bundle, err := DecodeFlowBundle(strings.NewReader(out.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Flows) != 1 || bundle.Flows[0].Request.ID != id {
		t.Fatalf("bundle %+v", bundle)
	}
	flow := bundle.Flows[0]
	if strings.Contains(flow.Request.URL, "secret") || strings.Contains(flow.Request.Headers[0].Value, "secret") || strings.Contains(string(flow.Bodies.Request), "hunter2") {
		t.Fatalf("secrets in export: %+v", flow)
	}
}

func TestFlowBundleImportRegeneratesIDs(t *testing.T) {
	source := NewStore(10, 1<<20)
	source.Add(Request{Device: "pixel", Method: "GET", URL: "https://example.test"}, Bodies{Response: []byte("ok")})
	var buf bytes.Buffer
	if err := source.ExportJSON(&buf, Query{Device: "pixel"}, true, false); err != nil {
		t.Fatal(err)
	}
	bundle, err := DecodeFlowBundle(&buf)
	if err != nil {
		t.Fatal(err)
	}
	dest := NewStore(10, 1<<20)
	ids := dest.ImportFlowBundle(bundle)
	if len(ids) != 1 || ids[0] != "1" {
		t.Fatalf("import ids %v", ids)
	}
	if got := dest.Requests(Query{Device: "pixel"}); len(got) != 1 || got[0].URL != "https://example.test" {
		t.Fatalf("imported flow %+v", got)
	}
}
