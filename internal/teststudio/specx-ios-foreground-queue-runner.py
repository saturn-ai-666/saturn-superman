#!/usr/bin/env python3
"""Superman iOS foreground queue adapter.

The installed SpecX skill owns the queue state, leases, delivery and final
gate. Its shipped foreground controller imports Android-specific readiness and
execution functions, so this small adapter replaces only those functions
before loading the same controller.
"""

from __future__ import annotations

import urllib.error
import urllib.request
from pathlib import Path

import background_runner as skill_runner


def wda_url(config: dict) -> str:
    return str(config.get("wda_url") or "http://127.0.0.1:8100").rstrip("/")


def wda_request(config: dict, path: str) -> bool:
    url = wda_url(config) + path
    try:
        with urllib.request.urlopen(url, timeout=float(config.get("command_timeout_seconds", 30))) as response:
            return 200 <= response.status < 300
    except (OSError, urllib.error.URLError, urllib.error.HTTPError):
        return False


def ios_ready(config: dict) -> bool:
    return wda_request(config, "/status") or wda_request(config, "/wd/hub/status")


def ios_recover(config: dict) -> bool:
    # WDA/go-ios owns the tunnel lifecycle. Do not run ADB reconnect or mutate
    # the user's VPN/network state from the iOS queue adapter.
    return ios_ready(config)


def ios_readiness(config: dict, wake: bool = True) -> tuple[bool, str]:
    if not ios_ready(config):
        return False, "WDA 未响应，等待 iOS 设备或 WDA 恢复"
    return True, "WDA 已响应，iOS 设备可执行"


def ios_wait_for_device(config: dict, case: dict, reason: str) -> dict:
    skill_runner.run_state(
        config,
        "fail-attempt",
        "--run-root",
        config["run_root"],
        "--case-id",
        case["case_id"],
        "--lease-id",
        case["lease_id"],
        "--reason",
        reason,
        "--failure-category",
        "device",
        "--next-action",
        "WDA 恢复后自动重试，禁止绕过设备安全状态",
    )
    return {"event": "waiting_for_device", "case_id": case["case_id"]}


def ios_get_current_case(config: dict, expected_mode: str = "foreground") -> dict | None:
    """Android get_current_case with the platform guard removed."""
    run_root = config["run_root"]
    skill_runner.reconcile_waiting(config, expected_mode)
    status = skill_runner.run_state(
        config, "status", "--run-root", run_root, "--stale-seconds", str(config["stale_seconds"])
    )
    if status.get("execution_mode") != expected_mode:
        raise skill_runner.RunnerError("批次执行模式与 iOS 前台入口不匹配")
    if status.get("platform", "").lower() != "ios":
        raise skill_runner.RunnerError("iOS 执行器禁止消费其他平台批次")
    if status.get("control_status") != "active":
        return {"case_id": "", "lifecycle": "execution_disabled"}
    controller = skill_runner.state_module()
    with controller.locked(Path(run_root)):
        state = controller.load_state(Path(run_root))
        running = [
            case
            for case in state["cases"].values()
            if case["lifecycle"] == "running" and case.get("worker_id") == config["worker_id"]
        ]
        if len(running) > 1:
            raise skill_runner.RunnerError("同一 iOS 执行器存在多个运行用例")
        current = dict(running[0]) if running else None
        waiting = [
            case
            for case in state["cases"].values()
            if case["lifecycle"] == "waiting_device" and case.get("worker_id") == config["worker_id"]
        ]
    if waiting and ios_ready(config):
        skill_runner.resume_device_waiters(config, expected_mode)
    if current is not None:
        return current
    claimed = skill_runner.run_state(
        config,
        "claim-next",
        "--run-root",
        run_root,
        "--worker-id",
        config["worker_id"],
        "--stale-seconds",
        str(config["stale_seconds"]),
        "--require-lease",
    )
    if claimed.get("case_id"):
        return claimed
    if claimed.get("case"):
        return claimed["case"]
    if not claimed.get("has_more_work"):
        return None
    guard = skill_runner.run_state(
        config,
        "yield-guard",
        "--run-root",
        run_root,
        "--stale-seconds",
        str(config["stale_seconds"]),
        allowed={0, 3},
    )
    next_case = guard.get("next_case")
    if next_case is not None:
        return next_case
    paused = guard.get("manual_pause_case_ids", [])
    if paused:
        return {"case_id": paused[0], "lifecycle": "paused_manual"}
    return {"case_id": "", "lifecycle": "waiting_condition"}


def ios_execute_case(config: dict, case: dict, expected_mode: str = "foreground") -> dict:
    # Reuse the Skill's precondition and controlled-mock gates. The actual
    # child command is our iOS Codex executor, configured below by Superman.
    return skill_runner.execute_case_locked(config, case, expected_mode=expected_mode)


# Patch module globals before importing the shipped foreground controller.
skill_runner.adb_is_ready = ios_ready
skill_runner.recover_adb = ios_recover
skill_runner.device_readiness = ios_readiness
skill_runner.wait_for_device = ios_wait_for_device
skill_runner.get_current_case = ios_get_current_case
skill_runner.execute_case = ios_execute_case


def main() -> int:
    import foreground_queue_runner

    return foreground_queue_runner.main()


if __name__ == "__main__":
    raise SystemExit(main())
