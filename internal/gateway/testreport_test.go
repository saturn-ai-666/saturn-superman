package gateway

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saturn-ai-666/saturn-superman/internal/traffic"
)

func TestAPIUIReportUsesOnlyApprovedTaskEvidence(t *testing.T) {
	ctx := context.Background()
	gateway, _ := newTrafficGateway(t)
	session, _ := connect(t, gateway, "比对报价界面和接口")
	if err := gateway.SetTraffic("pixel", true); err != nil {
		t.Fatal(err)
	}
	request := traffic.Request{Device: "pixel", Host: "quotes.example", Method: "GET",
		URL: "https://quotes.example/quote?token=secret-query", Start: time.Now(), End: time.Now(), Status: 200, Decrypted: true}
	requestID := gateway.cap.store.Add(request, traffic.Bodies{ResponseType: "application/json",
		Response: []byte(`{"quote":{"price":410.65,"token":"secret-body","extra":"not selected"}}`)})
	unreadID := gateway.cap.store.Add(request, traffic.Bodies{ResponseType: "application/json", Response: []byte(`{"quote":{"price":999}}`)})
	mustStatus(t, waitApproved(t, gateway, session, TrafficRequest{ID: requestID, Bodies: true}), StatusSettled)
	result := session.Release(ctx, ReleaseRequest{Summary: "Compared the quote.", Findings: []TestFinding{
		{Field: "Price", Observed: "410.65", RequestID: requestID, JSONPath: "$.quote.price", Verdict: "pass"},
		{Field: "Credential", Observed: "Present", RequestID: requestID, JSONPath: "$.quote.token", Verdict: "pass"},
		{Field: "Unread response", Observed: "999", RequestID: unreadID, JSONPath: "$.quote.price", Verdict: "pass"},
		{Field: "Unmapped", Observed: "0.79%", RequestID: requestID, JSONPath: "$.quote.turnover", Verdict: "pass"},
	}})
	mustStatus(t, result, StatusSettled)
	checkReport := func(page string) {
		t.Helper()
		for _, want := range []string{"<!doctype html>", "API and UI comparison", "1 passed · 0 failed · 3 unverified", "<strong>410.65</strong>", "https://quotes.example/quote", "$.quote.price"} {
			if !strings.Contains(page, want) {
				t.Errorf("report is missing %q", want)
			}
		}
		for _, forbidden := range []string{"secret-query", "secret-body", "not selected", "<strong>999</strong>"} {
			if strings.Contains(page, forbidden) {
				t.Errorf("report exposes %q", forbidden)
			}
		}
	}
	page, _ := readExport(t, result)
	checkReport(page)
	gateway.cap.store.Drop("pixel")
	path, err := gateway.ExportHistory(ctx, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	checkReport(string(data))
}
