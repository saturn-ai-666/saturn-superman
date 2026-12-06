package traffic

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("SUPERMAN_PROCESS_PLUGIN_HELPER") == "1" {
		dec := json.NewDecoder(os.Stdin)
		enc := json.NewEncoder(os.Stdout)
		for {
			var event processPluginEvent
			if err := dec.Decode(&event); err != nil {
				return
			}
			if os.Getenv("SUPERMAN_PROCESS_PLUGIN_EMPTY_BODY") == "1" && event.Kind == EventRequest {
				_ = enc.Encode(processPluginReply{RequestBodyPresent: true, RequestBody: []byte{}})
				continue
			}
			_ = enc.Encode(processPluginReply{RequestHeaders: http.Header{"X-Process-Plugin": {"ok"}}})
		}
	}
	os.Exit(m.Run())
}

func TestProcessPluginRoundTrip(t *testing.T) {
	p, err := StartProcessPlugin(context.Background(), ProcessPluginOptions{
		Command: os.Args[0], Env: []string{"SUPERMAN_PROCESS_PLUGIN_HELPER=1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	req, err := http.NewRequest(http.MethodGet, "https://example.test/", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := p.Handle(ctx, &Event{Kind: EventRequestHeaders, HTTPRequest: req}); err != nil {
		t.Fatal(err)
	}
	if req.Header.Get("X-Process-Plugin") != "ok" {
		t.Fatalf("plugin patch not applied: %#v", req.Header)
	}
}

func TestProcessPluginCanClearBody(t *testing.T) {
	p, err := StartProcessPlugin(context.Background(), ProcessPluginOptions{
		Command: os.Args[0], Env: []string{"SUPERMAN_PROCESS_PLUGIN_HELPER=1", "SUPERMAN_PROCESS_PLUGIN_EMPTY_BODY=1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	req, err := http.NewRequest(http.MethodPost, "https://example.test/", io.NopCloser(strings.NewReader("payload")))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := p.Handle(ctx, &Event{Kind: EventRequest, HTTPRequest: req, RequestBody: []byte("payload")}); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(req.Body)
	if err != nil || len(body) != 0 {
		t.Fatalf("plugin did not clear body: %q, err=%v", body, err)
	}
}

func TestProcessPluginLifecycle(t *testing.T) {
	p, err := StartProcessPlugin(context.Background(), ProcessPluginOptions{
		Command: os.Args[0], Env: []string{"SUPERMAN_PROCESS_PLUGIN_HELPER=1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := p.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.ConfigureValues(ctx, []string{"superman_example"}, map[string]any{"superman_example": true}); err != nil {
		t.Fatal(err)
	}
	if err := p.Configure(ctx, []string{"console_eventlog_verbosity"}); err != nil {
		t.Fatal(err)
	}
	if err := p.Done(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestProcessPluginRunsMitmproxyStyleAddon(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		t.Skip("python is not installed")
	}
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	runner := filepath.Join(root, "scripts", "superman_mitmproxy_runner.py")
	addon := filepath.Join(root, "scripts", "mitmproxy_style_example.py")
	p, err := StartProcessPlugin(context.Background(), ProcessPluginOptions{
		Command: python,
		Args:    []string{runner, "--addon", addon},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := p.Load(ctx); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, "https://example.test/path", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Handle(ctx, &Event{Kind: EventRequest, HTTPRequest: req, RequestBody: []byte("payload")}); err != nil {
		t.Fatal(err)
	}
	if got := req.Header.Get("X-Superman-Addon"); got != "mitmproxy-style" {
		t.Fatalf("request addon header %q", got)
	}
	if got := req.Header.Get("X-Superman-Body-Length"); got != "7" {
		t.Fatalf("request addon body length %q", got)
	}
	resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Request: req}
	if err := p.Handle(ctx, &Event{Kind: EventResponse, HTTPRequest: req, HTTPResponse: resp, ResponseBody: []byte("reply")}); err != nil {
		t.Fatal(err)
	}
	if got := resp.Header.Get("X-Superman-Addon-Result"); got != "ok" {
		t.Fatalf("response addon header %q", got)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("response addon status %d", resp.StatusCode)
	}
	patched, err := io.ReadAll(resp.Body)
	if err != nil || string(patched) != "patched-response" {
		t.Fatalf("response addon body %q, err=%v", patched, err)
	}
	result, err := p.Command(ctx, "superman.example", []any{"from-test"})
	if err != nil {
		t.Fatal(err)
	}
	resultMap, ok := result.(map[string]any)
	if !ok || resultMap["value"] != "from-test" {
		t.Fatalf("command result %#v", result)
	}
	if err := p.Done(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestProcessPluginRunsMitmproxyStreamHooks(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		t.Skip("python is not installed")
	}
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	runner := filepath.Join(root, "scripts", "superman_mitmproxy_runner.py")
	addon := filepath.Join(root, "scripts", "mitmproxy_stream_style_example.py")
	p, err := StartProcessPlugin(context.Background(), ProcessPluginOptions{
		Command: python,
		Args:    []string{runner, "--addon", addon},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := p.Load(ctx); err != nil {
		t.Fatal(err)
	}
	frame := &WebSocketFrame{FromClient: true, Opcode: 1, Fin: true, Payload: []byte("hello")}
	if err := p.Handle(ctx, &Event{Kind: EventWebSocketFrame, Frame: frame}); err != nil {
		t.Fatal(err)
	}
	if string(frame.Payload) != "patched-websocket" {
		t.Fatalf("websocket payload %q", frame.Payload)
	}
	chunk := &StreamChunk{FromClient: true, Payload: []byte("hello")}
	if err := p.Handle(ctx, &Event{Kind: EventTCPMessage, Chunk: chunk}); err != nil {
		t.Fatal(err)
	}
	if string(chunk.Payload) != "patched-tcp" {
		t.Fatalf("tcp payload %q", chunk.Payload)
	}
	if err := p.Done(ctx); err != nil {
		t.Fatal(err)
	}
}
