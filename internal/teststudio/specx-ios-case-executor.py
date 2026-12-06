#!/usr/bin/env python3
"""Run one iOS case through the user's real Codex session and WDA.

The surrounding Superman iOS queue is responsible for claim/lease/heartbeat
and settlement. This process owns only one case and returns the formal
completed/retryable JSON consumed by the Skill queue controller.
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import tempfile
import time
from pathlib import Path

from execution_metrics import codex_usage, record
from queue_progress import inspect_queue
from runtime_support import check_execution, terminate_tree
from case_plan import source_case


def parse_outcome(text: str) -> dict:
    for line in reversed(text.splitlines()):
        try:
            payload = json.loads(line)
        except json.JSONDecodeError:
            continue
        if isinstance(payload, dict) and payload.get("outcome") in {"completed", "retryable", "failed"}:
            return payload
    raise ValueError("iOS Codex 执行器未输出合法 outcome JSON")


def prompt_for(args: argparse.Namespace, run_root: str, case_id: str, worker_id: str) -> str:
    case = source_case(args.cases_file, case_id) if args.cases_file else {"case_id": case_id}
    actions_dir = Path(run_root) / "work" / case_id
    actions_file = actions_dir / "ios-actions.json"
    evidence_dir = Path(run_root) / "artifacts" / case_id / "ios-actions"
    runner = Path(args.ios_runner).resolve()
    command = [
        args.python_command,
        str(runner),
        "--wda-url",
        args.wda_url,
        "--actions-file",
        str(actions_file),
        "--evidence-dir",
        str(evidence_dir),
    ]
    if args.device_udid:
        command.extend(["--device-udid", args.device_udid])
    if args.bundle_id:
        command.extend(["--bundle-id", args.bundle_id])
    return f"""你是 iOS 移动端测试子执行器，只执行当前一条真实用例，不结束整个批次。

运行目录：{run_root}
当前用例：{case_id}
执行器：{worker_id}
测试用例来源：{args.case_source}
iOS 源码或构建资料：{args.app_source}
WDA 地址：{args.wda_url}
设备 UDID：{args.device_udid or '由当前 WDA 会话绑定'}
当前完整来源用例：
{json.dumps(case, ensure_ascii=False)}

先核验当前租约和真实设备页面，再执行前置、全部步骤和全部预期。不得把 WDA 响应、动作成功或定位成功直接判为业务通过。
控件定位优先 accessibility id、iOS predicate、class chain，坐标只能作为已核验的最后兜底；同一稳定页面上的连续动作不要重复 snapshot。
只在动作包含 evidence=true、动作类型为 snapshot/observe/source、页面发生变化或测试失败时保存截图和 page source；最终动作必须保存最终证据。
严禁直接修改 run-state.json、调用 complete-case、claim-next 或伪造截图/结果；队列控制器负责结算。

本次动作必须通过以下动作文件和命令执行，不能使用裸 curl 代替，也不能绕过 lease guard：
动作文件：{actions_file}
证据目录：{evidence_dir}
命令：{json.dumps(command, ensure_ascii=False)}

动作文件 JSON 形如：{{"actions":[{{"action":"snapshot","evidence":true}},{{"action":"tap","locator":{{"strategy":"accessibility id","value":"按钮标识"}}}},{{"action":"input","locator":{{"strategy":"accessibility id","value":"输入框标识"}},"text":"测试值"}},{{"action":"swipe","direction":"up"}},{{"action":"back"}},{{"action":"wait","seconds":1}}]}}。
命令执行后读取 actions-result.json、PNG 和 XML，并结合当前页面做断言。WDA 动作执行器会在每个动作前检查 SPECX_LEASE_ID。

必须按 Skill 正式交付流程生成 evidence.json、Markdown、Excel，并调用 backfill-case-result.py 回写和回读来源表。交付失败不能伪装成业务 Bug；真实设备/WDA/定位/网络问题返回 retryable 或 failed，并写明原因。
最终只输出一行 JSON：完成用例输出 {{"outcome":"completed","result":"通过|条件不满足|条件满足有bug","evidence_dir":"...","markdown":"...","excel":"...","backfill_receipt":"..."}}；可重试输出 {{"outcome":"retryable","reason":"...","next_action":"...","failure_category":"dependency|device|delivery|transient","defer_until_peers_settled":true}}。不要输出解释文字。
"""


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Superman iOS SpecX case executor")
    parser.add_argument("--codex-command", default="codex")
    parser.add_argument("--python-command", default=os.environ.get("SUPERMAN_SPECX_PYTHON", "python"))
    parser.add_argument("--ios-runner", required=True)
    parser.add_argument("--workspace-root", type=Path, default=Path.cwd())
    parser.add_argument("--case-source", required=True)
    parser.add_argument("--app-source", required=True)
    parser.add_argument("--cases-file", type=Path, required=True)
    parser.add_argument("--wda-url", default=os.environ.get("SUPERMAN_SPECX_WDA_URL", "http://127.0.0.1:8100"))
    parser.add_argument("--device-udid", default=os.environ.get("SUPERMAN_SPECX_IOS_UDID", ""))
    parser.add_argument("--bundle-id", default=os.environ.get("SUPERMAN_SPECX_IOS_BUNDLE_ID", ""))
    parser.add_argument("--timeout-seconds", type=float, default=600)
    args = parser.parse_args(argv)

    run_root = os.environ.get("SPECX_RUN_ROOT")
    case_id = os.environ.get("SPECX_CASE_ID")
    worker_id = os.environ.get("SPECX_WORKER_ID")
    lease_id = os.environ.get("SPECX_LEASE_ID")
    if not all((run_root, case_id, worker_id, lease_id)):
        print(json.dumps({"outcome": "retryable", "reason": "缺少 iOS SpecX 运行环境变量",
                          "next_action": "由 iOS 前台执行器重新领取用例"}, ensure_ascii=False))
        return 0

    started = time.monotonic()
    check_execution(Path(run_root), case_id, lease_id, worker_id)
    with tempfile.TemporaryDirectory(prefix="specx-ios-case-") as temporary:
        last_message = Path(temporary) / "last-message.txt"
        command = [
            args.codex_command,
            "exec",
            "--json",
            "--dangerously-bypass-approvals-and-sandbox",
            "-C",
            str(args.workspace_root.resolve()),
            "--output-last-message",
            str(last_message),
            prompt_for(args, run_root, case_id, worker_id),
        ]
        environment = {name: value for name, value in os.environ.items() if name != "CODEX_THREAD_ID"}
        process = None
        stdout = ""
        try:
            process = subprocess.Popen(command, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=environment,
                                       start_new_session=True)
            deadline = time.monotonic() + args.timeout_seconds
            while True:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    terminate_tree(process)
                    print(json.dumps({"outcome": "failed", "reason": "iOS 单用例执行超时",
                                      "next_action": "保留截图、页面树和检查点后继续队列"}, ensure_ascii=False))
                    return 0
                try:
                    stdout, _ = process.communicate(timeout=min(1, remaining))
                    break
                except subprocess.TimeoutExpired:
                    check_execution(Path(run_root), case_id, lease_id, worker_id)
            if process.returncode != 0:
                raise ValueError("iOS Codex 子执行器异常退出")
            output = last_message.read_text(encoding="utf-8") if last_message.exists() else stdout
            payload = parse_outcome(output)
            print(json.dumps(payload, ensure_ascii=False))
            return 0
        except (OSError, ValueError, subprocess.SubprocessError) as error:
            print(json.dumps({"outcome": "retryable", "reason": f"iOS 执行异常：{error}",
                              "next_action": "保留当前检查点并由前台队列重试",
                              "failure_category": "device"}, ensure_ascii=False))
            return 0
        finally:
            if process is not None and process.poll() is None:
                terminate_tree(process)
            record(run_root, "model", time.monotonic() - started, case_id=case_id,
                   model_calls=1, outcome="completed" if process and process.returncode == 0 else "retryable",
                   **codex_usage(stdout))
            inspect_queue({"run_root": run_root, "worker_id": worker_id})


if __name__ == "__main__":
    raise SystemExit(main())
