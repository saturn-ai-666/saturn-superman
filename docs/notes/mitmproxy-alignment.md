# Superman / mitmproxy parity plan

This document defines the compatibility target for Superman's native Go
traffic engine. The target is feature parity with mitmproxy's capture model,
not a Python runtime dependency. Superman keeps its phone routing, approvals,
test evidence, and desktop UI; the traffic engine provides the protocol and
flow primitives below.

## Current implementation status (2026-12-06)

- HTTP/1.1 CONNECT/TLS interception, HTTP/2 phone-side streams, WebSocket
  frames/messages, gzip/deflate/br/zstd decoding, trailers and TLS metadata:
  implemented and covered by unit/integration tests. Upstream HTTPS client
  certificates/custom roots are configurable per device, including mTLS.
- The explicit HTTP/1.1 proxy can now use a configured upstream HTTP proxy
  (`gateway.Options.TrafficUpstreamProxy` or
  `--traffic-upstream-proxy`); HTTPS is tunneled with CONNECT and HTTP/2 is
  negotiated after that tunnel. HTTP/3/QUIC intentionally remains direct.
- JSON flow export/import, native plugin events, a JSON-Lines process-plugin
  bridge, and common mitmproxy filters: implemented. Go addons run in-process;
  Python/Node/other-language addons can be started as trusted local child
  processes and may observe the addon lifecycle (`load`, `configure`, `done`),
  request/response hooks, WebSocket messages, and TCP/UDP messages; they may
  patch request/response headers, method/URL/status, bounded bodies and
  streaming body chunks, or abort a flow. The
  dependency-free `scripts/superman_mitmproxy_runner.py` loads module-level
  hooks and `addons = [...]` scripts. The gateway's
  `StartTrafficProcessPlugin` owns the child process and shuts it down with
  the gateway; the desktop/daemon `--traffic-plugin` entry point starts the
  bundled Python bridge; `ConfigureTrafficPlugins` passes option values and
  `TrafficPluginCommand` invokes addon commands.
- HTTP client replay, retained-response replay, and WebSocket replay plus HAR
  1.2 export/import are implemented for retained HTTP flows; TCP/UDP stream
  evidence has its own versioned JSON bundle, desktop import/export controls,
  and a bounded raw-stream replay API.
- Gateway exposes a shared non-blocking event hub and local Test Studio export
  buttons for HAR and flow JSON, so the UI no longer has to be the only place
  that knows how to serialize captured traffic. When the local HTTP panel is
  open, it also renders retained raw TCP/UDP sessions from the transparent
  adapter, including direction, byte counts, bounded chunks, expansion and
  clipboard export; the same filter box narrows HTTP and stream rows.
- HTTP/3/QUIC: implemented as a real `http3.Server` plus upstream transport
  and wired into Gateway's UDP listener. A phone still needs a transparent/TUN
  route to send QUIC traffic to it; an HTTP proxy PAC alone cannot redirect
  UDP/443.
- Generic TCP/UDP: implemented as bounded `StreamProxy` forwarding with
  capture and plugin events. TCP is bidirectional and half-close aware; UDP
  reuses one flow per client/target conversation, relays multiple datagrams
  in both directions, and closes it after an idle timeout. Its transparent
  destination callback is ready.
- `Proxy.ListenTransparentTCP` now accepts raw redirected TCP (no CONNECT),
  detects plaintext HTTP versus TLS, terminates TLS with the Superman CA,
  and routes HTTP/1.1 or HTTP/2 into the normal evidence path.
- Windows transparent interception: an optional WinDivert network-layer
  adapter now recovers original TCP/UDP/QUIC destinations, redirects each
  protocol to its matching local listener, and restores the original source
  endpoint on replies. Gateway exposes this through
  `Options.TrafficTransparent`, `TrafficTransparentIP`, and
  `TrafficTransparentFilter`. It requires an elevated process and is kept
  opt-in so ordinary Wi-Fi proxy capture is unaffected when the driver is
  unavailable.
- Linux transparent interception: a REDIRECT/TPROXY adapter now recovers
  TCP `SO_ORIGINAL_DST` and UDP `IP_ORIGDSTADDR`/IPv6 ancillary destinations,
  and feeds the same HTTP/1.1/2, HTTP/3 and raw UDP engines. It does not
  install iptables/nftables rules automatically; the operator must route
  traffic to the listener with the required privileges.
- macOS transparent interception: a PF adapter now resolves redirected TCP
  and UDP destinations by parsing `sudo -n /sbin/pfctl -s state`, matching
  mitmproxy's portable macOS strategy. It does not load PF rules or prompt for
  a password. Configure PF `rdr` rules externally and grant the running user
  passwordless access to that read-only `pfctl` command; HTTP/3 uses its own
  fixed listener port because PF rules cannot target a random port.

## Target layers

1. **Connection layer**: explicit HTTP proxy, CONNECT, TLS termination,
   upstream proxy, direct upstream, transparent/WireGuard routing, and
   generic TCP/UDP forwarding.
2. **Protocol layers**: HTTP/1.1, HTTP/2, HTTP/3/QUIC, WebSocket, and TLS
   metadata. Each protocol emits the same flow events.
3. **Flow model**: one connection can contain multiple HTTP exchanges. A
   WebSocket upgrade remains an HTTP flow and owns message-level WebSocket
   events, close state, and extensions.
4. **Body model**: raw bytes, decoded bytes, content type/encoding, truncation,
   streaming state, trailers, and binary previews are kept separately.
5. **Event bus**: addon lifecycle, connection, request headers/request,
   response headers/response, request and response body chunks, WebSocket
   start/frame/message/end, TCP/UDP start/message/end, close, error, and flow
   update events. The UI and MCP read snapshots from the same event stream.
6. **Persistence and replay**: bounded live memory plus optional flow files,
   HAR/JSON export, import, client replay, response replay, and request
   matching.
7. **Extension API**: versioned Go plugin/addon hooks with filters and safe
   commands for observe, modify, drop, tagging and host-invoked addon
   commands; HTTP and raw-stream replay remain explicit Gateway APIs.

## Filter compatibility

The HTTP panel uses the mitmproxy meanings for `~s` (has a response) and
`~c` (response status), plus request/response body and header selectors:
`~b`, `~bq`, `~bs`, `~h`, `~hq`, `~hs`, `~t`, `~tq`, and `~ts`. URL, domain,
source, destination, method, error, replay, WebSocket, HTTP/2, HTTP/3, TLS,
asset, and boolean selectors are also supported. A bounded raw body preview is
attached only for local filtering and is not duplicated in flow JSON exports.
The TCP/UDP panel uses the same boolean grammar with `~tcp`, `~udp`, `~src`,
`~dst`, `~e`, `~marked`, `~q`, and `~r`.

## Delivery order

### P0: protocol and evidence correctness — implemented

- Replace frame-only WebSocket capture with RFC 6455 message assembly.
- Add continuation handling, close code/reason, ping/pong policy, and
  permessage-deflate decoding.
- Add Brotli and zstd body decoding, HTTP trailers, raw/decoded metadata, and
  explicit streaming/truncation states.
- Add flow protocol/TLS/connection metadata and an event bus.
- Add structured filters and update the live panel to consume events.

### P1: HTTP/2 and durable flows — implemented

- Accept HTTP/2 from phones after CONNECT and preserve stream metadata.
- Keep upstream HTTP/2 multiplexing visible in the flow model.
- Add flow persistence, HAR/JSON export, import, and bounded retention policies.
- Add request/response replay and a WebSocket message viewer.

### P2: proxy modes and extensions — implemented on Windows/Linux/macOS PF

- `internal/traffic/http3.go` provides a real HTTP/3/QUIC listener and
  HTTP/3 upstream transport. It is usable directly or behind a transparent
  UDP/443 redirect.
- `internal/traffic/streamproxy.go` provides bounded generic TCP and UDP
  forwarding with flow evidence and plugin events.
- `StreamProxy.Resolve`/`ResolvePacket` are the original-destination hooks
  used by transparent adapters. Windows has WinDivert, Linux has
  REDIRECT/TPROXY socket-control implementations, and macOS has PF state
  lookup. The engine rejects a missing resolver instead of claiming traffic
  was captured.
- `internal/traffic/events.go` provides a versioned-in-practice native Go
  addon surface, with deterministic registration, request/response mutation,
  WebSocket frame/message and TCP/UDP events. Trusted addons can abort or
  drop a flow unit and replace bounded HTTP bodies, WebSocket frame payloads,
  or TCP/UDP chunks before forwarding. `ParseFilter` covers the common
  mitmproxy filter grammar used by the panel, including protocol, status,
  error, marked, content-type and asset predicates.

### Windows transparent mode

Set `gateway.Options.TrafficTransparent = true` to opt into the bundled
WinDivert adapter. The process must be elevated. Gateway chooses the local
interface matching the first active phone; set `TrafficTransparentIP` when the
machine has multiple NICs or a VPN. `TrafficTransparentFilter` can narrow the
WinDivert filter for a managed environment. The adapter accepts only phone
addresses known by Gateway, sends TCP to `Proxy.ListenTransparentTCP`, sends
non-443 UDP to `StreamProxy`, and sends UDP/443 to `HTTP3Proxy`.

The adapter is intentionally opt-in because it is a host-wide packet hook.
Without elevation or the bundled driver, Superman logs a clear adapter error
and keeps the ordinary explicit HTTP proxy path working.

### Linux/macOS fixed-port transparent mode

Set `gateway.Options.TrafficTransparent = true` and configure the optional
`TrafficTransparentTCPPort`, `TrafficTransparentUDPPort`, and
`TrafficTransparentHTTP3Port`. On Linux and macOS, when omitted, Superman uses
`TrafficPort+2`, `TrafficPort+3`, and `TrafficHTTP3Port+4`. Add PF `rdr` rules
on macOS, or REDIRECT/TPROXY rules on Linux, for the phone address that
redirect TCP/UDP traffic to those three local ports. macOS also needs a
sudoers entry allowing only:

```text
/sbin/pfctl -s state
```

Superman never enables PF, edits `/etc/pf.conf`, or asks for a password. If
`pfctl` is unavailable or sudo requires a password, the adapter reports the
reason and the regular explicit proxy remains available.

## Non-goals for the first implementation

- Embedding Python or copying mitmproxy's interactive console.
- Disabling certificate pinning for production apps.
- Sending captured credentials to MCP or remote agents. Local raw display is
  opt-in; agent-facing results remain redacted.

## Compatibility rules

- A flow must never be lost merely because its body is streamed or its socket
  remains open.
- Forwarding bytes and recording decoded evidence are separate operations.
- Protocol-specific details are additive; HTTP/1.1 consumers continue to work
  when the same request arrives over HTTP/2 or HTTP/3.
- Every bounded value is exposed with a `cut`, `dropped`, or `unsupported`
  reason instead of silently returning an empty body.
