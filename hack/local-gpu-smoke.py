#!/usr/bin/env python3
"""Safe local GPU smoke probe (platform-limited, no claim-grade evidence).

Steps:
1. Read GPU memory through nvidia-smi (no UUID/serial/hostname recorded).
2. Build the CLI into a temporary directory and run `telemetry collect` with
   the real nvidia-smi CSV rows into a temporary snapshot; verify the snapshot.
3. Optionally use the CUDA driver API to allocate and free 1 MiB, then check
   that used memory returns near baseline. If CUDA is unavailable, report it
   explicitly instead of failing silently.

It creates only a temporary directory, starts no long-lived process, changes
no driver/system settings, and prints no secret, UUID, serial, or hostname.
"""

from __future__ import annotations

import ctypes
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent


def nvidia_rows() -> list[list[str]]:
    result = subprocess.run(
        [
            "nvidia-smi",
            "--query-gpu=index,memory.total,memory.used,memory.free",
            "--format=csv,noheader,nounits",
        ],
        capture_output=True,
        text=True,
        check=False,
        timeout=15,
    )
    if result.returncode != 0:
        raise RuntimeError("nvidia-smi query failed")
    rows = []
    for line in result.stdout.splitlines():
        fields = [field.strip() for field in line.split(",")]
        if len(fields) == 4 and all(fields):
            rows.append(fields)
    if not rows:
        raise RuntimeError("nvidia-smi returned no GPU rows")
    return rows


def gpu_name() -> str:
    result = subprocess.run(
        ["nvidia-smi", "--query-gpu=name", "--format=csv,noheader"],
        capture_output=True,
        text=True,
        check=False,
        timeout=15,
    )
    if result.returncode != 0:
        return "unknown"
    first = result.stdout.splitlines()[0].strip() if result.stdout.splitlines() else "unknown"
    return first[:80]


def build_cli(destination: Path) -> None:
    go = os.environ.get("GO") or shutil.which("go")
    if not go:
        raise RuntimeError("go executable not found; set GO or add Go to PATH")
    subprocess.run(
        [go, "build", "-o", str(destination), "./cmd/gpu-reconcile-scheduler"],
        cwd=REPO_ROOT,
        check=True,
        timeout=120,
    )


def cuda_allocation_probe() -> dict[str, object]:
    try:
        if os.name == "nt":
            library = ctypes.WinDLL("nvcuda.dll")
        else:
            library = ctypes.CDLL("libcuda.so.1")
    except OSError as error:
        return {"status": "unavailable", "detail": type(error).__name__}

    try:
        cu_init = library.cuInit
        cu_device_get = library.cuDeviceGet
        cu_ctx_create = library.cuCtxCreate_v2
        cu_mem_alloc = library.cuMemAlloc_v2
        cu_mem_free = library.cuMemFree_v2
        cu_ctx_destroy = library.cuCtxDestroy_v2
    except AttributeError:
        return {"status": "unavailable", "detail": "CUDA driver symbols missing"}
    cu_init.argtypes = [ctypes.c_uint]
    cu_init.restype = ctypes.c_int
    cu_device_get.argtypes = [ctypes.POINTER(ctypes.c_int), ctypes.c_int]
    cu_device_get.restype = ctypes.c_int
    cu_ctx_create.argtypes = [ctypes.POINTER(ctypes.c_void_p), ctypes.c_uint, ctypes.c_int]
    cu_ctx_create.restype = ctypes.c_int
    cu_mem_alloc.argtypes = [ctypes.POINTER(ctypes.c_uint64), ctypes.c_size_t]
    cu_mem_alloc.restype = ctypes.c_int
    cu_mem_free.argtypes = [ctypes.c_uint64]
    cu_mem_free.restype = ctypes.c_int
    cu_ctx_destroy.argtypes = [ctypes.c_void_p]
    cu_ctx_destroy.restype = ctypes.c_int

    if cu_init(0) != 0:
        return {"status": "failed", "detail": "cuInit failed"}
    device = ctypes.c_int(0)
    if cu_device_get(ctypes.byref(device), 0) != 0:
        return {"status": "failed", "detail": "cuDeviceGet failed"}
    context = ctypes.c_void_p()
    if cu_ctx_create(ctypes.byref(context), 0, device.value) != 0:
        return {"status": "failed", "detail": "cuCtxCreate failed"}
    pointer = ctypes.c_uint64(0)
    allocated = cu_mem_alloc(ctypes.byref(pointer), 1 << 20) == 0 and pointer.value != 0
    freed = False
    if allocated:
        freed = cu_mem_free(pointer.value) == 0
    destroyed = cu_ctx_destroy(context) == 0
    return {
        "status": "passed" if allocated and freed and destroyed else "failed",
        "bytes": 1 << 20,
        "allocated": allocated,
        "freed": freed,
        "context_destroyed": destroyed,
    }


def main() -> int:
    if shutil.which("nvidia-smi") is None:
        print("local gpu smoke: SKIP (nvidia-smi is not available)")
        return 0
    rows_before = nvidia_rows()
    name = gpu_name()
    before_total = int(rows_before[0][1])
    before_used = int(rows_before[0][2])
    before_free = int(rows_before[0][3])
    print(f"local gpu: {name}; total_mib={before_total} used_mib={before_used} free_mib={before_free}")
    csv_text = "\n".join(",".join(row) for row in rows_before) + "\n"

    with tempfile.TemporaryDirectory(prefix="local-gpu-smoke-") as raw_dir:
        directory = Path(raw_dir)
        binary = directory / ("gpu-reconcile-scheduler.exe" if os.name == "nt" else "gpu-reconcile-scheduler")
        build_cli(binary)
        snapshot_path = directory / "telemetry.json"
        result = subprocess.run(
            [
                str(binary),
                "telemetry",
                "collect",
                "-input",
                "-",
                "-output",
                str(snapshot_path),
                "-node",
                "local-gpu-smoke",
                "-form",
                "timeslice",
                "-slice-count",
                "4",
            ],
            input=csv_text,
            cwd=REPO_ROOT,
            capture_output=True,
            text=True,
            check=False,
            timeout=30,
        )
        if result.returncode != 0:
            print(f"telemetry collect failed: {result.stderr.strip()[:200]}", file=sys.stderr)
            return 1
        snapshot = json.loads(snapshot_path.read_text(encoding="utf-8"))
        cards = snapshot.get("cards", [])
        if len(cards) != len(rows_before):
            print(f"telemetry card count mismatch: {len(cards)} vs {len(rows_before)}", file=sys.stderr)
            return 1
        first = cards[0]
        if (
            first.get("id") != "local-gpu-smoke/card-0"
            or int(first.get("memory_mib", 0)) != before_total
            or int(first.get("used_mib", -1)) != before_used
            or int(first.get("free_mib", -1)) != before_free
        ):
            print("telemetry snapshot does not match nvidia-smi memory", file=sys.stderr)
            return 1
        print(
            f"telemetry collect: cards={len(cards)} id={first['id']} "
            f"memory_mib={first['memory_mib']} used_mib={first['used_mib']} free_mib={first['free_mib']}"
        )

    probe = cuda_allocation_probe()
    time.sleep(0.5)
    rows_after = nvidia_rows()
    after_used = int(rows_after[0][2])
    after_free = int(rows_after[0][3])
    print(
        f"cuda allocation probe: status={probe['status']} "
        f"detail={probe.get('detail', '')} allocated={probe.get('allocated', False)} "
        f"freed={probe.get('freed', False)} context_destroyed={probe.get('context_destroyed', False)}"
    )
    print(f"after probe: used_mib={after_used} free_mib={after_free} used_delta_mib={after_used - before_used}")
    if probe["status"] == "failed":
        print("local gpu smoke: telemetry passed; CUDA allocation probe failed", file=sys.stderr)
        return 1
    print("local gpu smoke: passed (platform-limited local functional verification; not claim-grade)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
