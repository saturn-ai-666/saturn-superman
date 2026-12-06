package traffic

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestReplayAndHARRoundTrip(t *testing.T) {
	s := NewStore(10, 1<<20)
	id := s.Add(Request{Device: "pixel", Start: time.Now(), End: time.Now().Add(time.Millisecond), Method: "POST", Protocol: "HTTP/1.1", URL: "http://example.test/api", Headers: []Header{{Name: "Content-Type", Value: "text/plain"}}}, Bodies{Request: []byte("payload"), RequestType: "text/plain"})
	got := s.Replay(context.Background(), "pixel", id, ReplayOptions{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		if string(body) != "payload" || r.Method != "POST" {
			t.Errorf("replay request %s %q", r.Method, body)
		}
		return &http.Response{StatusCode: 201, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Request: r}, nil
	})})
	if got.Err != nil || got.Status != 201 || string(got.ResponseBody) != `{"ok":true}` {
		t.Fatalf("replay %+v", got)
	}
	var out strings.Builder
	if err := s.ExportHAR(&out, Query{Device: "pixel"}, true, false); err != nil {
		t.Fatal(err)
	}
	har, err := DecodeHAR(strings.NewReader(out.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(har.Log.Entries) != 1 || har.Log.Entries[0].Request.URL != "http://example.test/api" {
		t.Fatalf("HAR %+v", har.Log.Entries)
	}
	imported := HARToFlowBundle(har)
	if len(imported.Flows) != 1 || string(imported.Flows[0].Bodies.Request) != "payload" {
		t.Fatalf("imported %+v", imported)
	}
}

func TestResponseReplayTransportDoesNotDial(t *testing.T) {
	s := NewStore(10, 1<<20)
	url := "https://example.test/api"
	id := s.Add(Request{Device: "pixel", Method: "GET", Protocol: "HTTP/2.0", URL: url, Status: 200,
		ResponseHeaders: []Header{{Name: "Content-Type", Value: "application/json"}}}, Bodies{Response: []byte(`{"ok":true}`), ResponseType: "application/json"})
	transport := ResponseReplayTransport{Store: s, Device: "pixel", ID: id}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 2 || string(body) != `{"ok":true}` {
		t.Fatalf("response replay: status=%d proto=%d body=%q", resp.StatusCode, resp.ProtoMajor, body)
	}
	if _, err := transport.RoundTrip(mustRequest(t, http.MethodPost, url)); err == nil {
		t.Fatal("mismatched method was replayed")
	}
}

func mustRequest(t *testing.T, method, target string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestWebSocketReplayUsesRecordedMessages(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	serverDone := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		req, err := http.ReadRequest(reader)
		if err != nil {
			serverDone <- err
			return
		}
		if req.Header.Get("Upgrade") != "websocket" {
			serverDone <- io.ErrUnexpectedEOF
			return
		}
		if _, err := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n"); err != nil {
			serverDone <- err
			return
		}
		_, frame, err := readWebSocketFrame(reader, true)
		if err != nil {
			serverDone <- err
			return
		}
		if string(frame.Payload) != "hello" {
			serverDone <- &replayTestError{message: "unexpected client WebSocket payload"}
			return
		}
		_, _ = conn.Write([]byte{0x81, 5, 'w', 'o', 'r', 'l', 'd'})
		serverDone <- nil
	}()
	store := NewStore(10, 1<<20)
	wsURL := "ws://" + ln.Addr().String() + "/socket"
	id := store.Add(Request{Device: "pixel", WebSocket: true, URL: wsURL, Method: http.MethodGet, Headers: []Header{{Name: "User-Agent", Value: "test"}}, Messages: []WebSocketMessage{{FromClient: true, Opcode: 1, Payload: []byte("hello")}}}, Bodies{})
	result := store.ReplayWebSocket(context.Background(), "pixel", id, WebSocketReplayOptions{ReadTimeout: 200 * time.Millisecond})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if result.Status != http.StatusSwitchingProtocols || len(result.Frames) != 1 || string(result.Frames[0].Payload) != "world" {
		t.Fatalf("replay result %+v", result)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}

type replayTestError struct{ message string }

func (e *replayTestError) Error() string { return e.message }
