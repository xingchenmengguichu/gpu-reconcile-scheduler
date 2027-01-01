#!/usr/bin/env python3
"""Exercise cooperating CLI processes against shared local state files.

The script starts independent OS processes that share confirmation, outbox,
operations, and suppressor files, then verifies that concurrent writes do not
lose records, corrupt JSON, duplicate outbox messages, or bypass cooldown
state. It uses only a temporary directory and loopback-free local files.
"""

from __future__ import annotations

import concurrent.futures
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent


def build_binary(destination: Path) -> None:
    go = os.environ.get("GO") or shutil.which("go")
    if not go:
        raise RuntimeError("go executable not found; set GO or add Go to PATH")
    subprocess.run(
        [go, "build", "-o", str(destination), "./cmd/gpu-reconcile-scheduler"],
        cwd=REPO_ROOT,
        check=True,
    )


def run_processes(commands: list[list[str]]) -> list[subprocess.CompletedProcess[str]]:
    def run_one(command: list[str]) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            command,
            cwd=REPO_ROOT,
            capture_output=True,
            text=True,
            check=False,
            timeout=30,
        )

    with concurrent.futures.ThreadPoolExecutor(max_workers=len(commands)) as executor:
        return list(executor.map(run_one, commands))


def main() -> int:
    with tempfile.TemporaryDirectory(prefix="cross-process-locks-") as raw_dir:
        directory = Path(raw_dir)
        binary = directory / ("gpu-reconcile-scheduler.exe" if os.name == "nt" else "gpu-reconcile-scheduler")
        build_binary(binary)
        alert_paths = []
        for index in range(4):
            alert_path = directory / f"alert-{index}.json"
            alert_path.write_text(
                json.dumps(
                    {
                        "id": f"cross-process-alert-{index}",
                        "type": "catalog_conflict",
                        "severity": "warning",
                        "status": "firing",
                        "source": "catalog",
                        "cluster": "local",
                        "node": "node-a",
                        "card_id": f"node-a/card-{index}",
                        "observed_at_millis": 1700000000000,
                        "summary": f"Cross-process alert {index}",
                    }
                ),
                encoding="utf-8",
            )
            alert_paths.append(alert_path)

        confirmation_path = directory / "confirmations.json"
        outbox_path = directory / "outbox.json"
        operations_path = directory / "operations.jsonl"
        request_commands = [
            [
                str(binary),
                "alerts",
                "request",
                "-file",
                str(alert_path),
                "-confirmation-file",
                str(confirmation_path),
                "-confirm-base",
                "https://panel.example",
                "-operations-log",
                str(operations_path),
                "-actor",
                f"requester-{index}",
                "-role",
                "operator",
            ]
            for index, alert_path in enumerate(alert_paths)
        ]
        results = run_processes(request_commands)
        handles = []
        for index, result in enumerate(results):
            if result.returncode != 0:
                print(f"request process {index} failed: {result.stderr}", file=sys.stderr)
                return 1
            handles.append(json.loads(result.stdout)["handle"])
        confirmation_raw = confirmation_path.read_text(encoding="utf-8")
        records = json.loads(confirmation_raw)["records"]
        if len(records) != len(handles) or len({record["handle_hash"] for record in records}) != len(handles):
            print(f"confirmation records = {len(records)}, expected {len(handles)} distinct", file=sys.stderr)
            return 1
        for handle in handles:
            if handle in confirmation_raw:
                print("confirmation store persisted a raw handle", file=sys.stderr)
                return 1
        print(f"concurrent request processes: {len(records)} distinct confirmation records")

        confirm_commands = [
            [
                str(binary),
                "alerts",
                "confirm",
                "-confirmation-file",
                str(confirmation_path),
                "-handle",
                handle,
                "-actor",
                f"operator-{index}",
                "-role",
                "operator",
                "-outbox",
                str(outbox_path),
                "-operations-log",
                str(operations_path),
            ]
            for index, handle in enumerate(handles)
        ]
        results = run_processes(confirm_commands)
        for index, result in enumerate(results):
            if result.returncode != 0:
                print(f"confirm process {index} failed: {result.stderr}", file=sys.stderr)
                return 1
        records = json.loads(confirmation_path.read_text(encoding="utf-8"))["records"]
        if len(records) != len(handles) or any(record["status"] != "confirmed" for record in records):
            print(f"confirmation records after confirm = {records}", file=sys.stderr)
            return 1
        outbox = json.loads(outbox_path.read_text(encoding="utf-8"))
        messages = outbox["messages"]
        if len(messages) != len(handles) or len({message["id"] for message in messages}) != len(handles):
            print(f"outbox messages = {len(messages)}, expected {len(handles)} distinct", file=sys.stderr)
            return 1
        print(f"concurrent confirm processes: {len(messages)} distinct outbox messages")

        # Concurrent dispatch of the same alert event must allow exactly one
        # observation and suppress the rest through the shared cooldown state.
        event_path = directory / "dispatch-event.json"
        event_path.write_text(
            json.dumps(
                {
                    "id": "cross-process-dispatch",
                    "type": "observer_stale_telemetry",
                    "observed_at_millis": 1700000000000,
                    "cluster": "local",
                    "zone": "zone-a",
                    "node": "node-a",
                    "card_id": "node-a/card-0",
                    "summary": "Stale telemetry cross-process event",
                }
            ),
            encoding="utf-8",
        )
        dispatch_outbox = directory / "dispatch-outbox.json"
        suppressor_state = directory / "suppressor.json"
        dispatch_commands = [
            [
                str(binary),
                "alerts",
                "dispatch",
                "-event-file",
                str(event_path),
                "-outbox",
                str(dispatch_outbox),
                "-suppressor-state",
                str(suppressor_state),
                "-cooldown",
                "5m",
                "-operations-log",
                str(operations_path),
                "-actor",
                f"dispatch-{index}",
                "-role",
                "operator",
            ]
            for index in range(4)
        ]
        results = run_processes(dispatch_commands)
        allowed = 0
        for index, result in enumerate(results):
            if result.returncode != 0:
                print(f"dispatch process {index} failed: {result.stderr}", file=sys.stderr)
                return 1
            if json.loads(result.stdout)["allowed"]:
                allowed += 1
        if allowed != 1:
            print(f"dispatch allowed count = {allowed}, want exactly 1", file=sys.stderr)
            return 1
        dispatch_messages = json.loads(dispatch_outbox.read_text(encoding="utf-8"))["messages"]
        if len(dispatch_messages) != 1:
            print(f"dispatch outbox messages = {len(dispatch_messages)}, want 1", file=sys.stderr)
            return 1
        state = json.loads(suppressor_state.read_text(encoding="utf-8"))
        if state.get("version") != 1 or len(state.get("states", {})) != 1:
            print(f"suppressor state = {state}", file=sys.stderr)
            return 1
        print("concurrent dispatch processes: 1 allowed, 3 suppressed, 1 outbox message")

        lines = [line for line in operations_path.read_text(encoding="utf-8").splitlines() if line.strip()]
        for line_number, line in enumerate(lines, start=1):
            record = json.loads(line)
            if not record.get("id") or not record.get("action") or record.get("scope") != "alert-confirmation":
                print(f"invalid operations record line {line_number}", file=sys.stderr)
                return 1
        expected_actions = len(handles) * 2 + len(dispatch_commands)
        if len(lines) != expected_actions:
            print(f"operations records = {len(lines)}, expected {expected_actions}", file=sys.stderr)
            return 1
        print(f"concurrent operations appends: {len(lines)} valid JSONL records")

    print("cross-process lock check: passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
