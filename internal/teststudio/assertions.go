package teststudio

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// TrafficRecord is the neutral representation consumed by assertions. The
// existing Superman proxy can populate it without making the teststudio package
// depend on the proxy's in-memory store.
type TrafficRecord struct {
	ID              string
	CaseID          string
	StepID          int
	Protocol        string
	Method          string
	Host            string
	Path            string
	StatusCode      int
	ResponseBody    []byte
	Decryption      string
	WebSocketFrames []WebSocketFrame
}

type WebSocketFrame struct {
	Direction string
	Opcode    string
	Payload   []byte
}

type AssertionResult struct {
	Rule        string `json:"rule"`
	Status      string `json:"status"`
	Message     string `json:"message"`
	TrafficID   string `json:"traffic_id,omitempty"`
	JSONPath    string `json:"json_path,omitempty"`
	APIValue    any    `json:"api_value,omitempty"`
	ScreenValue string `json:"screen_value,omitempty"`
	Decryption  string `json:"decryption,omitempty"`
}

var jsonPathPart = regexp.MustCompile(`^([A-Za-z0-9_\-]+)(?:\[([0-9]+)\])?$`)

// EvaluateNetworkAssertion compares a response field with a value extracted
// from the screen. It intentionally reports missing or undecryptable data as
// an evidence problem, not as a business failure.
func EvaluateNetworkAssertion(a NetworkAssertion, traffic TrafficRecord, screenValue string) AssertionResult {
	result := AssertionResult{Rule: a.Rule, TrafficID: traffic.ID, JSONPath: a.Response.JSONPath, Decryption: traffic.Decryption, ScreenValue: screenValue}
	if a.Rule == "" {
		result.Status, result.Message = "blocked", "network assertion rule is empty"
		return result
	}
	if traffic.Decryption != "" && traffic.Decryption != "success" {
		result.Status, result.Message = "evidence_unavailable", "response body is not decryptable: "+traffic.Decryption
		return result
	}
	value, err := ExtractJSONPath(traffic.ResponseBody, a.Response.JSONPath)
	if err != nil {
		result.Status, result.Message = "evidence_unavailable", err.Error()
		return result
	}
	result.APIValue = value
	if a.Response.ExpectedType != "" && !jsonTypeMatches(value, a.Response.ExpectedType) {
		result.Status, result.Message = "failed", fmt.Sprintf("response value has type %s, want %s", jsonType(value), a.Response.ExpectedType)
		return result
	}
	apiText, screenText := transformValue(value, screenValue, a.Transform)
	if a.Rule == "api_value_equals_screen_value" || a.Rule == "screen_value_matches_jsonpath" {
		if valuesEqual(apiText, screenText) {
			result.Status, result.Message = "passed", "API value matches the screen value"
		} else {
			result.Status, result.Message = "failed", fmt.Sprintf("API value %q does not match screen value %q", apiText, screenText)
		}
		return result
	}
	if a.Rule == "api_value_contains_screen_value" {
		if strings.Contains(screenText, apiText) {
			result.Status, result.Message = "passed", "screen value contains the API value"
		} else {
			result.Status, result.Message = "failed", fmt.Sprintf("screen value %q does not contain API value %q", screenText, apiText)
		}
		return result
	}
	result.Status, result.Message = "blocked", "unsupported network assertion rule: "+a.Rule
	return result
}

// EvaluateWebSocketContains checks a decoded WebSocket text/JSON frame for a
// value. It is used for live quote and push-message assertions.
func EvaluateWebSocketContains(a NetworkAssertion, traffic TrafficRecord) AssertionResult {
	result := AssertionResult{Rule: a.Rule, TrafficID: traffic.ID, JSONPath: a.Response.JSONPath, Decryption: traffic.Decryption}
	if traffic.Decryption != "" && traffic.Decryption != "success" {
		result.Status, result.Message = "evidence_unavailable", "WebSocket content is not decryptable: "+traffic.Decryption
		return result
	}
	for _, frame := range traffic.WebSocketFrames {
		if frame.Opcode != "" && frame.Opcode != "text" {
			continue
		}
		if a.Response.JSONPath == "" {
			if strings.Contains(string(frame.Payload), a.Screen.Extract) {
				result.Status, result.Message = "passed", "WebSocket frame contains the expected text"
				return result
			}
			continue
		}
		value, err := ExtractJSONPath(frame.Payload, a.Response.JSONPath)
		if err == nil && strings.Contains(fmt.Sprint(value), a.Screen.Extract) {
			result.APIValue = value
			result.Status, result.Message = "passed", "WebSocket JSON field contains the expected value"
			return result
		}
	}
	result.Status, result.Message = "failed", "no matching WebSocket frame was observed"
	return result
}

// ExtractJSONPath supports the JSONPath subset used by the case contract:
// root $, object fields and numeric array indexes.
func ExtractJSONPath(body []byte, path string) (any, error) {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, fmt.Errorf("response is not valid JSON: %w", err)
	}
	path = strings.TrimSpace(path)
	if path == "$" || path == "" {
		return root, nil
	}
	if !strings.HasPrefix(path, "$.") {
		return nil, fmt.Errorf("unsupported JSONPath %q", path)
	}
	current := root
	for _, raw := range strings.Split(strings.TrimPrefix(path, "$."), ".") {
		m := jsonPathPart.FindStringSubmatch(raw)
		if m == nil {
			return nil, fmt.Errorf("unsupported JSONPath segment %q", raw)
		}
		object, ok := current.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("JSONPath segment %q is not an object", raw)
		}
		current, ok = object[m[1]]
		if !ok {
			return nil, fmt.Errorf("JSONPath field %q is missing", m[1])
		}
		if m[2] != "" {
			items, ok := current.([]any)
			if !ok {
				return nil, fmt.Errorf("JSONPath field %q is not an array", m[1])
			}
			i, _ := strconv.Atoi(m[2])
			if i < 0 || i >= len(items) {
				return nil, fmt.Errorf("JSONPath index %d is out of range", i)
			}
			current = items[i]
		}
	}
	return current, nil
}

func transformValue(api any, screen string, rules map[string]string) (string, string) {
	apiText, screenText := fmt.Sprint(api), strings.TrimSpace(screen)
	if rules == nil {
		return apiText, screenText
	}
	if strings.Contains(rules["api"], "round(") {
		if n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rules["api"], "round("), ")")); err == nil {
			if f, err := strconv.ParseFloat(apiText, 64); err == nil {
				apiText = strconv.FormatFloat(math.Round(f*math.Pow10(n))/math.Pow10(n), 'f', n, 64)
			}
		}
	}
	if rules["screen"] == "remove_currency_symbol" {
		screenText = strings.TrimSpace(strings.TrimLeft(screenText, "$¥€£￥"))
	}
	return apiText, screenText
}

func valuesEqual(a, b string) bool {
	if af, err := strconv.ParseFloat(strings.TrimSpace(a), 64); err == nil {
		if bf, err := strconv.ParseFloat(strings.TrimSpace(b), 64); err == nil {
			return math.Abs(af-bf) < 0.000001
		}
	}
	return strings.TrimSpace(a) == strings.TrimSpace(b)
}

func jsonType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case float64:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return "unknown"
	}
}

func jsonTypeMatches(v any, want string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	return want == "" || want == jsonType(v)
}
