#!/usr/bin/env python3
"""Build the CLI, generate deterministic QR files, and decode the PNG output.

This is a local verification helper, not a runtime dependency of the Go tests.
It requires Python OpenCV (cv2) with QRCodeDetectorAruco or QRCodeDetector.
The script uses a temporary directory, never contacts the network, and never
prints an admission token or webhook secret.
"""

from __future__ import annotations

import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import urllib.parse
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


def decode_qr(cv2, image_path: Path, expected: str) -> tuple[bool, str]:
    image = cv2.imread(str(image_path))
    if image is None:
        return False, "image could not be read"
    detectors = []
    if hasattr(cv2, "QRCodeDetectorAruco"):
        detectors.append(("aruco", cv2.QRCodeDetectorAruco()))
    detectors.append(("standard", cv2.QRCodeDetector()))
    for name, detector in detectors:
        for scale in (1, 2):
            candidate = image
            if scale != 1:
                candidate = cv2.resize(image, None, fx=scale, fy=scale, interpolation=cv2.INTER_NEAREST)
            text, _, _ = detector.detectAndDecode(candidate)
            if text == expected:
                return True, f"{name} scale={scale}"
    return False, "no detector decoded the expected confirmation URL"


def main() -> int:
    try:
        import cv2
    except ImportError as error:
        print(f"qr decode check: OpenCV (cv2) is required: {error}", file=sys.stderr)
        return 2
    with tempfile.TemporaryDirectory(prefix="qr-decode-") as raw_dir:
        directory = Path(raw_dir)
        binary = directory / ("gpu-reconcile-scheduler.exe" if os.name == "nt" else "gpu-reconcile-scheduler")
        build_binary(binary)
        alert_path = directory / "alert.json"
        alert_path.write_text(
            json.dumps(
                {
                    "id": "alert-qr-decode",
                    "type": "catalog_conflict",
                    "severity": "warning",
                    "status": "firing",
                    "source": "catalog",
                    "cluster": "local",
                    "node": "node-a",
                    "card_id": "node-a/card-a",
                    "observed_at_millis": 1700000000000,
                    "summary": "Synthetic QR verification alert",
                    "detail": "synthetic verification only",
                }
            ),
            encoding="utf-8",
        )
        cases = [
            ("short", 0),
            ("medium", 180),
            ("long", 260),
        ]
        for name, padding in cases:
            base = "https://panel.example" + (
                "" if padding == 0 else "/" + ("p" * padding)
            )
            confirmations = directory / f"confirmations-{name}.json"
            png_path = directory / f"qr-{name}.png"
            svg_path = directory / f"qr-{name}.svg"
            for output_path in (png_path, svg_path):
                result = subprocess.run(
                    [
                        str(binary),
                        "alerts",
                        "request",
                        "-file",
                        str(alert_path),
                        "-confirmation-file",
                        str(confirmations),
                        "-confirm-base",
                        base,
                        "-qr-out",
                        str(output_path),
                    ],
                    cwd=REPO_ROOT,
                    capture_output=True,
                    text=True,
                    check=False,
                )
                if result.returncode != 0:
                    print(result.stderr.strip(), file=sys.stderr)
                    return 1
                payload = json.loads(result.stdout)
                expected_url = payload["confirmation_url"]
                query = urllib.parse.parse_qs(urllib.parse.urlsplit(expected_url).query)
                if set(query) != {"action"} or query["action"] != [payload["handle"]] or payload["qr_format"] != output_path.suffix[1:]:
                    print(f"{name}: unexpected QR payload metadata: {payload}", file=sys.stderr)
                    return 1
                digest = hashlib.sha256(output_path.read_bytes()).hexdigest()
                if digest != payload["qr_sha256"]:
                    print(f"{name}: qr_sha256 does not match {output_path.name}", file=sys.stderr)
                    return 1
                if output_path.suffix == ".png":
                    ok, detail = decode_qr(cv2, output_path, expected_url)
                    if not ok:
                        print(f"{name}: decode failed: {detail}", file=sys.stderr)
                        return 1
                    print(
                        f"qr decode ok: case={name} version={payload['qr_version']} "
                        f"modules={payload['qr_modules']} mask={payload['qr_mask']} "
                        f"url_bytes={len(expected_url)} detector={detail} sha256={digest[:16]}"
                    )
                else:
                    svg_text = output_path.read_text(encoding="utf-8")
                    for fragment in ("<svg ", 'shape-rendering="crispEdges"', "<path fill=\"#000000\""):
                        if fragment not in svg_text:
                            print(f"{name}: svg missing {fragment!r}", file=sys.stderr)
                            return 1
    print("qr decode check: passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
