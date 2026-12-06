package ui

import (
	"testing"

	"github.com/saturn-ai-666/saturn-superman/internal/gateway"
)

func TestFilterTrafficRowsSupportsMitmproxyExpressions(t *testing.T) {
	rows := []gateway.TestStudioTraffic{
		{Method: "POST", URL: "https://api.example.test/quote", Host: "api.example.test", Status: 200, RequestHeaders: []string{"X-Trace: abc"}},
		{Method: "GET", URL: "https://api.example.test/health", Host: "api.example.test", Status: 500},
	}
	got := filterTrafficRows(rows, `~m POST & ~s 2xx & ~h x-trace`)
	if len(got) != 1 || got[0].Method != "POST" {
		t.Fatalf("filtered rows %+v", got)
	}
}

func TestFilterTrafficRowsLoadsCanonicalResponseAndBodySelectors(t *testing.T) {
	rows := []gateway.TestStudioTraffic{
		{Method: "POST", URL: "https://api.example.test/quote", Host: "api.example.test", Status: 201, RequestBody: `{"symbol":"AAPL"}`, ResponseBody: `{"price":123}`},
		{Method: "GET", URL: "https://api.example.test/health", Host: "api.example.test", Status: 204},
	}
	if got := filterTrafficRows(rows, `~s & ~c 2xx & ~bq AAPL`); len(got) != 1 || got[0].Method != "POST" {
		t.Fatalf("request body selector returned %+v", got)
	}
	if got := filterTrafficRows(rows, `~bs price`); len(got) != 1 || got[0].Method != "POST" {
		t.Fatalf("response body selector returned %+v", got)
	}
}
