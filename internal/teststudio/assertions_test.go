package teststudio

import "testing"

func TestExtractJSONPath(t *testing.T) {
	value, err := ExtractJSONPath([]byte(`{"data":{"items":[{"lastPrice":210.35}]}}`), "$.data.items[0].lastPrice")
	if err != nil || value != 210.35 {
		t.Fatalf("value=%v err=%v", value, err)
	}
}

func TestEvaluateNetworkAssertion(t *testing.T) {
	a := NetworkAssertion{
		Response:  NetworkResponseMatch{JSONPath: "$.data.lastPrice", ExpectedType: "number"},
		Transform: map[string]string{"api": "round(2)", "screen": "remove_currency_symbol"},
		Rule:      "api_value_equals_screen_value",
	}
	result := EvaluateNetworkAssertion(a, TrafficRecord{ID: "t-1", ResponseBody: []byte(`{"data":{"lastPrice":210.349}}`), Decryption: "success"}, "$210.35")
	if result.Status != "passed" {
		t.Fatalf("result=%#v", result)
	}
}

func TestEvaluateNetworkAssertionDoesNotTreatUndecryptedTrafficAsBusinessFailure(t *testing.T) {
	result := EvaluateNetworkAssertion(NetworkAssertion{Rule: "api_value_equals_screen_value", Response: NetworkResponseMatch{JSONPath: "$.x"}}, TrafficRecord{ID: "t-1", Decryption: "blocked_by_pinning"}, "x")
	if result.Status != "evidence_unavailable" {
		t.Fatalf("result=%#v", result)
	}
}

func TestEvaluateWebSocketContains(t *testing.T) {
	a := NetworkAssertion{Rule: "websocket_eventually_contains", Screen: ScreenValueMatch{Extract: "AAPL"}}
	result := EvaluateWebSocketContains(a, TrafficRecord{Decryption: "success", WebSocketFrames: []WebSocketFrame{{Opcode: "text", Payload: []byte(`{"symbol":"AAPL"}`)}}})
	if result.Status != "passed" {
		t.Fatalf("result=%#v", result)
	}
}
