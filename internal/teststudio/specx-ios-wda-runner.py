#!/usr/bin/env python3
"""Small W3C/WDA action runner used by the iOS SpecX executor.

It deliberately writes bounded, per-action screenshot and page-source
evidence. Lease ownership is checked before every action through the Skill's
runtime_support module.
"""

from __future__ import annotations

import argparse
import base64
import json
import os
import time
import urllib.error
import urllib.request
from pathlib import Path

from runtime_support import check_execution


class WDAError(RuntimeError):
    pass


def request(base: str, method: str, path: str, payload=None, timeout: float = 30):
    url = base.rstrip("/") + path
    data = None if payload is None else json.dumps(payload).encode("utf-8")
    req = urllib.request.Request(url, data=data, method=method, headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as response:
            raw = response.read()
            if not raw:
                return {}
            try:
                return json.loads(raw.decode("utf-8"))
            except json.JSONDecodeError:
                return {"value": raw.decode("utf-8", errors="replace")}
    except (OSError, urllib.error.URLError, urllib.error.HTTPError) as error:
        detail = getattr(error, "read", lambda: b"")()
        raise WDAError(f"WDA {method} {path} failed: {detail[:400]!r}") from error


def value_of(response):
    return response.get("value", response) if isinstance(response, dict) else response


def session_id(response: dict) -> str:
    value = response.get("value") if isinstance(response, dict) else None
    found = response.get("sessionId") or (value.get("sessionId") if isinstance(value, dict) else None)
    if not found:
        raise WDAError(f"WDA session response has no session id: {response}")
    return str(found)


def create_session(base: str, bundle_id: str | None, timeout: float) -> tuple[str, str]:
    caps = {
        "platformName": "iOS",
        "appium:automationName": "XCUITest",
        "appium:noReset": True,
        "appium:newCommandTimeout": 3600,
    }
    if bundle_id:
        caps["appium:bundleId"] = bundle_id
    payload = {"capabilities": {"alwaysMatch": caps, "firstMatch": [{}]}, "desiredCapabilities": caps}
    try:
        return session_id(request(base, "POST", "/session", payload, timeout)), base
    except WDAError:
        hub = base.rstrip("/") + "/wd/hub"
        return session_id(request(hub, "POST", "/session", payload, timeout)), hub


def locator_for(locator: dict) -> tuple[str, str]:
    strategy = str(locator.get("strategy") or locator.get("using") or "accessibility id").lower().strip()
    value = str(locator.get("value") or locator.get("text") or "")
    if not value:
        raise WDAError("locator value is empty")
    if strategy in {"accessibility id", "accessibility_id", "accessibility"}:
        return "accessibility id", value
    if strategy in {"xpath", "id", "class name", "name"}:
        return ("id" if strategy == "id" else strategy), value
    if "class chain" in strategy:
        return "-ios class chain", value
    if "predicate" in strategy:
        return "-ios predicate string", value
    if strategy in {"text", "label"}:
        safe = value.replace("\\", "\\\\").replace("'", "\\'")
        return "-ios predicate string", f"label == '{safe}' OR name == '{safe}'"
    return strategy, value


def find_element(base: str, sid: str, locator: dict, timeout: float):
    using, value = locator_for(locator)
    response = request(base, "POST", f"/session/{sid}/element", {"using": using, "value": value}, timeout)
    found = value_of(response)
    if not isinstance(found, dict):
        raise WDAError(f"element response invalid: {response}")
    element = found.get("element-6066-11e4-a52e-4f735466cecf") or found.get("ELEMENT")
    if not element:
        raise WDAError(f"element not found: {locator}")
    return str(element)


def guard():
    run_root = os.environ.get("SPECX_RUN_ROOT")
    case_id = os.environ.get("SPECX_CASE_ID")
    worker_id = os.environ.get("SPECX_WORKER_ID")
    lease_id = os.environ.get("SPECX_LEASE_ID")
    if not all((run_root, case_id, worker_id, lease_id)):
        raise WDAError("missing SpecX lease environment")
    check_execution(Path(run_root), case_id, lease_id, worker_id)


def save_source(base: str, sid: str, path: Path, timeout: float):
    source = value_of(request(base, "GET", f"/session/{sid}/source", None, timeout))
    path.write_text(str(source), encoding="utf-8")


def save_screenshot(base: str, sid: str, path: Path, timeout: float):
    value = value_of(request(base, "GET", f"/session/{sid}/screenshot", None, timeout))
    path.write_bytes(base64.b64decode(value))


def mobile_swipe(base: str, sid: str, action: dict, timeout: float):
    direction = str(action.get("direction") or "up")
    args = {"direction": direction, "duration": float(action.get("duration", 0.5))}
    for endpoint in ("/execute/sync", "/execute"):
        try:
            request(base, "POST", f"/session/{sid}{endpoint}", {"script": "mobile: swipe", "args": [args]}, timeout)
            return
        except WDAError:
            continue
    raise WDAError("WDA mobile: swipe failed")


def pointer_swipe(base: str, sid: str, start_x: int, start_y: int, end_x: int, end_y: int, timeout: float):
    actions = {
        "actions": [{
            "type": "pointer",
            "id": "superman-finger",
            "parameters": {"pointerType": "touch"},
            "actions": [
                {"type": "pointerMove", "duration": 0, "x": start_x, "y": start_y},
                {"type": "pointerDown", "button": 0},
                {"type": "pointerMove", "duration": 300, "x": end_x, "y": end_y},
                {"type": "pointerUp", "button": 0},
            ],
        }]
    }
    request(base, "POST", f"/session/{sid}/actions", actions, timeout)


def ios_back(base: str, sid: str, timeout: float):
    size = value_of(request(base, "GET", f"/session/{sid}/window/size", None, timeout))
    width = int(size.get("width", 390)) if isinstance(size, dict) else 390
    height = int(size.get("height", 844)) if isinstance(size, dict) else 844
    pointer_swipe(base, sid, 5, height // 2, max(120, width // 2), height // 2, timeout)


def execute_action(base: str, sid: str, action: dict, index: int, evidence: Path, timeout: float, save_evidence: bool):
    action_type = str(action.get("action") or action.get("type") or "").lower()
    locator = action.get("locator") or action.get("target")
    element = find_element(base, sid, locator, timeout) if isinstance(locator, dict) else None
    if action_type in {"snapshot", "observe", "source"}:
        pass
    elif action_type in {"tap", "click"}:
        if element:
            request(base, "POST", f"/session/{sid}/element/{element}/click", {}, timeout)
        elif "x" in action and "y" in action:
            pointer_swipe(base, sid, int(action["x"]), int(action["y"]), int(action["x"]), int(action["y"]), timeout)
        else:
            raise WDAError("tap requires a locator or x/y")
    elif action_type in {"input", "type", "send_keys"}:
        if not element:
            raise WDAError("input requires a locator")
        text = str(action.get("text") or action.get("value") or "")
        request(base, "POST", f"/session/{sid}/element/{element}/value", {"text": text, "value": list(text)}, timeout)
    elif action_type in {"swipe", "scroll"}:
        mobile_swipe(base, sid, action, timeout)
    elif action_type in {"back", "navigate_back"}:
        if element:
            request(base, "POST", f"/session/{sid}/element/{element}/click", {}, timeout)
        else:
            ios_back(base, sid, timeout)
    elif action_type in {"wait", "sleep"}:
        time.sleep(float(action.get("seconds", action.get("duration", 1))))
    elif action_type in {"launch", "activate"}:
        bundle_id = str(action.get("bundle_id") or "")
        if not bundle_id:
            raise WDAError("launch requires bundle_id")
        request(base, "POST", "/wda/apps/launch", {"bundleId": bundle_id}, timeout)
    elif action_type in {"terminate", "close"}:
        bundle_id = str(action.get("bundle_id") or "")
        request(base, "POST", "/wda/apps/terminate", {"bundleId": bundle_id}, timeout)
    else:
        raise WDAError(f"unsupported iOS action: {action_type}")
    if save_evidence:
        evidence.mkdir(parents=True, exist_ok=True)
        save_screenshot(base, sid, evidence / f"step-{index:03d}.png", timeout)
        save_source(base, sid, evidence / f"step-{index:03d}.xml", timeout)


def main() -> int:
    parser = argparse.ArgumentParser(description="Superman iOS WDA action runner")
    parser.add_argument("--wda-url", default=os.environ.get("SUPERMAN_SPECX_WDA_URL", "http://127.0.0.1:8100"))
    parser.add_argument("--device-udid")
    parser.add_argument("--bundle-id")
    parser.add_argument("--actions-file", type=Path, required=True)
    parser.add_argument("--evidence-dir", type=Path, required=True)
    args = parser.parse_args()
    timeout = 30.0
    payload = json.loads(args.actions_file.read_text(encoding="utf-8"))
    actions = payload.get("actions", payload) if isinstance(payload, dict) else payload
    if not isinstance(actions, list):
        raise SystemExit("actions-file must contain an actions list")
    args.evidence_dir.mkdir(parents=True, exist_ok=True)
    sid, base = create_session(args.wda_url, args.bundle_id, timeout)
    results = []
    current_index = 0
    try:
        for index, action in enumerate(actions, 1):
            current_index = index
            guard()
            action_type = str(action.get("action") or action.get("type") or "").lower()
            save_evidence = bool(action.get("evidence")) or action_type in {"snapshot", "observe", "source"} or index == len(actions)
            execute_action(base, sid, action, index, args.evidence_dir, timeout, save_evidence)
            results.append({"index": index, "action": action.get("action") or action.get("type"), "ok": True})
        (args.evidence_dir / "actions-result.json").write_text(
            json.dumps({"session_id": sid, "actions": results}, ensure_ascii=False, indent=2) + "\n",
            encoding="utf-8",
        )
        print(json.dumps({"ok": True, "evidence_dir": str(args.evidence_dir), "session_id": sid}, ensure_ascii=False))
        return 0
    except Exception as error:
        if current_index:
            try:
                save_screenshot(base, sid, args.evidence_dir / f"step-{current_index:03d}-failure.png", timeout)
                save_source(base, sid, args.evidence_dir / f"step-{current_index:03d}-failure.xml", timeout)
            except Exception:
                pass
        (args.evidence_dir / "actions-result.json").write_text(
            json.dumps({"session_id": sid, "actions": results, "error": str(error)}, ensure_ascii=False, indent=2) + "\n",
            encoding="utf-8",
        )
        print(json.dumps({"ok": False, "error": str(error), "evidence_dir": str(args.evidence_dir)}, ensure_ascii=False))
        return 2
    finally:
        try:
            request(base, "DELETE", f"/session/{sid}", None, timeout)
        except Exception:
            pass


if __name__ == "__main__":
    raise SystemExit(main())
