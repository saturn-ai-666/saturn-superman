# Superman traffic addon protocol

Superman can run a trusted local addon process through `Gateway.StartTrafficProcessPlugin`.
The process reads one UTF-8 JSON object per line from stdin and must write one
JSON reply per event to stdout. stderr is kept for diagnostics.

The desktop/daemon entry point can load the dependency-free Python bridge
directly:

```powershell
Superman.exe daemon --traffic-plugin .\my_addon.py
```

Repeat `--traffic-plugin` to load more than one addon. Superman looks for
`superman_mitmproxy_runner.py` next to the executable (or under `scripts/`)
and manages the child process for the Gateway lifetime.

## Event envelope

Every event has `kind` and `at`. Flow events may also contain:

- `request`: bounded Superman flow evidence;
- `http_request` / `http_response`: method, URL, protocol, status and headers;
- `request_body` / `response_body`: base64-encoded bounded body snapshots when
  the body has a known safe size;
- `chunk`: a bounded body/TCP/UDP chunk (`from_client`, `payload`, `cut`);
- `frame` / `message`: WebSocket wire and assembled message data;
- `stream`: bounded TCP/UDP flow evidence;
- `error`: the error text for an `error` event.

Lifecycle events are `load`, `configure` (with `updated` and optional
`options` values), and `done`. A host can invoke a registered addon command by
sending `kind: "command"`, with `command` and `arguments`.
Network hooks include `requestheaders`, `request`, `request_body_chunk`,
`responseheaders`, `response_body_chunk`, `response`, `error`,
`websocket_start`, `websocket_frame`, `websocket_message`, `websocket_end`,
`tcp_start`, `tcp_message`, `tcp_error`, `tcp_end`, `udp_start`,
`udp_message`, `udp_error`, and `udp_end`.

## Reply envelope

An empty `{}` continues the flow. The current safe mutations are:

```json
{
  "request_method": "GET",
  "request_url": "https://example.test/path",
  "request_headers": {"X-Test": ["superman"]},
  "request_headers_present": true,
  "response_status": 200,
  "response_headers": {"X-Test-Result": ["ok"]},
  "response_headers_present": true,
  "frame_payload": "...",
  "frame_payload_present": true,
  "message_payload": "...",
  "message_payload_present": true,
  "chunk_payload": "...",
  "chunk_payload_present": true,
  "request_body_present": true,
  "response_body_present": true,
  "drop": false,
  "note": "checked by addon",
  "mark": "interesting",
  "abort": false,
  "error": ""
}
```

`abort: true` or a non-empty `error` stops the current flow. Header patches
are applied to the live `http.Request` or `http.Response` before the proxy
forwards it. The `*_present` flags distinguish an intentional empty replacement
from an omitted mutation, so clearing `flow.request.headers` or assigning
`flow.request.content = b""` works.
Bounded HTTP request/response bodies, WebSocket frame/message
payloads, and TCP/UDP chunks can be replaced by the addon. `drop: true`
consumes the current WebSocket frame or raw stream chunk without forwarding
it. Unknown-length and large responses stay streaming and expose their body
through chunk events, so Superman does not silently turn an unbounded socket
into an addon memory sink.

Command replies use `result`:

```json
{"result":{"matched":true}}
```

This protocol follows mitmproxy's hook names and flow timing. For common
module-level hooks and `addons = [Addon(), ...]` scripts, use
`scripts/superman_mitmproxy_runner.py`; it supplies a dependency-free shim for
the frequently used `mitmproxy.http` request/response/flow objects. It is not
an implementation of every private Python `mitmproxy` class or interactive
console API.

## Minimal Python addon

`scripts/traffic_plugin_example.py` is a dependency-free example. A Go
embedding can start it as follows:

```go
plugin, err := gateway.StartTrafficProcessPlugin(ctx, "example",
    traffic.ProcessPluginOptions{
        Command: "python",
        Args:    []string{"scripts/traffic_plugin_example.py"},
    })
_ = plugin
```

For a conventional mitmproxy-style addon:

```powershell
python scripts/superman_mitmproxy_runner.py `
  --addon scripts/mitmproxy_style_example.py
```

The runner is a bridge process: Superman still owns capture, approvals,
bounded evidence and forwarding. The addon can inspect and change request or
response headers, bodies, method/URL or response status, rewrite bounded
WebSocket frames/messages and TCP/UDP chunks, drop a frame/chunk, and call
`flow.kill()` to block a flow. When the addon file changes, the runner calls
`done`, reloads the module, and calls `load` before processing the next event.

