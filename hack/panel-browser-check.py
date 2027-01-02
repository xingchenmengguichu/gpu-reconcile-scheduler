#!/usr/bin/env python3
"""Run browser, mobile, accessibility, and stale-response checks for the panel.

This is an optional local check. It requires Python Playwright with Chromium
and a Go toolchain. It starts a loopback admission server and the read-only
panel with a synthetic multi-card snapshot and seeded leases, then verifies:

- all panel pages on desktop and 390x844 mobile viewports;
- empty, degraded, unavailable, and unauthorized states;
- a delayed older response cannot overwrite a newer refresh or lease detail;
- the reader token never appears in the browser, assets, or API responses;
- CSP and security headers are present on the real panel process;
- landmarks, headings, labels, navigation state, skip link, live regions,
  table headers, focus, dark mode, reduced motion, and no overflow.

The script prints only check results and never prints or stores token values.
"""

from __future__ import annotations

import asyncio
import base64
import contextlib
import hashlib
import json
import os
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from collections import Counter
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[1]

CSP_REQUIRED = [
    "default-src 'self'",
    "script-src 'self'",
    "style-src 'self'",
    "connect-src 'self'",
    "base-uri 'none'",
    "form-action 'none'",
    "frame-ancestors 'none'",
    "object-src 'none'",
]

SECURITY_HEADERS = {
    "x-content-type-options": "nosniff",
    "x-frame-options": "DENY",
    "referrer-policy": "no-referrer",
    "cache-control": "no-store",
    "permissions-policy": "camera=(), microphone=(), geolocation=(), payment=(), usb=()",
    "cross-origin-resource-policy": "same-origin",
}

PAGES = [
    ("overview", "/overview", "Overview", "Overview"),
    ("leases", "/leases", "Leases", "Leases"),
    ("cards", "/cards", "Cards", "Cards"),
    ("catalog", "/catalog", "Catalog", "Catalog reconciliation"),
    ("topology", "/topology", "Topology", "Nodes and zones"),
    ("components", "/components", "Components", "Components"),
    ("events", "/events", "Events / Audit", "Events / Audit"),
    ("operations", "/operations", "Operations", "Operations"),
]

class BrowserUnavailable(RuntimeError):
    """Raised when the optional local browser runtime is not installed."""


NAV_LABELS = {
    "overview": "Overview",
    "leases": "Leases",
    "cards": "Cards",
    "catalog": "Catalog",
    "topology": "Topology",
    "components": "Components",
    "events": "Events / Audit",
    "operations": "Operations",
}


class PanelStack:
    """Loopback admission and panel processes for one browser check run."""

    def __init__(
        self,
        panel_url: str,
        wrong_panel_url: str,
        rbac_panel_url: str,
        reader_token: str,
        rbac_users: dict,
        lease_details: dict,
        alert_confirmation_path: str,
        alert_outbox_path: str,
        alert_operations_path: str,
        alert_confirmation_handle: str,
        alert_confirmation_url: str,
        alert_expired_handle: str,
        access_audit_path: str,
        notify_secret_path: str,
    ):
        self.panel_url = panel_url
        self.wrong_panel_url = wrong_panel_url
        self.rbac_panel_url = rbac_panel_url
        self.reader_token = reader_token
        self.rbac_users = rbac_users
        self.lease_details = lease_details
        self.alert_confirmation_path = alert_confirmation_path
        self.alert_outbox_path = alert_outbox_path
        self.alert_operations_path = alert_operations_path
        self.alert_confirmation_handle = alert_confirmation_handle
        self.alert_confirmation_url = alert_confirmation_url
        self.alert_expired_handle = alert_expired_handle
        self.access_audit_path = access_audit_path
        self.notify_secret_path = notify_secret_path


def check(condition: bool, message: str) -> None:
    if not condition:
        raise AssertionError(message)


def redact(text: str, token: str) -> str:
    if token:
        text = text.replace(token, "<token>")
    return text


def require_loopback_http_url(url: str, label: str) -> None:
    parsed = urllib.parse.urlsplit(url)
    if parsed.scheme != "http" or parsed.hostname != "127.0.0.1" or parsed.port is None:
        raise RuntimeError(f"{label}: local check only permits http://127.0.0.1:<port>")


def http_request(
    url: str,
    *,
    method: str = "GET",
    headers: dict | None = None,
    body: bytes | None = None,
    timeout: float = 5.0,
) -> tuple[int, dict[str, str], str]:
    require_loopback_http_url(url, "request")
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    request = urllib.request.Request(url, data=body, headers=headers or {}, method=method)
    try:
        with opener.open(request, timeout=timeout) as response:
            response_headers = {key.lower(): value for key, value in response.headers.items()}
            return response.status, response_headers, response.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as error:
        response_headers = {key.lower(): value for key, value in error.headers.items()}
        return error.code, response_headers, error.read().decode("utf-8", "replace")


def http_json(
    url: str,
    *,
    token: str | None = None,
    method: str = "GET",
    payload: dict | None = None,
    expected_status: int = 200,
) -> dict:
    headers = {"Accept": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    body = None
    if payload is not None:
        headers["Content-Type"] = "application/json"
        body = json.dumps(payload).encode("utf-8")
    status, _, response_body = http_request(url, method=method, headers=headers, body=body)
    path = urllib.parse.urlsplit(url).path
    if status != expected_status:
        raise RuntimeError(f"{method} {path} returned HTTP {status}: {redact(response_body, token or '')}")
    if not response_body.strip():
        return {}
    return json.loads(response_body)


def find_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def find_go_binary() -> str:
    go_binary = os.environ.get("GO") or shutil.which("go")
    if not go_binary:
        raise RuntimeError("Go toolchain not found; set GO or add go to PATH")
    return go_binary


def write_private_file(path: Path, content: str) -> None:
    path.write_text(content, encoding="utf-8")
    with contextlib.suppress(OSError):
        os.chmod(path, 0o600)


def process_log_tail(log_path: Path, token: str) -> str:
    if not log_path.exists():
        return ""
    detail = log_path.read_text(encoding="utf-8", errors="replace")
    return redact(detail[-1200:], token)


def wait_for_health(
    url: str,
    process: subprocess.Popen,
    log_path: Path,
    token: str,
    label: str,
    timeout: float = 20.0,
) -> None:
    deadline = time.monotonic() + timeout
    last_response = "no response"
    while time.monotonic() < deadline:
        if process.poll() is not None:
            raise RuntimeError(f"{label} exited before readiness: {process_log_tail(log_path, token)}")
        try:
            status, _, body = http_request(url, timeout=2)
            if status == 200:
                return
            last_response = f"HTTP {status}: {redact(body[:240], token)}"
        except Exception as error:
            last_response = redact(str(error), token)
        time.sleep(0.1)
    raise RuntimeError(
        f"timed out waiting for {label} ({last_response}): {process_log_tail(log_path, token)}"
    )


def terminate_process(process: subprocess.Popen | None) -> None:
    if process is None or process.poll() is not None:
        return
    process.terminate()
    try:
        process.wait(timeout=5)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=5)


def build_snapshot(now_millis: int) -> dict:
    sampled_at = now_millis - 1000
    future_sampled_at = now_millis + 60000
    declared_at = now_millis - 1000
    cards = [
        {
            "id": "node-a/card-gpu0",
            "node": "node-a",
            "uuid": "panel-gpu-0001",
            "pci_address": "0000:01:00.0",
            "form": "timeslice",
            "slice_count": 4,
            "used_slices": 0,
            "measured_used_slices": 1,
            "measured_slice_known": True,
            "memory_mib": 16384,
            "free_mib": 12288,
            "used_mib": 4096,
            "declared_free_mib": 14336,
            "declared_sampled_at_millis": declared_at,
            "declared_source": "allocator",
            "allocator_id": "panel-allocator",
            "allocator_epoch": 1,
            "allocator_sequence": 1,
        },
        {
            "id": "node-a/card-gpu1",
            "node": "node-a",
            "uuid": "panel-gpu-0002",
            "pci_address": "0000:02:00.0",
            "form": "timeslice",
            "slice_count": 4,
            "used_slices": 0,
            "measured_used_slices": 0,
            "measured_slice_known": True,
            "memory_mib": 16384,
            "free_mib": 16384,
            "used_mib": 0,
            "declared_free_mib": 16384,
            "declared_sampled_at_millis": declared_at,
            "declared_source": "allocator",
            "allocator_id": "panel-allocator",
            "allocator_epoch": 1,
            "allocator_sequence": 2,
        },
        {
            "id": "node-b/card-gpu0",
            "node": "node-b",
            "uuid": "panel-gpu-0003",
            "pci_address": "0000:03:00.0",
            "form": "timeslice",
            "slice_count": 2,
            "used_slices": 0,
            "measured_used_slices": 1,
            "measured_slice_known": True,
            "memory_mib": 8192,
            "free_mib": 6144,
            "used_mib": 2048,
            "declared_free_mib": 6144,
            "declared_sampled_at_millis": declared_at,
            "declared_source": "allocator",
            "allocator_id": "panel-allocator",
            "allocator_epoch": 1,
            "allocator_sequence": 3,
        },
    ]
    for card in cards:
        card["sampled_at_millis"] = sampled_at
    cards[2]["sampled_at_millis"] = future_sampled_at
    return {"sampled_at_millis": now_millis, "cards": cards}


def seed_lease(
    admission_url: str,
    owner_token: str,
    observer_token: str | None,
    *,
    pod_id: str,
    pod_uid: str,
    card_id: str,
    node: str,
    slices: int,
    memory_mib: int,
    prefix: str,
    activate: bool,
    complete: bool = False,
) -> str:
    reserve_response = http_json(
        admission_url + "/reserve",
        token=owner_token,
        method="POST",
        payload={
            "pod": {
                "id": pod_id,
                "pod_uid": pod_uid,
                "slices": slices,
                "memory_mib": memory_mib,
                "tenant": "demo",
            },
            "card_id": card_id,
            "node": node,
            "request_id": prefix + "-reserve",
        },
    )
    lease_id = reserve_response["lease"]["id"]
    if activate:
        activate_response = http_json(
            admission_url + "/activate",
            token=owner_token,
            method="POST",
            payload={"lease_id": lease_id, "request_id": prefix + "-activate"},
        )
        check(activate_response["lease"]["state"] == "active", f"{prefix} lease did not activate")
    if complete:
        check(observer_token is not None, "observer token is required to complete a lease")
        observed_at = int(time.time() * 1000)
        complete_response = http_json(
            admission_url + "/complete",
            token=observer_token,
            method="POST",
            payload={
                "lease_id": lease_id,
                "request_id": prefix + "-complete",
                "terminal_evidence": {
                    "pod_gone": True,
                    "device_released": True,
                    "observed_at_millis": observed_at,
                    "pod_gone_at_millis": observed_at,
                    "device_released_at_millis": observed_at,
                    "lease_id": lease_id,
                    "pod_uid": pod_uid,
                    "card_id": card_id,
                    "node": node,
                },
            },
        )
        check(complete_response["lease"]["state"] == "released", f"{prefix} lease did not release")
    return lease_id


@contextlib.contextmanager
def local_panel_stack():
    go_binary = find_go_binary()
    owner_token = secrets.token_hex(16)
    observer_token = secrets.token_hex(16)
    reader_token = secrets.token_hex(16)
    wrong_token = secrets.token_hex(16)
    processes: list[subprocess.Popen] = []
    log_files = []

    with tempfile.TemporaryDirectory(prefix="panel-browser-check-") as temp_dir:
        temp_path = Path(temp_dir)
        with contextlib.suppress(OSError):
            os.chmod(temp_path, 0o700)
        binary_name = "gpu-reconcile-scheduler.exe" if os.name == "nt" else "gpu-reconcile-scheduler"
        binary = temp_path / binary_name
        build = subprocess.run(
            [go_binary, "build", "-o", str(binary), "./cmd/gpu-reconcile-scheduler"],
            cwd=REPO_ROOT,
            env=os.environ.copy(),
            capture_output=True,
            text=True,
            check=False,
        )
        if build.returncode != 0:
            detail = (build.stderr or build.stdout or "").strip()
            detail = redact(detail, reader_token)[-1200:]
            raise RuntimeError("go build failed: " + detail)

        admission_port = find_free_port()
        panel_port = find_free_port()
        while panel_port == admission_port:
            panel_port = find_free_port()
        wrong_panel_port = find_free_port()
        while wrong_panel_port in (admission_port, panel_port):
            wrong_panel_port = find_free_port()
        admission_url = f"http://127.0.0.1:{admission_port}"
        panel_url = f"http://127.0.0.1:{panel_port}"
        rbac_panel_port = find_free_port()
        while rbac_panel_port in (admission_port, panel_port, wrong_panel_port):
            rbac_panel_port = find_free_port()
        wrong_panel_url = f"http://127.0.0.1:{wrong_panel_port}"
        rbac_panel_url = f"http://127.0.0.1:{rbac_panel_port}"

        now_millis = int(time.time() * 1000)
        snapshot_path = temp_path / "snapshot.json"
        snapshot_path.write_text(json.dumps(build_snapshot(now_millis), indent=2), encoding="utf-8")
        callers_path = temp_path / "callers.json"
        callers_path.write_text(
            json.dumps(
                {
                    "callers": [
                        {"name": "demo-owner", "token": owner_token},
                        {"name": "demo-observer", "token": observer_token, "evidence_observer": True},
                        {"name": "demo-reader", "token": reader_token, "read_only": True},
                    ]
                }
            ),
            encoding="utf-8",
        )
        with contextlib.suppress(OSError):
            os.chmod(callers_path, 0o600)
        zones_path = temp_path / "node-zones.json"
        zones_path.write_text(json.dumps({"zones": {"node-a": "zone-a", "node-b": "zone-b"}}), encoding="utf-8")
        reader_token_path = temp_path / "panel-token"
        write_private_file(reader_token_path, reader_token + "\n")
        wrong_token_path = temp_path / "wrong-panel-token"
        write_private_file(wrong_token_path, wrong_token + "\n")
        rbac_users = {
            "viewer": "viewer-user",
            "operator": "operator-user",
            "admin": "admin-user",
        }
        rbac_passwords = {role: secrets.token_hex(12) for role in rbac_users}
        rbac_entries = []
        for role in ("viewer", "operator", "admin"):
            salt = secrets.token_bytes(16)
            verifier = hashlib.pbkdf2_hmac(
                "sha256", rbac_passwords[role].encode("utf-8"), salt, 100000, 32
            ).hex()
            rbac_entries.append(
                {
                    "name": rbac_users[role],
                    "role": role,
                    "password_salt": salt.hex(),
                    "password_hash": verifier,
                    "password_iterations": 100000,
                }
            )
        rbac_path = temp_path / "rbac.json"
        write_private_file(rbac_path, json.dumps({"users": rbac_entries}))
        rbac_access_audit_path = temp_path / "rbac-access-audit.jsonl"
        rbac_operations_path = temp_path / "rbac-operations.jsonl"
        rbac_operations_path.write_text(
            "\n".join(
                [
                    json.dumps(
                        {
                            "id": "cli-operator-1",
                            "source": "cli",
                            "actor": "operator-user",
                            "role": "operator",
                            "scope": "catalog",
                            "action": "catalog.query",
                            "command": "catalog",
                            "target": "node-a",
                            "started_at_millis": now_millis - 1000,
                            "ended_at_millis": now_millis - 900,
                            "status": "ok",
                            "exit_status": 0,
                            "output": ["operator log output unique"],
                        }
                    ),
                    json.dumps(
                        {
                            "id": "cli-admin-1",
                            "source": "cli",
                            "actor": "admin-user",
                            "role": "admin",
                            "scope": "catalog",
                            "action": "catalog.admin",
                            "command": "catalog",
                            "target": "node-b",
                            "started_at_millis": now_millis - 2000,
                            "ended_at_millis": now_millis - 1900,
                            "status": "ok",
                            "exit_status": 0,
                            "output": ["admin log output unique"],
                        }
                    ),
                ]
            )
            + "\n",
            encoding="utf-8",
        )
        confirmation_path = temp_path / "alert-confirmations.json"
        alert_outbox_path = temp_path / "alert-outbox.json"
        notify_secret_path = temp_path / "notify-secret.json"
        session_path = temp_path / "panel-sessions.json"
        notify_key_path = temp_path / "notify.key"
        write_private_file(notify_key_path, "0123456789abcdef0123456789abcdef")

        def request_alert_confirmation(alert_id: str, ttl: str) -> tuple[str, str]:
            alert_path = temp_path / f"{alert_id}.json"
            write_private_file(
                alert_path,
                json.dumps(
                    {
                        "id": alert_id,
                        "type": "stale_telemetry",
                        "severity": "warning",
                        "status": "firing",
                        "source": "catalog",
                        "cluster": "local",
                        "region": "region-local",
                        "zone": "zone-a",
                        "node": "node-a",
                        "card_id": "node-a/card-gpu0",
                        "observed_at_millis": now_millis - 1000,
                        "summary": "Browser confirmation alert " + alert_id,
                        "detail": "Stale telemetry detected for node-a/card-gpu0",
                        "runbook_ref": "docs/operations/runbook.md#stale-card",
                    }
                ),
            )
            request = subprocess.run(
                [
                    str(binary),
                    "alerts",
                    "request",
                    "-file",
                    str(alert_path),
                    "-confirmation-file",
                    str(confirmation_path),
                    "-required-role",
                    "operator",
                    "-ttl",
                    ttl,
                    "-confirm-base",
                    rbac_panel_url,
                ],
                cwd=REPO_ROOT,
                capture_output=True,
                text=True,
                check=False,
            )
            if request.returncode != 0:
                detail = redact((request.stderr or request.stdout or "").strip(), reader_token)[-600:]
                raise RuntimeError("alerts request failed: " + detail)
            payload = json.loads(request.stdout)
            return payload["handle"], payload["confirmation_url"]

        alert_handle, alert_url = request_alert_confirmation("alert-browser-confirm-1", "5m")
        alert_expired_handle, expired_url = request_alert_confirmation("alert-browser-expired-1", "1ms")
        parsed_alert_url = urllib.parse.urlsplit(alert_url)
        parsed_expired_url = urllib.parse.urlsplit(expired_url)
        check(
            parsed_alert_url.path == "/alerts/confirm"
            and parsed_alert_url.netloc == urllib.parse.urlsplit(rbac_panel_url).netloc
            and set(urllib.parse.parse_qs(parsed_alert_url.query, keep_blank_values=True)) == {"action"}
            and urllib.parse.parse_qs(parsed_alert_url.query)["action"] == [alert_handle],
            "alerts request built an unexpected confirmation URL",
        )
        check(
            parsed_expired_url.path == "/alerts/confirm"
            and set(urllib.parse.parse_qs(parsed_expired_url.query, keep_blank_values=True)) == {"action"},
            "alerts request built an unexpected expired confirmation URL",
        )
        for value in (alert_url, expired_url, alert_handle, alert_expired_handle):
            assert_token_absent(value, reader_token, "alerts request output")

        admission_log = temp_path / "admission.log"
        panel_log = temp_path / "panel.log"
        wrong_panel_log = temp_path / "wrong-panel.log"
        rbac_panel_log = temp_path / "rbac-panel.log"
        admission_log_file = admission_log.open("wb")
        panel_log_file = panel_log.open("wb")
        wrong_panel_log_file = wrong_panel_log.open("wb")
        rbac_panel_log_file = rbac_panel_log.open("wb")
        log_files.extend([admission_log_file, panel_log_file, wrong_panel_log_file, rbac_panel_log_file])

        try:
            admission_process = subprocess.Popen(
                [
                    str(binary),
                    "serve",
                    "-addr",
                    f"127.0.0.1:{admission_port}",
                    "-journal",
                    str(temp_path / "journal.json"),
                    "-telemetry-snapshot",
                    str(snapshot_path),
                    "-node-zones-file",
                    str(zones_path),
                    "-auth-config",
                    str(callers_path),
                    "-audit-log",
                    str(temp_path / "audit.jsonl"),
                    "-max-age",
                    "1h",
                    "-evidence-max-age",
                    "300s",
                    "-max-live-leases-per-card",
                    "1",
                    "-idle-after",
                    "0",
                    "-interval",
                    "1s",
                    "-margin-mib",
                    "512",
                ],
                cwd=REPO_ROOT,
                stdout=admission_log_file,
                stderr=subprocess.STDOUT,
            )
            processes.append(admission_process)
            wait_for_health(admission_url + "/readyz", admission_process, admission_log, reader_token, "admission readiness")

            active_id = seed_lease(
                admission_url,
                owner_token,
                None,
                pod_id="demo-pod-active",
                pod_uid="demo-uid-active",
                card_id="node-a/card-gpu0",
                node="node-a",
                slices=1,
                memory_mib=1024,
                prefix="demo-active",
                activate=True,
            )
            released_id = seed_lease(
                admission_url,
                owner_token,
                observer_token,
                pod_id="demo-pod-released",
                pod_uid="demo-uid-released",
                card_id="node-a/card-gpu1",
                node="node-a",
                slices=1,
                memory_mib=1024,
                prefix="demo-released",
                activate=True,
                complete=True,
            )
            pending_id = seed_lease(
                admission_url,
                owner_token,
                None,
                pod_id="demo-pod-pending",
                pod_uid="demo-uid-pending",
                card_id="node-a/card-gpu1",
                node="node-a",
                slices=1,
                memory_mib=512,
                prefix="demo-pending",
                activate=False,
            )
            check(len({active_id, released_id, pending_id}) == 3, "seeded lease IDs are not distinct")

            panel_process = subprocess.Popen(
                [
                    str(binary),
                    "panel",
                    "-listen",
                    f"127.0.0.1:{panel_port}",
                    "-admission-url",
                    admission_url,
                    "-token-file",
                    str(reader_token_path),
                    "-component",
                    f"admission={admission_url}",
                    "-timeout",
                    "5s",
                ],
                cwd=REPO_ROOT,
                stdout=panel_log_file,
                stderr=subprocess.STDOUT,
            )
            processes.append(panel_process)
            wait_for_health(panel_url + "/healthz", panel_process, panel_log, reader_token, "panel readiness")

            wrong_panel_process = subprocess.Popen(
                [
                    str(binary),
                    "panel",
                    "-listen",
                    f"127.0.0.1:{wrong_panel_port}",
                    "-admission-url",
                    admission_url,
                    "-token-file",
                    str(wrong_token_path),
                    "-timeout",
                    "5s",
                ],
                cwd=REPO_ROOT,
                stdout=wrong_panel_log_file,
                stderr=subprocess.STDOUT,
            )
            processes.append(wrong_panel_process)
            wait_for_health(
                wrong_panel_url + "/healthz",
                wrong_panel_process,
                wrong_panel_log,
                wrong_token,
                "wrong-token panel readiness",
            )

            rbac_panel_process = subprocess.Popen(
                [
                    str(binary),
                    "panel",
                    "-listen",
                    f"127.0.0.1:{rbac_panel_port}",
                    "-admission-url",
                    admission_url,
                    "-token-file",
                    str(reader_token_path),
                    "-rbac-file",
                    str(rbac_path),
                    "-operations-log",
                    str(rbac_operations_path),
                    "-access-audit-log",
                    str(rbac_access_audit_path),
                    "-confirmation-file",
                    str(confirmation_path),
                    "-alert-outbox",
                    str(alert_outbox_path),
                    "-session-file",
                    str(session_path),
                    "-notify-secret-file",
                    str(notify_secret_path),
                    "-external-base-url",
                    "https://panel.example",
                    "-timeout",
                    "5s",
                ],
                cwd=REPO_ROOT,
                env={**os.environ, "PANEL_SECRET_KEY_FILE": str(notify_key_path)},
                stdout=rbac_panel_log_file,
                stderr=subprocess.STDOUT,
            )
            processes.append(rbac_panel_process)
            wait_for_health(
                rbac_panel_url + "/healthz",
                rbac_panel_process,
                rbac_panel_log,
                reader_token,
                "RBAC panel readiness",
            )

            lease_details = {
                active_id: http_json(panel_url + "/api/leases/" + urllib.parse.quote(active_id, safe="")),
                pending_id: http_json(panel_url + "/api/leases/" + urllib.parse.quote(pending_id, safe="")),
            }
            yield PanelStack(
                panel_url=panel_url,
                wrong_panel_url=wrong_panel_url,
                rbac_panel_url=rbac_panel_url,
                reader_token=reader_token,
                rbac_users={role: {"username": rbac_users[role], "password": rbac_passwords[role]} for role in rbac_users},
                lease_details=lease_details,
                alert_confirmation_path=str(confirmation_path),
                alert_outbox_path=str(alert_outbox_path),
                alert_operations_path=str(rbac_operations_path),
                alert_confirmation_handle=alert_handle,
                alert_confirmation_url=alert_url,
                alert_expired_handle=alert_expired_handle,
                access_audit_path=str(rbac_access_audit_path),
                notify_secret_path=str(notify_secret_path),
            )
        finally:
            for process in reversed(processes):
                terminate_process(process)
            for log_file in log_files:
                log_file.close()


def assert_token_absent(text: str, token: str, label: str) -> None:
    if token in text:
        raise AssertionError(f"{label} leaked the admission token")


def check_http_surface(panel_url: str, reader_token: str, lease_id: str) -> None:
    paths = [
        "/overview",
        "/leases",
        "/cards",
        "/catalog",
        "/topology",
        "/components",
        "/events",
        "/static/app.js",
        "/static/style.css",
        "/healthz",
        "/api/overview",
        "/api/leases",
        "/api/leases/" + urllib.parse.quote(lease_id, safe=""),
        "/api/cards",
        "/api/catalog",
        "/api/topology",
        "/api/components",
        "/api/events",
    ]
    page_paths = {"/overview", "/leases", "/cards", "/catalog", "/topology", "/components", "/events"}
    for path in paths:
        status, headers, body = http_request(panel_url + path)
        check(status == 200, f"GET {path} status = {status}")
        assert_token_absent(body, reader_token, f"GET {path} response body")
        for header, value in headers.items():
            assert_token_absent(value, reader_token, f"GET {path} header {header}")
        check("authorization" not in headers, f"GET {path} returned an Authorization header")
        check("set-cookie" not in headers, f"GET {path} returned a Set-Cookie header")
        csp = headers.get("content-security-policy", "")
        for directive in CSP_REQUIRED:
            check(directive in csp, f"GET {path} CSP is missing {directive}")
        for header, expected in SECURITY_HEADERS.items():
            check(headers.get(header) == expected, f"GET {path} {header} = {headers.get(header)!r}")
        check("strict-transport-security" not in headers, f"GET {path} plain HTTP response set HSTS")
        if path in page_paths:
            check("text/html" in headers.get("content-type", ""), f"GET {path} is not HTML")
            for expected_fragment in [
                '<html lang="en">',
                'class="skip-link" href="#main"',
                'nav class="site-nav" aria-label="Panel pages"',
                '<main id="main"',
                'role="status" aria-live="polite"',
                'aria-current="page"',
            ]:
                check(expected_fragment in body, f"GET {path} HTML is missing {expected_fragment}")
        if path == "/static/app.js":
            check("javascript" in headers.get("content-type", ""), "app.js content type is not JavaScript")
            for required in ["textContent", "AbortController", "isCurrent", "method: 'GET'"]:
                check(required in body, f"app.js is missing {required}")
        if path == "/static/style.css":
            check("text/css" in headers.get("content-type", ""), "style.css content type is not CSS")
            for required in ["prefers-color-scheme", "prefers-reduced-motion", "@media (max-width: 680px)"]:
                check(required in body, f"style.css is missing {required}")
            check("url(http" not in body and "@import" not in body, "style.css references an external resource")

    catalog = http_json(panel_url + "/api/catalog")
    check(catalog.get("available") is True, "catalog API is not available")
    check(len(catalog.get("entries", [])) == 3, "catalog API did not report three entries")
    cards = http_json(panel_url + "/api/cards")
    check(cards.get("available") is True, "cards API is not available")
    check(cards.get("summary", {}).get("stale") == 1, "cards summary did not report one stale card")
    overview = http_json(panel_url + "/api/overview")
    check(overview.get("lease_counts", {}).get("live") == 2, "overview did not report two live leases")
    check(overview.get("lease_counts", {}).get("terminal") == 1, "overview did not report one terminal lease")

    status, headers, body = http_request(panel_url + "/alerts/confirm")
    check(status == 200, f"GET /alerts/confirm status = {status}, want 200")
    check("text/html" in headers.get("content-type", ""), "GET /alerts/confirm is not HTML")
    for expected_fragment in [
        "Alert confirmation",
        "confirmation-consent",
        "confirmation-confirm",
        "Template preview",
    ]:
        check(expected_fragment in body, f"GET /alerts/confirm is missing {expected_fragment!r}")
    assert_token_absent(body, reader_token, "GET /alerts/confirm document")
    status, headers, body = http_request(
        panel_url + "/api/alerts/confirmation?action=missing",
        headers={"Accept": "application/json"},
    )
    check(status == 503, f"GET disabled confirmation API status = {status}, want 503")
    assert_token_absent(body, reader_token, "disabled confirmation API response")

    read_only_methods = [
        ("POST", "/api/cards"),
        ("PUT", "/api/catalog"),
        ("DELETE", "/api/leases/" + urllib.parse.quote(lease_id, safe="")),
        ("POST", "/overview"),
    ]
    for method, path in read_only_methods:
        status, headers, body = http_request(panel_url + path, method=method, body=b"")
        check(status == 405, f"{method} {path} status = {status}, want 405")
        check(headers.get("allow") == "GET, HEAD", f"{method} {path} Allow = {headers.get('allow')!r}")
        assert_token_absent(body, reader_token, f"{method} {path} response body")
    status, headers, body = http_request(
        panel_url + "/alerts/confirm",
        method="POST",
        headers={"Content-Type": "application/x-www-form-urlencoded"},
        body=b"action=missing",
    )
    check(status == 503, f"POST disabled confirmation status = {status}, want 503")
    assert_token_absent(body, reader_token, "disabled confirmation POST response")


class PageMonitor:
    """Collect browser errors, requests, responses, and token-disclosure checks."""

    def __init__(self, allowed_base: str, token: str):
        self.allowed_base = allowed_base
        self.token = token
        self.errors: list[str] = []
        self.requests: list[dict] = []
        self.responses: list[dict] = []
        self.allow_resource_errors = False
        self.allow_basic_auth = False
        self.allow_confirmation_post = False
        self.allow_session_post = False

    def attach(self, page) -> None:
        page.on("pageerror", self._on_page_error)
        page.on("console", self._on_console)
        page.on("request", self._on_request)
        page.on("response", self._on_response)

    def _on_page_error(self, error) -> None:
        self.errors.append("pageerror: " + redact(str(error), self.token))

    def _on_console(self, message) -> None:
        if message.type != "error":
            return
        if self.allow_resource_errors and message.text.startswith("Failed to load resource:"):
            return
        self.errors.append("console: " + redact(message.text, self.token))

    def _on_request(self, request) -> None:
        headers = {key.lower(): value for key, value in request.headers.items()}
        self.requests.append(
            {
                "method": request.method,
                "url": request.url,
                "headers": headers,
                "post_data": request.post_data or "",
            }
        )

    def _on_response(self, response) -> None:
        self.responses.append({"url": response.url, "status": response.status})

    async def assert_clean(self, page, scenario: str) -> None:
        check(not self.errors, f"{scenario} browser errors: {'; '.join(self.errors)}")
        html = await page.content()
        assert_token_absent(html, self.token, scenario + " document")
        browser_state = await page.evaluate(
            """() => ({
                href: window.location.href,
                cookie: document.cookie,
                localStorageValues: Object.values(localStorage),
                sessionStorageValues: Object.values(sessionStorage),
                inlineScripts: document.querySelectorAll('script:not([src])').length,
                inlineStyles: document.querySelectorAll('style').length,
                externalResources: document.querySelectorAll('[src^="http"], [href^="http"]').length,
                frames: document.querySelectorAll('iframe, object, embed').length,
                unsafeForms: Array.from(document.forms).filter(
                    (form) => ((form.getAttribute('method') || 'get').toLowerCase() !== 'get')
                ).length,
                writeControls: Array.from(document.querySelectorAll('button, a, input')).filter((element) => {
                    const text = ((element.innerText || element.value || element.getAttribute('aria-label') || '')).toLowerCase();
                    return /delete|remove|save|apply config|mutate|terminate lease/.test(text);
                }).length,
            })"""
        )
        for key, value in browser_state.items():
            assert_token_absent(str(value), self.token, f"{scenario} browser {key}")
        check(browser_state["inlineScripts"] == 0, f"{scenario} has inline scripts")
        check(browser_state["inlineStyles"] == 0, f"{scenario} has inline styles")
        check(browser_state["externalResources"] == 0, f"{scenario} references an external resource")
        check(browser_state["frames"] == 0, f"{scenario} contains frames or embedded objects")
        check(browser_state["unsafeForms"] == 0, f"{scenario} contains a non-GET form")
        check(browser_state["writeControls"] == 0, f"{scenario} contains a write-like control")

        asset_status = {}
        for request in self.requests:
            path = urllib.parse.urlsplit(request["url"]).path
            check(
                request["url"].startswith(self.allowed_base + "/") or request["url"] == self.allowed_base,
                f"{scenario} made an external request to {request['url']}",
            )
            confirmation_post = (
                self.allow_confirmation_post
                and request["method"] == "POST"
                and path == "/alerts/confirm"
            )
            session_post = (
                self.allow_session_post
                and request["method"] == "POST"
                and path in ("/session/login", "/session/logout", "/notify/webhook")
            )
            if session_post:
                headers = request["headers"]
                content_type = headers.get("content-type", "")
                check(
                    content_type.startswith("application/x-www-form-urlencoded"),
                    f"{scenario} session POST content type = {content_type!r}",
                )
                form = urllib.parse.parse_qs(request["post_data"], keep_blank_values=True)
                check(
                    set(form) in ({"name", "password", "next"}, {"csrf_token"}, {"csrf_token", "webhook"}, {"code", "webhook"})
                    and all(values and values[0] for values in form.values()),
                    f"{scenario} session POST form fields = {sorted(form)}",
                )
            elif confirmation_post:
                headers = request["headers"]
                content_type = headers.get("content-type", "")
                check(
                    content_type.startswith("application/x-www-form-urlencoded"),
                    f"{scenario} confirmation POST content type = {content_type!r}",
                )
                form = urllib.parse.parse_qs(request["post_data"], keep_blank_values=True)
                check(
                    set(form) == {"action", "csrf_token", "confirmation"}
                    and len(form["csrf_token"]) == 1
                    and form["csrf_token"][0] != ""
                    and form["action"][0] != ""
                    and form["confirmation"] == ["confirm"],
                    f"{scenario} confirmation POST form is incomplete",
                )
            else:
                check(request["method"] == "GET", f"{scenario} made non-GET browser request {request['method']} {path}")
            headers = request["headers"]
            if self.allow_basic_auth:
                authorization = headers.get("authorization", "")
                if authorization:
                    check(authorization.startswith("Basic "), f"{scenario} sent a non-Basic authorization header")
            else:
                check("authorization" not in headers, f"{scenario} sent an Authorization header")
            for header, value in headers.items():
                assert_token_absent(value, self.token, f"{scenario} request header {header}")
            assert_token_absent(request["post_data"], self.token, f"{scenario} request body")
        for response in self.responses:
            path = urllib.parse.urlsplit(response["url"]).path
            if path in ("/static/app.js", "/static/style.css"):
                asset_status[path] = response["status"]
        check(asset_status.get("/static/app.js") == 200, f"{scenario} did not load app.js successfully")
        check(asset_status.get("/static/style.css") == 200, f"{scenario} did not load style.css successfully")


async def open_page(
    browser,
    base_url: str,
    token: str,
    *,
    viewport: dict,
    color_scheme: str,
    http_credentials: dict | None = None,
):
    context_options = {
        "viewport": viewport,
        "color_scheme": color_scheme,
        "timezone_id": "UTC",
        "locale": "en-US",
        "reduced_motion": "reduce",
    }
    if http_credentials is not None:
        context_options["http_credentials"] = http_credentials
    context = await browser.new_context(**context_options)
    page = await context.new_page()
    monitor = PageMonitor(base_url, token)
    monitor.attach(page)
    return context, page, monitor


async def wait_for_selector_text(page, selector: str, expected: str) -> None:
    await page.wait_for_function(
        """([selector, expected]) => {
            const node = document.querySelector(selector);
            return node !== null && node.textContent.includes(expected);
        }""",
        arg=[selector, expected],
    )


async def wait_for_selector_ready(page, selector: str) -> None:
    await page.wait_for_selector(selector, state="visible")


async def assert_status(page, expected_text: str, expected_class: str | None, scenario: str) -> None:
    if expected_class is None:
        await page.wait_for_function(
            """() => {
                const node = document.querySelector('#page-status');
                return node !== null && node.textContent.trim() === '';
            }"""
        )
        content = await page.locator("#page-status").inner_text()
        check(content.strip() == "", f"{scenario} status is not empty: {content!r}")
        return
    await wait_for_selector_text(page, "#page-status", expected_text)
    content = await page.locator("#page-status").inner_text()
    check(expected_text in content, f"{scenario} status does not contain {expected_text!r}")
    notice = page.locator("#page-status .notice")
    check(await notice.count() == 1, f"{scenario} status has no single notice")
    check(
        await notice.evaluate("(node, className) => node.classList.contains(className)", expected_class),
        f"{scenario} status notice is missing {expected_class}",
    )
    if expected_class == "notice-error":
        check(await notice.get_attribute("role") == "alert", f"{scenario} error notice is missing role=alert")


async def check_page_semantics(
    page,
    page_key: str,
    path: str,
    title: str,
    heading: str,
    scenario: str,
    *,
    requires_table: bool = True,
    active_nav: bool = True,
) -> dict:
    information = await page.evaluate(
        """() => {
            const ids = new Set();
            const duplicateIds = [];
            document.querySelectorAll('[id]').forEach((element) => {
                if (ids.has(element.id)) {
                    duplicateIds.push(element.id);
                }
                ids.add(element.id);
            });
            const controls = Array.from(document.querySelectorAll('input, select, textarea'));
            const unlabeledControls = controls.filter((element) => {
                const hasLabel = element.labels && element.labels.length > 0;
                return !hasLabel && !element.getAttribute('aria-label') && !element.getAttribute('aria-labelledby');
            }).map((element) => element.id || element.tagName);
            const buttons = Array.from(document.querySelectorAll('button')).map((element) => ({
                name: (element.innerText || element.getAttribute('aria-label') || '').trim(),
                type: element.getAttribute('type'),
            }));
            const links = Array.from(document.querySelectorAll('a[href]')).map((element) => ({
                name: (element.innerText || element.getAttribute('aria-label') || '').trim(),
                href: element.getAttribute('href'),
            }));
            const currentLinks = Array.from(document.querySelectorAll('[aria-current="page"]')).map((element) => ({
                href: element.getAttribute('href'),
                text: element.innerText.trim(),
            }));
            const skip = document.querySelector('a.skip-link');
            const status = document.querySelector('#page-status');
            const refresh = document.querySelector('#refresh-button');
            const pageHead = document.querySelector('.page-head');
            return {
                lang: document.documentElement.lang,
                title: document.title,
                h1: Array.from(document.querySelectorAll('h1')).map((element) => element.innerText.trim()),
                skipHref: skip ? skip.getAttribute('href') : null,
                skipName: skip ? skip.innerText.trim() : null,
                mainId: document.querySelector('main') ? document.querySelector('main').id : null,
                navLabel: document.querySelector('nav') ? document.querySelector('nav').getAttribute('aria-label') : null,
                navLinks: document.querySelectorAll('nav a[href]').length,
                headerCount: document.querySelectorAll('body > header').length,
                footerCount: document.querySelectorAll('body > footer').length,
                currentLinks,
                statusRole: status ? status.getAttribute('role') : null,
                statusLive: status ? status.getAttribute('aria-live') : null,
                duplicateIds,
                unlabeledControls,
                buttons,
                links,
                positiveTabindex: Array.from(document.querySelectorAll('[tabindex]')).filter(
                    (element) => Number(element.getAttribute('tabindex')) > 0
                ).length,
                viewport: document.querySelector('meta[name="viewport"]')
                    ? document.querySelector('meta[name="viewport"]').getAttribute('content')
                    : null,
                scrollWidth: Math.max(document.documentElement.scrollWidth, document.body.scrollWidth),
                innerWidth: window.innerWidth,
                bodyBackground: getComputedStyle(document.body).backgroundColor,
                refreshTransition: refresh ? getComputedStyle(refresh).transitionDuration : 'missing',
                pageHeadDirection: pageHead ? getComputedStyle(pageHead).flexDirection : null,
                tableHeaders: Array.from(document.querySelectorAll('table th')).map((element) => element.getAttribute('scope')),
            };
        }"""
    )
    check(information["lang"] == "en", f"{scenario} html lang = {information['lang']!r}")
    check(information["title"] == title + " · Read-only panel", f"{scenario} title = {information['title']!r}")
    check(information["h1"] == [heading], f"{scenario} h1 = {information['h1']!r}")
    check(information["skipHref"] == "#main", f"{scenario} skip link target = {information['skipHref']!r}")
    check(information["skipName"] == "Skip to content", f"{scenario} skip link name is missing")
    check(information["mainId"] == "main", f"{scenario} main target is missing")
    check(information["navLabel"] == "Panel pages", f"{scenario} nav label = {information['navLabel']!r}")
    check(information["navLinks"] == 8, f"{scenario} nav link count = {information['navLinks']}")
    check(information["headerCount"] == 1, f"{scenario} top-level header count = {information['headerCount']}")
    check(information["footerCount"] == 1, f"{scenario} top-level footer count = {information['footerCount']}")
    if active_nav:
        check(
            information["currentLinks"] == [{"href": path, "text": NAV_LABELS[page_key]}],
            f"{scenario} current nav link = {information['currentLinks']!r}",
        )
    else:
        check(
            information["currentLinks"] == [],
            f"{scenario} confirmation page unexpectedly has a current nav link: {information['currentLinks']!r}",
        )
    check(information["statusRole"] == "status", f"{scenario} status role is missing")
    check(information["statusLive"] == "polite", f"{scenario} status live region is missing")
    check(not information["duplicateIds"], f"{scenario} has duplicate IDs: {information['duplicateIds']}")
    check(not information["unlabeledControls"], f"{scenario} has unlabeled controls: {information['unlabeledControls']}")
    for button in information["buttons"]:
        check(button["name"] != "", f"{scenario} button has no accessible name")
        check(button["type"] in ("button", "submit"), f"{scenario} button type = {button['type']!r}")
    for link in information["links"]:
        check(link["name"] != "", f"{scenario} link has no accessible name")
        check(
            link["href"] == "#main" or link["href"].startswith("/"),
            f"{scenario} link href is not local: {link['href']!r}",
        )
    check(information["positiveTabindex"] == 0, f"{scenario} has a positive tabindex")
    check(
        "width=device-width" in (information["viewport"] or ""),
        f"{scenario} viewport meta = {information['viewport']!r}",
    )
    check(
        information["scrollWidth"] <= information["innerWidth"] + 1,
        f"{scenario} horizontal overflow: {information['scrollWidth']} > {information['innerWidth']}",
    )
    for scope in information["tableHeaders"]:
        check(scope == "col", f"{scenario} table header scope = {scope!r}")

    if requires_table and page_key in ("cards", "catalog", "leases", "events", "components", "topology", "operations"):
        check(len(information["tableHeaders"]) > 0, f"{scenario} has no table headers")

    await page.evaluate(
        """() => {
            if (document.activeElement && typeof document.activeElement.blur === 'function') {
                document.activeElement.blur();
            }
        }"""
    )
    await page.keyboard.press("Tab")
    focused = await page.evaluate(
        """() => {
            const element = document.activeElement;
            return {
                className: element && typeof element.className === 'string' ? element.className : '',
                href: element ? element.getAttribute('href') : null,
                text: element ? (element.innerText || '').trim() : '',
            };
        }"""
    )
    check("skip-link" in focused["className"], f"{scenario} first Tab focus is not the skip link: {focused!r}")
    check(focused["href"] == "#main", f"{scenario} focused skip link target = {focused['href']!r}")
    skip_box = await page.locator("a.skip-link").bounding_box()
    check(
        skip_box is not None and skip_box["x"] >= 0 and skip_box["y"] >= 0 and skip_box["width"] > 0 and skip_box["height"] > 0,
        f"{scenario} skip link is not visible when focused",
    )

    client = await page.context.new_cdp_session(page)
    try:
        tree = await client.send("Accessibility.getFullAXTree")
    finally:
        await client.detach()
    nodes = [node for node in tree.get("nodes", []) if not node.get("ignored")]
    role_counts = Counter(node.get("role", {}).get("value") for node in nodes)
    for required_role in ("banner", "navigation", "main", "contentinfo"):
        check(role_counts.get(required_role, 0) >= 1, f"{scenario} accessibility tree lacks role {required_role}")
    for interactive_role in ("button", "link", "checkbox", "combobox", "textbox", "heading"):
        for node in nodes:
            if node.get("role", {}).get("value") == interactive_role:
                check(bool(node.get("name", {}).get("value")), f"{scenario} {interactive_role} has an empty accessible name")
    level_one_headings = []
    for node in nodes:
        if node.get("role", {}).get("value") != "heading":
            continue
        for prop in node.get("properties", []):
            if prop.get("name") == "level" and prop.get("value", {}).get("value") == 1:
                level_one_headings.append(node.get("name", {}).get("value"))
    check(level_one_headings == [heading], f"{scenario} accessibility level-1 headings = {level_one_headings!r}")
    root_areas = [node for node in nodes if node.get("role", {}).get("value") == "RootWebArea"]
    check(len(root_areas) == 1 and title in root_areas[0].get("name", {}).get("value", ""), f"{scenario} missing root web area")
    return information


async def scenario_pages_desktop(browser, stack: PanelStack) -> None:
    context, page, monitor = await open_page(
        browser,
        stack.panel_url,
        stack.reader_token,
        viewport={"width": 1280, "height": 920},
        color_scheme="light",
    )
    try:
        await page.goto(stack.panel_url + "/overview", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#overview-content .kpi-grid")
        await assert_status(page, "Degraded: 1 of 3 cards report stale telemetry", "notice-warning", "desktop overview")
        overview_text = await page.locator("#overview-content").text_content()
        for fragment in ["Admission", "Ready", "Live leases", "Terminal leases", "1 stale", "Degraded signals", "Card capacity summary"]:
            check(fragment in overview_text, f"desktop overview is missing {fragment!r}")
        information = await check_page_semantics(
            page, "overview", "/overview", "Overview", "Overview", "desktop overview"
        )
        check(
            information["bodyBackground"] == "rgb(244, 246, 249)",
            f"desktop light background = {information['bodyBackground']}",
        )

        await page.goto(stack.panel_url + "/leases", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#leases-table table")
        await assert_status(page, "", None, "desktop leases")
        await wait_for_selector_text(page, "#leases-summary", "Showing 3 of 3 leases")
        check(await page.locator("#leases-table tbody tr").count() == 3, "desktop leases does not show three rows")
        await check_page_semantics(page, "leases", "/leases", "Leases", "Leases", "desktop leases")
        active_row = page.locator("#leases-table tbody tr", has_text="demo-pod-active")
        await active_row.locator("button").click()
        await page.locator("#lease-detail").wait_for(state="visible")
        await wait_for_selector_text(page, "#lease-detail-content", "demo-pod-active")
        detail_text = await page.locator("#lease-detail-content").inner_text()
        for fragment in ["Lease ", "Transition history", "Request ID"]:
            check(fragment in detail_text, f"lease detail is missing {fragment!r}")
        await page.locator("#close-detail").click()
        await page.locator("#lease-detail").wait_for(state="hidden")
        await page.select_option("#lease-state-filter", "active")
        await page.locator("#lease-filters button[type=submit]").click()
        await wait_for_selector_text(page, "#leases-summary", "Showing 1 of 3 leases")
        await page.locator("#clear-filters").click()
        await wait_for_selector_text(page, "#leases-summary", "Showing 3 of 3 leases")

        await page.goto(stack.panel_url + "/cards", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#cards-table table")
        await assert_status(page, "", None, "desktop cards")
        cards_text = await page.locator("#cards-table").inner_text()
        check("node-b/card-gpu0" in cards_text, "desktop cards is missing the stale card")
        check("yes" in cards_text and "no" in cards_text, "desktop cards is missing stale flags")
        await wait_for_selector_text(page, "#cards-summary", "3 cards")
        await wait_for_selector_text(page, "#cards-summary", "1 stale")
        await wait_for_selector_text(page, "#cards-summary", "1 with positive gap")
        await check_page_semantics(page, "cards", "/cards", "Cards", "Cards", "desktop cards")

        await page.goto(stack.panel_url + "/catalog", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#catalog-entries table")
        await assert_status(page, "", None, "desktop catalog")
        catalog_text = await page.locator("#catalog-entries").inner_text()
        check("node-a/card-gpu0" in catalog_text and "node-b/card-gpu0" in catalog_text, "desktop catalog missing cards")
        differences_text = await page.locator("#catalog-differences").inner_text()
        check(differences_text != "", "desktop catalog differences section is empty")
        await wait_for_selector_text(page, "#catalog-summary", "3 cards")
        await wait_for_selector_text(page, "#catalog-summary", "1 stale")
        check("stale" in catalog_text, "desktop catalog is missing stale status")
        await check_page_semantics(page, "catalog", "/catalog", "Catalog", "Catalog reconciliation", "desktop catalog")
        await page.fill("#catalog-node-filter", "node-b")
        await page.locator("#catalog-filters button[type=submit]").click()
        await wait_for_selector_text(page, "#catalog-summary", "showing 1 of 1 matched entries")
        filtered_text = await page.locator("#catalog-entries").inner_text()
        check("node-b/card-gpu0" in filtered_text and "node-a/card-gpu0" not in filtered_text, "catalog node filter did not apply")
        await page.locator("#catalog-clear-filters").click()
        await wait_for_selector_text(page, "#catalog-summary", "showing 3 of 3 matched entries")

        await page.goto(stack.panel_url + "/topology", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#topology-zones table")
        await wait_for_selector_ready(page, "#topology-nodes table")
        await assert_status(page, "", None, "desktop topology")
        await wait_for_selector_text(page, "#topology-summary", "2 nodes · 2 zones")
        topology_text = await page.locator("#topology-zones").inner_text()
        check("zone-a" in topology_text and "zone-b" in topology_text, "desktop topology is missing zones")
        await check_page_semantics(page, "topology", "/topology", "Topology", "Nodes and zones", "desktop topology")

        await page.goto(stack.panel_url + "/components", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#components-table table")
        await assert_status(page, "All configured components are ready.", "notice-ok", "desktop components")
        await wait_for_selector_text(page, "#components-summary", "1 of 1 components ready")
        components_text = await page.locator("#components-table").inner_text()
        check("admission" in components_text and "ready" in components_text, "desktop components missing admission")
        await check_page_semantics(page, "components", "/components", "Components", "Components", "desktop components")

        await page.goto(stack.panel_url + "/events", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#events-table table")
        await assert_status(page, "", None, "desktop events")
        await wait_for_selector_text(page, "#events-page-info", "Showing")
        check(await page.locator("#events-table tbody tr").count() >= 3, "desktop events has fewer than three rows")
        await check_page_semantics(page, "events", "/events", "Events / Audit", "Events / Audit", "desktop events")

        await page.goto(stack.panel_url + "/operations", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#operations-table table")
        await assert_status(page, "", None, "desktop operations")
        await wait_for_selector_text(page, "#operations-page-info", "Showing")
        check(await page.locator("#operations-table tbody tr").count() >= 3, "desktop operations has fewer than three rows")
        await page.locator("#operations-table tbody tr").first.locator("button").click()
        await page.locator("#operation-detail").wait_for(state="visible")
        await wait_for_selector_text(page, "#operation-detail-content", "Operation ")
        await page.locator("#close-operation-detail").click()
        await page.locator("#operation-detail").wait_for(state="hidden")
        await check_page_semantics(page, "operations", "/operations", "Operations", "Operations", "desktop operations")
        await monitor.assert_clean(page, "desktop pages")
    finally:
        await context.close()
    print("panel-browser-check: desktop pages passed")


async def scenario_pages_mobile(browser, stack: PanelStack) -> None:
    context, page, monitor = await open_page(
        browser,
        stack.panel_url,
        stack.reader_token,
        viewport={"width": 390, "height": 844},
        color_scheme="dark",
    )
    try:
        selectors = {
            "overview": "#overview-content .kpi-grid",
            "leases": "#leases-table table",
            "cards": "#cards-table table",
            "catalog": "#catalog-entries table",
            "topology": "#topology-zones table",
            "components": "#components-table table",
            "events": "#events-table table",
            "operations": "#operations-table table",
        }
        for page_key, path, title, heading in PAGES:
            await page.goto(stack.panel_url + path, wait_until="domcontentloaded")
            await wait_for_selector_ready(page, selectors[page_key])
            information = await check_page_semantics(page, page_key, path, title, heading, "mobile " + page_key)
            check(
                information["bodyBackground"] == "rgb(14, 19, 26)",
                f"mobile dark background = {information['bodyBackground']}",
            )
            check(information["pageHeadDirection"] == "column", f"mobile {page_key} page header did not stack")
            check(
                all(part.strip() == "0s" for part in information["refreshTransition"].split(",")),
                f"mobile {page_key} reduced motion transition = {information['refreshTransition']}",
            )
            nav_visible = await page.locator("nav.site-nav a").evaluate_all(
                "(links) => links.every((link) => link.getBoundingClientRect().width > 0)"
            )
            check(nav_visible, f"mobile {page_key} nav links are not all visible")
            check(
                await page.locator("#refresh-button").is_visible(),
                f"mobile {page_key} refresh button is not visible",
            )
        await monitor.assert_clean(page, "mobile pages")
    finally:
        await context.close()
    print("panel-browser-check: mobile pages passed")


async def mock_json_route(page, pattern: str, status: int, payload: dict) -> None:
    async def handler(route) -> None:
        await route.fulfill(
            status=status,
            headers={
                "Content-Type": "application/json; charset=utf-8",
                "Cache-Control": "no-store",
            },
            body=json.dumps(payload),
        )

    await page.route(pattern, handler)


async def scenario_states(browser, stack: PanelStack) -> None:
    empty_cards = {
        "available": True,
        "generated_at_millis": 1000,
        "cards": [],
        "summary": {"total": 0, "nodes": 0, "zones": 0, "stale": 0, "gap_positive": 0, "gap_total_mib": 0, "live_leases": 0},
    }
    degraded_cards = {
        "available": False,
        "state": "unavailable",
        "message": "admission does not expose GET /cards (404 Not Found); this view is not enabled on the configured admission server",
        "generated_at_millis": 1000,
        "cards": None,
        "summary": None,
    }
    empty_catalog = {
        "available": True,
        "generated_at_millis": 1000,
        "entries": [],
        "differences": [],
        "summary": {"total": 0},
    }
    empty_leases = {
        "leases": [],
        "total": 0,
        "matched": 0,
        "counts": {"total": 0, "live": 0, "terminal": 0, "pending": 0, "active": 0, "released": 0, "expired": 0, "failed": 0},
        "filters": {"state": "", "card": "", "node": ""},
    }
    empty_events = {
        "available": True,
        "generated_at_millis": 1000,
        "events": [],
        "limit": 50,
        "offset": 0,
        "has_more": False,
    }
    empty_components = {"components": [], "total": 0, "ready": 0, "all_ready": False, "generated_at_millis": 1000}
    degraded_components = {
        "components": [
            {"name": "admission", "ready": False, "status_code": 503, "latency_millis": 12, "error": "probe failed"}
        ],
        "total": 1,
        "ready": 0,
        "all_ready": False,
        "generated_at_millis": 1000,
    }
    degraded_overview = {
        "generated_at_millis": 1000,
        "degraded": True,
        "degraded_reasons": ["admission is not ready (503 Service Unavailable): synthetic outage"],
        "admission": {"ready": False, "status_code": 503, "detail": "synthetic outage", "epoch": 1, "revision": 1},
        "lease_counts": {"total": 0, "live": 0, "terminal": 0, "pending": 0, "active": 0, "released": 0, "expired": 0, "failed": 0},
        "cards": {"available": False, "state": "unavailable", "message": "admission GET /cards is not enabled"},
    }

    cases = [
        (
            "/cards",
            "**/api/cards",
            200,
            empty_cards,
            "Admission reported no cards.",
            "notice-empty",
            "empty cards",
        ),
        (
            "/cards",
            "**/api/cards",
            200,
            degraded_cards,
            "this view is not enabled",
            "notice-unavailable",
            "degraded cards",
        ),
        (
            "/catalog",
            "**/api/catalog",
            200,
            empty_catalog,
            "Admission reported no catalog entries.",
            "notice-empty",
            "empty catalog",
        ),
        (
            "/leases",
            "**/api/leases*",
            200,
            empty_leases,
            "No leases recorded.",
            "notice-empty",
            "empty leases",
        ),
        (
            "/events",
            "**/api/events*",
            200,
            empty_events,
            "No audit events recorded yet.",
            "notice-empty",
            "empty events",
        ),
        (
            "/components",
            "**/api/components",
            200,
            empty_components,
            "No components are configured.",
            "notice-empty",
            "empty components",
        ),
        (
            "/components",
            "**/api/components",
            200,
            degraded_components,
            "1 component(s) are not ready.",
            "notice-warning",
            "degraded components",
        ),
        (
            "/overview",
            "**/api/overview",
            200,
            degraded_overview,
            "Degraded:",
            "notice-warning",
            "degraded overview",
        ),
    ]
    for path, pattern, status, payload, expected_text, expected_class, label in cases:
        context, page, monitor = await open_page(
            browser,
            stack.panel_url,
            stack.reader_token,
            viewport={"width": 1280, "height": 920},
            color_scheme="light",
        )
        try:
            await mock_json_route(page, pattern, status, payload)
            await page.goto(stack.panel_url + path, wait_until="domcontentloaded")
            await wait_for_selector_text(page, "#page-status", expected_text)
            await assert_status(page, expected_text, expected_class, label)
            if label == "empty events":
                check(await page.locator("#events-prev").is_disabled(), "empty events newer button is enabled")
                check(await page.locator("#events-next").is_disabled(), "empty events older button is enabled")
                check(await page.locator("#events-table table").count() == 0, "empty events rendered a table")
            if label in ("empty cards", "degraded cards", "empty catalog", "empty leases"):
                check(await page.locator("main table").count() == 0, f"{label} rendered a table")
            await monitor.assert_clean(page, label)
        finally:
            await context.close()
    print("panel-browser-check: empty and degraded states passed")

    context, page, monitor = await open_page(
        browser,
        stack.wrong_panel_url,
        stack.reader_token,
        viewport={"width": 1280, "height": 920},
        color_scheme="light",
    )
    try:
        monitor.allow_resource_errors = True
        await page.goto(stack.wrong_panel_url + "/cards", wait_until="domcontentloaded")
        await wait_for_selector_text(page, "#page-status", "Could not load data:")
        await assert_status(page, "admission rejected the panel credential", "notice-error", "unauthorized cards")
        status_text = await page.locator("#page-status").inner_text()
        check("read_only" in status_text, "unauthorized cards status does not explain the read_only caller requirement")
        check(await page.locator("main table").count() == 0, "unauthorized cards rendered a table")
        await check_page_semantics(
            page,
            "cards",
            "/cards",
            "Cards",
            "Cards",
            "unauthorized cards",
            requires_table=False,
        )
        await monitor.assert_clean(page, "unauthorized cards")
    finally:
        await context.close()
    print("panel-browser-check: unauthorized state passed")


async def scenario_stale_responses(browser, stack: PanelStack) -> None:
    stale_card = {
        "id": "node-a/card-stale-response",
        "node": "node-a",
        "zone": "zone-a",
        "uuid": "panel-gpu-stale",
        "pci_address": "0000:01:00.0",
        "form": "timeslice",
        "slice_count": 4,
        "used_slices": 0,
        "memory_mib": 8192,
        "declared_free_mib": 4096,
        "measured_free_mib": 4096,
        "measured_used_mib": 4096,
        "measured_at_millis": 999000,
        "stale": False,
        "declared_source": "allocator",
        "declared_sampled_at_millis": 998000,
        "live_leases": 0,
        "gap_mib": 0,
        "freshness_age_millis": 1000,
    }
    fresh_card = {
        "id": "node-a/card-fresh-response",
        "node": "node-a",
        "zone": "zone-a",
        "uuid": "panel-gpu-fresh",
        "pci_address": "0000:01:00.0",
        "form": "timeslice",
        "slice_count": 4,
        "used_slices": 0,
        "memory_mib": 8192,
        "declared_free_mib": 8192,
        "measured_free_mib": 8192,
        "measured_used_mib": 0,
        "measured_at_millis": 999000,
        "stale": False,
        "declared_source": "allocator",
        "declared_sampled_at_millis": 998000,
        "live_leases": 0,
        "gap_mib": 0,
        "freshness_age_millis": 1000,
    }

    def cards_payload(card: dict) -> dict:
        return {
            "available": True,
            "generated_at_millis": 1000,
            "cards": [card],
            "summary": {
                "total": 1,
                "nodes": 1,
                "zones": 1,
                "stale": 0,
                "gap_positive": 0,
                "gap_total_mib": 0,
                "live_leases": 0,
            },
        }

    context, page, monitor = await open_page(
        browser,
        stack.panel_url,
        stack.reader_token,
        viewport={"width": 1280, "height": 920},
        color_scheme="light",
    )
    try:
        first_request_started = asyncio.Event()
        request_count = 0

        async def cards_handler(route) -> None:
            nonlocal request_count
            request_count += 1
            if request_count == 1:
                first_request_started.set()
                await asyncio.sleep(0.9)
                try:
                    await route.fulfill(
                        status=200,
                        headers={"Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store"},
                        body=json.dumps(cards_payload(stale_card)),
                    )
                except Exception:
                    pass
                return
            await route.fulfill(
                status=200,
                headers={"Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store"},
                body=json.dumps(cards_payload(fresh_card)),
            )

        await page.route("**/api/cards", cards_handler)
        await page.goto(stack.panel_url + "/cards", wait_until="domcontentloaded")
        await asyncio.wait_for(first_request_started.wait(), timeout=5)
        await page.locator("#refresh-button").click()
        await wait_for_selector_text(page, "#cards-table", "node-a/card-fresh-response")
        await asyncio.sleep(1.2)
        cards_text = await page.locator("#cards-table").inner_text()
        check("node-a/card-fresh-response" in cards_text, "newer cards response is not displayed")
        check("node-a/card-stale-response" not in cards_text, "older cards response overwrote the newer response")
        check(request_count >= 2, "refresh did not issue a second cards request")
        await assert_status(page, "", None, "stale cards response")
        await monitor.assert_clean(page, "stale cards response")
    finally:
        await context.close()

    active_id = next(
        lease_id for lease_id, detail in stack.lease_details.items() if detail["lease"]["pod_id"] == "demo-pod-active"
    )
    pending_id = next(
        lease_id for lease_id, detail in stack.lease_details.items() if detail["lease"]["pod_id"] == "demo-pod-pending"
    )
    context, page, monitor = await open_page(
        browser,
        stack.panel_url,
        stack.reader_token,
        viewport={"width": 1280, "height": 920},
        color_scheme="light",
    )
    try:
        detail_started = asyncio.Event()

        async def detail_handler(route) -> None:
            path = urllib.parse.urlsplit(route.request.url).path
            requested_id = urllib.parse.unquote(path.rsplit("/", 1)[-1])
            if requested_id == active_id:
                detail_started.set()
                await asyncio.sleep(0.9)
                try:
                    await route.fulfill(
                        status=200,
                        headers={"Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store"},
                        body=json.dumps(stack.lease_details[active_id]),
                    )
                except Exception:
                    pass
                return
            await route.fulfill(
                status=200,
                headers={"Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store"},
                body=json.dumps(stack.lease_details[pending_id]),
            )

        await page.route("**/api/leases/*", detail_handler)
        await page.goto(stack.panel_url + "/leases", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#leases-table table")
        await page.locator("#leases-table tbody tr", has_text="demo-pod-active").locator("button").click()
        await asyncio.wait_for(detail_started.wait(), timeout=5)
        await page.locator("#leases-table tbody tr", has_text="demo-pod-pending").locator("button").click()
        await wait_for_selector_text(page, "#lease-detail-content", "demo-pod-pending")
        await asyncio.sleep(1.2)
        detail_text = await page.locator("#lease-detail-content").inner_text()
        check("demo-pod-pending" in detail_text, "newer lease detail is not displayed")
        check("demo-pod-active" not in detail_text, "older lease detail overwrote the newer lease detail")
        await monitor.assert_clean(page, "stale lease detail response")
    finally:
        await context.close()
    print("panel-browser-check: stale response checks passed")


async def scenario_rbac_visibility(browser, stack: PanelStack) -> None:
    status, headers, _ = http_request(stack.rbac_panel_url + "/api/operations")
    check(status == 401, f"unauthenticated RBAC operations status = {status}, want 401")
    check(headers.get("www-authenticate", "").startswith("Basic "), "RBAC 401 did not send a Basic challenge")
    for role in ("viewer", "operator", "admin"):
        credentials = stack.rbac_users[role]
        username = credentials["username"]
        password = credentials["password"]
        context, page, monitor = await open_page(
            browser,
            stack.rbac_panel_url,
            stack.reader_token,
            viewport={"width": 1280, "height": 920},
            color_scheme="light",
            http_credentials={"username": username, "password": password},
        )
        monitor.allow_basic_auth = True
        try:
            await page.goto(stack.rbac_panel_url + "/operations", wait_until="domcontentloaded")
            await wait_for_selector_ready(page, "#operations-table table")
            await assert_status(page, "", None, f"rbac {role} operations")
            table_text = await page.locator("#operations-table").inner_text()
            check("cli-operator-1" in table_text, f"rbac {role} cannot see operator operation record")
            content = await page.content()
            check(password not in content, f"rbac {role} document exposed its password")
            assert_token_absent(content, stack.reader_token, f"rbac {role} document")
            basic_header = "Basic " + base64.b64encode(f"{username}:{password}".encode("utf-8")).decode("ascii")
            if role == "admin":
                check("cli-admin-1" in table_text, "rbac admin cannot see admin operation record")
                await page.locator("#operations-table tbody tr", has_text="cli-admin-1").locator("button").click()
                await wait_for_selector_text(page, "#operation-detail-content", "admin log output unique")
                await page.locator("#close-operation-detail").click()
                await page.locator("#operation-detail").wait_for(state="hidden")
            else:
                check("cli-admin-1" not in table_text, f"rbac {role} saw an admin-role operation record")
            if role == "viewer":
                check(await page.locator("#operations-table tbody button").count() == 0, "rbac viewer sees operation detail buttons")
                check("operator log output unique" not in content, "rbac viewer received operation output text")
                events_status, _, _ = http_request(
                    stack.rbac_panel_url + "/api/events", headers={"Authorization": basic_header}
                )
                check(events_status == 403, f"rbac viewer events status = {events_status}, want 403")
                detail_status, _, _ = http_request(
                    stack.rbac_panel_url + "/api/operations/cli-operator-1", headers={"Authorization": basic_header}
                )
                check(detail_status == 403, f"rbac viewer operation detail status = {detail_status}, want 403")
            elif role == "operator":
                await page.locator("#operations-table tbody tr", has_text="cli-operator-1").locator("button").click()
                await wait_for_selector_text(page, "#operation-detail-content", "operator log output unique")
                await page.locator("#close-operation-detail").click()
                await page.locator("#operation-detail").wait_for(state="hidden")
                hidden_status, _, _ = http_request(
                    stack.rbac_panel_url + "/api/operations/cli-admin-1", headers={"Authorization": basic_header}
                )
                check(hidden_status == 404, f"rbac operator hidden admin record status = {hidden_status}, want 404")
            await monitor.assert_clean(page, f"rbac {role} operations")
        finally:
            await context.close()
    access_raw = Path(stack.access_audit_path).read_text(encoding="utf-8")
    access_records = [json.loads(line) for line in access_raw.splitlines() if line.strip()]
    check(len(access_records) >= 6, f"access audit records = {len(access_records)}, want >= 6")
    roles_seen = {record.get("role") for record in access_records}
    check({"viewer", "operator", "admin"} <= roles_seen, f"access audit roles = {roles_seen!r}")
    check(
        any(
            record.get("actor") == "anonymous"
            and record.get("target") == "/api/operations"
            and record.get("status") == "denied"
            for record in access_records
        ),
        "access audit did not record the unauthenticated denial",
    )
    check(
        any(
            record.get("actor") == stack.rbac_users["viewer"]["username"]
            and record.get("target") == "/api/events"
            and record.get("status") == "denied"
            for record in access_records
        ),
        "access audit did not record viewer role denial",
    )
    for record in access_records:
        check(record.get("action") == "panel.access", f"unexpected access audit action {record!r}")
        check(record.get("scope") == "panel-access", f"unexpected access audit scope {record!r}")
        check(record.get("source") == "api", f"unexpected access audit source {record!r}")
    assert_token_absent(access_raw, stack.reader_token, "access audit log")
    for role in ("viewer", "operator", "admin"):
        password = stack.rbac_users[role]["password"]
        check(password not in access_raw, f"access audit log leaked {role} password")
    print("panel-browser-check: RBAC visibility passed")


async def scenario_alert_confirmation(browser, stack: PanelStack) -> None:
    operator = stack.rbac_users["operator"]
    viewer = stack.rbac_users["viewer"]
    operator_credentials = {"username": operator["username"], "password": operator["password"]}
    viewer_credentials = {"username": viewer["username"], "password": viewer["password"]}
    operator_header = {
        "Authorization": "Basic "
        + base64.b64encode(f"{operator['username']}:{operator['password']}".encode("utf-8")).decode("ascii")
    }
    viewer_header = {
        "Authorization": "Basic "
        + base64.b64encode(f"{viewer['username']}:{viewer['password']}".encode("utf-8")).decode("ascii")
    }
    handle = stack.alert_confirmation_handle
    preview_api = stack.rbac_panel_url + "/api/alerts/confirmation?action=" + urllib.parse.quote(handle, safe="")
    confirm_page_url = stack.alert_confirmation_url

    status, headers, body = http_request(preview_api)
    check(status == 401, f"unauthenticated confirmation preview status = {status}, want 401")
    check(headers.get("www-authenticate", "").startswith("Basic "), "unauthenticated preview lacks Basic challenge")
    status, _, body = http_request(preview_api, headers=viewer_header)
    check(status == 403, f"viewer confirmation preview status = {status}, want 403")
    assert_token_absent(body, stack.reader_token, "viewer confirmation preview response")
    check(handle not in body, "viewer confirmation preview leaked the handle")

    # Viewer browser view: the page loads but the preview is rejected by role.
    context, page, monitor = await open_page(
        browser,
        stack.rbac_panel_url,
        stack.reader_token,
        viewport={"width": 1280, "height": 920},
        color_scheme="light",
        http_credentials=viewer_credentials,
    )
    monitor.allow_basic_auth = True
    monitor.allow_resource_errors = True
    try:
        await page.goto(confirm_page_url, wait_until="domcontentloaded")
        await wait_for_selector_text(page, "#page-status", "cannot view this alert confirmation")
        await assert_status(page, "cannot view this alert confirmation", "notice-error", "viewer confirmation page")
        check(not await page.locator("#confirmation-actions").is_visible(), "viewer sees confirmation actions")
        content = await page.content()
        check(handle not in content, "viewer confirmation page rendered the action handle in HTML")
        assert_token_absent(content, stack.reader_token, "viewer confirmation page")
        await monitor.assert_clean(page, "viewer alert confirmation")
    finally:
        await context.close()

    # Mobile operator preview verifies responsive semantics without consuming.
    context, page, monitor = await open_page(
        browser,
        stack.rbac_panel_url,
        stack.reader_token,
        viewport={"width": 390, "height": 844},
        color_scheme="dark",
        http_credentials=operator_credentials,
    )
    monitor.allow_basic_auth = True
    try:
        await page.goto(confirm_page_url, wait_until="domcontentloaded")
        await wait_for_selector_text(page, "#confirmation-template", '"interactive"')
        await wait_for_selector_ready(page, "#confirmation-confirm")
        await assert_status(page, "", None, "mobile confirmation preview")
        await check_page_semantics(
            page,
            "alerts-confirm",
            "/alerts/confirm",
            "Alert confirmation",
            "Alert confirmation",
            "mobile alert confirmation",
            requires_table=False,
            active_nav=False,
        )
        content = await page.content()
        check(handle not in content, "mobile confirmation page rendered the action handle in HTML")
        assert_token_absent(content, stack.reader_token, "mobile confirmation page")
        await monitor.assert_clean(page, "mobile alert confirmation")
    finally:
        await context.close()

    # Desktop operator explicit confirmation and dry-run outbox delivery.
    context, page, monitor = await open_page(
        browser,
        stack.rbac_panel_url,
        stack.reader_token,
        viewport={"width": 1280, "height": 920},
        color_scheme="light",
        http_credentials=operator_credentials,
    )
    monitor.allow_basic_auth = True
    monitor.allow_confirmation_post = True
    try:
        await page.goto(confirm_page_url, wait_until="domcontentloaded")
        await wait_for_selector_text(page, "#confirmation-template", '"interactive"')
        await wait_for_selector_ready(page, "#confirmation-confirm")
        await assert_status(page, "", None, "desktop confirmation preview")
        target_text = await page.locator("#confirmation-target").inner_text()
        for fragment in [
            "alert-browser-confirm-1",
            "stale_telemetry",
            "node-a",
            "node-a/card-gpu0",
            "Browser confirmation alert alert-browser-confirm-1",
        ]:
            check(fragment in target_text, f"confirmation target is missing {fragment!r}")
        template_text = await page.locator("#confirmation-template").inner_text()
        for fragment in [
            '"msg_type": "interactive"',
            "Browser confirmation alert alert-browser-confirm-1",
            "stale_telemetry",
            "docs/operations/runbook.md#stale-card",
        ]:
            check(fragment in template_text, f"confirmation template preview is missing {fragment!r}")
        check(
            "operator" in await page.locator("#confirmation-required-role").inner_text(),
            "confirmation preview did not show the required role",
        )
        check(
            await page.locator("#confirmation-confirm").is_disabled(),
            "confirmation button is enabled before explicit consent",
        )
        content = await page.content()
        check(handle not in content, "desktop confirmation page rendered the action handle in HTML")
        assert_token_absent(content, stack.reader_token, "desktop confirmation page")
        await check_page_semantics(
            page,
            "alerts-confirm",
            "/alerts/confirm",
            "Alert confirmation",
            "Alert confirmation",
            "desktop alert confirmation",
            requires_table=False,
            active_nav=False,
        )

        await page.locator("#confirmation-consent").check()
        check(
            not await page.locator("#confirmation-confirm").is_disabled(),
            "confirmation button stayed disabled after explicit consent",
        )
        await page.locator("#confirmation-confirm").click()
        await wait_for_selector_text(page, "#confirmation-result", "dry-run")
        await wait_for_selector_text(page, "#confirmation-result", "confirmed")
        result_text = await page.locator("#confirmation-result").inner_text()
        for fragment in [
            "alert-browser-confirm-1",
            "dry_run",
            "dry-run sender",
            "Outbox enqueued",
            "yes",
        ]:
            check(fragment in result_text, f"confirmation result is missing {fragment!r}")
        await assert_status(page, "Alert confirmed.", "notice-ok", "desktop alert confirmation result")
        await monitor.assert_clean(page, "desktop alert confirmation")
        posts = [request for request in monitor.requests if request["method"] == "POST"]
        check(
            len(posts) == 1
            and urllib.parse.urlsplit(posts[0]["url"]).path == "/alerts/confirm"
            and "confirmation=confirm" in posts[0]["post_data"]
            and "csrf_token=" in posts[0]["post_data"],
            f"confirmation browser POSTs = {posts!r}",
        )
    finally:
        await context.close()

    confirmation_raw = Path(stack.alert_confirmation_path).read_text(encoding="utf-8")
    confirmations = json.loads(confirmation_raw)
    records = [record for record in confirmations.get("records", []) if record["alert"]["id"] == "alert-browser-confirm-1"]
    check(len(records) == 1, "confirmation store does not contain the confirmed alert")
    record = records[0]
    check(
        record["status"] == "confirmed"
        and record.get("confirmed_by") == operator["username"]
        and record.get("outbox_enqueued") is True,
        f"confirmed record = {record!r}",
    )
    check(handle not in confirmation_raw, "confirmation store persisted the raw handle")
    assert_token_absent(confirmation_raw, stack.reader_token, "confirmation store")

    outbox_raw = Path(stack.alert_outbox_path).read_text(encoding="utf-8")
    outbox = json.loads(outbox_raw)
    messages = outbox.get("messages", [])
    check(len(messages) == 1, f"outbox messages = {messages!r}")
    message = messages[0]
    check(
        message["kind"] == "feishu_alert"
        and message["state"] == "dry_run"
        and "Browser confirmation alert alert-browser-confirm-1" in message["body"],
        f"outbox message = {message!r}",
    )
    check(handle not in outbox_raw, "outbox persisted the raw confirmation handle")
    assert_token_absent(outbox_raw, stack.reader_token, "outbox")

    audit_lines = [
        json.loads(line)
        for line in Path(stack.alert_operations_path).read_text(encoding="utf-8").splitlines()
        if line.strip()
    ]
    confirm_audit = [
        entry
        for entry in audit_lines
        if entry.get("scope") == "alert-confirmation"
        and entry.get("action") == "alert.confirm"
        and entry.get("status") == "ok"
        and entry.get("target") == "alert-browser-confirm-1"
    ]
    check(len(confirm_audit) == 1, f"confirmation audit records = {confirm_audit!r}")
    check(
        confirm_audit[0].get("actor") == operator["username"]
        and "outbox_state=dry_run" in "\n".join(confirm_audit[0].get("output", [])),
        f"confirmation audit = {confirm_audit[0]!r}",
    )
    preview_audit = [
        entry
        for entry in audit_lines
        if entry.get("scope") == "alert-confirmation" and entry.get("action") == "alert.preview"
    ]
    check(len(preview_audit) >= 1, "confirmation preview was not audited")
    audit_raw = "\n".join(json.dumps(entry) for entry in audit_lines)
    check(handle not in audit_raw, "operations audit persisted the action handle")
    assert_token_absent(audit_raw, stack.reader_token, "operations audit")

    access_raw = Path(stack.access_audit_path).read_text(encoding="utf-8")
    access_records = [json.loads(line) for line in access_raw.splitlines() if line.strip()]
    check(
        any(
            record.get("actor") == operator["username"]
            and record.get("role") == "operator"
            and record.get("target") == "/alerts/confirm"
            and record.get("status") == "ok"
            for record in access_records
        ),
        "access audit did not record operator confirmation page access",
    )
    check(
        any(
            record.get("actor") == viewer["username"]
            and record.get("role") == "viewer"
            and record.get("target") == "/api/alerts/confirmation"
            and record.get("status") == "denied"
            for record in access_records
        ),
        "access audit did not record viewer denied confirmation preview",
    )
    check(handle not in access_raw, "access audit persisted the action handle")
    check(stack.alert_expired_handle not in access_raw, "access audit persisted the expired action handle")
    assert_token_absent(access_raw, stack.reader_token, "access audit log")
    for role in ("viewer", "operator", "admin"):
        password = stack.rbac_users[role]["password"]
        check(password not in access_raw, f"access audit log leaked {role} password")

    # Replaying the scan URL must show a used-handle error and add no message.
    context, page, monitor = await open_page(
        browser,
        stack.rbac_panel_url,
        stack.reader_token,
        viewport={"width": 1280, "height": 920},
        color_scheme="light",
        http_credentials=operator_credentials,
    )
    monitor.allow_basic_auth = True
    monitor.allow_resource_errors = True
    try:
        await page.goto(confirm_page_url, wait_until="domcontentloaded")
        await wait_for_selector_text(page, "#page-status", "already used")
        await assert_status(page, "already used", "notice-error", "replayed confirmation page")
        check(not await page.locator("#confirmation-actions").is_visible(), "replayed confirmation shows actions")
        content = await page.content()
        check(handle not in content, "replayed confirmation page rendered the handle in HTML")
        assert_token_absent(content, stack.reader_token, "replayed confirmation page")
        await monitor.assert_clean(page, "replayed alert confirmation")
        check(
            len(json.loads(Path(stack.alert_outbox_path).read_text(encoding="utf-8")).get("messages", [])) == 1,
            "replaying a confirmation added an outbox message",
        )
    finally:
        await context.close()

    # Expired handles are rejected at the API and in the confirmation page.
    expired_api = (
        stack.rbac_panel_url
        + "/api/alerts/confirmation?action="
        + urllib.parse.quote(stack.alert_expired_handle, safe="")
    )
    status, _, body = http_request(expired_api, headers=operator_header)
    check(status == 410, f"expired confirmation API status = {status}, want 410")
    check("expired" in body, "expired confirmation API response did not explain expiration")
    check(stack.alert_expired_handle not in body, "expired confirmation API leaked the handle")
    assert_token_absent(body, stack.reader_token, "expired confirmation API response")

    context, page, monitor = await open_page(
        browser,
        stack.rbac_panel_url,
        stack.reader_token,
        viewport={"width": 390, "height": 844},
        color_scheme="dark",
        http_credentials=operator_credentials,
    )
    monitor.allow_basic_auth = True
    monitor.allow_resource_errors = True
    try:
        expired_page = (
            stack.rbac_panel_url
            + "/alerts/confirm?action="
            + urllib.parse.quote(stack.alert_expired_handle, safe="")
        )
        await page.goto(expired_page, wait_until="domcontentloaded")
        await wait_for_selector_text(page, "#page-status", "expired")
        await assert_status(page, "expired", "notice-error", "expired confirmation page")
        check(not await page.locator("#confirmation-actions").is_visible(), "expired confirmation shows actions")
        content = await page.content()
        check(stack.alert_expired_handle not in content, "expired confirmation page rendered the handle")
        assert_token_absent(content, stack.reader_token, "expired confirmation page")
        await monitor.assert_clean(page, "expired alert confirmation")
    finally:
        await context.close()
    print("panel-browser-check: alert confirmation preview, dry-run, replay, expiry, and RBAC passed")


async def scenario_session_binding(browser, stack: PanelStack) -> None:
    """ADR 0044: cookie login, QR binding from a second session, direct rebind, and logout."""
    url = stack.rbac_panel_url
    admin = stack.rbac_users["admin"]
    synthetic_webhook = "https://open.feishu.cn/open-apis/bot/v2/hook/browser-check-synthetic-token"
    status, _, _ = http_request(url + "/api/notify/webhook")
    check(status == 401, f"unauthenticated binding status = {status}, want 401")

    # The desktop: a public login page, a rejected wrong password, then a session.
    context, page, monitor = await open_page(
        browser,
        url,
        stack.reader_token,
        viewport={"width": 1280, "height": 920},
        color_scheme="light",
    )
    monitor.allow_resource_errors = True
    monitor.allow_session_post = True
    try:
        await page.goto(url + "/session/login", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#session-login-form")
        check(await page.locator("#session-logout").count() == 0, "login page shows a logout control")
        print("panel-browser-check: session step 1 login page ready", flush=True)
        await page.fill("#session-login-name", admin["username"])
        await page.fill("#session-login-password", "not-the-password")
        await page.click("#session-login-submit", no_wait_after=True)
        try:
            await wait_for_selector_text(page, "#page-status", "Login failed")
        except Exception:
            diagnostics = await page.evaluate(
                "() => ({status: (document.querySelector('#page-status') || {}).textContent, url: window.location.href, submitDisabled: document.getElementById('session-login-submit').disabled, handler: typeof window.fetch})"
            )
            print(f"panel-browser-check: login diagnostics = {diagnostics}; console = {monitor.errors}", flush=True)
            raise
        check(page.url.endswith("/session/login"), f"rejected login navigated to {page.url}")
        print("panel-browser-check: session step 2 wrong password rejected", flush=True)
        await page.fill("#session-login-password", admin["password"])
        await page.click("#session-login-submit", no_wait_after=True)
        await page.wait_for_url(url + "/overview", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#session-logout")
        print("panel-browser-check: session step 3 logged in", flush=True)
        check(await page.locator('.site-nav a[href="/bind"]').count() == 1, "admin session lacks the Webhook navigation link")
        cookies = await context.cookies()
        session_cookies = [cookie for cookie in cookies if cookie["name"] == "gpu_reconcile_panel_session"]
        check(
            len(session_cookies) == 1 and session_cookies[0]["httpOnly"] and session_cookies[0]["sameSite"] == "Strict",
            f"session cookie attributes = {session_cookies}",
        )

        # The desktop renders a QR whose URL carries only the panel address and a one-time code.
        await page.goto(url + "/bind", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#binding-qr-image svg")
        await wait_for_selector_text(page, "#binding-state", "not bound")
        bind_url = (await page.locator("#binding-url").inner_text()).strip()
        code = bind_url.rsplit("code=", 1)[-1]
        check(bind_url.startswith("https://panel.example/bind?code=") and len(code) == 64, f"bind URL = {bind_url}")

        # The phone: a second session of the same admin user redeems the code.
        phone_context, phone, phone_monitor = await open_page(
            browser,
            url,
            stack.reader_token,
            viewport={"width": 390, "height": 844},
            color_scheme="dark",
        )
        phone_monitor.allow_resource_errors = True
        phone_monitor.allow_session_post = True
        try:
            await phone.goto(url + "/session/login?next=" + urllib.parse.quote("/bind?code=" + code, safe=""), wait_until="domcontentloaded")
            await wait_for_selector_ready(phone, "#session-login-form")
            await phone.fill("#session-login-name", admin["username"])
            await phone.fill("#session-login-password", admin["password"])
            await phone.click("#session-login-submit", no_wait_after=True)
            await phone.wait_for_url(url + "/bind?code=" + code, wait_until="domcontentloaded")
            await wait_for_selector_ready(phone, "#binding-phone-form")
            print("panel-browser-check: session step 4 phone logged in on the bind link", flush=True)
            check(await phone.locator("#binding-qr-image").count() == 0, "phone page shows a desktop QR")
            await phone.fill("#binding-phone-webhook", synthetic_webhook)
            await phone.click("#binding-phone-submit", no_wait_after=True)
            await wait_for_selector_text(phone, "#page-status", "Webhook bound")
            phone_html = await phone.content()
            check("browser-check-synthetic-token" not in phone_html, "phone page echoed the webhook")
            # The same code cannot be used twice; the form is spent, so the
            # replay is a direct POST from the phone session.
            replay_status = await phone.evaluate(
                "([code, webhook]) => fetch('/notify/webhook', {method: 'POST', credentials: 'same-origin', headers: {'Content-Type': 'application/x-www-form-urlencoded; charset=utf-8'}, body: new URLSearchParams({code, webhook}).toString()}).then((response) => response.status)",
                [code, synthetic_webhook],
            )
            check(replay_status == 403, f"replayed binding code status = {replay_status}, want 403")
            await phone_monitor.assert_clean(phone, "phone binding")
            print("panel-browser-check: session step 5 phone bound and replay rejected", flush=True)
        finally:
            await phone_context.close()

        # The desktop notices the phone binding through the status poll.
        await wait_for_selector_text(page, "#page-status", "Webhook bound from the phone")
        await wait_for_selector_text(page, "#binding-state", "bound")
        status = await page.evaluate("() => fetch('/api/notify/webhook', {credentials: 'same-origin'}).then((response) => response.json())")
        check(
            status.get("bound") is True
            and status.get("delivery_active") is True
            and len(status.get("fingerprint", "")) == 8
            and "synthetic" not in json.dumps(status),
            f"binding status = {status}",
        )

        # Direct entry by the desktop session replaces the binding.
        await page.fill("#binding-direct-webhook", synthetic_webhook)
        await page.click("#binding-direct-submit", no_wait_after=True)
        await wait_for_selector_text(page, "#page-status", "Webhook bound.")
        print("panel-browser-check: session step 6 desktop direct rebind", flush=True)
        posted = [request for request in monitor.requests if request["method"] == "POST" and request["url"].endswith("/notify/webhook")]
        check(len(posted) == 1 and set(urllib.parse.parse_qs(posted[0]["post_data"])) == {"csrf_token", "webhook"}, "desktop binding POST is incomplete")

        # Logout revokes the session.
        await page.click("#session-logout", no_wait_after=True)
        await page.wait_for_url(url + "/session/login", wait_until="domcontentloaded")
        await wait_for_selector_ready(page, "#session-login-form")
        probe = await page.evaluate("() => fetch('/api/notify/webhook', {credentials: 'same-origin'}).then((response) => response.status)")
        check(probe == 401, f"revoked session status probe = {probe}, want 401")
        store_text = Path(stack.notify_secret_path).read_text(encoding="utf-8")
        check("browser-check-synthetic-token" not in store_text and '"ciphertext"' in store_text, "notify secret store holds the webhook in clear text")
        await monitor.assert_clean(page, "session binding")
    finally:
        await context.close()
    print("panel-browser-check: session login, QR binding, and logout passed", flush=True)


async def run_browser_checks(browser, stack: PanelStack) -> None:
    await scenario_pages_desktop(browser, stack)
    await scenario_pages_mobile(browser, stack)
    await scenario_states(browser, stack)
    await scenario_stale_responses(browser, stack)
    await scenario_rbac_visibility(browser, stack)
    await scenario_alert_confirmation(browser, stack)
    # The binding scenario installs a real sender for a synthetic webhook, so
    # it runs last: no later confirmation may flush the outbox.
    await scenario_session_binding(browser, stack)


def main() -> int:
    try:
        from playwright.async_api import async_playwright
    except ImportError:
        print(
            "SKIP: Python Playwright is not installed; the panel browser check is optional "
            "and is not a required CI check. Install locally with 'python -m pip install playwright' "
            "and 'python -m playwright install chromium'."
        )
        return 0

    known_token = ""
    try:
        with local_panel_stack() as stack:
            known_token = stack.reader_token
            check_http_surface(stack.panel_url, stack.reader_token, next(iter(stack.lease_details)))

            async def run() -> None:
                async with async_playwright() as playwright:
                    try:
                        browser = await playwright.chromium.launch(headless=True)
                    except Exception as error:
                        message = str(error)
                        if "Executable doesn't exist" in message or "playwright install" in message:
                            raise BrowserUnavailable(
                                "Chromium is not installed for Python Playwright; run "
                                "'python -m playwright install chromium'"
                            ) from error
                        raise
                    try:
                        await run_browser_checks(browser, stack)
                    finally:
                        await browser.close()

            asyncio.run(run())
    except SystemExit:
        raise
    except BrowserUnavailable as error:
        print(f"SKIP: {error}", file=sys.stderr)
        return 0
    except Exception as error:
        message = redact(str(error), known_token)
        print(f"FAIL: {message}", file=sys.stderr)
        return 1

    print("panel-browser-check: all browser checks passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
