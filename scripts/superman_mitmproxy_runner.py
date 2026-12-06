#!/usr/bin/env python3
"""Run common mitmproxy-style Python addons through Superman's JSON-Lines bridge.

This is deliberately dependency-free. It supports module-level hook functions
and the usual ``addons = [Addon(), ...]`` form, while exposing small flow
objects with the attributes used by ordinary header/filter addons.
"""

import argparse
import base64
import importlib.util
import json
import logging
import sys
import types
from collections.abc import MutableMapping
from pathlib import Path
from urllib.parse import parse_qs, urlsplit


SHIM_CTX = None


class Headers(MutableMapping):
    def __init__(self, values=None):
        self._values = {}
        for key, value in (values or {}).items():
            self[key] = value

    def __getitem__(self, key):
        values = self._values[self._find(key)]
        return values[0] if values else ""

    def __setitem__(self, key, value):
        if isinstance(value, (list, tuple)):
            values = [str(item) for item in value]
        else:
            values = [str(value)]
        old = self._find(key, missing=True)
        if old is not None:
            del self._values[old]
        self._values[str(key)] = values

    def __delitem__(self, key):
        del self._values[self._find(key)]

    def __iter__(self):
        return iter(self._values)

    def __len__(self):
        return len(self._values)

    def _find(self, key, missing=False):
        for existing in self._values:
            if existing.lower() == str(key).lower():
                return existing
        if missing:
            return None
        raise KeyError(key)

    def get_all(self, key):
        existing = self._find(key, missing=True)
        return list(self._values.get(existing, []))

    def set_all(self, key, values):
        self[key] = list(values)

    def items(self, multi=False):
        if multi:
            return [(key, value) for key, values in self._values.items() for value in values]
        return [(key, values[0] if values else "") for key, values in self._values.items()]

    def add(self, key, value):
        existing = self._find(key, missing=True)
        if existing is None:
            self[key] = value
        else:
            self._values[existing].append(str(value))

    def to_json(self):
        return {key: list(values) for key, values in self._values.items()}


class Request:
    def __init__(self, value=None):
        value = value or {}
        self.method = value.get("method", "")
        self.url = value.get("url", "")
        self.host = value.get("host", "")
        self.proto = value.get("proto", "")
        self.headers = Headers(value.get("headers"))
        self._content = decode_bytes(value.get("body"))
        self._body_present = "body" in value
        self._content_dirty = False

    @classmethod
    def make(cls, method="GET", url="", content=b"", headers=None):
        request = cls({"method": method, "url": url, "headers": headers or {}})
        request.content = content.encode() if isinstance(content, str) else bytes(content)
        return request

    @property
    def content(self):
        return self._content

    @content.setter
    def content(self, value):
        self._content = value.encode() if isinstance(value, str) else bytes(value or b"")
        self._content_dirty = True

    @property
    def raw_content(self):
        return self.content

    @property
    def text(self):
        return self.content.decode("utf-8", errors="replace")

    @text.setter
    def text(self, value):
        self.content = str(value).encode("utf-8")

    def json(self):
        return json.loads(self.content.decode("utf-8"))

    @property
    def pretty_url(self):
        return self.url

    @property
    def scheme(self):
        return urlsplit(self.url).scheme

    @property
    def path(self):
        return urlsplit(self.url).path or "/"

    @property
    def query(self):
        return parse_qs(urlsplit(self.url).query, keep_blank_values=True)

    @property
    def pretty_host(self):
        return self.host or urlsplit(self.url).hostname or ""

    @property
    def port(self):
        return urlsplit(self.url).port


class Response:
    def __init__(self, value=None):
        value = value or {}
        self.status_code = int(value.get("status_code", 0) or 0)
        self.headers = Headers(value.get("headers"))
        self._content = decode_bytes(value.get("body"))
        self._body_present = "body" in value
        self._content_dirty = False
        self.reason = value.get("reason", "")

    @classmethod
    def make(cls, status_code, content=b"", headers=None):
        response = cls({"status_code": status_code, "headers": headers or {}})
        response.content = content.encode() if isinstance(content, str) else bytes(content)
        return response

    @property
    def content(self):
        return self._content

    @content.setter
    def content(self, value):
        self._content = value.encode() if isinstance(value, str) else bytes(value or b"")
        self._content_dirty = True

    @property
    def raw_content(self):
        return self.content

    @property
    def text(self):
        return self.content.decode("utf-8", errors="replace")

    @text.setter
    def text(self, value):
        self.content = str(value).encode("utf-8")

    def json(self):
        return json.loads(self.content.decode("utf-8"))


class HTTPFlow:
    def __init__(self, event):
        self.request = Request(event_http_message(event, "http_request", "request_body"))
        response = event_http_message(event, "http_response", "response_body")
        self.response = Response(response) if response else None
        self.websocket = None
        self.error = event.get("error") or None
        self.metadata = {}
        self.marked = ""
        self.live = True
        self._killed = False

    def kill(self):
        self._killed = True

    def intercept(self):
        self._intercepted = True

    def resume(self):
        self._intercepted = False

    def copy(self):
        clone = HTTPFlow({})
        clone.request = self.request
        clone.response = self.response
        clone.websocket = self.websocket
        clone.error = self.error
        clone.metadata = dict(self.metadata)
        clone.marked = self.marked
        clone.live = self.live
        return clone


class Message:
    def __init__(self, value=None):
        value = value or {}
        self.content = decode_bytes(value.get("payload", ""))
        self.from_client = bool(value.get("from_client", False))
        self.injected = False
        self.drop = False


class WebSocketMessage(Message):
    pass


class StreamFlow:
    def __init__(self, event):
        self.stream = event.get("stream") or {}
        self.messages = [Message(event.get("chunk"))] if event.get("chunk") else []
        self.error = event.get("error") or None
        self._killed = False

    def kill(self):
        self._killed = True


class TCPFlow(StreamFlow):
    pass


class UDPFlow(StreamFlow):
    pass


class OptionStore(dict):
    def __getattr__(self, name):
        try:
            return self[name]
        except KeyError as exc:
            raise AttributeError(name) from exc

    def __setattr__(self, name, value):
        self[name] = value


class Loader:
    def __init__(self):
        self.options = SHIM_CTX.options if SHIM_CTX is not None else OptionStore()

    def add_option(self, name, *_args, **kwargs):
        # mitmproxy's common form is (name, type, default, help).
        default = kwargs.get("default")
        if len(_args) >= 2:
            default = _args[1]
        self.options.setdefault(name, default)

    def add_command(self, *_args, **_kwargs):
        return None


class Log:
    def __getattr__(self, name):
        return getattr(logging.getLogger("superman-addon"), name, logging.info)


class CommandAPI:
    def command(self, name):
        def decorate(function):
            function._superman_command = name
            return function

        return decorate


def install_mitmproxy_shim():
    global SHIM_CTX
    root = types.ModuleType("mitmproxy")
    http = types.ModuleType("mitmproxy.http")
    http.Headers = Headers
    http.Request = Request
    http.Response = Response
    http.HTTPFlow = HTTPFlow
    websocket = types.ModuleType("mitmproxy.websocket")
    websocket.WebSocketMessage = WebSocketMessage
    tcp = types.ModuleType("mitmproxy.tcp")
    tcp.TCPFlow = TCPFlow
    udp = types.ModuleType("mitmproxy.udp")
    udp.UDPFlow = UDPFlow
    flow = types.ModuleType("mitmproxy.flow")
    flow.Flow = HTTPFlow
    ctx = types.SimpleNamespace(log=Log(), options=OptionStore())
    command = types.ModuleType("mitmproxy.command")
    command.command = CommandAPI()
    root.http = http
    root.websocket = websocket
    root.tcp = tcp
    root.udp = udp
    root.flow = flow
    root.ctx = ctx
    root.command = command.command
    SHIM_CTX = ctx
    sys.modules["mitmproxy"] = root
    sys.modules["mitmproxy.http"] = http
    sys.modules["mitmproxy.websocket"] = websocket
    sys.modules["mitmproxy.tcp"] = tcp
    sys.modules["mitmproxy.udp"] = udp
    sys.modules["mitmproxy.flow"] = flow
    sys.modules["mitmproxy.command"] = command


def decode_bytes(value):
    if value is None:
        return b""
    try:
        return base64.b64decode(value) if isinstance(value, str) else bytes(value)
    except Exception:
        return b""


def event_http_message(event, key, body_key):
    if event.get(key) is None and body_key not in event:
        return None
    value = dict(event.get(key) or {})
    if body_key in event:
        value["body"] = event.get(body_key)
    return value


def load_addons(path):
    spec = importlib.util.spec_from_file_location("superman_user_addon", path)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"cannot load addon: {path}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    addons = getattr(module, "addons", None)
    if addons is None:
        addons = [module]
    return list(addons)


def call_addons(addons, hook, argument, lifecycle=False):
    for addon in addons:
        method = getattr(addon, hook, None)
        if method is None:
            continue
        try:
            if lifecycle:
                method(argument) if argument is not None else method()
            else:
                method(argument)
        except Exception as exc:
            if lifecycle:
                raise
            print(f"addon {hook} failed: {exc}", file=sys.stderr)


def reply_for(event, flow):
    reply = {}
    if isinstance(flow, HTTPFlow):
        if flow.request is not None:
            reply["request_method"] = flow.request.method
            reply["request_url"] = flow.request.url
            reply["request_headers"] = flow.request.headers.to_json()
            reply["request_headers_present"] = True
            if flow.request._body_present or flow.request._content_dirty:
                reply["request_body"] = encode_bytes(flow.request.content)
                reply["request_body_present"] = True
        if flow.response is not None:
            reply["response_status"] = flow.response.status_code
            reply["response_headers"] = flow.response.headers.to_json()
            reply["response_headers_present"] = True
            if flow.response._body_present or flow.response._content_dirty:
                reply["response_body"] = encode_bytes(flow.response.content)
                reply["response_body_present"] = True
        if flow.marked:
            reply["mark"] = flow.marked
        if flow.websocket and flow.websocket.messages:
            message = flow.websocket.messages[0]
            key = "frame_payload" if event.get("kind") == "websocket_frame" else "message_payload"
            if message.content is not None:
                reply[key] = encode_bytes(message.content)
                reply[key + "_present"] = True
            if message.drop:
                reply["drop"] = True
    elif isinstance(flow, StreamFlow) and flow.messages:
        message = flow.messages[-1]
        reply["chunk_payload"] = encode_bytes(message.content)
        reply["chunk_payload_present"] = True
        if message.drop:
            reply["drop"] = True
    if getattr(flow, "_killed", False):
        reply["abort"] = True
    return reply


def invoke_command(addons, name, arguments):
    for addon in addons:
        for attribute in dir(addon):
            method = getattr(addon, attribute, None)
            if getattr(method, "_superman_command", None) == name:
                return method(*(arguments or []))
    raise RuntimeError(f"addon command is not registered: {name}")


def encode_bytes(value):
    return base64.b64encode(bytes(value)).decode("ascii")


def handle_event(addons, event):
    kind = event.get("kind", "")
    if kind == "load":
        call_addons(addons, "load", Loader(), lifecycle=True)
        return {}
    if kind == "configure":
        if SHIM_CTX is not None:
            SHIM_CTX.options.update(event.get("options") or {})
        call_addons(addons, "configure", set(event.get("updated") or []), lifecycle=True)
        return {}
    if kind == "done":
        call_addons(addons, "done", None, lifecycle=True)
        return {}
    if kind == "command":
        return {"result": invoke_command(addons, event.get("command", ""), event.get("arguments") or [])}

    if kind.startswith(("request", "response", "websocket", "error")):
        flow = HTTPFlow(event)
    else:
        flow = StreamFlow(event)
    hook = kind
    if kind in ("request_body_chunk", "response_body_chunk"):
        # mitmproxy addons normally consume the complete request/response in
        # request/response. The chunk remains available as evidence, but does
        # not cause a duplicate user hook.
        return reply_for(event, flow)
    if kind in ("websocket_frame", "websocket_message"):
        value = event.get("frame") if kind == "websocket_frame" else event.get("message")
        flow.websocket = types.SimpleNamespace(messages=[Message(value)])
    call_addons(addons, hook, flow)
    return reply_for(event, flow)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--addon", required=True)
    args = parser.parse_args()
    install_mitmproxy_shim()
    addon_path = Path(args.addon).resolve()
    addons = load_addons(addon_path)
    loaded_mtime = addon_path.stat().st_mtime_ns
    for line in sys.stdin:
        if not line.strip():
            continue
        try:
            event = json.loads(line)
            current_mtime = addon_path.stat().st_mtime_ns
            if current_mtime != loaded_mtime and event.get("kind") != "load":
                try:
                    call_addons(addons, "done", None, lifecycle=True)
                    addons = load_addons(addon_path)
                    call_addons(addons, "load", Loader(), lifecycle=True)
                    loaded_mtime = current_mtime
                except Exception as reload_error:
                    print(f"addon reload failed: {reload_error}", file=sys.stderr)
            output = handle_event(addons, event)
        except Exception as exc:
            print(f"addon lifecycle failed: {exc}", file=sys.stderr)
            output = {"error": str(exc)}
        sys.stdout.write(json.dumps(output, ensure_ascii=False) + "\n")
        sys.stdout.flush()


if __name__ == "__main__":
    main()
