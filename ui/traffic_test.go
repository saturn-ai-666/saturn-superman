package ui

import (
	"bytes"
	"strings"
	"testing"

	"rsc.io/qr"

	"github.com/saturn-ai-666/saturn-superman/internal/gateway"
)

func TestTrafficCertificateQRTracksCurrentLink(t *testing.T) {
	var state trafficState
	state.init()
	const deviceID = "test-phone"
	const certURL = "http://192.168.1.5:9278/superman-ca.crt?key="
	first := state.certificateCode(deviceID, certURL+"OLDKEY")
	if first == nil || state.certificateCode(deviceID, certURL+"OLDKEY") != first {
		t.Fatal("certificate code was not generated or reused")
	}
	updated := state.certificateCode(deviceID, certURL+"NEWKEY")
	expected, err := qr.Encode(certURL+"NEWKEY", qr.M)
	if err != nil {
		t.Fatal(err)
	}
	if updated == nil || !bytes.Equal(updated.Bitmap, expected.Bitmap) || bytes.Equal(updated.Bitmap, first.Bitmap) {
		t.Fatal("certificate code did not update to the complete new URL")
	}
	if state.certificateCode(deviceID, "") != nil || len(state.certQR) != 0 {
		t.Fatal("certificate code remained after the link became unavailable")
	}
}

// A taken port is named with the address and what it keeps from working;
// the route's own port is shown while the phone is routed over another.
func TestTrafficProblemNamesThePort(t *testing.T) {
	got := trafficProblem(gateway.TrafficSetup{Problem: gateway.TrafficListenFailed, ProblemAddr: "192.168.1.5:9278"}, "Pixel 9")
	if !strings.Contains(got, "port 9278 at 192.168.1.5") || !strings.Contains(got, "Pixel 9's Wi-Fi proxy") {
		t.Errorf("listen failed: %q", got)
	}
	got = trafficProblem(gateway.TrafficSetup{Problem: gateway.TrafficRouteListenFailed}, "Pixel 9")
	if !strings.Contains(got, "127.0.0.1") || !strings.Contains(got, "cable") || !strings.Contains(got, "Wi-Fi proxy isn't affected") {
		t.Errorf("route listen failed: %q", got)
	}
	if p := trafficPortOf(gateway.TrafficSetup{Routed: true, RoutePort: 51234, Proxies: []string{"192.168.1.5:9277"}}); p != 51234 {
		t.Errorf("routed port %d", p)
	}
	if p := trafficPortOf(gateway.TrafficSetup{Proxies: []string{"192.168.1.5:9277"}}); p != 9277 {
		t.Errorf("proxy port %d", p)
	}
}
