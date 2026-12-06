package traffic

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"
)

// EventKind is the small, protocol-neutral hook surface exposed to native
// Superman plugins. It deliberately follows mitmproxy's addon lifecycle
// names while keeping the payload Go-native.
type EventKind string

const (
	// EventLoad, EventConfigure and EventDone mirror mitmproxy's addon
	// lifecycle. They are explicit control events and do not represent a
	// network flow.
	EventLoad      EventKind = "load"
	EventConfigure EventKind = "configure"
	EventDone      EventKind = "done"
	EventCommand   EventKind = "command"

	EventRequestHeaders    EventKind = "requestheaders"
	EventRequest           EventKind = "request"
	EventRequestBodyChunk  EventKind = "request_body_chunk"
	EventResponseHeaders   EventKind = "responseheaders"
	EventResponse          EventKind = "response"
	EventResponseBodyChunk EventKind = "response_body_chunk"
	EventError             EventKind = "error"
	EventWebSocketStart    EventKind = "websocket_start"
	EventWebSocketFrame    EventKind = "websocket_frame"
	EventWebSocketMessage  EventKind = "websocket_message"
	EventWebSocketEnd      EventKind = "websocket_end"
	EventTCPStart          EventKind = "tcp_start"
	EventTCPMessage        EventKind = "tcp_message"
	EventTCPData           EventKind = EventTCPMessage // compatibility name
	EventTCPError          EventKind = "tcp_error"
	EventTCPEnd            EventKind = "tcp_end"
	EventUDPStart          EventKind = "udp_start"
	EventUDPMessage        EventKind = "udp_message"
	EventUDPDatagram       EventKind = EventUDPMessage // compatibility name
	EventUDPError          EventKind = "udp_error"
	EventUDPEnd            EventKind = "udp_end"
	EventConnectionStart   EventKind = "connection_start"
	EventConnectionEnd     EventKind = "connection_end"
	EventFlowEnd           EventKind = "flow_end"
)

// Event is delivered synchronously to registered plugins. HTTPRequest and
// HTTPResponse are mutable before the proxy writes them, so a plugin can add
// headers or adjust a request. Request is the bounded evidence record that
// will be stored; plugins must not retain its pointers after Handle returns.
type Event struct {
	Kind         EventKind
	At           time.Time
	Request      *Request
	HTTPRequest  *http.Request
	HTTPResponse *http.Response
	// RequestBody and ResponseBody are optional bounded snapshots. They are
	// populated on request/response hooks when the body is safely materialized;
	// streaming-only bodies remain available through body-chunk events.
	RequestBody  []byte
	ResponseBody []byte
	Frame        *WebSocketFrame
	Message      *WebSocketMessage
	Stream       *StreamFlow
	Chunk        *StreamChunk
	Err          error
	// Drop asks the forwarding layer to consume this frame/message/chunk
	// without sending it onward. It is set by trusted addons; ordinary
	// observers leave it false.
	Drop bool
}

// Plugin is Superman's native equivalent of a mitmproxy addon. A plugin may
// observe every captured protocol event and return an error to abort the
// current flow. ProcessPlugin adapts the same lifecycle to a JSON-Lines
// process, so Python/Node/other-language addons do not need to be linked into
// Superman.
type Plugin interface {
	Handle(context.Context, *Event) error
}

// PluginLifecycle is optional. It is the native equivalent of mitmproxy's
// load(), configure() and done() addon hooks. Network traffic continues to
// work for plugins that only implement Plugin.
type PluginLifecycle interface {
	Load(context.Context) error
	Configure(context.Context, []string) error
	Done(context.Context) error
}

// PluginOptionsLifecycle is an optional extension of PluginLifecycle that
// also receives the current option values during configure.
type PluginOptionsLifecycle interface {
	ConfigureValues(context.Context, []string, map[string]any) error
}

// PluginCommand is the native equivalent of a mitmproxy addon command.
// Arguments are JSON-compatible values and the result is returned to the
// embedding caller.
type PluginCommand interface {
	Command(context.Context, string, []any) (any, error)
}

// PluginFunc adapts a function into a Plugin.
type PluginFunc func(context.Context, *Event) error

func (f PluginFunc) Handle(ctx context.Context, e *Event) error { return f(ctx, e) }

// PluginRegistry owns a stable, ordered set of plugins. Registration and
// removal are safe while a proxy is serving phone traffic.
type PluginRegistry struct {
	mu      sync.RWMutex
	plugins map[string]Plugin
}

func NewPluginRegistry() *PluginRegistry { return &PluginRegistry{plugins: map[string]Plugin{}} }

func (r *PluginRegistry) Add(name string, p Plugin) error {
	if r == nil || p == nil {
		return errors.New("traffic: nil plugin")
	}
	if name == "" {
		return errors.New("traffic: plugin name is empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.plugins == nil {
		r.plugins = map[string]Plugin{}
	}
	if _, exists := r.plugins[name]; exists {
		return errors.New("traffic: plugin already registered: " + name)
	}
	r.plugins[name] = p
	return nil
}

func (r *PluginRegistry) Remove(name string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.plugins[name]; !ok {
		return false
	}
	delete(r.plugins, name)
	return true
}

func (r *PluginRegistry) Names() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.plugins))
	for name := range r.plugins {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Emit runs plugins in registration order. The registry snapshots them before
// invoking code, so a plugin may add/remove another plugin from its callback.
func (r *PluginRegistry) Emit(ctx context.Context, e *Event) error {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	names := make([]string, 0, len(r.plugins))
	for name := range r.plugins {
		names = append(names, name)
	}
	slices.Sort(names)
	ordered := make([]Plugin, 0, len(names))
	for _, name := range names {
		if p := r.plugins[name]; p != nil {
			ordered = append(ordered, p)
		}
	}
	r.mu.RUnlock()
	for _, p := range ordered {
		if err := p.Handle(ctx, e); err != nil {
			return err
		}
	}
	return nil
}

// Load invokes the optional addon load hook in deterministic registration
// order. A registry may be loaded more than once by an embedding application;
// lifecycle state is owned by the plugin itself.
func (r *PluginRegistry) Load(ctx context.Context) error {
	if r == nil {
		return nil
	}
	for _, p := range r.snapshot() {
		if lifecycle, ok := p.(PluginLifecycle); ok {
			if err := lifecycle.Load(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

// Configure invokes the optional addon configure hook in deterministic
// registration order.
func (r *PluginRegistry) Configure(ctx context.Context, updated []string) error {
	return r.ConfigureValues(ctx, updated, nil)
}

// ConfigureValues invokes configure with the updated option names and their
// current JSON-compatible values.
func (r *PluginRegistry) ConfigureValues(ctx context.Context, updated []string, values map[string]any) error {
	if r == nil {
		return nil
	}
	for _, p := range r.snapshot() {
		if lifecycle, ok := p.(PluginOptionsLifecycle); ok {
			if err := lifecycle.ConfigureValues(ctx, slices.Clone(updated), clonePluginOptions(values)); err != nil {
				return err
			}
			continue
		}
		if lifecycle, ok := p.(PluginLifecycle); ok {
			if err := lifecycle.Configure(ctx, slices.Clone(updated)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Command invokes the first registered plugin that implements the named
// command. Names are resolved deterministically by plugin registration name.
func (r *PluginRegistry) Command(ctx context.Context, name string, args []any) (any, error) {
	if r == nil {
		return nil, errors.New("traffic: plugin registry is nil")
	}
	for _, p := range r.snapshot() {
		if command, ok := p.(PluginCommand); ok {
			return command.Command(ctx, name, slices.Clone(args))
		}
	}
	return nil, errors.New("traffic: plugin command is not registered: " + name)
}

// Done invokes the optional addon done hook in reverse registration order so
// dependent addons are torn down before the addons they depend on.
func (r *PluginRegistry) Done(ctx context.Context) error {
	if r == nil {
		return nil
	}
	plugins := r.snapshot()
	for i := len(plugins) - 1; i >= 0; i-- {
		if lifecycle, ok := plugins[i].(PluginLifecycle); ok {
			if err := lifecycle.Done(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *PluginRegistry) snapshot() []Plugin {
	r.mu.RLock()
	names := make([]string, 0, len(r.plugins))
	for name := range r.plugins {
		names = append(names, name)
	}
	slices.Sort(names)
	ordered := make([]Plugin, 0, len(names))
	for _, name := range names {
		if p := r.plugins[name]; p != nil {
			ordered = append(ordered, p)
		}
	}
	r.mu.RUnlock()
	return ordered
}

func clonePluginOptions(values map[string]any) map[string]any {
	if values == nil {
		return nil
	}
	out := make(map[string]any, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}
