#!/usr/bin/env python3
"""Minimal Superman JSON-Lines traffic addon.

The process must answer every event, including lifecycle events, with one JSON
object. It adds a diagnostic request header and logs no request body.
"""

import json
import sys


def main() -> None:
    for line in sys.stdin:
        if not line.strip():
            continue
        event = json.loads(line)
        reply = {}
        if event.get("kind") in ("requestheaders", "request"):
            request = event.get("http_request") or {}
            headers = dict(request.get("headers") or {})
            headers["X-Superman-Addon"] = ["example"]
            reply["request_headers"] = headers
        sys.stdout.write(json.dumps(reply, ensure_ascii=False) + "\n")
        sys.stdout.flush()


if __name__ == "__main__":
    main()
