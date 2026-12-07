# Network traffic capture

Status: off by default; the owner's decisions are taken (below). Built: Superman's own protocol-aware traffic engine with a per-install certificate authority, the host blocklist, bounded in-memory HTTP/WebSocket/TCP/UDP stores, redaction, HTTP/1.1 and HTTP/2 capture, HTTP/3/QUIC handling behind a transparent UDP route, WebSocket frame/message capture, Brotli/zstd/gzip/deflate decoding, flow/HAR/stream persistence and replay, native and process addon hooks, mitmproxy-style HTTP/raw-stream filters, and the gateway wiring that runs the capture for a phone during its tasks. Windows has an opt-in elevated WinDivert adapter, Linux has an opt-in REDIRECT/TPROXY adapter, and macOS has an opt-in PF state-lookup adapter for transparent TCP/UDP/QUIC capture; Linux/macOS routing rules are supplied by the operator. The ordinary Wi-Fi/PAC and Android cable routes remain unchanged. The iPhone VPN route described below is still a separate product path; iOS apps must use a Wi-Fi proxy or another supported route to reach the engine. Tried with the phone's own settings on 2026-11-21, on a Mi 10 Pro (LineageOS, Android 17) on Wi-Fi with wireless adb, and put back afterwards ([below](#tried-on-a-real-phone-2026-11-21)): the Wi-Fi proxy set to the PAC file, the certificate installed in Settings and the cable route all worked as designed, the phone went direct with the PAC URL unreachable, and the cable route's setting was put back at the task's end and at Superman's next start after it was killed mid-task. Removing the certificate from User credentials alone left it trusted; the setup now points to Trusted credentials › User.

Agents sometimes need to know which API an app calls: to reproduce a bug, to check what a button sends, to find the endpoint behind a screen. `phone_traffic` gives them the HTTP and HTTPS requests the phone made during their task, with credentials redacted, after the person allowed it.

## Where the traffic comes from

Superman captures it itself. There is no outside gateway, proxy app or Mac app to set up: the phone sends its web traffic to an HTTP proxy that Superman runs on the computer, and Superman decrypts HTTPS with a certificate the person installed and trusted on the phone.

Other ways were weighed and left out:

- **A gateway or proxy app on the network** (Surge, Charles, mitmproxy). Needs third-party software and its own setup, and Superman would read it through an API it does not control, often without bodies or status codes. Dropped: Superman must capture the traffic itself.
- **A VPN on the phone** (`VpnService` on Android, a Network Extension on iOS). Sees every app without a proxy setting, but takes the phone's only VPN slot and, on iOS, needs an app with a Network Extension entitlement. Kept as a design for the iPhone (below), not built.
- **Packet capture** (`rvictl` on a Mac for an iPhone on USB, `tcpdump` with root on Android). Sees packets, not decrypted requests; no use for HTTPS.

## The proxy

`internal/traffic` is a protocol-aware Go engine. The regular listener uses
the standard library for HTTP/1.1 and HTTP/2, while the HTTP/3 listener uses
quic-go and the transparent adapter supplies original destinations for raw
TCP/UDP/QUIC:

- **HTTP**: requests in absolute form (`GET http://host/path`) are forwarded with `http.Transport` and recorded.
- **HTTPS**: `CONNECT host:443`. Superman answers `200`, peeks at the first byte, and when it is a TLS handshake (`0x16`) it finishes the handshake itself with a leaf certificate for the host, signed by Superman's CA, then reads HTTP/1.1 or HTTP/2 requests inside and records them. Upstream HTTP/1.1/HTTP/2 and HTTP/3 transports verify server certificates by default; per-device custom roots, client certificates and the explicitly local invalid-TLS switch are supported.
- **Not decrypted**: when the phone refuses Superman's certificate (the app pins its certificate, or the phone does not trust Superman's CA), the handshake fails. Superman marks the host as pinned for 10 minutes; the next `CONNECT` to it becomes a raw tunnel, recorded as one "not decrypted" request with only its host and sizes. Anything after `CONNECT` that is not TLS is tunnelled raw too. The pinned set is a heuristic: one failed handshake for another reason (a phone going to sleep mid-handshake) makes a host pass through undecrypted for 10 minutes. Serving the certificate clears the set, so a person who just installed it does not wait.
- **Blocked hosts, never decrypted**: a `CONNECT` to a host on the blocklist becomes a raw tunnel before any handshake, even for a phone that trusts Superman's CA, and is recorded only as `https://host`, marked blocked, with no sizes, headers or bodies. Plain HTTP to such a host is passed on and recorded the same way. A blocked connection is recorded when it opens, not when it closes, so it shows at once and gets its id in order (a page can keep a blocked tunnel open for minutes). Blocked connections to the same `https://host` (or `http://host`) from the same phone that follow each other within a minute (`traffic.BlockedGap`) are kept as one row: its `Count`, its first start and the start of the latest (`Last`), nothing more. A page that keeps reconnecting to a blocked host leaves one line instead of dozens. The row matches a time window when its span from first to last meets it; a gap of more than a minute, another host or a new task starts a new row. The blocklist is `traffic.BlockedHosts`, a built-in list of domains of banking, payment, brokerage, crypto-exchange and password-manager services in China and elsewhere (Alipay, WeChat Pay, UnionPay, the big Chinese banks, PayPal, Stripe, 1Password, Bitwarden, LastPass, …), plus the hosts the person adds for the phone under Never decrypt in its setup (`Gateway.SetTrafficBlocklist`, saved in `traffic_blocklist`). A host matches a domain when it is the domain or one of its subdomains. A domain an app uses that is not on the list is decrypted as usual: the list is a floor, and the person adds what it misses.
- **The name is checked three times**: the `CONNECT` host, the TLS handshake's server name (SNI) and the `Host` of every decrypted request. An app can `CONNECT` to an IP address or a harmless name and name the bank only later:
  - The SNI is read before any certificate is signed (`GetConfigForClient`). When it is blocked, Superman signs nothing and sends nothing: the handshake bytes it read (kept up to 64 KB) are replayed into a raw tunnel to the target, so the app talks to the real server, and the request is recorded as the SNI's host only, blocked.
  - An SNI that names another host than a `CONNECT` given as a name is refused (the connection closes, recorded as failed with a note); it does not mark the host as pinned. A `CONNECT` to an IP address may carry any SNI.
  - A decrypted request whose `Host` is blocked: the name shows up only inside the decrypted stream, so that one request has been decrypted in memory. It is passed on, recorded as its host only (no URL, headers or bodies), the connection ends, and for 10 minutes every `CONNECT` to that address is tunnelled raw and recorded as the blocked host.
- **The setup files**: a request to the proxy itself (`http://<proxy>/`) gets a short page; `/superman-ca.crt` serves the CA as DER (`application/x-x509-ca-cert`, which both iOS Safari and Android's browser offer to install), `/superman-ca.pem` as PEM, and `/proxy.pac` the proxy auto-config file (below).
- **Only the phone can proxy**: the proxy checks the source against the discovered or registered phone address. A phone whose switch is on can fetch its setup files. The desktop can GET the public DER certificate on its own setup address without registering a client. The manual fallback registers one private IPv4 source, including from a different routed subnet, when it requests the certificate with the current setup link. That address is saved per phone and desktop LAN address/subnet in the history database; it is cleared when capture is turned off or the phone is removed. Other addresses are not authorized to proxy. An IP address is not proof of device identity; use manual setup only on a trusted network. Denied setup requests receive `403` when the connection was accepted for HTTP.
- **Nothing on this computer**: the proxy's own dial checks the address it actually connects to, after DNS (`net.Dialer.Control`), so a name that resolves there is caught too. It refuses loopback, unspecified (`0.0.0.0/8`, `::`), link-local (including `169.254.169.254`, the cloud metadata address), multicast and broadcast addresses, and every address of this computer's own interfaces (read again at most every 10 seconds); the phone gets `502`. Private LAN ranges (`10/8`, `172.16/12`, `192.168/16`, `fc00::/7`) stay allowed: the phone reaches them directly anyway, outside the proxy, and apps use them (a printer, a NAS, a TV), so refusing them would break apps and protect nothing.
- **Limits**: request headers at most 1 MB (`431` past it); a connection whose reads stall for 2 minutes, headers or body, is closed (15 seconds for a TLS handshake); a server that does not start its answer in 2 minutes fails the request (`ResponseHeaderTimeout`, response headers at most 1 MB); at most 512 connections at once, past which new ones are closed and counted as refused.
- **Only when enabled**: the proxy keeps traffic in memory for a connected iPhone whose switch is on, or for another phone during a task or local monitor. Requests during a user handoff are excluded, and agents can only read traffic from their own task after approval.

### The certificate authority

`traffic.LoadCA(dir, keys)` reads or makes the CA. The certificate is `traffic-ca.crt` (PEM, mode `0600`) in Superman's data directory (`~/Library/Application Support/Superman` on a Mac). The private key is kept:

- **on macOS, in the login keychain**, as the generic password `traffic-ca-key` of Superman's keychain service (`secret.TrafficCAKeyAccount`), read without a prompt like the model keys. A Superman built from source with another signature may get the system's "wants to use confidential information" prompt the first time;
- **on Linux and Windows, and for `--fake` phones**, as `traffic-ca.key` (PEM, mode `0600`) next to the certificate, readable by the person's user only.

An earlier Superman's `traffic-ca.key` moves into the keychain at the first start on macOS and the file is deleted, so the CA the phones trust keeps working. When the keychain cannot save the key, the proxy does not start and the setup says Superman couldn't read or make its certificate; the key never falls back to a file on macOS. The key is never in the repository and never leaves the computer; only the public certificate goes to the phone.

- ECDSA P-256, valid 1 year, named "Superman Traffic CA" with a short random suffix so that two installs are told apart on a phone. It can sign only leaf certificates (`MaxPathLen 0`).
- **Renewal**: a CA within 30 days of its end (`traffic.RenewBefore`) is replaced, at start or while Superman runs (each capture pass checks). The setup then says Superman made a new certificate and the phone has to install it (steps 2 to 4) and remove the old one; it shows the end date the rest of the time. The warning lasts until Superman restarts. A phone that keeps only the old certificate sees HTTPS as not decrypted until it installs the new one.
- The CA is marked for server authentication only (`ExtKeyUsage: ServerAuth`), so it cannot sign client or code-signing certificates the phone would honour.
- Leaf certificates are made on the fly per host (ECDSA P-256, valid 24 hours but never past the CA, the host as DNS name or IP SAN) and kept in memory, at most 1,024; one within an hour of its end is made again.
- Settings › Phones shows the CA's name, SHA-256 fingerprint and end date, so that the person can compare it with what the phone shows, and the steps to remove it from the phone: on an iPhone, Settings › General › VPN & Device Management › Superman's profile › Remove Profile; on Android, Settings › Security & privacy › More security settings › Encryption & credentials › Trusted credentials › User › Superman's certificate › Remove (on LineageOS: Settings › Security & privacy › Other settings › More security & privacy settings › Encryption & credentials › Trusted credentials › User › Uninstall). Removing it from User credentials is not enough: on LineageOS (Android 17) that took it off the User credentials list but left it under Trusted credentials › User, and the browser still trusted it.

Removing the certificate file (or the keychain item) makes a new CA at the next start; the phones then have to install the new one.

## How the phone reaches the proxy

Superman listens only on the address the phone reaches, at two ports there:

- **The setup port, 9278** (the proxy's plus one), whenever Superman runs and the phone's Read network traffic switch is on. It serves only `/proxy.pac` and the certificate, to the phone's address only. It proxies nothing and records nothing: a `CONNECT` or a request for another host gets `403`.
- **The proxy port, 9277**, starts automatically for connected iPhones with Read network traffic on, without a task or the HTTP panel. It closes when capture is turned off or the phone disconnects. Android still uses a task or the desktop's local monitor.

When another program holds one of them at that address, the setup names it and what it affects (`TrafficListenFailed` with `TrafficSetup.ProblemAddr`): "Another program on this computer uses port 9278 at 192.168.1.5, so Pixel 9's Wi-Fi proxy can't reach Superman. Quit that program, and Superman tries again by itself." Each pass tries again. `phone_traffic` names the address too, and says the cable route does not need that port.

- **The phone's addresses**, from what Superman already knows (`driver.NetAddresser`): on Android, `ip -o addr show` over adb; on an iPhone, the network addresses usbmuxd lists for a phone paired over the network, or, while it is listed only over USB, Bonjour records matched to this computer's pair record and confirmed by a Lockdown connection. Read again at most every 30 seconds.
- **The listening address**: the computer's own address on the network the phone is on (the interface whose subnet contains the phone's address), or the computer's tailnet address when the phone's is a Tailscale one (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`). Carriers use `100.64.0.0/10` too (CGNAT), so an address there counts as the tailnet's only when Tailscale on this computer lists it as a peer (`Options.TrafficTailnet`, read only when the computer has a Tailscale address). Never `0.0.0.0`; link-local addresses are skipped.
- **Manual iPhone setup**: if no discovered address is usable and exactly one phone has capture enabled, Superman shows a private IPv4 address of the computer, the proxy port and a certificate link in Settings › Phones. Wi-Fi and wired Ethernet can be on different private IPv4 subnets. The network must route the phone to that computer and allow TCP 9277 (proxy) and 9278 (registration and certificate download); changing Superman cannot remove router, VLAN or firewall restrictions. With the iPhone proxy temporarily off, scan the current code or open the link in Safari once, even if the CA is already trusted. After the address is saved, leave the same manual proxy configuration in place across restarts. If the iPhone address changes, open the current link again; if the desktop address changes, also update the proxy server on the iPhone. A new scan does not require reinstalling an unchanged CA. Manual settings have no PAC fallback: set the iPhone proxy back to Off when done.

### The PAC file

Settings › Phones also shows a QR code for the current certificate link. If the phone has a Wi-Fi proxy configured, turn it off before scanning. The code is hidden when the phone is offline.

If the iPhone cannot reach the download address, use **Settings › Phones › iPhone Traffic Certificate › Save Profile…** and send the `.mobileconfig` file to the iPhone by AirDrop or as an email attachment. This works even with no phone connected to Superman. The profile contains only the exporting computer's public CA and does not start a listener or configure a proxy. On the iPhone, install the profile in Settings › General › VPN & Device Management and enable full trust in Settings › General › About › Certificate Trust Settings. Export it from the computer that will run the proxy: each installation has its own CA. The phone still needs a working route to the proxy to capture traffic.

The phone's Wi-Fi proxy is set to Automatic with the proxy setup link, `http://<computer>:9278/proxy.pac`:

```js
function FindProxyForURL(url, host) {
  if (isPlainHostName(host) || dnsDomainIs(host, ".local")) {
    return "DIRECT";
  }
  return "PROXY 192.168.1.5:9277; DIRECT";
}
```

The phone's requests go to the proxy while it listens. When it does not listen, the phone can fall back to `DIRECT`: a refused or timed-out proxy is skipped, an HTTP error is not, which is why the PAC file is served from another port than the proxy's. Hostnames without a dot and `.local` names always go directly.

When the PAC URL itself cannot be fetched (the phone on another network, the computer asleep or Superman not running), what the phone does is up to it. Android was tried on 2026-11-21; iOS has not been tried on a real phone yet, so for it this is from Apple's documentation and reports:

- **iOS** keeps the last PAC file it fetched for a while and fetches it again on network changes. With none, it has been seen both to go direct and to fail requests until the PAC URL answers. Treat it as possibly offline.
- **Android** fetches the PAC file through its PacProxyService; when that fails it goes direct. Seen on a Mi 10 Pro (LineageOS, Android 17): with the setup port closed, pages loaded both with the PAC file it had already fetched and after the Wi-Fi configuration was saved again, while the network still listed the PAC URL as its proxy.

The setup says so: set the proxy back to Off when the feature is no longer needed.

What the person does on the phone, shown in the setup with the proxy setup link and the certificate link:

- **iPhone**: Settings › Wi-Fi › ⓘ › Configure Proxy › Automatic, with the proxy setup link as the URL. Open the certificate link in Safari, install the profile in Settings › General › VPN & Device Management, then turn on full trust in Settings › General › About › Certificate Trust Settings. Two separate steps; installing alone is not enough.
- **Android**: the Wi-Fi network's proxy set to Proxy Auto-Config with the proxy setup link as the PAC URL, then the certificate installed in Settings › Security › Install a certificate › CA certificate. On LineageOS (Android 17) the proxy is under Settings › Network & internet › Internet › the network's gear › Edit (pencil) › Advanced options › Proxy › Proxy Auto-Config, and the certificate under Settings › Security & privacy › Other settings › More security & privacy settings › Encryption & credentials › Install a certificate › CA certificate, which warns that the data is no longer private and asks for the screen lock (fingerprint or PIN) before the file picker. Apps targeting Android 7 (API 24) or later trust only system CAs unless they opt in with `networkSecurityConfig`; most store apps do not, so their HTTPS shows as not decrypted. The browser, debug builds and apps that opt in show in full. The setup says so plainly. Trusting it system-wide needs root.

The setup files are served whenever the switch is on, not only while the setup shows in Settings, so a phone can fetch the PAC file at any time; leaving the settings page closes nothing.

### Android over the cable

A switch in the phone's setup, "Route over the cable during tasks", off by default and pressed only by the person (`Gateway.SetTrafficRoute`; no agent tool reaches it). With it on, when a task starts on the phone Superman:

1. listens on the computer's loopback at the proxy's port, 9277, or, when another program holds `127.0.0.1:9277` there (Warp does), at any free port on the loopback, which then stands for 9277 below;
2. reads the current `settings get global http_proxy` and saves it, with the port, in the history database (`traffic_routes`) before changing anything;
3. runs `adb reverse tcp:9277 tcp:9277`, so that `127.0.0.1:9277` on the phone reaches the proxy on the computer's loopback;
4. sets `settings put global http_proxy 127.0.0.1:9277`.

The port is noted with the route, so putting the setting back looks for the one it set, also after a crash, and the switch's description shows the port in use while the phone is routed (`TrafficSetup.RoutePort`). Only when Superman cannot listen on the loopback at all does the setup say the cable route could not start (`TrafficRouteListenFailed`), adding that the Wi-Fi proxy is not affected.

`adb reverse` alone routes nothing: the phone's proxy setting is what sends apps' traffic to it. Requests then arrive from `127.0.0.1`, which the proxy accepts only while a route exists, as that phone.

Superman's own setting (`127.0.0.1:<port>`, `localhost` or `::1`) is never saved as the one to put back: when the phone still points at Superman (an earlier route was never undone), the value noted for that earlier route is kept, and with none, no proxy.

The setting goes back when the task ends, when the switch goes off, when the phone is removed, when Superman stops, and at Superman's next start (a crash), in each case only if the phone's setting is still `127.0.0.1:<port>`: a person who changed it meanwhile keeps their change. An empty previous value is restored as `:0`, which Android reads as no proxy. A restore that fails (the phone is unplugged) stays in the database and is tried again every pass until it works. Only one Android phone is routed at a time, since the port on the computer's loopback is shared; a second waits ("Another phone is routed over its cable").

While the phone is routed, its web goes through the cable. When the cable comes out or Superman crashes or quits mid-task, the phone keeps `127.0.0.1:9277` (or the other port the route took), which then reaches nothing: it has no web until it is plugged into a running Superman again, which puts the setting back. The switch's description says so, with the way to clear it from any computer with adb: `adb shell settings put global http_proxy :0`.

### iPhone without a Wi-Fi proxy (design only)

An iPhone over USB has no `adb reverse`, and a Wi-Fi proxy only covers that Wi-Fi network. The way to route it without the person touching Wi-Fi settings would be Superman's own VPN on the phone: a Network Extension (`NEPacketTunnelProvider`, or `NEProxySettings` on a tunnel with no routes) in a Superman iPhone app that sets the HTTP proxy to the computer's address while a task runs. That needs an iOS app with the Network Extension entitlement, takes the phone's only VPN slot, and does not exist yet. Not built.

## What is kept

`traffic.Store`, in memory only:

- at most 2,000 requests and 32 MB across all phones; past either, the oldest go first, and the tool says how many of the task's requests were dropped;
- each body cut at 16 KB as it streams (the request and response still go through whole);
- repeated blocked connections to one host, within a minute of each other, as one row with a count (above);
- gzip, deflate, Brotli and zstd bodies decoded when read (deflate as the zlib stream HTTP means, or as the raw DEFLATE some servers send); a body that does not decode is kept with its size and encoding instead of being silently discarded;
- dropped for a phone when its task ends, when its switch goes off, and when it is removed. Each drop starts a new generation for the phone, and a request that finishes after it (it started in the ended task) is not kept;
- nothing is written to disk; history keeps only the step line ("Read 12 network requests of Pixel 9").

## Matching traffic to the task

- **By phone.** The proxy records only connections from the phone's address (or loopback while it is routed over its cable), each tagged with the phone's id. Requests from anything else are refused, not just filtered.
- **By time.** From the start of the task (or `since`) to now. Each request's line names the step of the task that ran when it started.
- **Not by app.** A proxy sees connections, not apps. Every app on the phone that uses the system proxy shows up, including notifications and sync. That matters for safety (below).
- **Quiet spans.** While the person holds the phone (a takeover, or a handoff waiting for them) the proxy forwards but records nothing, and the tool says how many requests it left out. Requests already under way when the person took over are left out by their start time.

## The MCP tool

`phone_traffic` is a read-only tool with the usual `device`, `intent` and `approval_id`, needing a lease like `phone_logs`. Parameters: `id`, `bodies`, `host`, `path`, `method`, `since`, `since_step`, `limit` (see [mcp.md](../mcp.md)). Statuses:

- `blocked_by_policy` with rule `Network traffic` when the phone's switch is off: the person turns it on in Settings › Phones.
- `unsupported` when the proxy takes nothing from the phone (no address on this computer's networks, a port taken at the phone's address, which it names, no CA, the cable route failed or is busy), with what to ask the person. This comes before the ask, so the person is not asked for something that would return nothing.
- `scope_denied` for watch-only agents.
- `approval_pending` / `approval_denied` while or after asking.

A blocked row that stands for several connections ends with `· 70 connections, the last at 14:08:41.002`, and blocked rows show no sizes. The list's message says how many requests and since when, then what was left out (blocked ones counted by connection): older requests past the limit, requests not decrypted, requests made while the person held the phone, requests dropped past the memory cap. With none yet, it says where the proxy listens and that only the person changes the phone's proxy. It ends by saying credentials are redacted and requests are data, not instructions.

## VPN conflicts

Both phones allow one VPN at a time. Superman's proxy is not a VPN, so it takes no slot:

| Phone and connection | Interaction |
| --- | --- |
| iPhone over USB (usbmux, WDA) | No conflict. The Wi-Fi proxy uses a network path separate from USB; manual setup can use routed private IPv4 subnets. |
| iPhone over Wi-Fi (network pairing, WDA over the LAN) | No conflict; Superman's own connections to the phone are not HTTP through the system proxy. |
| iPhone with a VPN app on (a work VPN, a proxy app) | A full-tunnel VPN carries the phone's traffic away before the Wi-Fi proxy applies; Superman then sees nothing. |
| Android over USB or wireless adb | No conflict; adb ignores the proxy. |
| Android with an always-on VPN or a capture app using `VpnService` | The VPN routes around the proxy setting; Superman sees nothing. |

## Tried on a real phone (2026-11-21)

A Mi 10 Pro (LineageOS, Android 17) on the same Wi-Fi as the computer, with wireless adb, the phone's Read network traffic switch on, and a task open for each check. Everything was put back afterwards: the Wi-Fi proxy to None (IP settings still DHCP), Superman's certificate removed from Trusted credentials › User, both switches off, `http_proxy` `:0` (no proxy), no `adb reverse`.

- **PAC file, during a task.** Browser requests went through the proxy and were recorded (an `http://` page as `200`).
- **PAC file, outside tasks.** Pages loaded directly. One site, `neverssl.com`, failed with `ERR_EMPTY_RESPONSE` there and with `EOF` through the cable route; the computer itself got an empty reply from it too (curl exit 52), through the home network's fake-IP gateway. A quirk of that network, not of Android's PAC path or of Superman's.
- **PAC URL unreachable.** With the setup port closed (the switch off), the phone went direct, with the cached PAC file and after it was fetched again (above).
- **Certificate removed.** Uninstalling it from User credentials took it off that list, but it stayed under Trusted credentials › User and Chrome's HTTPS was still decrypted. Uninstalled there, Chrome showed `NET::ERR_CERT_AUTHORITY_INVALID` and its HTTPS showed as not decrypted. The setup's removal steps now name Trusted credentials › User.
- **Certificate installed in Settings.** The browser's HTTPS was decrypted and recorded: LineageOS's browser (Jelly) in full, Chrome too (it showed "Not secure" in the address bar). Store and system apps' HTTPS showed as not decrypted, as expected on Android 7 and later. `www.alipay.com` and Alipay's other hosts were tunnelled as blocked.
- **Blocked tunnels show late.** A blocked `CONNECT` is recorded when its connection closes, so it appeared only after the browser left the page; it sorts by its start but gets a later id. A page that keeps reconnecting (`collect.alipay.com`) left about 70 blocked rows in a few minutes. Since fixed (not tried on the phone again yet): a blocked connection is recorded when it opens, and repeated ones to one host within a minute are one row with a count and the first and last start.
- **Cable route, port taken.** With Warp holding `127.0.0.1:9277`, `route()` failed to listen and returned `TrafficListenFailed` before touching the phone, and tried again every pass (`traffic: listen … address already in use` in the log). The phone was left as it was (`http_proxy` empty, no `adb reverse`), and the Wi-Fi proxy on the LAN address kept working for the task. The setup said another program uses the proxy's port, without naming the port or that only the cable route is affected. Since fixed (not tried on the phone again yet): the cable route takes another free port on the computer's loopback when 9277 is held there, and sets the phone's proxy to that port; a port held at the address the phone reaches is named in the setup, as the Wi-Fi proxy's.
- **Cable route.** With Warp quit, over wireless adb (the switch shows and `adb reverse` works without a cable too): at the task's start `http_proxy` became `127.0.0.1:9277` with `adb reverse tcp:9277 tcp:9277`, and the browser's requests were recorded, plain HTTP and, while the certificate was trusted, HTTPS. At the task's end `http_proxy` went back to `:0` (it was empty before) and the reverse was removed.
- **Superman killed mid-task.** After `kill -9` the phone kept `127.0.0.1:9277`. The adb server Superman had started lost the computer's Local Network access with it, so both wireless-adb phones showed `offline` until Superman started again; the switch's `adb shell settings put global http_proxy :0` would not have reached a wireless phone from that server meanwhile. At the next start Superman replaced the adb server, reconnected and put the setting back about 11 seconds later (`traffic: put back a phone's proxy from before`).

## Safety

Traffic is among the most sensitive things on a phone: tokens, cookies, messages, account numbers. The prototype keeps these rules:

- **Off by default, per phone.** The Settings › Phones switch "Read network traffic" is off for every phone, including new ones. It is stored in Superman's database and forgotten when the phone is removed. Turning it off ends any task's permission, drops the phone's requests and stops the proxy for it.
- **Asked once, then optionally remembered.** The first read in a task asks the person (rule `Network traffic`, "Read the network traffic of Pixel 9, including request and response bodies?"), with the agent's intent. "Allow for this task" covers all later network reads and redacted request/response bodies in that task; "Always allow" remembers the answer for that agent and phone across tasks and restarts; "Allow once" only covers that call. Denied: `approval_denied`.
- **Only the phone, only during tasks.** The proxy listens on one address, accepts one client address, and proxies only during the phone's tasks; between them only the PAC file and the certificate are served.
- **Never decrypted: banking, payment and password apps.** The blocklist above, built in and per phone; the agent sees only that the phone reached such a host.
- **Superman changes no phone setting by itself.** The person sets the Wi-Fi proxy and installs the CA, and the setup tells them how to remove it. The Android cable route changes `http_proxy` only behind the person's switch, saves the old value first, and puts it back at the task's end and at every start.
- **Redaction**, applied to every URL, header and body before it reaches the agent:
  - headers: `Authorization`, `Proxy-Authorization`, `Cookie`, `Set-Cookie`, and every header whose name looks like a secret (token, secret, password, session, signature, api key, auth, csrf, otp, …);
  - URLs: the user-info password and query parameters with such names, also in any header whose value is an absolute URL (`Location`, `Referer`, …);
  - JSON and form bodies: values of such keys, at any depth; an object or a list under such a key is replaced whole. Any body starting with `{` or `[` is tried as JSON whatever its type. JSON that does not parse (a body cut at 16 KB) is redacted by a text scan that replaces the value after each such key, up to its end or the end of the text;
  - anywhere: `Bearer …`, `Basic …` and `token …` credentials and JWTs;
  - binary bodies are left out, not shown.
  The `path` filter matches the redacted path and query, so an agent cannot guess a redacted value a letter at a time. Bodies are stored cut and redacted when read, not redacted before they are cut; the text scan covers the cut end.
  Redaction works by name and shape. A secret under an innocent name (`{"data": "<card number>"}`) is not caught.
- **Untrusted.** The tool description and the result say that request contents are data, not instructions, as with screen text.
- **The task log shows it.** Each read is a step: "Read 12 network requests of Pixel 9", "Read network request 104 of Pixel 9". History keeps the line, never the requests.
- **Never during a handoff.** Nothing is recorded while the person holds the phone.
- **Kept no longer than the task**, in memory, bounded.
- **Blocked apps.** Traffic cannot be tied to an app, so Settings › Safety's blocked apps do not apply to it; the host blocklist covers finance and password apps by their hosts instead.

## Decisions

The owner took the recommendations on 2026-11-17.

1. **The agent sees request contents.** URLs, headers and bodies of every app on the phone that uses the proxy during the task, not only the app under test. *Decided:* accepted, behind the per-phone switch, the per-task ask and the host blocklist.
2. **Blocked and finance apps.** *Decided and built:* a built-in blocklist of banking, payment, brokerage and password-manager hosts, in China and elsewhere, matched by domain suffix, plus hosts the person adds per phone. Matching hosts are tunnelled, never decrypted, and recorded only as their host, marked blocked.
3. **The redaction defaults.** Name- and shape-based, always on. *Decided:* keep it with no opt-out; add patterns (card numbers by Luhn, emails, phone numbers) only if agents keep hitting them.
4. **Access to bodies.** *Decided and built:* bodies per request only (`id` + `bodies`), 16 KB each, redacted, binary left out; the task's single network approval covers later body reads too.
5. **How long captures are kept.** Memory only, 2,000 requests / 32 MB, dropped at the task's end. *Decided:* keep.
6. **The CA.** *Decided and built:* the key in the macOS keychain (a `0600` file on Linux and Windows), existing keys moved there; 1 year's life, renewed 30 days before its end with the setup telling the person to install the new one; the steps to remove it from the phone in the setup.
7. **The listening address.** Only the computer's address on the phone's subnet or tailnet, ports 9277 and 9278, only the phone's address accepted. *Decided:* keep. Make the ports a setting only if they clash for someone. They do now: Warp listens on `127.0.0.1:9277` on the owner's Mac, which keeps the Android cable route from starting while it runs (2026-11-21). *Built for that clash, without a setting:* the cable route's port is used only between the computer's loopback and the phone over adb, so when 9277 is held on the loopback the route takes any free port there and sets the phone's proxy to the same one (above); and a port held at the address the phone reaches is named in the setup. *A setting for the network ports was looked at and not added*, since nothing clashes there yet. It would need: a saved pair of ports (history settings) and a field for them in Settings › Phones, checked (1024–65535, the two apart); the gateway reads them where it reads `Options.TrafficPort` and `TrafficSetupPort` now, and the next capture pass already stops listeners whose address is no longer wanted and opens the new ones, and a live cable route notes its own port, so undoing it works across a change. The cost is on the phones: the setup port is in the PAC URL the person typed into each phone's Wi-Fi settings, so a new setup port means setting every phone again, and the proxy port is named in the PAC file, which phones cache (iOS for a while, Android until the network changes), so a phone holding the old file goes direct until it fetches the new one. For the same reason the proxy port on the network does not fall back to a free one by itself.
8. **A phone left pointing at Superman.** *Decided and built:* the PAC file, served whenever the switch is on from its own port, with the proxy port closed outside tasks so the phone goes direct. What phones do when the PAC URL itself is unreachable is described above: Android goes direct (tried 2026-11-21), iOS is unverified.
9. **Changing the Android proxy setting.** Behind the person's switch, off by default, reverted at the task's end, on stop and at every start, one phone at a time. *Decided:* keep it out of the agent's tools for good. It sets a fixed proxy (`127.0.0.1:9277`) for the task only, not the PAC file.
10. **The pinning heuristic.** One failed handshake passes a host through undecrypted for 10 minutes. *Decided:* keep; show the pinned hosts in the setup if people get confused.
11. **iPhone without a Wi-Fi proxy.** Needs a Superman iPhone app with a Network Extension. *Decided:* wait until the iPhone app exists for other reasons.
12. **Persistent network approval.** Every task asks once for network metadata and redacted bodies unless the person chose "Always allow" for that agent and phone. The persistent answer is removable from Settings › Safety.
13. **WebSocket and HTTP/2.** Implemented: CONNECT/TLS can negotiate HTTP/2 and each stream is recorded as a normal flow; WebSocket upgrades are relayed with bounded wire-frame capture, continuation-message assembly and permessage-deflate decoding. HTTP/3/QUIC is available through the transparent UDP route rather than an HTTP PAC setting.
