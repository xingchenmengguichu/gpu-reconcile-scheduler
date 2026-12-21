#!/usr/bin/env python3
"""Capture operator console screenshots and verify browser behavior.

This is an optional local check. It requires Python Playwright with Chromium
and a Go toolchain to build the local extender binary. It serves the real
console assets from a temporary extender process, mocks the admin JSON
endpoints with deterministic synthetic fixtures, and never prints or stores
the throwaway admin token.
"""

from __future__ import annotations

import argparse
import contextlib
import copy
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
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[1]
DEFAULT_OUTPUT_DIR = REPO_ROOT / "docs" / "assets"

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
}


def fetch(url: str) -> tuple[int, dict[str, str], str]:
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    try:
        with opener.open(url, timeout=5) as response:
            headers = {key.lower(): value for key, value in response.headers.items()}
            return response.status, headers, response.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as error:
        headers = {key.lower(): value for key, value in error.headers.items()}
        return error.code, headers, error.read().decode("utf-8", "replace")


def find_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def find_go_binary() -> str:
    go_binary = os.environ.get("GO") or shutil.which("go")
    if not go_binary:
        raise RuntimeError("Go toolchain not found; set GO or add go to PATH.")
    return go_binary


@contextlib.contextmanager
def local_extender():
    go_binary = find_go_binary()
    token = secrets.token_hex(16)
    with tempfile.TemporaryDirectory(prefix="console-capture-") as temp_dir:
        temp_path = Path(temp_dir)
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
            detail = (build.stderr or build.stdout or "").strip().replace(token, "<token>")
            raise RuntimeError("go build failed: " + detail[-1200:])

        port = find_free_port()
        base_url = f"http://127.0.0.1:{port}"
        server_env = os.environ.copy()
        server_env.pop("EXTENDER_AUTH_TOKEN", None)
        server_env.pop("EXTENDER_ADMIN_INGEST_TOKEN", None)
        server_env["EXTENDER_ADMIN_TOKEN"] = token
        log_path = temp_path / "extender.log"
        log_file = log_path.open("wb")
        process = subprocess.Popen(
            [
                str(binary),
                "extender",
                "-addr=127.0.0.1:0",
                f"-admin-addr=127.0.0.1:{port}",
            ],
            cwd=REPO_ROOT,
            env=server_env,
            stdout=log_file,
            stderr=subprocess.STDOUT,
        )
        try:
            ready = False
            for _ in range(75):
                if process.poll() is not None:
                    break
                try:
                    status, _, _ = fetch(base_url + "/healthz")
                    if status == 200:
                        ready = True
                        break
                except Exception:
                    pass
                time.sleep(0.2)
            if not ready:
                log_file.flush()
                detail = log_path.read_text(encoding="utf-8", errors="replace").replace(token, "<token>")
                raise RuntimeError(f"local extender did not become ready on {base_url}: {detail[-1200:]}")
            yield base_url, token
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=5)
            log_file.close()


def base_config(revision: int = 7) -> dict:
    return {
        "reconcile_enabled": True,
        "margin_mib": 512,
        "max_age_ms": 10000,
        "weights": {"interference": 1, "gap": 1, "packing": 0.5},
        "revision": revision,
    }


def make_overview(config: dict) -> dict:
    return {
        "config": copy.deepcopy(config),
        "revision": config["revision"],
        "process_local": True,
        "persistence": "process-local; resets on restart",
        "health": {"status": "ok"},
        "readiness": {"ready": True, "state": "ready"},
        "telemetry": {
            "configured": True,
            "state": "ok",
            "source": "snapshot",
            "age_ms": 1250,
            "fresh_cards": 6,
            "stale_cards": 1,
        },
        "inventory": {"configured": True, "state": "ok", "pods": 2},
        "topology_policy": {
            "configured": True,
            "endpoints": 8,
            "fragmentation_weight": 2,
            "topology_weight": 1,
        },
        "access": {"role": "admin", "can_write": True},
        "form_policy": "strict",
    }


def base_audit() -> list[dict]:
    return [
        {
            "at_ms": 1765999340000,
            "actor": "admin",
            "revision": 5,
            "fields": ["max_age_ms"],
            "changes": [{"field": "max_age_ms", "old": 5000, "new": 10000}],
        },
        {
            "at_ms": 1765999700000,
            "actor": "admin",
            "revision": 6,
            "fields": ["margin_mib"],
            "changes": [{"field": "margin_mib", "old": 256, "new": 512}],
            "reason": "restore default headroom after synthetic maintenance",
        },
        {
            "at_ms": 1766000000000,
            "actor": "admin",
            "revision": 7,
            "fields": ["weights"],
            "changes": [
                {
                    "field": "weights",
                    "old": {"interference": 1, "gap": 1, "packing": 0.25},
                    "new": {"interference": 1, "gap": 1, "packing": 0.5},
                }
            ],
            "reason": "favor packing for synthetic burst",
        },
    ]


class Scene:
    """Deterministic synthetic admin API state for one browser context."""

    def __init__(self, config=None, overview=None, audit=None):
        self.config = copy.deepcopy(config or base_config())
        self.overview = copy.deepcopy(overview) if overview is not None else make_overview(self.config)
        self.audit = copy.deepcopy(audit) if audit is not None else base_audit()
        self.requests: list[dict] = []
        self.put_requests: list[dict] = []
        self.next_audit_ms = 1766000300000
        self.token = ""

    @staticmethod
    def fulfill_json(route, status: int, payload) -> None:
        route.fulfill(
            status=status,
            headers={
                "Content-Type": "application/json; charset=utf-8",
                "Cache-Control": "no-store",
            },
            body=json.dumps(payload),
        )

    def handle(self, route) -> None:
        request = route.request
        path = urllib.parse.urlsplit(request.url).path
        method = request.method
        headers = {key.lower(): value for key, value in request.headers.items()}
        self.requests.append({"method": method, "path": path})
        if path == "/admin/config" and method == "GET":
            self.fulfill_json(route, 200, self.config)
            return
        if path == "/admin/config" and method == "PUT":
            body = request.post_data_json if request.post_data else {}
            reason = headers.get("x-audit-reason", "")
            self.put_requests.append(
                {
                    "body": copy.deepcopy(body),
                    "reason": reason,
                    "reason_header_present": "x-audit-reason" in headers,
                    "if_match": headers.get("if-match", ""),
                    "auth_ok": headers.get("authorization", "") == "Bearer " + self.token,
                }
            )
            old_config = copy.deepcopy(self.config)
            if isinstance(body, dict):
                for key, value in body.items():
                    if key == "weights" and isinstance(value, dict):
                        self.config["weights"] = copy.deepcopy(value)
                    elif key != "revision":
                        self.config[key] = copy.deepcopy(value)
            self.config["revision"] = int(self.config.get("revision", 0)) + 1
            changes = []
            for field in ["reconcile_enabled", "margin_mib", "max_age_ms", "weights"]:
                if field in body and old_config.get(field) != body[field]:
                    changes.append({"field": field, "old": old_config.get(field), "new": copy.deepcopy(body[field])})
            entry = {
                "at_ms": self.next_audit_ms,
                "actor": "admin",
                "revision": self.config["revision"],
                "fields": [change["field"] for change in changes],
                "changes": changes,
            }
            if reason:
                entry["reason"] = reason
            self.audit.append(entry)
            self.next_audit_ms += 60000
            self.overview["config"] = copy.deepcopy(self.config)
            self.overview["revision"] = self.config["revision"]
            route.fulfill(
                status=200,
                headers={
                    "Content-Type": "application/json; charset=utf-8",
                    "Cache-Control": "no-store",
                    "ETag": f'"{self.config["revision"]}"',
                },
                body=json.dumps(self.config),
            )
            return
        if path == "/admin/overview" and method == "GET":
            self.fulfill_json(route, 200, self.overview)
            return
        if path == "/admin/audit" and method == "GET":
            self.fulfill_json(route, 200, {"entries": self.audit})
            return
        self.fulfill_json(route, 404, {"error": "unexpected mock route"})


def assert_static_server(base_url: str, token: str) -> None:
    assets = [
        ("/ui", "text/html"),
        ("/ui/app.js", "javascript"),
        ("/ui/style.css", "text/css"),
    ]
    html = ""
    for path, content_type in assets:
        status, headers, body = fetch(base_url + path)
        assert status == 200, f"GET {path} status = {status}"
        assert content_type in headers.get("content-type", ""), f"unexpected content type for {path}"
        assert token not in body, f"{path} reflected the admin token"
        csp = headers.get("content-security-policy", "")
        for directive in CSP_REQUIRED:
            assert directive in csp, f"CSP for {path} is missing {directive}"
        for header, expected in SECURITY_HEADERS.items():
            assert headers.get(header) == expected, f"{header} for {path} = {headers.get(header)!r}"
        if path == "/ui":
            html = body
    assert 'href="/metrics"' not in html, "console still links to /metrics on the admin listener"
    status, _, _ = fetch(base_url + "/metrics")
    assert status == 404, f"admin listener /metrics status = {status}, want 404"


def new_page(browser, scene: Scene, token: str, *, viewport=None, color_scheme="light"):
    context = browser.new_context(
        viewport=viewport or {"width": 1280, "height": 920},
        color_scheme=color_scheme,
        timezone_id="UTC",
        locale="en-US",
        reduced_motion="reduce",
    )
    page = context.new_page()
    errors: list[str] = []
    all_requests: list[dict] = []
    page.on("pageerror", lambda error: errors.append(str(error)))
    page.on("console", lambda message: errors.append(message.text) if message.type == "error" else None)
    page.on(
        "request",
        lambda request: all_requests.append(
            {"method": request.method, "path": urllib.parse.urlsplit(request.url).path}
        ),
    )
    scene.token = token
    scene.requests.clear()
    scene.put_requests.clear()
    page.route("**/admin/**", scene.handle)
    return context, page, errors, all_requests


def text_of(page, selector: str) -> str:
    return (page.locator(selector).text_content() or "").strip()


def wait_for_text(page, selector: str, expected: str) -> None:
    page.wait_for_function(
        """([selector, expected]) => {
            const element = document.querySelector(selector);
            return Boolean(element) && (element.textContent || "").includes(expected);
        }""",
        arg=[selector, expected],
    )


def connect(page, base_url: str, token: str) -> None:
    page.goto(base_url + "/ui", wait_until="load")
    assert page.locator('a[href="/metrics"]').count() == 0, "console has a /metrics link"
    page.fill("#token", token)
    page.click("#connect")
    wait_for_text(page, "#connection-badge", "Connected")
    wait_for_text(page, "#status", "Connected.")
    wait_for_text(page, "#overview-refreshed", "Updated ")
    assert page.input_value("#token") == "", "token field was not cleared after connect"
    assert token not in page.content(), "console HTML reflected the admin token"


def assert_no_horizontal_overflow(page, label: str) -> None:
    metrics = page.evaluate(
        """() => ({
            documentScroll: document.documentElement.scrollWidth,
            documentClient: document.documentElement.clientWidth,
            bodyScroll: document.body.scrollWidth,
            innerWidth: window.innerWidth
        })"""
    )
    assert metrics["documentScroll"] <= metrics["documentClient"], f"{label}: document overflow {metrics}"
    assert metrics["bodyScroll"] <= metrics["innerWidth"], f"{label}: body overflow {metrics}"


def assert_no_browser_errors(errors: list[str], label: str) -> None:
    assert not errors, f"{label}: browser errors: {errors}"


def assert_common_overview(page) -> None:
    config_text = text_of(page, "#overview-config")
    for part in [
        "Gate on",
        "Margin 512 MiB",
        "Max sample age 10 s",
        "Interference 1 (40%)",
        "Gap 1 (40%)",
        "Packing 0.5 (20%)",
    ]:
        assert part in config_text, f"overview config missing {part!r}: {config_text!r}"
    assert text_of(page, "#overview-health") == "Healthy"
    assert page.locator("#overview-health").get_attribute("data-state") == "online"
    assert text_of(page, "#overview-ready") == "Ready"
    assert page.locator("#overview-ready").get_attribute("data-state") == "online"
    assert text_of(page, "#overview-telemetry-state") == "OK"
    telemetry_text = text_of(page, "#overview-telemetry")
    for part in ["Source: snapshot", "6 fresh / 1 stale", "newest sample age 1.25 s"]:
        assert part in telemetry_text, f"telemetry missing {part!r}: {telemetry_text!r}"
    assert text_of(page, "#overview-inventory-state") == "OK"
    assert "Configured · 2 pod(s)" in text_of(page, "#overview-inventory")
    topology = text_of(page, "#overview-topology")
    for part in ["Configured", "Endpoints: 8", "Fragmentation weight: 2", "Topology weight: 1"]:
        assert part in topology, f"topology missing {part!r}: {topology!r}"


def audit_reason_values(page) -> list[str]:
    rows = page.locator("#audit tr")
    values = []
    for index in range(rows.count()):
        values.append((rows.nth(index).locator("td").nth(3).locator(".cell-value").text_content() or "").strip())
    return values


def wait_for_dialog_click(page, selector: str, accept: bool, expected: str) -> str:
    messages: list[str] = []

    def handle(dialog):
        messages.append(dialog.message)
        if accept:
            dialog.accept()
        else:
            dialog.dismiss()

    page.once("dialog", handle)
    page.click(selector)
    page.wait_for_timeout(200)
    assert messages, f"expected confirmation dialog for {selector}"
    assert expected in messages[0], f"dialog message = {messages[0]!r}, want {expected!r}"
    return messages[0]


def scenario_primary(browser, base_url: str, token: str, output_dir: Path) -> None:
    scene = Scene()
    context, page, errors, requests = new_page(browser, scene, token)
    try:
        connect(page, base_url, token)
        assert_common_overview(page)
        assert text_of(page, "#overview-form-policy") == "Strict"
        assert page.locator("#overview-form-policy-row").is_visible()
        assert text_of(page, "#access-badge") == "Writable · admin"
        assert page.locator("#access-badge").get_attribute("data-state") == "online"
        assert page.locator("#settings-readonly").is_hidden()
        assert page.locator("#margin").is_enabled()
        rows = page.locator("#audit tr")
        assert rows.count() == 3, f"audit rows = {rows.count()}"
        reasons = audit_reason_values(page)
        assert reasons[0] == "favor packing for synthetic burst"
        assert reasons[1] == "restore default headroom after synthetic maintenance"
        assert reasons[2] == "—"
        assert all(request["path"] != "/metrics" for request in requests), "browser requested /metrics"
        assert_no_horizontal_overflow(page, "desktop light")
        assert_no_browser_errors(errors, "desktop light")
        page.screenshot(path=str(output_dir / "console-light.png"), full_page=True)

        dark_scene = Scene()
        dark_context, dark_page, dark_errors, _ = new_page(browser, dark_scene, token, color_scheme="dark")
        try:
            connect(dark_page, base_url, token)
            assert_common_overview(dark_page)
            assert dark_page.evaluate('window.matchMedia("(prefers-color-scheme: dark)").matches') is True
            background = dark_page.evaluate('getComputedStyle(document.body).backgroundColor')
            assert background == "rgb(14, 19, 26)", f"dark background = {background!r}"
            assert_no_horizontal_overflow(dark_page, "desktop dark")
            assert_no_browser_errors(dark_errors, "desktop dark")
            dark_page.screenshot(path=str(output_dir / "console-dark.png"), full_page=True)
        finally:
            dark_context.close()

        mobile_scene = Scene()
        mobile_context, mobile_page, mobile_errors, _ = new_page(
            browser, mobile_scene, token, viewport={"width": 390, "height": 844}
        )
        try:
            connect(mobile_page, base_url, token)
            assert mobile_page.evaluate("window.innerWidth") == 390
            assert (
                mobile_page.evaluate('getComputedStyle(document.querySelector("#audit-card thead")).display')
                == "none"
            )
            assert mobile_page.locator("#audit tr").first.locator(".cell-label").first.is_visible()
            assert_no_horizontal_overflow(mobile_page, "mobile 390x844")
            assert_no_browser_errors(mobile_errors, "mobile 390x844")
            mobile_page.screenshot(path=str(output_dir / "console-mobile.png"), full_page=True)
        finally:
            mobile_context.close()
    finally:
        context.close()


def scenario_audit_reason(browser, base_url: str, token: str) -> None:
    scene = Scene()
    context, page, errors, _ = new_page(browser, scene, token)
    try:
        connect(page, base_url, token)
        scene.requests.clear()
        scene.put_requests.clear()
        page.fill("#margin", "256")
        page.fill("#audit_reason", "  margin rollback for test  ")
        assert page.locator("#dirty").is_visible()
        assert page.locator("#save").is_enabled()
        page.click("#save")
        wait_for_text(page, "#status", "Applied. Revision 8.")
        assert len(scene.put_requests) == 1, f"PUT requests = {scene.put_requests}"
        put = scene.put_requests[0]
        assert put["body"] == {"margin_mib": 256}, f"PUT body = {put['body']}"
        assert put["reason"] == "margin rollback for test", f"reason = {put['reason']!r}"
        assert put["reason_header_present"] is True
        assert put["if_match"] == '"7"', f"If-Match = {put['if_match']!r}"
        assert put["auth_ok"] is True
        assert page.input_value("#audit_reason") == "", "reason was not cleared after apply"
        assert page.locator("#audit tr").count() == 4
        assert audit_reason_values(page)[0] == "margin rollback for test"
        changes = (
            page.locator("#audit tr").first.locator("td").nth(5).locator(".cell-value").text_content() or ""
        )
        for part in ["margin_mib", "512", "256"]:
            assert part in changes, f"changes cell missing {part!r}: {changes!r}"

        page.fill("#max_age", "5000")
        page.click("#save")
        wait_for_text(page, "#status", "Applied. Revision 9.")
        second = scene.put_requests[1]
        assert second["body"] == {"max_age_ms": 5000}, f"second PUT body = {second['body']}"
        assert second["reason_header_present"] is False, "empty reason still sent a header"
        assert second["reason"] == ""

        page.fill("#w_gap", "1.2")
        page.fill("#audit_reason", "r" * 230)
        assert len(page.input_value("#audit_reason")) <= 200
        page.click("#save")
        wait_for_text(page, "#status", "Applied. Revision 10.")
        third = scene.put_requests[2]
        assert third["body"] == {"weights": {"interference": 1, "gap": 1.2, "packing": 0.5}}, (
            f"third PUT body = {third['body']}"
        )
        assert third["reason_header_present"] is True
        assert third["reason"] == "r" * 200, f"bounded reason length = {len(third['reason'])}"
        assert len(audit_reason_values(page)[0]) == 200
        assert_no_horizontal_overflow(page, "audit reason")
        assert_no_browser_errors(errors, "audit reason")
    finally:
        context.close()


def scenario_refresh_status(browser, base_url: str, token: str) -> None:
    scene = Scene()
    context, page, errors, _ = new_page(browser, scene, token)
    try:
        connect(page, base_url, token)
        initial_stamp = text_of(page, "#overview-refreshed")
        assert initial_stamp.startswith("Updated ")
        page.fill("#margin", "777")
        assert page.locator("#dirty").is_visible()
        assert page.locator("#save").is_enabled()
        scene.overview["telemetry"]["fresh_cards"] = 5
        scene.overview["telemetry"]["stale_cards"] = 2
        scene.overview["telemetry"]["age_ms"] = 2500
        scene.audit.append(
            {
                "at_ms": 1766000300000,
                "actor": "admin",
                "revision": 7,
                "fields": ["margin_mib"],
                "changes": [{"field": "margin_mib", "old": 512, "new": 512}],
                "reason": "status refresh test",
            }
        )
        scene.requests.clear()
        dialogs: list[str] = []
        page.on("dialog", lambda dialog: (dialogs.append(dialog.message), dialog.dismiss()))
        time.sleep(1.1)
        page.click("#refresh-status")
        wait_for_text(page, "#status", "Status and audit refreshed at")
        assert dialogs == [], f"refresh status opened a dialog: {dialogs}"
        assert scene.requests == [
            {"method": "GET", "path": "/admin/overview"},
            {"method": "GET", "path": "/admin/audit"},
        ], f"refresh requests = {scene.requests}"
        assert page.input_value("#margin") == "777", "refresh status discarded the dirty edit"
        assert page.locator("#dirty").is_visible(), "refresh status cleared dirty state"
        assert page.locator("#save").is_enabled(), "refresh status disabled Apply"
        assert text_of(page, "#revision") == "Revision 7"
        refreshed_stamp = text_of(page, "#overview-refreshed")
        assert refreshed_stamp.startswith("Updated ")
        assert refreshed_stamp != initial_stamp, "refresh status did not update the timestamp"
        telemetry = text_of(page, "#overview-telemetry")
        assert "5 fresh / 2 stale" in telemetry and "2.5 s" in telemetry, telemetry
        assert audit_reason_values(page)[0] == "status refresh test"
        assert_no_horizontal_overflow(page, "refresh status")
        assert_no_browser_errors(errors, "refresh status")
    finally:
        context.close()


def scenario_dirty_confirmations(browser, base_url: str, token: str) -> None:
    scene = Scene()
    context, page, errors, _ = new_page(browser, scene, token)
    try:
        connect(page, base_url, token)
        page.fill("#margin", "777")
        prevented = page.evaluate(
            """() => {
                const event = new Event("beforeunload", {cancelable: true});
                window.dispatchEvent(event);
                return event.defaultPrevented;
            }"""
        )
        assert prevented is True, "beforeunload was not cancelled while dirty"

        wait_for_dialog_click(page, "#reload", False, "Discard unsaved changes")
        assert page.input_value("#margin") == "777", "cancelled reload discarded edits"
        assert page.locator("#dirty").is_visible()
        wait_for_text(page, "#status", "Reload cancelled. Your edits are kept.")

        scene.requests.clear()
        wait_for_dialog_click(page, "#reload", True, "Discard unsaved changes")
        wait_for_text(page, "#status", "Reloaded. Revision 7.")
        assert page.input_value("#margin") == "512", "reload did not restore the server value"
        assert page.locator("#dirty").is_hidden()
        assert page.locator("#save").is_disabled()
        assert any(
            request["method"] == "GET" and request["path"] == "/admin/config" for request in scene.requests
        ), f"reload did not refetch config: {scene.requests}"

        prevented_clean = page.evaluate(
            """() => {
                const event = new Event("beforeunload", {cancelable: true});
                window.dispatchEvent(event);
                return event.defaultPrevented;
            }"""
        )
        assert prevented_clean is False, "beforeunload stayed cancelled after reload"

        page.fill("#audit_reason", "pending reason")
        assert page.locator("#dirty").is_hidden()
        prevented_reason = page.evaluate(
            """() => {
                const event = new Event("beforeunload", {cancelable: true});
                window.dispatchEvent(event);
                return event.defaultPrevented;
            }"""
        )
        assert prevented_reason is True, "beforeunload ignored a pending audit reason"
        wait_for_dialog_click(page, "#reload", False, "Discard unsaved changes")
        assert page.input_value("#audit_reason") == "pending reason"
        wait_for_text(page, "#status", "Reload cancelled. Your edits are kept.")
        page.fill("#audit_reason", "")
        assert page.locator("#dirty").is_hidden()

        page.fill("#margin", "777")
        assert page.locator("#dirty").is_visible()
        wait_for_dialog_click(page, "#disconnect", False, "Discard unsaved changes")
        assert page.locator("#connection-badge").text_content().strip() == "Connected"
        assert page.input_value("#margin") == "777"
        assert page.locator("#dirty").is_visible()
        wait_for_text(page, "#status", "Disconnect cancelled. Your edits are kept.")

        wait_for_dialog_click(page, "#disconnect", True, "Discard unsaved changes")
        wait_for_text(page, "#status", "Disconnected.")
        assert page.locator("#connection-badge").text_content().strip() == "Not connected"
        assert page.locator("#margin").is_disabled()
        assert page.locator("#dirty").is_hidden()
        assert page.evaluate('sessionStorage.getItem("gpuReconcileAdminToken")') is None
        assert page.input_value("#token") == ""
        assert_no_horizontal_overflow(page, "dirty confirmations")
        assert_no_browser_errors(errors, "dirty confirmations")
    finally:
        context.close()


def scenario_invalid_focus(browser, base_url: str, token: str) -> None:
    scene = Scene()
    context, page, errors, _ = new_page(browser, scene, token)
    try:
        connect(page, base_url, token)
        page.fill("#margin", "-1")
        page.click("#save")
        wait_for_text(page, "#margin-error", "0 or greater")
        assert page.locator("#margin-error").is_visible()
        assert page.locator("#margin").get_attribute("aria-invalid") == "true"
        assert page.evaluate("document.activeElement && document.activeElement.id") == "margin"
        assert "Fix the highlighted fields before applying." in text_of(page, "#status")
        assert page.locator("#status").get_attribute("role") == "status"
        described = page.locator("#margin").get_attribute("aria-describedby") or ""
        assert "margin-error" in described and "margin-help" in described

        page.fill("#margin", "512")
        page.fill("#w_interference", "0")
        page.fill("#w_gap", "0")
        page.fill("#w_packing", "0")
        page.click("#save")
        wait_for_text(page, "#weights-error", "At least one weight must be greater than 0.")
        assert page.locator("#weights-error").is_visible()
        for selector in ["#w_interference", "#w_gap", "#w_packing"]:
            assert page.locator(selector).get_attribute("aria-invalid") == "true"
        assert page.evaluate("document.activeElement && document.activeElement.id") == "w_interference"
        assert_no_horizontal_overflow(page, "invalid focus")
        assert_no_browser_errors(errors, "invalid focus")
    finally:
        context.close()


def scenario_read_only(browser, base_url: str, token: str, output_dir: Path) -> None:
    config = base_config()
    overview = make_overview(config)
    overview["access"] = {"role": "viewer", "can_write": False}
    overview["form_policy"] = "legacy"
    scene = Scene(config=config, overview=overview)
    context, page, errors, _ = new_page(browser, scene, token)
    try:
        connect(page, base_url, token)
        assert "Read-only access: configuration editing is disabled." in text_of(page, "#status")
        assert text_of(page, "#access-badge") == "Read-only · viewer"
        assert page.locator("#access-badge").get_attribute("data-state") == "readonly"
        assert page.locator("#settings-readonly").is_visible()
        assert page.locator("#settings-readonly-note").is_visible()
        assert page.evaluate("document.getElementById('settings-fields').disabled") is True
        assert page.locator("#margin").is_disabled()
        assert page.locator("#audit_reason").is_disabled()
        assert page.locator("#save").is_disabled()
        assert page.locator("#refresh-status").is_enabled()
        assert page.locator("#reload").is_enabled()
        assert text_of(page, "#overview-form-policy") == "Legacy"
        assert page.locator("#overview-form-policy-row").is_visible()
        assert page.locator("#audit tr").count() == 3

        scene.overview["telemetry"]["fresh_cards"] = 4
        scene.audit.append(
            {
                "at_ms": 1766000300000,
                "actor": "admin",
                "revision": 7,
                "fields": ["margin_mib"],
                "changes": [{"field": "margin_mib", "old": 512, "new": 512}],
                "reason": "viewer refresh check",
            }
        )
        scene.requests.clear()
        page.click("#refresh-status")
        wait_for_text(page, "#status", "Status and audit refreshed at")
        assert "read-only" in text_of(page, "#status").lower()
        assert scene.requests == [
            {"method": "GET", "path": "/admin/overview"},
            {"method": "GET", "path": "/admin/audit"},
        ], f"read-only refresh requests = {scene.requests}"
        assert audit_reason_values(page)[0] == "viewer refresh check"
        assert page.evaluate("document.getElementById('settings-fields').disabled") is True
        assert page.locator("#save").is_disabled()
        assert page.input_value("#margin") == "512"
        assert_no_horizontal_overflow(page, "read-only")
        assert_no_browser_errors(errors, "read-only")
        page.screenshot(path=str(output_dir / "console-readonly.png"), full_page=True)
    finally:
        context.close()


def scenario_legacy_without_access(browser, base_url: str, token: str) -> None:
    config = base_config()
    overview = make_overview(config)
    overview.pop("access", None)
    overview.pop("form_policy", None)
    scene = Scene(config=config, overview=overview)
    context, page, errors, _ = new_page(browser, scene, token)
    try:
        connect(page, base_url, token)
        assert page.locator("#access-badge").is_hidden()
        assert page.locator("#settings-readonly").is_hidden()
        assert page.locator("#overview-form-policy-row").is_hidden()
        assert page.locator("#margin").is_enabled()
        assert "Read-only access" not in text_of(page, "#status")
        page.fill("#margin", "256")
        assert page.locator("#dirty").is_visible()
        assert page.locator("#save").is_enabled()
        assert_no_browser_errors(errors, "legacy access")
    finally:
        context.close()


def scenario_degraded_overview(browser, base_url: str, token: str) -> None:
    config = base_config()
    overview = make_overview(config)
    overview.pop("access", None)
    overview.pop("form_policy", None)
    overview.pop("topology_policy", None)
    overview["health"] = {"status": "degraded"}
    overview["readiness"] = {
        "ready": False,
        "state": "not_ready",
        "reason": "no telemetry source configured",
    }
    overview["telemetry"] = {
        "configured": True,
        "state": "error",
        "source": "snapshot",
        "fresh_cards": 0,
        "stale_cards": 0,
        "last_error": "synthetic telemetry snapshot could not be parsed",
    }
    overview["inventory"] = {
        "configured": True,
        "state": "error",
        "pods": 0,
        "last_error": "synthetic inventory file is unreadable",
    }
    scene = Scene(config=config, overview=overview)
    context, page, errors, _ = new_page(browser, scene, token)
    try:
        connect(page, base_url, token)
        assert text_of(page, "#overview-health") == "Degraded"
        assert page.locator("#overview-health").get_attribute("data-state") == "pending"
        assert text_of(page, "#overview-ready") == "Not ready"
        assert page.locator("#overview-ready").get_attribute("data-state") == "error"
        assert text_of(page, "#overview-ready-reason") == "no telemetry source configured"
        assert text_of(page, "#overview-telemetry-state") == "Error"
        assert page.locator("#overview-telemetry-state").get_attribute("data-state") == "error"
        assert page.locator("#overview-telemetry-item").evaluate("el => el.classList.contains('has-error')")
        assert text_of(page, "#overview-telemetry-error") == "synthetic telemetry snapshot could not be parsed"
        assert page.locator("#overview-telemetry-error").is_visible()
        assert page.locator("#overview-telemetry-error").get_attribute("aria-live") == "polite"
        telemetry_dd = page.locator("#overview-telemetry-item dd")
        assert "overview-telemetry-error" in (telemetry_dd.get_attribute("aria-describedby") or "")
        assert text_of(page, "#overview-inventory-state") == "Error"
        assert page.locator("#overview-inventory-state").get_attribute("data-state") == "error"
        assert page.locator("#overview-inventory-item").evaluate("el => el.classList.contains('has-error')")
        assert text_of(page, "#overview-inventory-error") == "synthetic inventory file is unreadable"
        assert page.locator("#overview-inventory-error").is_visible()
        inventory_dd = page.locator("#overview-inventory-item dd")
        assert "overview-inventory-error" in (inventory_dd.get_attribute("aria-describedby") or "")
        assert page.locator("#overview-topology-row").is_hidden()
        assert page.locator("#overview-form-policy-row").is_hidden()
        assert page.locator("#margin").is_enabled()
        assert_no_horizontal_overflow(page, "degraded overview")
        assert_no_browser_errors(errors, "degraded overview")
    finally:
        context.close()


def run_all(browser, base_url: str, token: str, output_dir: Path) -> None:
    scenario_primary(browser, base_url, token, output_dir)
    scenario_audit_reason(browser, base_url, token)
    scenario_refresh_status(browser, base_url, token)
    scenario_dirty_confirmations(browser, base_url, token)
    scenario_invalid_focus(browser, base_url, token)
    scenario_read_only(browser, base_url, token, output_dir)
    scenario_legacy_without_access(browser, base_url, token)
    scenario_degraded_overview(browser, base_url, token)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output-dir", default=str(DEFAULT_OUTPUT_DIR), help="directory for console screenshots")
    args = parser.parse_args()
    output_dir = Path(args.output_dir)
    try:
        from playwright.sync_api import sync_playwright
    except ImportError:
        print(
            "SKIP: Python Playwright is not installed; console screenshot capture is optional "
            "and is not a CI check. Install locally with 'python -m pip install playwright' "
            "and 'python -m playwright install chromium'."
        )
        return 0
    output_dir.mkdir(parents=True, exist_ok=True)
    try:
        with local_extender() as (base_url, token):
            assert_static_server(base_url, token)
            with sync_playwright() as playwright:
                try:
                    browser = playwright.chromium.launch(headless=True)
                except Exception as error:
                    if "Executable doesn't exist" in str(error) or "playwright install" in str(error):
                        print(
                            "SKIP: Chromium is not installed for Python Playwright; run "
                            "'python -m playwright install chromium' to capture screenshots locally."
                        )
                        return 0
                    raise
                try:
                    run_all(browser, base_url, token, output_dir)
                finally:
                    browser.close()
    except Exception as error:
        print(f"FAIL: {error}", file=sys.stderr)
        return 1
    print(f"OK: console browser checks passed; screenshots written to {output_dir}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
