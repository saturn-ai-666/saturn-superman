package traffic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// ProcessPluginOptions describes the child process used by ProcessPlugin.
// The protocol is one JSON object per line in each direction. Every event
// must receive one reply before the next event is sent.
type ProcessPluginOptions struct {
	Command string
	Args    []string
	Dir     string
	Env     []string
}

// ProcessPlugin is a serialized, request/reply plugin bridge. It is intended
// for trusted local addons; it does not grant the child process extra sandbox
// permissions beyond the host OS account running Superman.
type ProcessPlugin struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	decode  *json.Decoder
	done    chan struct{}
	waitErr error

	mu     sync.Mutex
	ioMu   sync.Mutex
	closed bool
}

type processPluginEvent struct {
	Kind         EventKind           `json:"kind"`
	At           time.Time           `json:"at"`
	Updated      []string            `json:"updated,omitempty"`
	Options      map[string]any      `json:"options,omitempty"`
	Command      string              `json:"command,omitempty"`
	Arguments    []any               `json:"arguments,omitempty"`
	Request      *Request            `json:"request,omitempty"`
	HTTPRequest  *processHTTPMessage `json:"http_request,omitempty"`
	HTTPResponse *processHTTPMessage `json:"http_response,omitempty"`
	RequestBody  []byte              `json:"request_body,omitempty"`
	ResponseBody []byte              `json:"response_body,omitempty"`
	Frame        *WebSocketFrame     `json:"frame,omitempty"`
	Message      *WebSocketMessage   `json:"message,omitempty"`
	Stream       *StreamFlow         `json:"stream,omitempty"`
	Chunk        *StreamChunk        `json:"chunk,omitempty"`
	Error        string              `json:"error,omitempty"`
}

type processHTTPMessage struct {
	Method     string      `json:"method,omitempty"`
	URL        string      `json:"url,omitempty"`
	Host       string      `json:"host,omitempty"`
	Proto      string      `json:"proto,omitempty"`
	StatusCode int         `json:"status_code,omitempty"`
	Headers    http.Header `json:"headers,omitempty"`
}

type processPluginReply struct {
	Abort                  bool        `json:"abort,omitempty"`
	Error                  string      `json:"error,omitempty"`
	Note                   string      `json:"note,omitempty"`
	Mark                   string      `json:"mark,omitempty"`
	RequestMethod          string      `json:"request_method,omitempty"`
	RequestURL             string      `json:"request_url,omitempty"`
	RequestHeaders         http.Header `json:"request_headers,omitempty"`
	RequestHeadersPresent  bool        `json:"request_headers_present,omitempty"`
	RequestBody            []byte      `json:"request_body,omitempty"`
	RequestBodyPresent     bool        `json:"request_body_present,omitempty"`
	ResponseStatus         int         `json:"response_status,omitempty"`
	ResponseHeaders        http.Header `json:"response_headers,omitempty"`
	ResponseHeadersPresent bool        `json:"response_headers_present,omitempty"`
	ResponseBody           []byte      `json:"response_body,omitempty"`
	ResponseBodyPresent    bool        `json:"response_body_present,omitempty"`
	FramePayload           []byte      `json:"frame_payload,omitempty"`
	FramePayloadPresent    bool        `json:"frame_payload_present,omitempty"`
	MessagePayload         []byte      `json:"message_payload,omitempty"`
	MessagePayloadPresent  bool        `json:"message_payload_present,omitempty"`
	ChunkPayload           []byte      `json:"chunk_payload,omitempty"`
	ChunkPayloadPresent    bool        `json:"chunk_payload_present,omitempty"`
	Drop                   bool        `json:"drop,omitempty"`
	Result                 any         `json:"result,omitempty"`
}

// StartProcessPlugin starts a local addon process. The process stays alive
// until Close or until it exits; its stderr remains attached to the current
// process for normal diagnostic visibility.
func StartProcessPlugin(ctx context.Context, options ProcessPluginOptions) (*ProcessPlugin, error) {
	if strings.TrimSpace(options.Command) == "" {
		return nil, errors.New("traffic: process plugin command is empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, options.Command, options.Args...)
	cmd.Dir = options.Dir
	if options.Env != nil {
		cmd.Env = append(os.Environ(), options.Env...)
	}
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("traffic: process plugin stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("traffic: process plugin stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("traffic: start process plugin: %w", err)
	}
	p := &ProcessPlugin{cmd: cmd, stdin: stdin, decode: json.NewDecoder(bufio.NewReader(stdout)), done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		p.waitErr = err
		p.mu.Unlock()
		close(p.done)
	}()
	return p, nil
}

func (p *ProcessPlugin) Handle(ctx context.Context, e *Event) error {
	if p == nil || e == nil {
		return errors.New("traffic: nil process plugin event")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	message := processPluginEvent{Kind: e.Kind, At: e.At, Request: e.Request, Frame: e.Frame, Message: e.Message, Stream: e.Stream, Chunk: e.Chunk,
		RequestBody: append([]byte(nil), e.RequestBody...), ResponseBody: append([]byte(nil), e.ResponseBody...)}
	if message.At.IsZero() {
		message.At = time.Now()
	}
	if e.Err != nil {
		message.Error = e.Err.Error()
	}
	message.HTTPRequest = processRequest(e.HTTPRequest)
	message.HTTPResponse = processResponse(e.HTTPResponse)
	_, err := p.call(ctx, message, e)
	return err
}

// Load, Configure and Done make a ProcessPlugin usable as a mitmproxy-style
// addon without requiring the child process to understand Superman's Go
// interfaces. The child receives the same JSON-Lines envelope as flow events.
func (p *ProcessPlugin) Load(ctx context.Context) error {
	_, err := p.call(ctx, processPluginEvent{Kind: EventLoad, At: time.Now()}, nil)
	return err
}

func (p *ProcessPlugin) Configure(ctx context.Context, updated []string) error {
	return p.ConfigureValues(ctx, updated, nil)
}

// ConfigureValues sends option names and their current values to an external
// addon. It is separate from Configure so existing native callers remain
// source-compatible.
func (p *ProcessPlugin) ConfigureValues(ctx context.Context, updated []string, options map[string]any) error {
	_, err := p.call(ctx, processPluginEvent{Kind: EventConfigure, At: time.Now(), Updated: slices.Clone(updated), Options: clonePluginOptions(options)}, nil)
	return err
}

func (p *ProcessPlugin) Done(ctx context.Context) error {
	_, err := p.call(ctx, processPluginEvent{Kind: EventDone, At: time.Now()}, nil)
	return err
}

// Command invokes a named addon command and returns its JSON-compatible
// result. The command event is serialized with flow events.
func (p *ProcessPlugin) Command(ctx context.Context, name string, args []any) (any, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("traffic: plugin command name is empty")
	}
	reply, err := p.call(ctx, processPluginEvent{Kind: EventCommand, At: time.Now(), Command: name, Arguments: slices.Clone(args)}, nil)
	if err != nil {
		return nil, err
	}
	return reply.Result, nil
}

func (p *ProcessPlugin) call(ctx context.Context, message processPluginEvent, e *Event) (processPluginReply, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	p.ioMu.Lock()
	defer p.ioMu.Unlock()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return processPluginReply{}, errors.New("traffic: process plugin is closed")
	}
	p.mu.Unlock()
	if err := json.NewEncoder(p.stdin).Encode(message); err != nil {
		return processPluginReply{}, fmt.Errorf("traffic: write process plugin event: %w", err)
	}
	reply, err := decodeProcessPluginReply(ctx, p.decode, p.done, p)
	if err != nil {
		return processPluginReply{}, err
	}
	if reply.Error != "" {
		return processPluginReply{}, errors.New("traffic process plugin: " + reply.Error)
	}
	if e != nil && (reply.RequestHeadersPresent || reply.RequestHeaders != nil) && e.HTTPRequest != nil {
		e.HTTPRequest.Header = reply.RequestHeaders
	}
	if e != nil && e.HTTPRequest != nil {
		if reply.RequestMethod != "" {
			e.HTTPRequest.Method = reply.RequestMethod
		}
		if reply.RequestURL != "" {
			parsed, err := url.Parse(reply.RequestURL)
			if err != nil {
				return processPluginReply{}, fmt.Errorf("traffic process plugin: invalid request_url: %w", err)
			}
			e.HTTPRequest.URL = parsed
		}
		if reply.RequestBodyPresent || reply.RequestBody != nil {
			e.HTTPRequest.Body = io.NopCloser(bytes.NewReader(reply.RequestBody))
			e.HTTPRequest.ContentLength = int64(len(reply.RequestBody))
		}
	}
	if e != nil && (reply.ResponseHeadersPresent || reply.ResponseHeaders != nil) && e.HTTPResponse != nil {
		e.HTTPResponse.Header = reply.ResponseHeaders
	}
	if e != nil && reply.ResponseStatus != 0 && e.HTTPResponse != nil {
		e.HTTPResponse.StatusCode = reply.ResponseStatus
	}
	if e != nil && (reply.ResponseBodyPresent || reply.ResponseBody != nil) && e.HTTPResponse != nil {
		e.HTTPResponse.Body = io.NopCloser(bytes.NewReader(reply.ResponseBody))
		e.HTTPResponse.ContentLength = int64(len(reply.ResponseBody))
	}
	if e != nil && (reply.FramePayloadPresent || reply.FramePayload != nil) && e.Frame != nil {
		e.Frame.Payload = append([]byte(nil), reply.FramePayload...)
		e.Frame.Cut = false
	}
	if e != nil && (reply.MessagePayloadPresent || reply.MessagePayload != nil) && e.Message != nil {
		e.Message.Payload = append([]byte(nil), reply.MessagePayload...)
		e.Message.Cut = false
	}
	if e != nil && (reply.ChunkPayloadPresent || reply.ChunkPayload != nil) && e.Chunk != nil {
		e.Chunk.Payload = append([]byte(nil), reply.ChunkPayload...)
		e.Chunk.Cut = false
	}
	if e != nil && e.Request != nil {
		if reply.Note != "" {
			e.Request.Note = reply.Note
		}
		if reply.Mark != "" {
			e.Request.Note = reply.Mark
		}
	}
	if reply.Abort {
		return processPluginReply{}, errors.New("traffic process plugin aborted the flow")
	}
	if e != nil && reply.Drop {
		e.Drop = true
	}
	return reply, nil
}

func decodeProcessPluginReply(ctx context.Context, decode *json.Decoder, done <-chan struct{}, p *ProcessPlugin) (processPluginReply, error) {
	result := make(chan struct {
		reply processPluginReply
		err   error
	}, 1)
	go func() {
		var reply processPluginReply
		err := decode.Decode(&reply)
		result <- struct {
			reply processPluginReply
			err   error
		}{reply: reply, err: err}
	}()
	select {
	case r := <-result:
		if r.err != nil {
			return processPluginReply{}, fmt.Errorf("traffic: read process plugin reply: %w", r.err)
		}
		return r.reply, nil
	case <-done:
		p.mu.Lock()
		err := p.waitErr
		p.mu.Unlock()
		if err == nil {
			return processPluginReply{}, errors.New("traffic: process plugin exited")
		}
		return processPluginReply{}, fmt.Errorf("traffic: process plugin exited: %w", err)
	case <-ctx.Done():
		return processPluginReply{}, ctx.Err()
	}
}

func processRequest(r *http.Request) *processHTTPMessage {
	if r == nil {
		return nil
	}
	return &processHTTPMessage{Method: r.Method, URL: r.URL.String(), Host: r.Host, Proto: r.Proto, Headers: r.Header.Clone()}
}

func processResponse(r *http.Response) *processHTTPMessage {
	if r == nil {
		return nil
	}
	url := ""
	if r.Request != nil && r.Request.URL != nil {
		url = r.Request.URL.String()
	}
	return &processHTTPMessage{URL: url, Proto: r.Proto, StatusCode: r.StatusCode, Headers: r.Header.Clone()}
}

// Close stops the child process. A plugin can be closed repeatedly.
func (p *ProcessPlugin) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	_ = p.stdin.Close()
	p.mu.Unlock()
	select {
	case <-p.done:
		p.mu.Lock()
		err := p.waitErr
		p.mu.Unlock()
		return err
	case <-time.After(2 * time.Second):
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		<-p.done
		p.mu.Lock()
		err := p.waitErr
		p.mu.Unlock()
		return err
	}
}

var _ Plugin = (*ProcessPlugin)(nil)
var _ PluginLifecycle = (*ProcessPlugin)(nil)
var _ PluginOptionsLifecycle = (*ProcessPlugin)(nil)
var _ PluginCommand = (*ProcessPlugin)(nil)
