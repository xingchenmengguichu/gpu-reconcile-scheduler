#!/usr/bin/env python3
"""Executable harness for the single-node real-GPU protocol.

Subcommands:
  plan         print the pre-registered grids and counts
  collect      run the real GPU hidden-occupancy and CUDA allocation phase
  summarize    recompute the collect summary from raw_measurements.csv
  cluster      run the single-node k3s gate and lease phases
  lease        run only the 10 paired lease trials (platform-limited WSL2 check)
  closed-loop  prepare/run the owner-gated native closed-loop deployment phase
  cuda-holder  internal hidden CUDA allocation helper
  cuda-request internal CUDA allocation probe

The harness uses only the Python standard library. It never treats a missing
dependency as a pass: collect and cluster exit nonzero with an explicit error
when a required driver, tool, cluster, or evidence condition is absent.
"""

from __future__ import annotations

import argparse
import base64
import csv
import ctypes
import datetime
import hashlib
import json
import os
import platform
import random
import re
import secrets
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any, Dict, Iterable, List, Optional, Sequence, Tuple

import single_node as protocol


class HarnessError(RuntimeError):
    """An explicit precondition, measurement, or protocol failure."""


OWNER_CALLER_NAME = "owner"
OBSERVER_CALLER_NAME = "observer"
READER_CALLER_NAME = "reader"
ADMISSION_CALLERS_SECRET = "admission-callers"
ADMISSION_CALLERS_KEY = "callers.json"
ADMISSION_CALLERS_MOUNT = "/etc/gpu-reconcile/auth"
PROVENANCE_SCRIPT_FILES: Tuple[str, ...] = (
    "experiments/single-node/harness.py",
    "experiments/single-node/single_node.py",
    "experiments/single-node/env/run_native_linux.sh",
    "experiments/single-node/env/run_wsl_platform_limited.sh",
    "experiments/single-node/env/run_native_closed_loop.sh",
    "experiments/single-node/env/preflight.sh",
    "experiments/k3s-gpu-smoke/run.sh",
)


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _git_output(root: Path, arguments: Sequence[str]) -> Optional[str]:
    try:
        completed = subprocess.run(
            ["git", "-C", str(root)] + list(arguments),
            text=True,
            encoding="utf-8",
            errors="replace",
            capture_output=True,
            timeout=20,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    if completed.returncode != 0:
        return None
    return completed.stdout


def build_provenance(
    root: Optional[Path] = None,
    script_files: Optional[Sequence[str]] = None,
) -> Dict[str, Any]:
    """Return metadata provenance with exact fields git_commit, tracked_tree, scripts."""
    repository = root if root is not None else Path(__file__).resolve().parents[2]
    commit = (_git_output(repository, ["rev-parse", "HEAD"]) or "").strip()
    if not commit:
        commit = "unavailable"
    status = _git_output(
        repository, ["status", "--porcelain", "--untracked-files=all"]
    )
    if status is None or status.strip():
        tracked_tree = "dirty"
    else:
        tracked_tree = "clean"
    if commit == "unavailable":
        tracked_tree = "dirty"
    relative_paths = list(PROVENANCE_SCRIPT_FILES if script_files is None else script_files)
    scripts: Dict[str, str] = {}
    for relative_path in relative_paths:
        normalized = relative_path.replace("\\", "/")
        path = repository / normalized
        scripts[normalized] = sha256_file(path) if path.is_file() else "missing"
    return {
        "git_commit": commit,
        "tracked_tree": tracked_tree,
        "scripts": scripts,
    }


def _git_archive_sha256(repository: Path, commit: str) -> str:
    if not commit or commit == "unavailable":
        return ""
    try:
        completed = subprocess.run(
            ["git", "-C", str(repository), "archive", "--format=tar", commit],
            capture_output=True,
            timeout=60,
        )
    except (OSError, subprocess.SubprocessError):
        return ""
    if completed.returncode != 0 or not completed.stdout:
        return ""
    return hashlib.sha256(completed.stdout).hexdigest()


def build_source_metadata(root: Optional[Path] = None) -> Dict[str, Any]:
    """Return source commit, tree, archive hash, and clean-source status."""
    repository = root if root is not None else Path(__file__).resolve().parents[2]
    commit = (_git_output(repository, ["rev-parse", "HEAD"]) or "").strip()
    tree = (_git_output(repository, ["rev-parse", "HEAD^{tree}"]) or "").strip()
    archive_sha256 = _git_archive_sha256(repository, commit)
    status = _git_output(
        repository, ["status", "--porcelain", "--untracked-files=all"]
    )
    tracked_dirty = False
    untracked: List[str] = []
    if status:
        for line in status.splitlines():
            if line.startswith("?? "):
                untracked.append(line[3:].strip())
            elif line.strip():
                tracked_dirty = True
    clean = bool(
        commit
        and tree
        and archive_sha256
        and status is not None
        and not status.strip()
    )
    return {
        "commit": commit or "unavailable",
        "tree": tree or "unavailable",
        "archive_sha256": archive_sha256 or "unavailable",
        "clean": clean,
        "tracked_dirty": tracked_dirty,
        "untracked": untracked,
        "status_readable": status is not None,
    }


def source_record(state: Dict[str, Any]) -> Dict[str, str]:
    return {
        field: str(state.get(field, "unavailable"))
        for field in protocol.SOURCE_FIELDS
    }


def source_state_error(state: Dict[str, Any]) -> str:
    if not state.get("status_readable"):
        return "cannot inspect source status with git status"
    if state.get("tracked_dirty"):
        return "tracked files are dirty; commit or revert them before a native run"
    if state.get("untracked"):
        return "untracked source files are present; remove or commit them before a native run"
    return protocol.source_record_error(source_record(state))


def approval_record_from_args(args: argparse.Namespace) -> Dict[str, str]:
    return {
        field: str(getattr(args, field, "") or "").strip()
        for field in protocol.APPROVAL_FIELDS
    }


def reviewer_handoff_from_args(args: argparse.Namespace) -> Dict[str, Any]:
    return {
        "reviewer": str(getattr(args, "reviewer", "") or "").strip(),
        "handoff_reference": str(
            getattr(args, "reviewer_handoff_reference", "")
            or getattr(args, "reviewer_handoff", "")
            or ""
        ).strip(),
        "self_attestation": False,
    }


def build_callers_config(
    owner_token: str, observer_token: str, reader_token: Optional[str] = None
) -> Dict[str, Any]:
    """Build the strict -auth-config JSON for named active callers."""
    if not owner_token or not observer_token:
        raise HarnessError("owner and observer tokens are required")
    if owner_token == observer_token:
        raise HarnessError("owner and observer tokens must be distinct")
    callers = [
        {"name": OWNER_CALLER_NAME, "token": owner_token},
        {
            "name": OBSERVER_CALLER_NAME,
            "token": observer_token,
            "evidence_observer": True,
        },
    ]
    if reader_token is not None:
        if not reader_token:
            raise HarnessError("reader token must be non-empty when supplied")
        if reader_token in (owner_token, observer_token):
            raise HarnessError("reader token must be distinct from owner and observer tokens")
        callers.append(
            {"name": READER_CALLER_NAME, "token": reader_token, "read_only": True}
        )
    return {"callers": callers}


def authorization_headers(token: Optional[str]) -> Dict[str, str]:
    if not token:
        return {}
    return {"Authorization": "Bearer %s" % token}


def request_headers(
    token: Optional[str],
    payload: Optional[Dict[str, Any]] = None,
) -> Dict[str, str]:
    headers = authorization_headers(token)
    if payload is not None:
        headers["Content-Type"] = "application/json"
    return headers


def build_reuse_admit_payload(
    pod_name: str,
    card_id: str,
    node: str,
    memory_mib: int,
) -> Tuple[Dict[str, Any], str]:
    """Build the post-release reuse probe with a non-empty active Pod UID."""
    reuse_pod_uid = "%s-reuse-uid" % pod_name
    payload = {
        "pod": {
            "id": "%s-reuse" % pod_name,
            "pod_uid": reuse_pod_uid,
            "slices": 1,
            "memory_mib": memory_mib,
            "deadline_ms": 0,
            "tenant": "experiment",
            "sensitive": False,
        },
        "card_id": card_id,
        "node": node,
        "request_id": "reuse-%s" % pod_name,
    }
    return payload, reuse_pod_uid


def build_terminal_evidence(
    *,
    pod_gone: bool,
    device_released: bool,
    observed_at_millis: int,
    pod_uid: str = "",
    lease_id: str = "",
    card_id: str = "",
    node: str = "",
    observed_by: str = "",
) -> Dict[str, Any]:
    """Build a terminal evidence payload; observed_by is left for the server."""
    if observed_at_millis < 0:
        raise HarnessError("observed_at_millis must be >= 0")
    evidence: Dict[str, Any] = {
        "pod_gone": bool(pod_gone),
        "device_released": bool(device_released),
        "observed_at_millis": int(observed_at_millis),
        "pod_gone_at_millis": int(observed_at_millis),
        "device_released_at_millis": int(observed_at_millis),
    }
    for key, value in (
        ("pod_uid", pod_uid),
        ("lease_id", lease_id),
        ("card_id", card_id),
        ("node", node),
        ("observed_by", observed_by),
    ):
        if value:
            evidence[key] = value
    return evidence


def admission_callers_secret_manifest(namespace: str, config: Dict[str, Any]) -> str:
    """Render the Namespace-local Secret holding callers.json for -auth-config."""
    callers_json = json.dumps(config, indent=2, sort_keys=True)
    indented = "\n".join("    " + line for line in callers_json.splitlines())
    return """apiVersion: v1
kind: Secret
metadata:
  name: %s
  namespace: %s
type: Opaque
stringData:
  %s: |
%s
""" % (ADMISSION_CALLERS_SECRET, namespace, ADMISSION_CALLERS_KEY, indented)


def build_probe_pod_manifest(
    name: str,
    mib: int,
    image: str,
    *,
    extra_args: Sequence[str] = (),
    grace: Optional[int] = None,
    custom_scheduler: bool = True,
    scheduling_gate: Optional[str] = None,
) -> str:
    """Render the CUDA probe Pod manifest, optionally with a Kubernetes scheduling gate."""
    args = ["--mib", str(mib)] + list(extra_args)
    args_lines = "\n".join("            - %s" % json.dumps(item) for item in args)
    grace_line = "      terminationGracePeriodSeconds: %d\n" % grace if grace is not None else ""
    scheduler_line = "      schedulerName: gpu-reconcile-scheduler\n" if custom_scheduler else ""
    gate_line = ""
    if scheduling_gate:
        gate_line = "      schedulingGates:\n        - name: %s\n" % json.dumps(scheduling_gate)
    return """apiVersion: v1
kind: Pod
metadata:
  name: %s
  annotations:
    gpu-reconcile/memory-mib: "%d"
spec:
%s%s%s      restartPolicy: Never
      containers:
        - name: probe
          image: %s
          imagePullPolicy: IfNotPresent
          args:
%s
          resources:
            requests:
              nvidia.com/gpu: "1"
            limits:
              nvidia.com/gpu: "1"
""" % (name, mib, grace_line, scheduler_line, gate_line, image, args_lines)


def release_scheduling_gate_patch() -> str:
    return json.dumps([{"op": "remove", "path": "/spec/schedulingGates"}])


def build_closed_loop_webhook_manifest(namespace: str, ca_bundle: str) -> str:
    """Render the activeLoop webhook Service and MutatingWebhookConfiguration."""
    return """apiVersion: v1
kind: Service
metadata:
  name: lease-gate-controller-webhook
  namespace: %s
  labels:
    app: lease-gate-controller
spec:
  selector:
    app: lease-gate-controller
  ports:
    - name: https
      port: 443
      targetPort: 9443
---
apiVersion: admissionregistration.k8s.io/v1
kind: MutatingWebhookConfiguration
metadata:
  name: gpu-reconcile-lease-gate
webhooks:
  - name: lease-gate-controller.gpu-reconcile.io
    admissionReviewVersions: ["v1"]
    sideEffects: None
    failurePolicy: Fail
    matchPolicy: Equivalent
    reinvocationPolicy: Never
    namespaceSelector:
      matchLabels:
        kubernetes.io/metadata.name: %s
    rules:
      - apiGroups: [""]
        apiVersions: ["v1"]
        operations: ["CREATE"]
        resources: ["pods"]
        scope: Namespaced
    clientConfig:
      service:
        name: lease-gate-controller-webhook
        namespace: %s
        path: /mutate
        port: 443
      caBundle: %s
""" % (namespace, namespace, namespace, ca_bundle)


def build_closed_loop_collector_manifest(
    collector_image: str,
    telemetry_host_path: str,
    declared_source: str = protocol.CLOSED_LOOP_DECLARED_SOURCE,
) -> str:
    """Render the collector sharing the atomic telemetry snapshot volume."""
    if declared_source not in protocol.CLOSED_LOOP_DECLARED_SOURCES:
        raise HarnessError(
            "closed-loop collector declared source %r is not one of %s"
            % (declared_source, ", ".join(protocol.CLOSED_LOOP_DECLARED_SOURCES))
        )
    return """apiVersion: v1
kind: ConfigMap
metadata:
  name: closed-loop-collector
data:
  collect.sh: |
    #!/bin/sh
    set -u
    while true; do
      if nvidia-smi --query-gpu=index,memory.total,memory.used,memory.free,uuid,pci.bus_id \\
        --format=csv,noheader,nounits > /var/lib/gpu/telemetry/gpu.csv 2>/tmp/nvidia-smi.err; then
        if gpu-reconcile-scheduler telemetry collect \\
          -input /var/lib/gpu/telemetry/gpu.csv \\
          -output /var/lib/gpu/telemetry/snapshot.json.tmp \\
          -node "$NODE_NAME" \\
          -form timeslice \\
          -slice-count 4 \\
          -declared-file /var/lib/gpu/telemetry/declared.json \\
          -declared-source "%s"; then
          mv /var/lib/gpu/telemetry/snapshot.json.tmp /var/lib/gpu/telemetry/snapshot.json
        else
          echo "collect failed; retrying on the next interval" >&2
        fi
      else
        cat /tmp/nvidia-smi.err >&2 || true
        echo "nvidia-smi failed; retrying on the next interval" >&2
      fi
      sleep 1
    done
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: closed-loop-collector
  labels:
    app: closed-loop-collector
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: closed-loop-collector
  template:
    metadata:
      labels:
        app: closed-loop-collector
    spec:
      automountServiceAccountToken: false
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: collector
          image: %s
          imagePullPolicy: IfNotPresent
          command: ["/bin/sh", "/scripts/collect.sh"]
          env:
            - name: NODE_NAME
              valueFrom:
                fieldRef:
                  fieldPath: spec.nodeName
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop:
                - ALL
          volumeMounts:
            - name: script
              mountPath: /scripts
              readOnly: true
            - name: tmp
              mountPath: /tmp
            - name: telemetry
              mountPath: /var/lib/gpu/telemetry
      volumes:
        - name: script
          configMap:
            name: closed-loop-collector
            defaultMode: 0555
        - name: tmp
          emptyDir: {}
        - name: telemetry
          hostPath:
            path: %s
            type: Directory
""" % (declared_source, collector_image, telemetry_host_path)


def now_ms() -> int:
    return int(time.time() * 1000)


def timeless_now() -> str:
    return datetime.datetime.now(datetime.timezone.utc).isoformat().replace("+00:00", "Z")


def ensure_dir(path: Path) -> Path:
    path.mkdir(parents=True, exist_ok=True)
    return path


def write_json_file(path: Path, value: Any) -> None:
    path.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n", encoding="utf-8")


def write_csv_file(path: Path, columns: Sequence[str], rows: Iterable[Dict[str, Any]]) -> None:
    with path.open("w", newline="", encoding="utf-8") as handle:
        writer = csv.DictWriter(handle, fieldnames=list(columns), lineterminator="\n")
        writer.writeheader()
        writer.writerows(protocol.csv_rows(columns, rows))


def read_csv_file(path: Path) -> List[Dict[str, str]]:
    with path.open("r", newline="", encoding="utf-8") as handle:
        return list(csv.DictReader(handle))


def run_command(
    command: Sequence[str],
    *,
    input_text: Optional[str] = None,
    env: Optional[Dict[str, str]] = None,
    timeout: Optional[float] = None,
    cwd: Optional[Path] = None,
    check: bool = True,
) -> subprocess.CompletedProcess:
    try:
        completed = subprocess.run(
            list(command),
            input=input_text,
            text=True,
            encoding="utf-8",
            errors="replace",
            capture_output=True,
            timeout=timeout,
            cwd=str(cwd) if cwd is not None else None,
            env=env,
        )
    except FileNotFoundError as error:
        raise HarnessError("missing required tool: %s" % command[0]) from error
    except subprocess.TimeoutExpired as error:
        raise HarnessError("command timed out: %s" % " ".join(command[:3])) from error
    if check and completed.returncode != 0:
        detail = (completed.stderr or completed.stdout or "").strip()
        if len(detail) > 600:
            detail = detail[-600:]
        raise HarnessError(
            "command failed (%d): %s%s"
            % (completed.returncode, " ".join(command[:3]), ": " + detail if detail else "")
        )
    return completed


class CudaDriver:
    LOAD_CANDIDATES = ("libcuda.so.1", "libcuda.so") if os.name != "nt" else ("nvcuda.dll",)

    def __init__(self) -> None:
        self.lib = None
        errors = []
        for candidate in self.LOAD_CANDIDATES:
            try:
                self.lib = ctypes.CDLL(candidate)
                break
            except OSError as error:
                errors.append("%s: %s" % (candidate, error))
        if self.lib is None:
            raise HarnessError("CUDA driver library is unavailable (%s)" % "; ".join(errors))
        self.cuInit = self._symbol(("cuInit",))
        self.cuInit.argtypes = [ctypes.c_uint]
        self.cuInit.restype = ctypes.c_int
        self.cuDeviceGet = self._symbol(("cuDeviceGet",))
        self.cuDeviceGet.argtypes = [ctypes.POINTER(ctypes.c_int), ctypes.c_int]
        self.cuDeviceGet.restype = ctypes.c_int
        self.cuCtxCreate = self._symbol(("cuCtxCreate_v2", "cuCtxCreate"))
        self.cuCtxCreate.argtypes = [ctypes.POINTER(ctypes.c_void_p), ctypes.c_uint, ctypes.c_int]
        self.cuCtxCreate.restype = ctypes.c_int
        self.cuCtxDestroy = self._symbol(("cuCtxDestroy_v2", "cuCtxDestroy"))
        self.cuCtxDestroy.argtypes = [ctypes.c_void_p]
        self.cuCtxDestroy.restype = ctypes.c_int
        self.cuMemAlloc = self._symbol(("cuMemAlloc_v2", "cuMemAlloc"))
        self.cuMemAlloc.argtypes = [ctypes.POINTER(ctypes.c_uint64), ctypes.c_size_t]
        self.cuMemAlloc.restype = ctypes.c_int
        self.cuMemFree = self._symbol(("cuMemFree_v2", "cuMemFree"))
        self.cuMemFree.argtypes = [ctypes.c_uint64]
        self.cuMemFree.restype = ctypes.c_int
        self.cuMemGetInfo = self._symbol(("cuMemGetInfo_v2", "cuMemGetInfo"))
        self.cuMemGetInfo.argtypes = [ctypes.POINTER(ctypes.c_size_t), ctypes.POINTER(ctypes.c_size_t)]
        self.cuMemGetInfo.restype = ctypes.c_int
        self.cuMemsetD8 = self._symbol(("cuMemsetD8_v2", "cuMemsetD8"))
        self.cuMemsetD8.argtypes = [ctypes.c_uint64, ctypes.c_ubyte, ctypes.c_size_t]
        self.cuMemsetD8.restype = ctypes.c_int
        self.cuCtxSynchronize = self._symbol(("cuCtxSynchronize",))
        self.cuCtxSynchronize.argtypes = []
        self.cuCtxSynchronize.restype = ctypes.c_int
        self.cuGetErrorName = None
        for name in ("cuGetErrorName", "cuGetErrorName_v2"):
            try:
                self.cuGetErrorName = getattr(self.lib, name)
                self.cuGetErrorName.argtypes = [ctypes.c_int, ctypes.POINTER(ctypes.c_char_p)]
                self.cuGetErrorName.restype = ctypes.c_int
                break
            except AttributeError:
                continue

    def _symbol(self, names: Sequence[str]):
        for name in names:
            try:
                return getattr(self.lib, name)
            except AttributeError:
                continue
        raise HarnessError("CUDA driver symbol is unavailable: %s" % "/".join(names))

    def error_name(self, code: int) -> str:
        if self.cuGetErrorName is not None:
            name = ctypes.c_char_p()
            try:
                if self.cuGetErrorName(code, ctypes.byref(name)) == 0 and name.value:
                    return name.value.decode("utf-8", "replace")
            except Exception:
                pass
        known = {
            0: "CUDA_SUCCESS",
            1: "CUDA_ERROR_INVALID_VALUE",
            2: "CUDA_ERROR_OUT_OF_MEMORY",
            3: "CUDA_ERROR_NOT_INITIALIZED",
            4: "CUDA_ERROR_DEINITIALIZED",
            100: "CUDA_ERROR_NO_DEVICE",
            101: "CUDA_ERROR_INVALID_DEVICE",
            201: "CUDA_ERROR_INVALID_CONTEXT",
            400: "CUDA_ERROR_INVALID_HANDLE",
            700: "CUDA_ERROR_ILLEGAL_ADDRESS",
            719: "CUDA_ERROR_LAUNCH_FAILED",
        }
        return known.get(code, "CUDA_ERROR_%d" % code)


class CudaContext:
    def __init__(self) -> None:
        self.driver = CudaDriver()
        self.context = ctypes.c_void_p()
        code = self.driver.cuInit(0)
        if code != 0:
            raise HarnessError("cuInit failed: %s" % self.driver.error_name(code))
        device = ctypes.c_int()
        code = self.driver.cuDeviceGet(ctypes.byref(device), 0)
        if code != 0:
            raise HarnessError("cuDeviceGet failed: %s" % self.driver.error_name(code))
        code = self.driver.cuCtxCreate(ctypes.byref(self.context), 0, device)
        if code != 0:
            raise HarnessError("cuCtxCreate failed: %s" % self.driver.error_name(code))

    def close(self) -> None:
        if self.context and self.context.value:
            self.driver.cuCtxDestroy(self.context)
            self.context = ctypes.c_void_p()

    def memory_info_mib(self) -> Tuple[int, int]:
        free = ctypes.c_size_t()
        total = ctypes.c_size_t()
        code = self.driver.cuMemGetInfo(ctypes.byref(free), ctypes.byref(total))
        if code != 0:
            raise HarnessError("cuMemGetInfo failed: %s" % self.driver.error_name(code))
        return int(round(free.value / (1024 * 1024))), int(round(total.value / (1024 * 1024)))

    def allocate_bytes(self, size_bytes: int) -> Tuple[Optional[int], int, str]:
        pointer = ctypes.c_uint64()
        code = self.driver.cuMemAlloc(ctypes.byref(pointer), int(size_bytes))
        if code != 0:
            return None, code, self.driver.error_name(code)
        return int(pointer.value), 0, ""

    def commit_bytes(self, pointer: int, size_bytes: int) -> Tuple[int, str]:
        code = self.driver.cuMemsetD8(
            ctypes.c_uint64(pointer), ctypes.c_ubyte(0x5A), ctypes.c_size_t(int(size_bytes))
        )
        if code != 0:
            return code, self.driver.error_name(code)
        code = self.driver.cuCtxSynchronize()
        if code != 0:
            return code, self.driver.error_name(code)
        return 0, ""

    def free(self, pointer: int) -> None:
        if pointer:
            self.driver.cuMemFree(ctypes.c_uint64(pointer))


def allocate_chunks(
    context: CudaContext,
    mib: int,
    chunk_mib: int = protocol.COLLECT_CHUNK_MIB,
    single: bool = False,
    touch: bool = False,
) -> Tuple[List[int], int, int, str, int, str, int, int]:
    """Allocate mib, optionally touch every page, and return failure details."""
    free_before, total = context.memory_info_mib()
    pointers: List[int] = []
    pointer_sizes: List[int] = []
    allocated_mib = 0
    committed_mib = 0
    failure_stage = ""
    failure_code = 0
    failure_name = ""
    try:
        if single:
            pointer, code, name = context.allocate_bytes(mib * 1024 * 1024)
            if pointer is None:
                return pointers, 0, 0, "allocate", code, name, free_before, total
            pointers.append(pointer)
            pointer_sizes.append(mib * 1024 * 1024)
            allocated_mib = mib
        else:
            remaining = mib
            while remaining > 0:
                take = min(chunk_mib, remaining)
                pointer, code, name = context.allocate_bytes(take * 1024 * 1024)
                if pointer is None:
                    failure_stage, failure_code, failure_name = "allocate", code, name
                    break
                pointers.append(pointer)
                pointer_sizes.append(take * 1024 * 1024)
                allocated_mib += take
                remaining -= take
        if failure_code == 0 and touch:
            for pointer, size in zip(pointers, pointer_sizes):
                code, name = context.commit_bytes(pointer, size)
                if code != 0:
                    failure_stage, failure_code, failure_name = "commit", code, name
                    break
                committed_mib += size // (1024 * 1024)
    except Exception:
        for pointer in reversed(pointers):
            context.free(pointer)
        raise
    return (
        pointers,
        allocated_mib,
        committed_mib,
        failure_stage,
        failure_code,
        failure_name,
        free_before,
        total,
    )

def free_all(context: CudaContext, pointers: Iterable[int]) -> None:
    for pointer in reversed(list(pointers)):
        context.free(pointer)


def command_cuda_holder(args: argparse.Namespace) -> int:
    context = CudaContext()
    pointers: List[int] = []
    try:
        touch = bool(getattr(args, "touch", False))
        pointers, allocated, committed, stage, code, name, free_before, total = allocate_chunks(
            context, args.mib, protocol.COLLECT_CHUNK_MIB, touch=touch
        )
        ready = {
            "requested_mib": args.mib,
            "allocated_mib": allocated,
            "committed_mib": committed,
            "touch_pages": touch,
            "ok": code == 0 and allocated == args.mib and (not touch or committed == args.mib),
            "failure_code": code,
            "failure_name": name,
            "failure_stage": stage,
            "cu_free_mib_before": free_before,
            "cu_total_mib": total,
        }
        ready_path = Path(args.ready_file)
        ready_path.write_text(json.dumps(ready), encoding="utf-8")
        if not ready["ok"]:
            print("cuda-holder: allocation failed: %s" % name, file=sys.stderr)
            return 3
        stopping = False

        def stop_handler(_signum, _frame):
            nonlocal stopping
            stopping = True

        try:
            import signal
            signal.signal(signal.SIGTERM, stop_handler)
            signal.signal(signal.SIGINT, stop_handler)
        except Exception:
            pass
        while not stopping:
            time.sleep(0.1)
        return 0
    finally:
        free_all(context, pointers)
        context.close()


def command_cuda_request(args: argparse.Namespace) -> int:
    result: Dict[str, Any] = {
        "requested_mib": args.mib,
        "allocated_mib": 0,
        "committed_mib": 0,
        "touch_pages": bool(getattr(args, "touch", False)),
        "hold_ms": int(getattr(args, "hold_ms", 0)),
        "ok": False,
        "failure_code": -1,
        "failure_name": "",
        "failure_stage": "",
        "cu_free_mib_before": 0,
        "cu_free_mib_after": 0,
        "cu_total_mib": 0,
    }
    context = None
    pointers: List[int] = []
    try:
        context = CudaContext()
        touch = bool(getattr(args, "touch", False))
        pointers, allocated, committed, stage, code, name, free_before, total = allocate_chunks(
            context, args.mib, protocol.COLLECT_CHUNK_MIB, single=args.single, touch=touch
        )
        free_after, _ = context.memory_info_mib()
        result.update({
            "allocated_mib": allocated,
            "committed_mib": committed,
            "ok": code == 0 and allocated == args.mib and (not touch or committed == args.mib),
            "failure_code": code,
            "failure_name": name,
            "failure_stage": stage,
            "cu_free_mib_before": free_before,
            "cu_free_mib_after": free_after,
            "cu_total_mib": total,
        })
        if result["ok"] and getattr(args, "hold_ms", 0) > 0:
            time.sleep(args.hold_ms / 1000.0)
    except HarnessError as error:
        result["failure_name"] = str(error)[:200]
    finally:
        if context is not None:
            free_all(context, pointers)
            context.close()
    print(json.dumps(result, sort_keys=True))
    return 0 if result["ok"] else 3


def query_gpu() -> Dict[str, Any]:
    completed = run_command(
        [
            "nvidia-smi",
            "--query-gpu=index,name,memory.total,memory.used,memory.free,driver_version",
            "--format=csv,noheader,nounits",
        ],
        check=True,
        timeout=20,
    )
    rows = protocol.parse_nvidia_smi_query(completed.stdout)
    for row in rows:
        if row["index"] == 0:
            return row
    raise HarnessError("nvidia-smi did not report GPU index 0")


def _start_holder(mib: int, work_dir: Path, label: str, touch: bool = False) -> Tuple[subprocess.Popen, int, Dict[str, Any]]:
    ready_path = work_dir / ("%s.ready.json" % label)
    if ready_path.exists():
        ready_path.unlink()
    command = [
        sys.executable,
        str(Path(__file__).resolve()),
        "cuda-holder",
        "--mib",
        str(mib),
        "--ready-file",
        str(ready_path),
    ]
    if touch:
        command.append("--touch")
    process = subprocess.Popen(
        command,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    deadline = time.monotonic() + 45
    while not ready_path.exists():
        if process.poll() is not None:
            stderr = (process.stderr.read() if process.stderr else "").strip()
            raise HarnessError("CUDA holder exited before ready: %s" % stderr[-400:])
        if time.monotonic() > deadline:
            process.kill()
            process.wait()
            raise HarnessError("CUDA holder did not become ready within 45s")
        time.sleep(0.05)
    ready = json.loads(ready_path.read_text(encoding="utf-8"))
    if not ready.get("ok"):
        process.wait(timeout=10)
        raise HarnessError("CUDA holder allocation failed: %s" % ready.get("failure_name", "unknown"))
    return process, now_ms(), ready


def _stop_holder(process: Optional[subprocess.Popen], baseline_used_mib: int, timeout: float = 15.0) -> Tuple[int, bool, int]:
    if process is None:
        return 0, True, baseline_used_mib
    if process.poll() is None:
        process.terminate()
    try:
        process.wait(timeout=10)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=10)
    deadline = time.monotonic() + timeout
    last_used = baseline_used_mib
    while time.monotonic() <= deadline:
        current = query_gpu()
        last_used = current["used_mib"]
        if last_used <= baseline_used_mib + protocol.LEASE_MEMORY_TOLERANCE_MIB:
            return now_ms(), True, last_used
        time.sleep(0.1)
    return 0, False, last_used


def _wait_holder_visible(baseline_used_mib: int, hidden_mib: int, timeout: float = 8.0) -> Dict[str, Any]:
    if hidden_mib <= 0:
        return query_gpu()
    deadline = time.monotonic() + timeout
    while True:
        current = query_gpu()
        if current["used_mib"] >= baseline_used_mib + hidden_mib - 128:
            return current
        if time.monotonic() > deadline:
            raise HarnessError(
                "hidden holder of %d MiB is not visible in nvidia-smi (baseline used %d, now %d)"
                % (hidden_mib, baseline_used_mib, current["used_mib"])
            )
        time.sleep(0.1)


def _run_request(
    mib: int,
    single: bool = False,
    touch: bool = False,
    hold_ms: int = 0,
    timeout: float = 180.0,
) -> Dict[str, Any]:
    command = [
        sys.executable,
        str(Path(__file__).resolve()),
        "cuda-request",
        "--mib",
        str(mib),
    ]
    if single:
        command.append("--single")
    if touch:
        command.append("--touch")
    if hold_ms > 0:
        command.extend(["--hold-ms", str(hold_ms)])
    completed = run_command(command, check=False, timeout=timeout)
    line = ""
    for candidate in reversed((completed.stdout or "").splitlines()):
        if candidate.strip():
            line = candidate.strip()
            break
    if not line:
        detail = (completed.stderr or "").strip()[-400:]
        raise HarnessError("CUDA request produced no result: %s" % detail)
    try:
        result = json.loads(line)
    except json.JSONDecodeError as error:
        raise HarnessError("CUDA request result is not JSON: %r" % line[:200]) from error
    if result.get("failure_code") == -1:
        raise HarnessError("CUDA request could not initialize: %s" % result.get("failure_name", ""))
    return result


def request_failure_stage(result: Dict[str, Any]) -> str:
    if result.get("ok"):
        return ""
    return str(result.get("failure_stage") or "allocate")


def _collect_probe_row(trial_id: str, probe_result: Dict[str, Any], gpu_before: Dict[str, Any]) -> Dict[str, Any]:
    succeeded = bool(probe_result.get("ok"))
    return {
        "trial_id": trial_id,
        "trial_kind": "failure_probe",
        "repeat": "",
        "order": "",
        "h_mib": 0,
        "r_mib": protocol.FAILURE_PROBE_MIB,
        "total_mib": gpu_before["total_mib"],
        "baseline_free_mib": gpu_before["free_mib"],
        "baseline_used_mib": gpu_before["used_mib"],
        "measured_free_mib": gpu_before["free_mib"],
        "measured_used_mib": gpu_before["used_mib"],
        "cu_free_mib": probe_result.get("cu_free_mib_before"),
        "cu_total_mib": probe_result.get("cu_total_mib"),
        "touch_pages": False,
        "actual_alloc_result": "succeeded" if succeeded else "failed",
        "actual_allocated_mib": probe_result.get("allocated_mib", 0),
        "actual_failure_code": probe_result.get("failure_code"),
        "actual_failure_name": probe_result.get("failure_name", ""),
        "failure_stage": request_failure_stage(probe_result),
        "committed_mib": probe_result.get("committed_mib", 0),
        "holder_ready_ms": 0,
        "release_ms": 0,
        "snapshot_ms": now_ms(),
        "allocation_start_ms": 0,
        "allocation_ms": 0,
        "timestamp_ms": now_ms(),
        "notes": "single_allocation_failure_probe",
    }


def require_release_complete(trial_id: str, release_ok: bool) -> None:
    if not release_ok:
        raise HarnessError(
            "device memory for trial %s did not return to baseline after holder release"
            % trial_id
        )


def _collect_trial(
    trial: Dict[str, Any],
    work_dir: Path,
    reserve_mib: int,
    touch: bool = False,
) -> Dict[str, Any]:
    baseline = query_gpu()
    h_mib = int(trial["h_mib"])
    r_mib = int(trial["r_mib"])
    if baseline["free_mib"] - h_mib < reserve_mib:
        raise HarnessError(
            "trial %s needs hidden %d MiB plus reserve %d MiB but only %d MiB is free"
            % (trial["trial_id"], h_mib, reserve_mib, baseline["free_mib"])
        )
    holder = None
    holder_ready_ms = 0
    try:
        if h_mib > 0:
            holder, holder_ready_ms, _ready = _start_holder(
                h_mib, work_dir, "holder-%s" % trial["trial_id"], touch=touch
            )
        snapshot_gpu = _wait_holder_visible(baseline["used_mib"], h_mib)
        snapshot_ms = now_ms()
        allocation_start_ms = now_ms()
        request_result = _run_request(r_mib, touch=touch)
        allocation_ms = now_ms() - allocation_start_ms
        release_ms = 0
        release_ok = True
        if holder is not None:
            release_ms, release_ok, _last_used = _stop_holder(holder, baseline["used_mib"])
            holder = None
        require_release_complete(trial["trial_id"], release_ok)
        succeeded = bool(request_result.get("ok"))
        result = "succeeded" if succeeded else "failed"
        notes = ""
        return {
            "trial_id": trial["trial_id"],
            "trial_kind": "grid",
            "repeat": trial["repeat"],
            "order": trial["order"],
            "h_mib": h_mib,
            "r_mib": r_mib,
            "total_mib": snapshot_gpu["total_mib"],
            "baseline_free_mib": baseline["free_mib"],
            "baseline_used_mib": baseline["used_mib"],
            "measured_free_mib": snapshot_gpu["free_mib"],
            "measured_used_mib": snapshot_gpu["used_mib"],
            "cu_free_mib": request_result.get("cu_free_mib_before"),
            "cu_total_mib": request_result.get("cu_total_mib"),
            "touch_pages": touch,
            "actual_alloc_result": result,
            "actual_allocated_mib": request_result.get("allocated_mib", 0),
            "actual_failure_code": request_result.get("failure_code"),
            "actual_failure_name": request_result.get("failure_name", ""),
            "failure_stage": request_failure_stage(request_result),
            "committed_mib": request_result.get("committed_mib", 0),
            "holder_ready_ms": holder_ready_ms,
            "release_ms": release_ms,
            "snapshot_ms": snapshot_ms,
            "allocation_start_ms": allocation_start_ms,
            "allocation_ms": allocation_ms,
            "timestamp_ms": snapshot_ms,
            "notes": notes,
        }
    finally:
        if holder is not None:
            _stop_holder(holder, baseline["used_mib"])
            try:
                holder.wait(timeout=5)
            except Exception:
                holder.kill()


def _write_collect_outputs(
    output_dir: Path,
    raw_rows: List[Dict[str, Any]],
    metadata: Dict[str, Any],
    margins: Optional[Sequence[int]] = None,
) -> Dict[str, Any]:
    summary = protocol.summarize_collect(raw_rows, margins) if margins is not None else protocol.summarize_collect(raw_rows)
    decisions = protocol.derive_decision_rows(raw_rows, margins) if margins is not None else protocol.derive_decision_rows(raw_rows)
    write_csv_file(output_dir / "raw_measurements.csv", protocol.RAW_COLUMNS, raw_rows)
    write_csv_file(output_dir / "decisions.csv", protocol.DECISION_COLUMNS, decisions)
    write_json_file(output_dir / "summary.json", summary)
    write_json_file(output_dir / "metadata.json", metadata)
    return summary


def _parse_int_list(value: str) -> List[int]:
    values = []
    for part in value.split(","):
        part = part.strip()
        if part:
            values.append(int(part))
    if not values:
        raise argparse.ArgumentTypeError("list must not be empty")
    return values


def platform_details() -> Dict[str, str]:
    release = platform.release()
    proc_version = ""
    try:
        proc_version = Path("/proc/version").read_text(encoding="utf-8", errors="replace").strip()
    except OSError:
        pass
    return {
        "platform_class": protocol.classify_platform(
            sys.platform, release, proc_version, os.environ.get("WSL_DISTRO_NAME", "")
        ),
        "kernel_release": release,
    }


def command_collect(args: argparse.Namespace) -> int:
    output_dir = Path(args.output_dir)
    ensure_dir(output_dir)
    details = platform_details()
    if getattr(args, "require_native_linux", False) and details["platform_class"] != protocol.NATIVE_LINUX:
        raise HarnessError(
            "--require-native-linux requires native Linux; detected %s"
            % details["platform_class"]
        )
    work_dir = Path(tempfile.mkdtemp(prefix="single-node-collect-"))
    hidden = args.hidden_mib if args.hidden_mib is not None else list(protocol.COLLECT_HIDDEN_MIB)
    requests = args.request_mib if args.request_mib is not None else list(protocol.COLLECT_REQUEST_MIB)
    margins = protocol.resolve_collect_margins(args.margins)
    grid = protocol.build_collect_grid(hidden, requests, args.repeats, args.seed)
    metadata: Dict[str, Any] = {
        "schema": "single-node-collect-metadata/v1",
        "kind": "collect",
        "started_at": timeless_now(),
        "output_dir": str(output_dir),
        "python": platform.python_version(),
        "platform": sys.platform,
        "platform_class": details["platform_class"],
        "kernel_release": details["kernel_release"],
        "machine": platform.machine(),
        "grid": {
            "hidden_mib": list(hidden),
            "request_mib": list(requests),
            "margins_mib": list(margins),
            "repeats": args.repeats,
            "seed": args.seed,
            "chunk_mib": protocol.COLLECT_CHUNK_MIB,
            "reserve_mib": args.reserve_mib,
            "failure_probe_mib": protocol.FAILURE_PROBE_MIB,
            "touch_pages": bool(getattr(args, "touch", False)),
            "require_actual_failure": bool(getattr(args, "require_actual_failure", False)),
            "require_native_linux": bool(getattr(args, "require_native_linux", False)),
        },
        "protocol": "v2-touch" if getattr(args, "touch", False) else "v1-allocate-only",
        "expected": protocol.expected_collect_counts(len(grid), margins),
        "provenance": build_provenance(),
        "status": "running",
    }
    rows: List[Dict[str, Any]] = []
    try:
        initial = query_gpu()
        metadata["gpu"] = {
            "name": initial["name"],
            "driver_version": initial["driver_version"],
            "total_mib": initial["total_mib"],
            "baseline_free_mib": initial["free_mib"],
            "baseline_used_mib": initial["used_mib"],
        }
        try:
            protocol.validate_collect_fit(initial["free_mib"], hidden, args.reserve_mib)
        except ValueError as error:
            raise HarnessError(str(error)) from error
        probe_before = _run_request(protocol.FAILURE_PROBE_MIB, single=True)
        rows.append(_collect_probe_row("probe-before", probe_before, initial))
        if probe_before.get("ok") or probe_before.get("failure_code") != 2:
            metadata["status"] = "failed_failure_probe"
            metadata["finished_at"] = timeless_now()
            summary = _write_collect_outputs(output_dir, rows, metadata, margins)
            raise HarnessError(
                "failure probe did not return CUDA_ERROR_OUT_OF_MEMORY: code=%s name=%s"
                % (probe_before.get("failure_code"), probe_before.get("failure_name"))
            )
        print("collect: failure probe returned %s" % probe_before.get("failure_name"), file=sys.stderr)
        for index, trial in enumerate(grid, start=1):
            row = _collect_trial(
                trial,
                work_dir,
                args.reserve_mib,
                touch=bool(getattr(args, "touch", False)),
            )
            rows.append(row)
            print(
                "collect: %d/%d %s h=%d r=%d free=%d result=%s"
                % (
                    index,
                    len(grid),
                    row["trial_id"],
                    row["h_mib"],
                    row["r_mib"],
                    row["measured_free_mib"],
                    row["actual_alloc_result"],
                ),
                file=sys.stderr,
            )
        probe_after = _run_request(protocol.FAILURE_PROBE_MIB, single=True)
        rows.append(_collect_probe_row("probe-after", probe_after, query_gpu()))
        metadata["status"] = "complete"
        metadata["finished_at"] = timeless_now()
        summary = _write_collect_outputs(output_dir, rows, metadata, margins)
        all_holds = all(item["holds"] for item in summary["criteria"])
        actual_failure = bool(summary["validity"]["actual_failure_observed"])
        out_of_memory_failure = bool(
            summary["validity"]["actual_out_of_memory_failure_observed"]
        )
        attributable_failure = bool(
            summary["validity"]["attributable_out_of_memory_failure_observed"]
        )
        print(
            "collect: wrote %s (%d rows, %d decision rows, actual_failure_observed=%s, "
            "out_of_memory_failure_observed=%s, attributable_failure_observed=%s, touch=%s)"
            % (
                output_dir,
                len(rows),
                summary["validity"]["decision_rows"],
                actual_failure,
                out_of_memory_failure,
                attributable_failure,
                summary["validity"]["touch_pages_enabled"],
            ),
            file=sys.stderr,
        )
        if getattr(args, "require_actual_failure", False) and not attributable_failure:
            print(
                "collect: no attributable out-of-memory allocation/commit failure was observed; "
                "platform validity gate failed",
                file=sys.stderr,
            )
            return 4
        return 0 if all_holds and summary["validity"]["failure_probe_oom_observed"] else 3
    except Exception as error:
        metadata["status"] = "error"
        metadata["error"] = str(error)[:400]
        metadata["finished_at"] = timeless_now()
        _write_collect_outputs(output_dir, rows, metadata, margins)
        raise
    finally:
        import shutil
        shutil.rmtree(work_dir, ignore_errors=True)


def command_summarize(args: argparse.Namespace) -> int:
    input_path = Path(args.input)
    try:
        raw_rows = read_csv_file(input_path)
    except FileNotFoundError as error:
        raise HarnessError("raw measurement CSV does not exist: %s" % input_path) from error
    margins = protocol.resolve_collect_margins(args.margins)
    summary = protocol.summarize_collect(raw_rows, margins)
    if args.output:
        write_json_file(Path(args.output), summary)
    if args.decision_csv:
        write_csv_file(
            Path(args.decision_csv),
            protocol.DECISION_COLUMNS,
            protocol.derive_decision_rows(raw_rows, margins),
        )
    print(json.dumps(summary, indent=2, sort_keys=True))
    all_holds = all(item["holds"] for item in summary["criteria"])
    return 0 if all_holds and summary["validity"]["failure_probe_oom_observed"] else 3


def build_lease_grid_metadata() -> Dict[str, Any]:
    """Return the pre-registered lease grid metadata for cluster and lease runs."""
    return {
        "request_mib": protocol.LEASE_REQUEST_MIB,
        "repeats": protocol.LEASE_REPEATS,
        "seed": protocol.LEASE_SEED,
        "idle_after_ms": protocol.LEASE_IDLE_AFTER_MS,
        "poll_interval": protocol.LEASE_POLL_INTERVAL,
        "release_delay_seconds": protocol.LEASE_RELEASE_DELAY_SECONDS,
        "probe_offset_ms": protocol.LEASE_PROBE_OFFSET_MS,
        "termination_grace_seconds": protocol.LEASE_TERMINATION_GRACE_SECONDS,
        "margin_mib": protocol.LEASE_MARGIN_MIB,
        "max_age": protocol.LEASE_MAX_AGE,
        "scheduling_gate": protocol.LEASE_SCHEDULING_GATE,
        "evidence_callers": [OWNER_CALLER_NAME, OBSERVER_CALLER_NAME],
        "timer_auth": "none",
        "timer_baseline": "experiments/single-node/timer-baseline",
    }


def build_closed_loop_grid_metadata() -> Dict[str, Any]:
    """Return the pre-registered native closed-loop deployment grid metadata."""
    return {
        "request_mib": protocol.LEASE_REQUEST_MIB,
        "repeats": protocol.CLOSED_LOOP_REPEATS,
        "seed": protocol.CLOSED_LOOP_SEED,
        "margin_mib": protocol.LEASE_MARGIN_MIB,
        "max_age": protocol.CLOSED_LOOP_MAX_AGE,
        "telemetry_interval_ms": protocol.CLOSED_LOOP_TELEMETRY_INTERVAL_MS,
        "baseline_samples": protocol.CLOSED_LOOP_BASELINE_SAMPLES,
        "baseline_interval_seconds": protocol.CLOSED_LOOP_BASELINE_INTERVAL_SECONDS,
        "baseline_drift_tolerance_mib": protocol.CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB,
        "release_delay_seconds": protocol.LEASE_RELEASE_DELAY_SECONDS,
        "hold_seconds": protocol.LEASE_HOLD_SECONDS,
        "negative_control_offset_ms": protocol.CLOSED_LOOP_NEGATIVE_CONTROL_OFFSET_MS,
        "termination_grace_seconds": protocol.LEASE_TERMINATION_GRACE_SECONDS,
        "scheduling_gate": protocol.LEASE_SCHEDULING_GATE,
        "evidence_callers": [
            OWNER_CALLER_NAME,
            OBSERVER_CALLER_NAME,
            READER_CALLER_NAME,
        ],
        "timer_arm": "not-run-in-closed-loop-phase",
    }


class ClusterRunner:
    def __init__(
        self,
        args: argparse.Namespace,
        *,
        lease_only: bool = False,
        closed_loop: bool = False,
    ) -> None:
        self.args = args
        self.lease_only = lease_only
        self.closed_loop_phase = closed_loop
        self.root = Path(__file__).resolve().parents[2]
        self.suffix = str(os.getpid())
        namespace = args.namespace or ("gpu-reconcile-single-node-%s" % self.suffix)
        if closed_loop and not args.namespace:
            namespace = "gpu-reconcile-closed-loop-%s" % self.suffix
        self.namespace = namespace
        self.cluster_role_base = "gpu-reconcile-single-node-scheduler-%s" % self.suffix
        self.closed_loop_cluster_role_base = (
            "gpu-reconcile-closed-loop-gate-%s" % self.suffix
        )
        self.closed_loop_cluster_role_created = False
        self.node = ""
        self.created_namespace = False
        self.cluster_roles_created = False
        self.pf_processes: List[subprocess.Popen] = []
        self.holders: List[subprocess.Popen] = []
        self.work_dir = ensure_dir(Path(tempfile.mkdtemp(prefix="single-node-cluster-")))
        self.output_dir = ensure_dir(Path(args.output_dir))
        self.extender_image = args.extender_image
        self.baseline_image = args.baseline_image
        self.probe_image = args.probe_image
        self.scheduler_image = args.scheduler_image
        self.lease_controller_image = getattr(
            args,
            "lease_controller_image",
            "localhost/gpu-reconcile-scheduler:lease-controller-single-node",
        )
        self.lease_gate_controller_image = getattr(
            args,
            "lease_gate_controller_image",
            "localhost/gpu-reconcile-scheduler:lease-gate-controller-single-node",
        )
        self.collector_image = getattr(
            args,
            "collector_image",
            "localhost/gpu-reconcile-collector:single-node",
        )
        self.kubeconfig = getattr(args, "kubeconfig", "")
        self.admin_token = secrets.token_hex(16)
        self.owner_token = secrets.token_hex(32)
        self.observer_token = secrets.token_hex(32)
        self.reader_token = secrets.token_hex(32)
        while len({self.owner_token, self.observer_token, self.reader_token}) != 3:
            self.observer_token = secrets.token_hex(32)
            self.reader_token = secrets.token_hex(32)
        self.binary = Path(args.binary) if args.binary else None
        self.all_rows: Dict[str, List[Dict[str, Any]]] = {
            "cluster_gate": [],
            "lease": [],
            "closed_loop": [],
        }
        self.telemetry_host_path = self.work_dir / "telemetry"
        ensure_dir(self.telemetry_host_path)
        self.closed_loop_journal_host_path = self.work_dir / "journal"
        ensure_dir(self.closed_loop_journal_host_path)
        self.closed_loop_webhook_ca_bundle = ""
        self.closed_loop_webhook_created = False
        self.approval = (
            getattr(args, "native_approval", None)
            or approval_record_from_args(args)
        )
        self.reviewer_handoff = (
            getattr(args, "native_reviewer_handoff", None)
            or reviewer_handoff_from_args(args)
        )
        source_state = getattr(args, "native_source_state", None)
        if source_state is None:
            source_state = build_source_metadata()
        self.source = source_record(source_state)
        self.telemetry_stop = threading.Event()
        self.telemetry_thread: Optional[threading.Thread] = None
        self.telemetry_samples = 0
        self.telemetry_errors = 0
        self.telemetry_last_error = ""
        self.closed_loop_baseline: Dict[str, Any] = {}
        if closed_loop:
            details = platform_details()
            self.metadata: Dict[str, Any] = {
                "schema": protocol.CLOSED_LOOP_METADATA_SCHEMA,
                "kind": "closed-loop",
                "mode": protocol.CLOSED_LOOP_MODE,
                "claim_grade": False,
                "evidence_scope": "native-linux",
                "protocol": "v2-touch",
                "started_at": timeless_now(),
                "namespace_suffix": self.suffix,
                "output_dir": str(self.output_dir),
                "python": platform.python_version(),
                "platform": sys.platform,
                "platform_class": details["platform_class"],
                "kernel_release": details["kernel_release"],
                "machine": platform.machine(),
                "grids": {"closed_loop": build_closed_loop_grid_metadata()},
                "deployment_contract": dict(
                    protocol.CLOSED_LOOP_DEPLOYMENT_CONTRACT
                ),
                "timer_arm": {
                    "paired": False,
                    "reason": (
                        "the production active path forbids disabled terminal "
                        "evidence and the observer always requires a device-release "
                        "observation; the timer-only baseline remains in the "
                        "harness-driven lease phase"
                    ),
                },
                "approval": self.approval,
                "reviewer_handoff": self.reviewer_handoff,
                "source": self.source,
                "provenance": build_provenance(),
                "status": "running",
            }
        elif lease_only:
            details = platform_details()
            policy = protocol.lease_evidence_policy(details["platform_class"])
            self.metadata: Dict[str, Any] = {
                "schema": "single-node-lease-only-metadata/v1",
                "kind": "lease-only",
                "mode": policy["mode"],
                "claim_grade": policy["claim_grade"],
                "evidence_scope": policy["evidence_scope"],
                "protocol": "v2-touch",
                "started_at": timeless_now(),
                "namespace_suffix": self.suffix,
                "output_dir": str(self.output_dir),
                "python": platform.python_version(),
                "platform": sys.platform,
                "platform_class": details["platform_class"],
                "kernel_release": details["kernel_release"],
                "machine": platform.machine(),
                "grids": {"lease": build_lease_grid_metadata()},
                "provenance": build_provenance(),
                "status": "running",
            }
        else:
            self.metadata = {
                "schema": "single-node-cluster-metadata/v1",
                "kind": "cluster",
                "protocol": "v2-touch",
                "started_at": timeless_now(),
                "namespace_suffix": self.suffix,
                "output_dir": str(self.output_dir),
                "python": platform.python_version(),
                "platform": sys.platform,
                "platform_class": platform_details()["platform_class"],
                "kernel_release": platform.release(),
                "machine": platform.machine(),
                "grids": {
                    "cluster_gate": {
                        "hidden_mib": list(protocol.CLUSTER_HIDDEN_MIB),
                        "request_mib": list(protocol.CLUSTER_REQUEST_MIB),
                        "repeats": protocol.CLUSTER_REPEATS,
                        "seed": protocol.CLUSTER_SEED,
                        "gate_margin_mib": protocol.CLUSTER_GATE_MARGIN_MIB,
                        "gate_max_age": protocol.CLUSTER_GATE_MAX_AGE,
                        "require_actual_failure": bool(getattr(args, "require_actual_failure", False)),
                    },
                    "lease": build_lease_grid_metadata(),
                },
                "provenance": build_provenance(),
                "status": "running",
            }

    def run(self, command: Sequence[str], **kwargs) -> subprocess.CompletedProcess:
        if self.kubeconfig and command and command[0] == "kubectl":
            env = dict(kwargs.get("env") or os.environ)
            env["KUBECONFIG"] = self.kubeconfig
            kwargs["env"] = env
        return run_command(command, **kwargs)

    def kubectl(self, args: Sequence[str], **kwargs) -> subprocess.CompletedProcess:
        return self.run(["kubectl", "-n", self.namespace] + list(args), **kwargs)

    def kubectl_cluster(self, args: Sequence[str], **kwargs) -> subprocess.CompletedProcess:
        return self.run(["kubectl"] + list(args), **kwargs)

    def close(self, keep: bool) -> None:
        self._stop_closed_loop_telemetry()
        for process in self.pf_processes:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
        for process in self.holders:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
        if not keep:
            if self.closed_loop_webhook_created:
                try:
                    self.run(
                        [
                            "kubectl",
                            "delete",
                            "mutatingwebhookconfiguration/gpu-reconcile-lease-gate",
                            "--ignore-not-found",
                        ],
                        check=False,
                        timeout=20,
                    )
                except Exception:
                    pass
            if self.created_namespace:
                try:
                    self.run(
                        ["kubectl", "delete", "namespace", self.namespace, "--ignore-not-found", "--wait=false"],
                        check=False, timeout=20,
                    )
                except Exception:
                    pass
            if self.cluster_roles_created:
                for resource in (
                    "clusterrolebinding/%s" % self.cluster_role_base,
                    "clusterrolebinding/%s-builtin" % self.cluster_role_base,
                    "clusterrole/%s" % self.cluster_role_base,
                ):
                    try:
                        self.run(["kubectl", "delete", resource, "--ignore-not-found"], check=False, timeout=20)
                    except Exception:
                        pass
            if self.closed_loop_cluster_role_created:
                for resource in (
                    "clusterrolebinding/%s" % self.closed_loop_cluster_role_base,
                    "clusterrole/%s" % self.closed_loop_cluster_role_base,
                ):
                    try:
                        self.run(["kubectl", "delete", resource, "--ignore-not-found"], check=False, timeout=20)
                    except Exception:
                        pass
        import shutil
        shutil.rmtree(self.work_dir, ignore_errors=True)

    def preflight(self) -> None:
        if not sys.platform.startswith("linux"):
            raise HarnessError(
                "cluster phase requires Linux or WSL2 with k3s and NVIDIA container runtime; "
                "current platform is %s" % sys.platform
            )
        if getattr(self.args, "require_native_linux", False) or self.closed_loop_phase:
            details = platform_details()
            if details["platform_class"] != protocol.NATIVE_LINUX:
                raise HarnessError(
                    "--require-native-linux requires native Linux; detected %s"
                    % details["platform_class"]
                )
        required = ["kubectl", "nvidia-smi"]
        if not self.args.skip_image_build:
            required.extend(["docker", "k3s"])
        elif not self.binary:
            raise HarnessError(
                "SKIP_IMAGE_BUILD=1 requires --binary or GPU_RECONCILE_BIN for telemetry collect"
            )
        if self.closed_loop_phase:
            required.append("openssl")
        for tool in required:
            if not _tool_exists(tool):
                raise HarnessError("missing required tool: %s" % tool)
        nodes = self.kubectl_cluster(
            ["get", "nodes", "-o", "jsonpath={range .items[*]}{.metadata.name}{'\\n'}{end}"],
            check=False, timeout=15,
        )
        if nodes.returncode != 0:
            raise HarnessError("no reachable Kubernetes cluster: %s" % (nodes.stderr or "").strip()[:300])
        node_list = [line.strip() for line in nodes.stdout.splitlines() if line.strip()]
        if not node_list:
            raise HarnessError("the cluster has no nodes")
        selected = self.args.node or os.environ.get("NODE_NAME", "")
        if selected:
            if selected not in node_list:
                raise HarnessError("NODE_NAME is not present in the cluster")
            self.node = selected
        else:
            if len(node_list) != 1:
                raise HarnessError("expected one node for this protocol; set NODE_NAME")
            self.node = node_list[0]
        node_info = self.kubectl_cluster(["get", "node", self.node, "-o", "json"], timeout=15)
        info = json.loads(node_info.stdout)
        conditions = info.get("status", {}).get("conditions", [])
        if not any(c.get("type") == "Ready" and c.get("status") == "True" for c in conditions):
            raise HarnessError("node is not Ready")
        version = info.get("status", {}).get("nodeInfo", {}).get("kubeletVersion", "")
        if "+k3s" not in version:
            raise HarnessError("node kubelet is not k3s (%s)" % version)
        allocatable = info.get("status", {}).get("allocatable", {})
        gpu_slots = allocatable.get("nvidia.com/gpu")
        if gpu_slots is None:
            raise HarnessError("node has no nvidia.com/gpu allocatable resource")
        try:
            slot_count = int(gpu_slots)
        except ValueError as error:
            raise HarnessError("invalid nvidia.com/gpu allocatable value: %r" % gpu_slots) from error
        if slot_count < 4:
            raise HarnessError("node advertises %d nvidia.com/gpu slots; time-slicing replicas=4 is required" % slot_count)
        pods = self.kubectl_cluster(["get", "pods", "-A", "-o", "json"], timeout=20)
        pod_data = json.loads(pods.stdout)
        device_plugin = False
        busy_gpu_pods = []
        for pod in pod_data.get("items", []):
            namespace = pod.get("metadata", {}).get("namespace", "")
            name = pod.get("metadata", {}).get("name", "")
            phase = pod.get("status", {}).get("phase", "")
            for container in pod.get("spec", {}).get("containers", []):
                image = container.get("image", "")
                if "k8s-device-plugin" in image:
                    device_plugin = True
                resources = container.get("resources", {})
                for section in ("requests", "limits"):
                    values = resources.get(section, {}) or {}
                    if "nvidia.com/gpu" in values and phase in ("Pending", "Running"):
                        if namespace != "kube-system":
                            busy_gpu_pods.append((namespace, name))
        if not device_plugin:
            raise HarnessError("no NVIDIA device plugin pod is present in the cluster")
        if busy_gpu_pods:
            raise HarnessError(
                "other GPU pods are active; run only on an idle card (%d pods found)"
                % len(busy_gpu_pods)
            )
        gpu = query_gpu()
        hidden_max = max(protocol.CLUSTER_HIDDEN_MIB + protocol.COLLECT_HIDDEN_MIB)
        protocol.validate_collect_fit(gpu["free_mib"], [hidden_max], protocol.COLLECT_RESERVE_MIB)
        minimum_lease_free = (
            protocol.LEASE_REQUEST_MIB + protocol.LEASE_MARGIN_MIB + protocol.COLLECT_RESERVE_MIB
        )
        if gpu["free_mib"] < minimum_lease_free:
            raise HarnessError(
                "idle free memory %d MiB is below the lease requirement %d MiB"
                % (gpu["free_mib"], minimum_lease_free)
            )
        self.metadata["gpu"] = {
            "name": gpu["name"],
            "driver_version": gpu["driver_version"],
            "total_mib": gpu["total_mib"],
            "baseline_free_mib": gpu["free_mib"],
            "baseline_used_mib": gpu["used_mib"],
        }
        self.prepare_images()

    def prepare_images(self) -> None:
        if not self.args.skip_image_build:
            self.run(
                [
                    "docker", "build", "--file", "deploy/images/Dockerfile.extender",
                    "--tag", self.extender_image, str(self.root),
                ],
                timeout=900,
            )
            self.run(
                [
                    "docker", "build", "--file", "experiments/single-node/Dockerfile.probe",
                    "--tag", self.probe_image, str(self.root),
                ],
                timeout=900,
            )
            self.run(
                [
                    "docker", "build", "--file", "experiments/single-node/Dockerfile.baseline",
                    "--tag", self.baseline_image, str(self.root),
                ],
                timeout=900,
            )
            if self.closed_loop_phase:
                self.run(
                    [
                        "docker", "build", "--file", "deploy/images/Dockerfile.lease-controller",
                        "--tag", self.lease_controller_image, str(self.root),
                    ],
                    timeout=900,
                )
                self.run(
                    [
                        "docker", "build", "--file", "deploy/images/Dockerfile.lease-gate-controller",
                        "--tag", self.lease_gate_controller_image, str(self.root),
                    ],
                    timeout=900,
                )
                self.run(
                    [
                        "docker", "build", "--file", "deploy/images/Dockerfile.collector",
                        "--tag", self.collector_image, str(self.root),
                    ],
                    timeout=900,
                )
            self.import_image(self.extender_image)
            self.import_image(self.probe_image)
            self.import_image(self.baseline_image)
            if self.closed_loop_phase:
                self.import_image(self.lease_controller_image)
                self.import_image(self.lease_gate_controller_image)
                self.import_image(self.collector_image)
        if self.binary is None:
            container_id = self.run(
                ["docker", "create", self.extender_image], timeout=60
            ).stdout.strip()
            try:
                destination = self.work_dir / "gpu-reconcile-scheduler"
                self.run(
                    ["docker", "cp", "%s:/usr/local/bin/gpu-reconcile-scheduler" % container_id, str(destination)],
                    timeout=60,
                )
                destination.chmod(0o755)
                self.binary = destination
            finally:
                self.run(["docker", "rm", "-f", container_id], check=False, timeout=60)
        if not self.binary.exists():
            raise HarnessError("host telemetry binary is missing: %s" % self.binary)

    def import_image(self, image: str) -> None:
        saver = subprocess.Popen(["docker", "save", image], stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        importer = subprocess.Popen(
            ["k3s", "ctr", "-n", "k8s.io", "images", "import", "-"],
            stdin=saver.stdout,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        )
        assert saver.stdout is not None
        saver.stdout.close()
        _out, err = importer.communicate(timeout=300)
        saver_err = saver.stderr.read() if saver.stderr else b""
        saver.wait(timeout=60)
        if saver.returncode != 0 or importer.returncode != 0:
            detail = (saver_err + err).decode("utf-8", "replace").strip()[-400:]
            raise HarnessError("image import failed for %s: %s" % (image, detail))

    def setup_cluster(self) -> None:
        existing = self.kubectl_cluster(["get", "namespace", self.namespace], check=False, timeout=15)
        if existing.returncode == 0:
            raise HarnessError("namespace %s already exists; choose a new namespace" % self.namespace)
        self.kubectl_cluster(["create", "namespace", self.namespace], timeout=30)
        self.created_namespace = True
        secret = """apiVersion: v1
kind: Secret
metadata:
  name: extender-admin-token
  namespace: %s
type: Opaque
stringData:
  token: %s
""" % (self.namespace, self.admin_token)
        self.kubectl(["apply", "-f", "-"], input_text=secret, timeout=30)
        self._apply_admission_callers()
        self._setup_scheduler()

    def _apply_admission_callers(self) -> None:
        config = build_callers_config(
            self.owner_token,
            self.observer_token,
            self.reader_token if self.closed_loop_phase else None,
        )
        manifest = admission_callers_secret_manifest(self.namespace, config)
        self.kubectl(["apply", "-f", "-"], input_text=manifest, timeout=30)
        if self.closed_loop_phase:
            tokens = """apiVersion: v1
kind: Secret
metadata:
  name: admission-caller-tokens
  namespace: %s
type: Opaque
stringData:
  owner-token: %s
  observer-token: %s
  reader-token: %s
""" % (
                self.namespace,
                self.owner_token,
                self.observer_token,
                self.reader_token,
            )
            self.kubectl(["apply", "-f", "-"], input_text=tokens, timeout=30)

    def _setup_scheduler(self) -> None:
        service_account = """apiVersion: v1
kind: ServiceAccount
metadata:
  name: scheduler
  namespace: %s
---
apiVersion: v1
kind: Secret
metadata:
  name: scheduler-token
  namespace: %s
  annotations:
    kubernetes.io/service-account.name: scheduler
type: kubernetes.io/service-account-token
""" % (self.namespace, self.namespace)
        self.kubectl(["apply", "-f", "-"], input_text=service_account, timeout=30)
        token_data = ""
        for _ in range(60):
            result = self.kubectl(
                ["get", "secret", "scheduler-token", "-o", "jsonpath={.data.token}"],
                check=False, timeout=10,
            )
            token_data = (result.stdout or "").strip()
            if token_data:
                break
            time.sleep(1)
        if not token_data:
            raise HarnessError("scheduler service account token was not populated")
        import base64
        token = base64.b64decode(token_data).decode("utf-8")
        ca_result = self.kubectl(
            ["get", "secret", "scheduler-token", "-o", "jsonpath={.data.ca\\.crt}"],
            timeout=10,
        )
        ca_data = ca_result.stdout.strip()
        kubeconfig = """apiVersion: v1
kind: Config
clusters:
  - name: cluster
    cluster:
      server: https://kubernetes.default.svc
      certificate-authority-data: %s
users:
  - name: scheduler
    user:
      token: %s
contexts:
  - name: scheduler
    context:
      cluster: cluster
      user: scheduler
current-context: scheduler
""" % (ca_data, token)
        kubeconfig_path = self.work_dir / "scheduler-kubeconfig"
        kubeconfig_path.write_text(kubeconfig, encoding="utf-8")
        secret_yaml = self.kubectl(
            ["create", "secret", "generic", "scheduler-kubeconfig",
             "--from-file=kubeconfig=%s" % kubeconfig_path, "--dry-run=client", "-o", "yaml"],
            timeout=30,
        ).stdout
        self.kubectl(["apply", "-f", "-"], input_text=secret_yaml, timeout=30)
        config_text = (self.root / "experiments/k3s-gpu-smoke/manifests/scheduler-config.yaml").read_text(encoding="utf-8")
        config_text = config_text.replace("NAMESPACE", self.namespace)
        config_path = self.work_dir / "scheduler-config.yaml"
        config_path.write_text(config_text, encoding="utf-8")
        configmap_yaml = self.kubectl(
            ["create", "configmap", "scheduler-config",
             "--from-file=config.yaml=%s" % config_path, "--dry-run=client", "-o", "yaml"],
            timeout=30,
        ).stdout
        self.kubectl(["apply", "-f", "-"], input_text=configmap_yaml, timeout=30)
        scheduler_text = (self.root / "experiments/k3s-gpu-smoke/manifests/scheduler.yaml").read_text(encoding="utf-8")
        scheduler_text = scheduler_text.replace("NAMESPACE", self.namespace)
        scheduler_text = scheduler_text.replace("SCHEDULER_IMAGE", self.scheduler_image)
        scheduler_text = scheduler_text.replace("gpu-reconcile-k3s-scheduler", self.cluster_role_base)
        self.cluster_roles_created = True
        self.kubectl(["apply", "-f", "-"], input_text=scheduler_text, timeout=30)
        self.kubectl(
            ["rollout", "status", "deployment/gpu-reconcile-scheduler-secondary", "--timeout=180s"],
            timeout=200,
        )

    def _apply_extender(self) -> None:
        args_yaml = "\n".join("            - %s" % item for item in [
            "-addr=:8080",
            "-admin-addr=:9091",
            "-margin-mib=%d" % protocol.CLUSTER_GATE_MARGIN_MIB,
            "-max-age=%s" % protocol.CLUSTER_GATE_MAX_AGE,
            "-telemetry-dir=/var/lib/gpu-reconcile/telemetry",
        ])
        manifest = """apiVersion: apps/v1
kind: Deployment
metadata:
  name: gpu-reconcile-scheduler
  labels:
    app: gpu-reconcile-scheduler
spec:
  replicas: 1
  selector:
    matchLabels:
      app: gpu-reconcile-scheduler
  template:
    metadata:
      labels:
        app: gpu-reconcile-scheduler
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: extender
          image: %s
          imagePullPolicy: IfNotPresent
          args:
%s
          env:
            - name: EXTENDER_ADMIN_TOKEN
              valueFrom:
                secretKeyRef:
                  name: extender-admin-token
                  key: token
          ports:
            - name: http
              containerPort: 8080
            - name: admin
              containerPort: 9091
          readinessProbe:
            httpGet:
              path: /healthz
              port: http
            initialDelaySeconds: 1
            periodSeconds: 1
          resources:
            requests:
              cpu: 50m
              memory: 64Mi
            limits:
              cpu: 200m
              memory: 128Mi
          volumeMounts:
            - name: telemetry
              mountPath: /var/lib/gpu-reconcile/telemetry
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop:
                - ALL
      volumes:
        - name: telemetry
          emptyDir: {}
---
apiVersion: v1
kind: Service
metadata:
  name: gpu-reconcile-scheduler
  labels:
    app: gpu-reconcile-scheduler
spec:
  selector:
    app: gpu-reconcile-scheduler
  ports:
    - name: http
      port: 8080
      targetPort: http
    - name: admin
      port: 9091
      targetPort: admin
""" % (self.extender_image, args_yaml)
        self.kubectl(["apply", "-f", "-"], input_text=manifest, timeout=30)
        self.kubectl(
            ["rollout", "status", "deployment/gpu-reconcile-scheduler", "--timeout=180s"],
            timeout=200,
        )

    def _start_port_forward(self, service: str, remote_port: int) -> int:
        local_port = _free_port()
        env = os.environ.copy()
        if self.kubeconfig:
            env["KUBECONFIG"] = self.kubeconfig
        process = subprocess.Popen(
            ["kubectl", "-n", self.namespace, "port-forward", "service/%s" % service,
             "%d:%d" % (local_port, remote_port)],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            env=env,
        )
        self.pf_processes.append(process)
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline:
            if process.poll() is not None:
                raise HarnessError("kubectl port-forward exited early for service %s" % service)
            if _port_open(local_port):
                time.sleep(0.3)
                return local_port
            time.sleep(0.1)
        raise HarnessError("port-forward did not open for service %s" % service)

    def _stop_port_forwards(self) -> None:
        for process in self.pf_processes:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
        self.pf_processes = []

    def _push_snapshot(self, admin_port: int) -> Dict[str, Any]:
        gpu = query_gpu()
        csv_path = self.work_dir / "gpu.csv"
        csv_path.write_text(
            "%d, %d, %d, %d\n" % (gpu["index"], gpu["total_mib"], gpu["used_mib"], gpu["free_mib"]),
            encoding="utf-8",
        )
        declared = {
            "cards": {
                "%s/card-0" % self.node: {"declared_free_mib": gpu["total_mib"], "used_slices": 0}
            }
        }
        declared_path = self.work_dir / "declared.json"
        write_json_file(declared_path, declared)
        snapshot_path = self.work_dir / "snapshot.json"
        sampled_at = now_ms()
        if hasattr(self, "_last_snapshot_ms") and sampled_at <= self._last_snapshot_ms:
            time.sleep(0.002)
            sampled_at = now_ms()
        self._last_snapshot_ms = sampled_at
        env = os.environ.copy()
        env["EXTENDER_ADMIN_TOKEN"] = self.admin_token
        query = urllib.parse.urlencode({"node": self.node})
        self.run(
            [
                str(self.binary),
                "telemetry", "collect",
                "-input", str(csv_path),
                "-output", str(snapshot_path),
                "-node", self.node,
                "-form", "timeslice",
                "-slice-count", "4",
                "-sampled-at", str(sampled_at),
                "-declared-file", str(declared_path),
                "-push-url", "http://127.0.0.1:%d/admin/telemetry?%s" % (admin_port, query),
                "-push-token-env", "EXTENDER_ADMIN_TOKEN",
            ],
            env=env,
            timeout=30,
        )
        snapshot = json.loads(snapshot_path.read_text(encoding="utf-8"))
        card = snapshot["cards"][0]
        return {
            "total_mib": card["memory_mib"],
            "measured_free_mib": card["free_mib"],
            "measured_used_mib": card["used_mib"],
            "declared_free_mib": card.get("declared_free_mib", card["free_mib"]),
            "sampled_at_millis": snapshot["sampled_at_millis"],
        }

    def _new_pod_name(self, prefix: str) -> str:
        return ("%s-%s" % (prefix, secrets.token_hex(3))).lower()

    def _apply_pod(self, manifest: str) -> None:
        self.kubectl(["apply", "-f", "-"], input_text=manifest, timeout=30)

    def _delete_pod(self, name: str, grace: Optional[int] = None, wait: bool = True) -> None:
        command = ["delete", "pod", name, "--ignore-not-found"]
        if grace is not None:
            command.extend(["--grace-period=%d" % grace])
            if grace == 0:
                command.append("--force")
        if wait:
            command.extend(["--wait=true", "--timeout=40s"])
        else:
            command.append("--wait=false")
        self.kubectl(command, check=False, timeout=50)

    def _pod_json(self, name: str) -> Optional[Dict[str, Any]]:
        result = self.kubectl(["get", "pod", name, "-o", "json"], check=False, timeout=15)
        if result.returncode != 0:
            return None
        try:
            return json.loads(result.stdout)
        except json.JSONDecodeError:
            return None

    def _pod_logs(self, name: str) -> str:
        result = self.kubectl(["logs", name], check=False, timeout=15)
        return result.stdout or ""

    def _scheduler_reason(self, name: str) -> str:
        describe = self.kubectl(["describe", "pod", name], check=False, timeout=15)
        text = describe.stdout or ""
        for token in (
            "measured_shortfall", "stale_telemetry", "declared_stale",
            "declared_memory", "slices", "form_policy", "no_cards",
        ):
            if re.search(r"\b%s\b" % re.escape(token), text):
                return token
        return ""

    def _probe_pod_manifest(self, name: str, mib: int, extra_args: Sequence[str],
                            grace: Optional[int] = None, custom_scheduler: bool = True,
                            scheduling_gate: Optional[str] = None) -> str:
        return build_probe_pod_manifest(
            name,
            mib,
            self.probe_image,
            extra_args=extra_args,
            grace=grace,
            custom_scheduler=custom_scheduler,
            scheduling_gate=scheduling_gate,
        )

    def _release_scheduling_gate(self, pod_name: str) -> None:
        result = self.kubectl(
            ["patch", "pod", pod_name, "--type=json", "-p", release_scheduling_gate_patch()],
            check=False,
            timeout=30,
        )
        if result.returncode != 0:
            detail = (result.stderr or result.stdout or "").strip()[-300:]
            raise HarnessError(
                "failed to release lease scheduling gate for %s: %s" % (pod_name, detail)
            )

    def _run_cluster_gate_trial(
        self, arm: str, trial: Dict[str, Any], admin_port: Optional[int], tag: str
    ) -> Dict[str, Any]:
        h_mib = int(trial["h_mib"])
        r_mib = int(trial["r_mib"])
        margin = protocol.CLUSTER_GATE_MARGIN_MIB if arm == "gate" else 0
        baseline = query_gpu()
        if baseline["free_mib"] - h_mib < protocol.COLLECT_RESERVE_MIB:
            raise HarnessError("cluster trial hidden %d MiB does not fit free memory" % h_mib)
        holder = None
        holder_ready_ms = 0
        pod_name = ""
        try:
            if h_mib > 0:
                holder, holder_ready_ms, _ready = _start_holder(
                    h_mib, self.work_dir, "cluster-holder-%s-%s" % (arm, tag), touch=True
                )
                self.holders.append(holder)
            _wait_holder_visible(baseline["used_mib"], h_mib)
            if arm == "gate":
                assert admin_port is not None
                snapshot = self._push_snapshot(admin_port)
                measured_free = snapshot["measured_free_mib"]
                declared_free = snapshot["declared_free_mib"]
            else:
                # Declared-only baseline: stock kube-scheduler sees only the
                # declared nvidia.com/gpu allocation. No memory admission runs.
                gpu_now = query_gpu()
                measured_free = gpu_now["free_mib"]
                declared_free = gpu_now["total_mib"]
            expected_reject = arm == "gate" and measured_free - margin < r_mib
            pod_name = self._new_pod_name("gate")
            manifest = self._probe_pod_manifest(
                pod_name, r_mib, ["--hold-seconds", "0", "--touch"], custom_scheduler=(arm == "gate")
            )
            self._apply_pod(manifest)
            bound = False
            terminal = False
            startup_result = "not_started"
            scheduler_reason = ""
            allocated_mib = ""
            failure_code = ""
            notes = ""
            deadline = time.monotonic() + (20 if expected_reject else 90)
            while time.monotonic() < deadline:
                pod = self._pod_json(pod_name)
                if pod is None:
                    if expected_reject:
                        break
                    raise HarnessError("probe pod disappeared before observation")
                spec = pod.get("spec", {})
                status = pod.get("status", {})
                node_name = spec.get("nodeName") or ""
                phase = status.get("phase") or ""
                if node_name:
                    bound = True
                if bound and phase in ("Succeeded", "Failed"):
                    terminal = True
                    break
                if expected_reject and not bound:
                    reason = self._scheduler_reason(pod_name)
                    if reason:
                        scheduler_reason = reason
                        if reason == "measured_shortfall":
                            break
                # Surface image or scheduling configuration failures early.
                statuses = status.get("containerStatuses") or []
                for item in statuses:
                    waiting = (item.get("state") or {}).get("waiting") or {}
                    if waiting.get("reason") in ("ErrImagePull", "ImagePullBackOff", "CreateContainerConfigError"):
                        raise HarnessError("probe pod failed to start container: %s" % waiting.get("reason"))
                time.sleep(0.4)
            if expected_reject:
                if bound:
                    decision, binding = "admitted", "bound"
                    notes = "gate_bound_below_margin"
                else:
                    decision, binding = "rejected", "unbound"
                    if not scheduler_reason:
                        scheduler_reason = self._scheduler_reason(pod_name) or "pending_timeout"
            else:
                if bound and terminal:
                    decision, binding = "admitted", "bound"
                    logs = self._pod_logs(pod_name)
                    match = re.search(r"ALLOCATED mib=(\d+)", logs)
                    failed = re.search(r"(?:ALLOCATION_FAILED|COMMIT_FAILED) code=(\d+)", logs)
                    phase = (self._pod_json(pod_name) or {}).get("status", {}).get("phase", "")
                    if phase == "Failed" and failed:
                        startup_result = "failed"
                        failure_code = failed.group(1)
                        if "COMMIT_FAILED" in logs:
                            notes = "commit_failed"
                    elif phase == "Succeeded" and match:
                        startup_result = "succeeded"
                        allocated_mib = match.group(1)
                    else:
                        raise HarnessError(
                            "probe pod terminal outcome has no expected allocation log (phase %s)" % phase
                        )
                else:
                    decision, binding = ("admitted", "bound") if bound else ("rejected", "unbound")
                    startup_result = "not_started"
                    scheduler_reason = self._scheduler_reason(pod_name) or "pending_timeout"
                    notes = "unexpected_unbound_or_timeout"
            self._delete_pod(pod_name, wait=True)
            return {
                "trial_id": "%s-%s" % (arm, trial["trial_id"]),
                "arm": arm,
                "repeat": trial["repeat"],
                "order": trial["order"],
                "h_mib": h_mib,
                "r_mib": r_mib,
                "margin_mib": margin,
                "declared_free_mib": declared_free,
                "measured_free_mib": measured_free,
                "decision": decision,
                "binding": binding,
                "startup_result": startup_result,
                "scheduler_reason": scheduler_reason,
                "allocated_mib": allocated_mib,
                "failure_code": failure_code,
                "timestamp_ms": now_ms(),
                "notes": notes,
            }
        finally:
            if pod_name:
                self._delete_pod(pod_name, wait=True)
            if holder is not None:
                _release_ms, ok, _used = _stop_holder(holder, baseline["used_mib"])
                self.holders = [item for item in self.holders if item is not holder]
                if not ok:
                    raise HarnessError("hidden holder memory did not release after cluster trial")

    def run_cluster_gate(self) -> Dict[str, Any]:
        grid = protocol.build_cluster_grid()
        rows: List[Dict[str, Any]] = []
        try:
            for arm in ("declared_only", "gate"):
                admin_port = None
                if arm == "gate":
                    self._apply_extender()
                    admin_port = self._start_port_forward("gpu-reconcile-scheduler", 9091)
                try:
                    for index, trial in enumerate(grid, start=1):
                        row = self._run_cluster_gate_trial(arm, trial, admin_port, "%s-%d" % (arm, index))
                        rows.append(row)
                        self.all_rows["cluster_gate"] = rows
                        write_csv_file(
                            self.output_dir / "cluster_gate_trials.csv",
                            protocol.CLUSTER_GATE_COLUMNS,
                            rows,
                        )
                        print(
                            "cluster gate: %s %s h=%d r=%d free=%d -> %s/%s/%s"
                            % (arm, row["trial_id"], row["h_mib"], row["r_mib"],
                               row["measured_free_mib"], row["decision"], row["binding"],
                               row["startup_result"]),
                            file=sys.stderr,
                        )
                finally:
                    self._stop_port_forwards()
        finally:
            write_csv_file(self.output_dir / "cluster_gate_trials.csv", protocol.CLUSTER_GATE_COLUMNS, rows)
        summary = protocol.summarize_cluster_gate(rows)
        write_json_file(self.output_dir / "cluster_gate_summary.json", summary)
        return summary

    def _admission_snapshot_configmap(self, total_mib: int, used_mib: int, free_mib: int) -> None:
        timestamp = now_ms()
        snapshot = protocol.make_telemetry_snapshot(
            self.node, total_mib, used_mib, free_mib, timestamp,
            declared_free_mib=total_mib, declared_sampled_at_ms=timestamp,
        )
        path = self.work_dir / "lease-telemetry.json"
        write_json_file(path, snapshot)
        yaml = self.kubectl(
            ["create", "configmap", "lease-telemetry",
             "--from-file=snapshot.json=%s" % path, "--dry-run=client", "-o", "yaml"],
            timeout=30,
        ).stdout
        self.kubectl(["apply", "-f", "-"], input_text=yaml, timeout=30)

    def _apply_admission(self, name: str, arm: str) -> None:
        common_flags = [
            "-addr=:8080",
            "-journal=/var/lib/gpu-reconcile/leases.json",
            "-telemetry-snapshot=/etc/gpu-telemetry/snapshot.json",
            "-margin-mib=%d" % protocol.LEASE_MARGIN_MIB,
            "-max-age=%s" % protocol.LEASE_MAX_AGE,
            "-idle-after=%dms" % protocol.LEASE_IDLE_AFTER_MS,
            "-interval=%s" % protocol.LEASE_POLL_INTERVAL,
            "-operation-timeout=5s",
        ]
        if arm == "evidence_gated":
            image = self.extender_image
            command = '["/usr/local/bin/gpu-reconcile-scheduler"]'
            flags = ["serve"] + common_flags + [
                "-require-terminal-evidence",
                "-auth-config=%s/%s" % (ADMISSION_CALLERS_MOUNT, ADMISSION_CALLERS_KEY),
            ]
        elif arm == "timer_only":
            image = self.baseline_image
            command = '["/usr/local/bin/timer-baseline"]'
            flags = common_flags
        else:
            raise HarnessError("unknown lease arm %s" % arm)
        args_yaml = "\n".join("            - %s" % item for item in flags)
        auth_mount = ""
        auth_volume = ""
        if arm == "evidence_gated":
            auth_mount = "            - name: auth\n              mountPath: %s\n              readOnly: true\n" % ADMISSION_CALLERS_MOUNT
            auth_volume = "        - name: auth\n          secret:\n            secretName: %s\n" % ADMISSION_CALLERS_SECRET
        manifest = """apiVersion: apps/v1
kind: Deployment
metadata:
  name: %s
  labels:
    app: %s
spec:
  replicas: 1
  selector:
    matchLabels:
      app: %s
  template:
    metadata:
      labels:
        app: %s
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: admission
          image: %s
          imagePullPolicy: IfNotPresent
          command: %s
          args:
%s
          ports:
            - name: http
              containerPort: 8080
          readinessProbe:
            httpGet:
              path: /readyz
              port: http
            initialDelaySeconds: 1
            periodSeconds: 1
          resources:
            requests:
              cpu: 50m
              memory: 64Mi
            limits:
              cpu: 200m
              memory: 128Mi
          volumeMounts:
            - name: state
              mountPath: /var/lib/gpu-reconcile
            - name: telemetry
              mountPath: /etc/gpu-telemetry
              readOnly: true
%s          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop:
                - ALL
      volumes:
        - name: state
          emptyDir: {}
        - name: telemetry
          configMap:
            name: lease-telemetry
%s---
apiVersion: v1
kind: Service
metadata:
  name: %s
  labels:
    app: %s
spec:
  selector:
    app: %s
  ports:
    - name: http
      port: 8080
      targetPort: http
""" % (name, name, name, name, image, command, args_yaml, auth_mount, auth_volume, name, name, name)
        self.kubectl(["apply", "-f", "-"], input_text=manifest, timeout=30)
        self.kubectl(["rollout", "status", "deployment/%s" % name, "--timeout=180s"], timeout=200)

    def _closed_loop_snapshot_path(self) -> Path:
        return self.telemetry_host_path / "snapshot.json"

    def _write_closed_loop_snapshot(self) -> Dict[str, Any]:
        if self.binary is None or not self.binary.exists():
            raise HarnessError("host telemetry binary is missing for closed-loop refresh")
        gpu = query_gpu()
        stamp = now_ms()
        card_id = "%s/card-0" % self.node
        csv_path = self.work_dir / "closed-loop-gpu.csv"
        csv_path.write_text(
            "%d, %d, %d, %d\n"
            % (gpu["index"], gpu["total_mib"], gpu["used_mib"], gpu["free_mib"]),
            encoding="utf-8",
        )
        declared_path = self.telemetry_host_path / "declared.json"
        write_json_file(
            declared_path,
            {
                "cards": {
                    card_id: {
                        "declared_free_mib": gpu["total_mib"],
                        "used_slices": 0,
                        "declared_source": protocol.CLOSED_LOOP_DECLARED_SOURCE,
                    }
                }
            },
        )
        temporary = self.telemetry_host_path / "snapshot.json.tmp"
        self.run(
            [
                str(self.binary),
                "telemetry",
                "collect",
                "-input",
                str(csv_path),
                "-output",
                str(temporary),
                "-node",
                self.node,
                "-form",
                "timeslice",
                "-slice-count",
                "4",
                "-sampled-at",
                str(stamp),
                "-declared-file",
                str(declared_path),
            ],
            timeout=30,
        )
        os.replace(temporary, self._closed_loop_snapshot_path())
        return {
            "sampled_at_millis": stamp,
            "measured_used_mib": gpu["used_mib"],
            "measured_free_mib": gpu["free_mib"],
        }

    def _closed_loop_telemetry_loop(self) -> None:
        while not self.telemetry_stop.wait(
            protocol.CLOSED_LOOP_TELEMETRY_INTERVAL_MS / 1000.0
        ):
            try:
                self._write_closed_loop_snapshot()
            except Exception as error:
                self.telemetry_errors += 1
                self.telemetry_last_error = str(error)[:200]
            else:
                self.telemetry_samples += 1

    def _start_closed_loop_telemetry(self) -> None:
        self._write_closed_loop_snapshot()
        self.telemetry_stop.clear()
        self.telemetry_thread = threading.Thread(
            target=self._closed_loop_telemetry_loop,
            name="closed-loop-telemetry",
            daemon=True,
        )
        self.telemetry_thread.start()

    def _stop_closed_loop_telemetry(self) -> None:
        self.telemetry_stop.set()
        thread = self.telemetry_thread
        if thread is not None and thread.is_alive():
            thread.join(timeout=5)
        self.telemetry_thread = None

    def _prepare_closed_loop_declared(self) -> None:
        """Write the immutable static-capacity declared view for the collector."""
        gpu = query_gpu()
        card_id = "%s/card-0" % self.node
        write_json_file(
            self.telemetry_host_path / "declared.json",
            {
                "cards": {
                    card_id: {
                        "declared_free_mib": gpu["total_mib"],
                        "used_slices": 0,
                        "declared_source": protocol.CLOSED_LOOP_DECLARED_SOURCE,
                    }
                }
            },
        )

    def _apply_closed_loop_collector(self) -> None:
        manifest = build_closed_loop_collector_manifest(
            self.collector_image,
            self.telemetry_host_path.as_posix(),
            protocol.CLOSED_LOOP_DECLARED_SOURCE,
        )
        self.kubectl(["apply", "-f", "-"], input_text=manifest, timeout=30)
        self.kubectl(
            ["rollout", "status", "deployment/closed-loop-collector", "--timeout=180s"],
            timeout=200,
        )

    def _apply_closed_loop_webhook_tls(self) -> None:
        if not _tool_exists("openssl"):
            raise HarnessError(
                "openssl is required to generate the active-loop webhook TLS secret"
            )
        webhook_dns = "lease-gate-controller-webhook.%s.svc" % self.namespace
        config_path = self.work_dir / "webhook-openssl.cnf"
        config_path.write_text(
            """[req]
distinguished_name = dn
x509_extensions = v3_ext
prompt = no
[dn]
CN = %s
[v3_ext]
basicConstraints = critical,CA:TRUE
keyUsage = critical,digitalSignature,keyEncipherment,keyCertSign
extendedKeyUsage = serverAuth
subjectAltName = DNS:%s,DNS:lease-gate-controller-webhook.%s.svc.cluster.local
"""
            % (webhook_dns, webhook_dns, self.namespace),
            encoding="utf-8",
        )
        cert_path = self.work_dir / "webhook.crt"
        key_path = self.work_dir / "webhook.key"
        self.run(
            [
                "openssl",
                "req",
                "-x509",
                "-newkey",
                "rsa:2048",
                "-nodes",
                "-sha256",
                "-days",
                "2",
                "-config",
                str(config_path),
                "-keyout",
                str(key_path),
                "-out",
                str(cert_path),
            ],
            timeout=60,
        )
        self.closed_loop_webhook_ca_bundle = base64.b64encode(
            cert_path.read_bytes()
        ).decode("ascii")
        secret_yaml = self.kubectl(
            [
                "create",
                "secret",
                "tls",
                "lease-gate-controller-webhook-tls",
                "--cert=%s" % cert_path,
                "--key=%s" % key_path,
                "--dry-run=client",
                "-o",
                "yaml",
            ],
            timeout=30,
        ).stdout
        self.kubectl(["apply", "-f", "-"], input_text=secret_yaml, timeout=30)

    def _apply_closed_loop_webhook(self) -> None:
        if not getattr(self, "closed_loop_webhook_ca_bundle", ""):
            raise HarnessError("closed-loop webhook TLS CA bundle is missing")
        manifest = build_closed_loop_webhook_manifest(
            self.namespace, self.closed_loop_webhook_ca_bundle
        )
        self.kubectl(["apply", "-f", "-"], input_text=manifest, timeout=30)
        self.closed_loop_webhook_created = True

    def _closed_loop_probe_manifest(
        self,
        name: str,
        mib: int,
        extra_args: Sequence[str],
        grace: Optional[int] = None,
    ) -> str:
        """Render a probe Pod enrolled by the webhook gate and schedulerName."""
        return self._probe_pod_manifest(
            name,
            mib,
            extra_args,
            grace=grace,
            custom_scheduler=False,
            scheduling_gate=None,
        )

    def _sample_closed_loop_baseline(self) -> Dict[str, Any]:
        samples: List[int] = []
        for index in range(protocol.CLOSED_LOOP_BASELINE_SAMPLES):
            gpu = query_gpu()
            samples.append(int(gpu["used_mib"]))
            if index + 1 < protocol.CLOSED_LOOP_BASELINE_SAMPLES:
                time.sleep(protocol.CLOSED_LOOP_BASELINE_INTERVAL_SECONDS)
        ordered = sorted(samples)
        middle = len(ordered) // 2
        if len(ordered) % 2:
            baseline_used = ordered[middle]
        else:
            baseline_used = (ordered[middle - 1] + ordered[middle]) // 2
        drift = max(samples) - min(samples)
        tolerance = protocol.CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB
        return {
            "samples": protocol.CLOSED_LOOP_BASELINE_SAMPLES,
            "interval_seconds": protocol.CLOSED_LOOP_BASELINE_INTERVAL_SECONDS,
            "used_mib": baseline_used,
            "drift_mib": drift,
            "tolerance_mib": tolerance,
            "stable": drift <= tolerance,
            "observed_used_mib": samples,
        }

    def _closed_loop_manifest_args(self, flags: Sequence[str]) -> str:
        return "\n".join("            - %s" % item for item in flags)

    def _apply_closed_loop_admission(self) -> None:
        flags = [
            "serve",
            "-addr=:8080",
            "-journal=/var/lib/gpu-reconcile/leases.json",
            "-telemetry-snapshot=/etc/gpu/telemetry/snapshot.json",
            "-margin-mib=%d" % protocol.LEASE_MARGIN_MIB,
            "-max-age=%s" % protocol.CLOSED_LOOP_MAX_AGE,
            "-declared-max-age-millis=%d"
            % protocol.CLOSED_LOOP_DECLARED_MAX_AGE_MILLIS,
            "-evidence-max-age=%s" % protocol.CLOSED_LOOP_MAX_AGE,
            "-idle-after=%dms" % protocol.LEASE_IDLE_AFTER_MS,
            "-interval=%s" % protocol.LEASE_POLL_INTERVAL,
            "-operation-timeout=5s",
            "-require-terminal-evidence",
            "-max-live-leases-per-card=1",
            "-require-declared-source=true",
            "-expected-declared-source=%s" % protocol.CLOSED_LOOP_DECLARED_SOURCE,
            "-auth-config=%s/%s" % (ADMISSION_CALLERS_MOUNT, ADMISSION_CALLERS_KEY),
        ]
        manifest = """apiVersion: apps/v1
kind: Deployment
metadata:
  name: admission
  labels:
    app: admission
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: admission
  template:
    metadata:
      labels:
        app: admission
    spec:
      automountServiceAccountToken: false
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: admission
          image: %s
          imagePullPolicy: IfNotPresent
          command: ["/usr/local/bin/gpu-reconcile-scheduler"]
          args:
%s
          ports:
            - name: http
              containerPort: 8080
          readinessProbe:
            httpGet:
              path: /readyz
              port: http
            initialDelaySeconds: 1
            periodSeconds: 1
          resources:
            requests:
              cpu: 50m
              memory: 64Mi
            limits:
              cpu: 200m
              memory: 256Mi
          volumeMounts:
            - name: state
              mountPath: /var/lib/gpu-reconcile
            - name: telemetry
              mountPath: /etc/gpu/telemetry
              readOnly: true
            - name: auth
              mountPath: %s
              readOnly: true
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop:
                - ALL
      volumes:
        - name: state
          hostPath:
            path: %s
            type: Directory
        - name: telemetry
          hostPath:
            path: %s
            type: Directory
        - name: auth
          secret:
            secretName: %s
---
apiVersion: v1
kind: Service
metadata:
  name: admission
  labels:
    app: admission
spec:
  selector:
    app: admission
  ports:
    - name: http
      port: 8080
      targetPort: http
""" % (
            self.extender_image,
            self._closed_loop_manifest_args(flags),
            ADMISSION_CALLERS_MOUNT,
            getattr(
                self,
                "closed_loop_journal_host_path",
                self.telemetry_host_path.parent / "journal",
            ).as_posix(),
            self.telemetry_host_path.as_posix(),
            ADMISSION_CALLERS_SECRET,
        )
        self.kubectl(["apply", "-f", "-"], input_text=manifest, timeout=30)
        self.kubectl(
            ["rollout", "status", "deployment/admission", "--timeout=180s"],
            timeout=200,
        )

    def _apply_closed_loop_extender(self) -> None:
        flags = [
            "-addr=:8080",
            "-margin-mib=%d" % protocol.LEASE_MARGIN_MIB,
            "-max-age=%s" % protocol.CLOSED_LOOP_MAX_AGE,
            "-declared-max-age-millis=%d"
            % protocol.CLOSED_LOOP_DECLARED_MAX_AGE_MILLIS,
            "-telemetry-snapshot=/etc/gpu/telemetry/snapshot.json",
            "-lease-admission-url=http://admission:8080",
            "-lease-token-env=ADMISSION_LEASE_TOKEN",
            "-require-lease",
            "-require-declared-source=true",
            "-expected-declared-source=%s" % protocol.CLOSED_LOOP_DECLARED_SOURCE,
        ]
        manifest = """apiVersion: apps/v1
kind: Deployment
metadata:
  name: gpu-reconcile-scheduler
  labels:
    app: gpu-reconcile-scheduler
spec:
  replicas: 1
  selector:
    matchLabels:
      app: gpu-reconcile-scheduler
  template:
    metadata:
      labels:
        app: gpu-reconcile-scheduler
    spec:
      automountServiceAccountToken: false
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: extender
          image: %s
          imagePullPolicy: IfNotPresent
          args:
%s
          env:
            - name: ADMISSION_LEASE_TOKEN
              valueFrom:
                secretKeyRef:
                  name: admission-caller-tokens
                  key: reader-token
          ports:
            - name: http
              containerPort: 8080
          readinessProbe:
            httpGet:
              path: /healthz
              port: http
            initialDelaySeconds: 1
            periodSeconds: 1
          resources:
            requests:
              cpu: 50m
              memory: 64Mi
            limits:
              cpu: 200m
              memory: 128Mi
          volumeMounts:
            - name: telemetry
              mountPath: /etc/gpu/telemetry
              readOnly: true
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop:
                - ALL
      volumes:
        - name: telemetry
          hostPath:
            path: %s
            type: Directory
---
apiVersion: v1
kind: Service
metadata:
  name: gpu-reconcile-scheduler
  labels:
    app: gpu-reconcile-scheduler
spec:
  selector:
    app: gpu-reconcile-scheduler
  ports:
    - name: http
      port: 8080
      targetPort: http
""" % (
            self.extender_image,
            self._closed_loop_manifest_args(flags),
            self.telemetry_host_path.as_posix(),
        )
        self.kubectl(["apply", "-f", "-"], input_text=manifest, timeout=30)
        self.kubectl(
            ["rollout", "status", "deployment/gpu-reconcile-scheduler", "--timeout=180s"],
            timeout=200,
        )

    def _apply_closed_loop_gate_controller(self) -> None:
        card_id = "%s/card-0" % self.node
        flags = [
            "-admission-url=http://admission:8080",
            "-admission-token-env=ADMISSION_TOKEN",
            "-node=%s" % self.node,
            "-card=%s" % card_id,
            "-namespace=%s" % self.namespace,
            "-interval=1s",
            "-unscheduled-timeout=30s",
            "-webhook-listen=:9443",
            "-webhook-cert=/etc/webhook-tls/tls.crt",
            "-webhook-key=/etc/webhook-tls/tls.key",
            "-webhook-scheduler-name=gpu-reconcile-scheduler",
            "-webhook-enforce-scheduler=true",
        ]
        manifest = """apiVersion: v1
kind: ServiceAccount
metadata:
  name: lease-gate-controller
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: lease-gate-controller
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list", "watch", "patch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: lease-gate-controller
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: lease-gate-controller
subjects:
  - kind: ServiceAccount
    name: lease-gate-controller
    namespace: %s
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: %s
rules:
  - apiGroups: [""]
    resources: ["nodes"]
    verbs: ["get", "list", "watch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: %s
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: %s
subjects:
  - kind: ServiceAccount
    name: lease-gate-controller
    namespace: %s
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: lease-gate-controller
  labels:
    app: lease-gate-controller
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: lease-gate-controller
  template:
    metadata:
      labels:
        app: lease-gate-controller
    spec:
      serviceAccountName: lease-gate-controller
      automountServiceAccountToken: true
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: controller
          image: %s
          imagePullPolicy: IfNotPresent
          args:
%s
          env:
            - name: ADMISSION_TOKEN
              valueFrom:
                secretKeyRef:
                  name: admission-caller-tokens
                  key: owner-token
          ports:
            - name: webhook
              containerPort: 9443
          volumeMounts:
            - name: webhook-tls
              mountPath: /etc/webhook-tls
              readOnly: true
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop:
                - ALL
          resources:
            requests:
              cpu: 50m
              memory: 64Mi
            limits:
              cpu: 200m
              memory: 128Mi
      volumes:
        - name: webhook-tls
          secret:
            secretName: lease-gate-controller-webhook-tls
""" % (
            self.namespace,
            self.closed_loop_cluster_role_base,
            self.closed_loop_cluster_role_base,
            self.closed_loop_cluster_role_base,
            self.namespace,
            self.lease_gate_controller_image,
            self._closed_loop_manifest_args(flags),
        )
        self.kubectl(["apply", "-f", "-"], input_text=manifest, timeout=30)
        self.closed_loop_cluster_role_created = True
        self.kubectl(
            ["rollout", "status", "deployment/lease-gate-controller", "--timeout=180s"],
            timeout=200,
        )

    def _apply_closed_loop_observer(self, release_baseline_used_mib: int) -> None:
        flags = [
            "-role=observer",
            "-admission-url=http://admission:8080",
            "-admission-token-env=ADMISSION_OBSERVER_TOKEN",
            "-lease-read-url=http://admission:8080",
            "-lease-read-token-env=ADMISSION_READ_TOKEN",
            "-namespace=%s" % self.namespace,
            "-require-terminal-evidence",
            "-device-release-snapshot=/etc/gpu/telemetry/snapshot.json",
            "-device-release-source=%s" % protocol.CLOSED_LOOP_DECLARED_SOURCE,
            "-device-release-max-age=%s" % protocol.CLOSED_LOOP_MAX_AGE,
            "-evidence-max-age=%s" % protocol.CLOSED_LOOP_MAX_AGE,
            "-device-release-baseline-used-mib=%d" % release_baseline_used_mib,
            "-device-release-baseline-used-slices=0",
            "-interval=1s",
            "-resync=10s",
            "-missing-grace=5s",
            "-metrics-addr=0.0.0.0:9093",
        ]
        manifest = """apiVersion: v1
kind: ServiceAccount
metadata:
  name: observer
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: observer
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list", "watch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: observer
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: observer
subjects:
  - kind: ServiceAccount
    name: observer
    namespace: %s
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: observer
  labels:
    app: observer
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: observer
  template:
    metadata:
      labels:
        app: observer
    spec:
      serviceAccountName: observer
      automountServiceAccountToken: true
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: observer
          image: %s
          imagePullPolicy: IfNotPresent
          args:
%s
          env:
            - name: ADMISSION_OBSERVER_TOKEN
              valueFrom:
                secretKeyRef:
                  name: admission-caller-tokens
                  key: observer-token
            - name: ADMISSION_READ_TOKEN
              valueFrom:
                secretKeyRef:
                  name: admission-caller-tokens
                  key: reader-token
          ports:
            - name: metrics
              containerPort: 9093
          livenessProbe:
            httpGet:
              path: /healthz
              port: metrics
            initialDelaySeconds: 2
            periodSeconds: 5
          readinessProbe:
            httpGet:
              path: /healthz
              port: metrics
            initialDelaySeconds: 2
            periodSeconds: 2
          resources:
            requests:
              cpu: 50m
              memory: 64Mi
            limits:
              cpu: 200m
              memory: 128Mi
          volumeMounts:
            - name: telemetry
              mountPath: /etc/gpu/telemetry
              readOnly: true
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop:
                - ALL
      volumes:
        - name: telemetry
          hostPath:
            path: %s
            type: Directory
---
apiVersion: v1
kind: Service
metadata:
  name: observer
  labels:
    app: observer
spec:
  selector:
    app: observer
  ports:
    - name: metrics
      port: 9093
      targetPort: metrics
""" % (
            self.namespace,
            self.lease_controller_image,
            self._closed_loop_manifest_args(flags),
            self.telemetry_host_path.as_posix(),
        )
        self.kubectl(["apply", "-f", "-"], input_text=manifest, timeout=30)
        self.kubectl(
            ["rollout", "status", "deployment/observer", "--timeout=180s"],
            timeout=200,
        )

    def _deploy_closed_loop(self) -> None:
        baseline = self.closed_loop_baseline
        release_baseline = int(baseline["used_mib"]) + int(baseline["tolerance_mib"])
        self._prepare_closed_loop_declared()
        self._apply_closed_loop_collector()
        self._apply_closed_loop_webhook_tls()
        self._apply_closed_loop_admission()
        self._apply_closed_loop_extender()
        self._apply_closed_loop_gate_controller()
        self._apply_closed_loop_webhook()
        self._apply_closed_loop_observer(release_baseline)

    def _wait_closed_loop_snapshot_fresh(self, timeout: float = 60.0) -> None:
        deadline = time.monotonic() + timeout
        path = self._closed_loop_snapshot_path()
        while time.monotonic() < deadline:
            if path.is_file():
                try:
                    snapshot = json.loads(path.read_text(encoding="utf-8"))
                    sampled_at = int(snapshot.get("sampled_at_millis", 0))
                except (OSError, ValueError, TypeError):
                    sampled_at = 0
                if sampled_at > 0 and now_ms() - sampled_at <= 5000:
                    return
            time.sleep(0.5)
        raise HarnessError(
            "closed-loop collector snapshot is not fresh at %s" % path
        )

    def _closed_loop_status(
        self, base_url: str, token: Optional[str] = None
    ) -> Optional[Dict[str, Any]]:
        try:
            status, _text, parsed = self._http(
                base_url, "GET", "/status", token=token or self.reader_token
            )
        except HarnessError:
            return None
        if status != 200 or not isinstance(parsed, dict):
            return None
        return parsed

    @staticmethod
    def _closed_loop_find_lease(
        status: Optional[Dict[str, Any]], lease_id: str
    ) -> Optional[Dict[str, Any]]:
        if not status or not lease_id:
            return None
        for lease in status.get("leases", []):
            if isinstance(lease, dict) and lease.get("id") == lease_id:
                return lease
        return None

    def _closed_loop_observer_metrics(self, observer_url: str) -> str:
        try:
            status, text, _parsed = self._http(observer_url, "GET", "/metrics")
        except HarnessError:
            return ""
        return text if status == 200 else ""

    def _closed_loop_wait_gate_lease(
        self,
        pod_name: str,
        admission_url: str,
        deadline: float,
    ) -> Dict[str, Any]:
        result = {
            "lease_id": "",
            "pod_uid": "",
            "activated_before_gate_release": False,
            "scheduling_gate_removed": False,
            "lease_state": "",
            "pod_bound": False,
        }
        while time.monotonic() < deadline:
            pod = self._pod_json(pod_name)
            if pod is None:
                raise HarnessError("closed-loop Pod disappeared before lease activation")
            metadata = pod.get("metadata", {}) or {}
            spec = pod.get("spec", {}) or {}
            annotations = metadata.get("annotations", {}) or {}
            gates = [
                str(gate.get("name", ""))
                for gate in (spec.get("schedulingGates") or [])
                if isinstance(gate, dict)
            ]
            lease_id = str(annotations.get("gpu-reconcile/lease-id", "") or "")
            lease_card = str(annotations.get("gpu-reconcile/lease-card-id", "") or "")
            lease_node = str(annotations.get("gpu-reconcile/lease-node", "") or "")
            pod_uid = str(metadata.get("uid", "") or "")
            pod_bound = bool(spec.get("nodeName"))
            result["pod_bound"] = pod_bound
            if lease_id and not gates:
                status = self._closed_loop_status(admission_url)
                lease = self._closed_loop_find_lease(status, lease_id)
                if lease is not None:
                    state = str(lease.get("state", ""))
                    result["lease_state"] = state
                    if (
                        state == "active"
                        and pod_uid
                        and lease.get("pod_uid") == pod_uid
                        and lease_card == "%s/card-0" % self.node
                        and lease_node == self.node
                    ):
                        result.update(
                            {
                                "lease_id": lease_id,
                                "pod_uid": pod_uid,
                                "activated_before_gate_release": (
                                    not pod_bound or state == "active"
                                ),
                                "scheduling_gate_removed": True,
                            }
                        )
                        return result
            time.sleep(0.1)
        raise HarnessError("closed-loop Pod did not acquire an active lease and lose its gate")

    def _closed_loop_wait_startup(self, pod_name: str) -> Tuple[bool, str]:
        pod_bound = False
        deadline = time.monotonic() + 90
        while time.monotonic() < deadline:
            pod = self._pod_json(pod_name)
            if pod is None:
                raise HarnessError("closed-loop Pod disappeared before startup")
            spec = pod.get("spec", {}) or {}
            status = pod.get("status", {}) or {}
            phase = status.get("phase", "")
            if spec.get("nodeName"):
                pod_bound = True
            if phase == "Failed":
                raise HarnessError("closed-loop Pod failed before allocation")
            logs = self._pod_logs(pod_name) if phase == "Running" else ""
            if "ALLOCATED" in logs:
                return pod_bound, "succeeded"
            time.sleep(0.2)
        raise HarnessError("closed-loop Pod did not allocate within 90s")

    def _run_closed_loop_trial(
        self, trial: Dict[str, Any], admission_url: str, observer_url: str
    ) -> Dict[str, Any]:
        baseline = self.closed_loop_baseline
        baseline_used = int(baseline["used_mib"])
        tolerance = int(baseline["tolerance_mib"])
        pod_name = self._new_pod_name("closed-loop-rep%d" % int(trial["repeat"]))
        blocked_pod = self._new_pod_name("closed-loop-blocked")
        reuse_pod = self._new_pod_name("closed-loop-reuse")
        lease_id = ""
        pod_uid = ""
        controller_lease_created = False
        pod_uid_bound = False
        activated_before_gate_release = False
        scheduling_gate_removed = False
        pod_bound = False
        startup_result = "not_started"
        holding_used = 0
        delete_requested_ms = 0
        probe_offset_ms = 0
        nc_pod_present = False
        nc_device_released = False
        nc_lease_state = ""
        nc_observer_blocked = False
        nc_second_pod_bound = False
        pod_gone_ms = 0
        device_released_ms = 0
        lease_release_ms = 0
        terminal_state = ""
        premature_release = False
        observer_terminal_action_ok = False
        reuse_lease_created = False
        reuse_bound = False
        reuse_released = False
        try:
            manifest = self._closed_loop_probe_manifest(
                pod_name,
                protocol.LEASE_REQUEST_MIB,
                [
                    "--hold-seconds", str(protocol.LEASE_HOLD_SECONDS),
                    "--release-delay", str(protocol.LEASE_RELEASE_DELAY_SECONDS),
                    "--touch",
                ],
                grace=protocol.LEASE_TERMINATION_GRACE_SECONDS,
            )
            self._apply_pod(manifest)
            lease_info = self._closed_loop_wait_gate_lease(
                pod_name, admission_url, time.monotonic() + 90
            )
            lease_id = lease_info["lease_id"]
            pod_uid = lease_info["pod_uid"]
            controller_lease_created = bool(lease_id)
            pod_uid_bound = bool(pod_uid)
            activated_before_gate_release = bool(
                lease_info["activated_before_gate_release"]
            )
            scheduling_gate_removed = bool(lease_info["scheduling_gate_removed"])
            pod_bound, startup_result = self._closed_loop_wait_startup(pod_name)
            time.sleep(0.2)
            holding_gpu = query_gpu()
            holding_used = int(holding_gpu["used_mib"])
            if holding_used < baseline_used + protocol.LEASE_REQUEST_MIB // 2:
                raise HarnessError(
                    "closed-loop allocation is not visible in nvidia-smi (baseline %d, holding %d)"
                    % (baseline_used, holding_used)
                )
            delete_requested_ms = now_ms()
            self._delete_pod(
                pod_name,
                grace=protocol.LEASE_TERMINATION_GRACE_SECONDS,
                wait=False,
            )
            probe_at = (
                delete_requested_ms
                + protocol.CLOSED_LOOP_NEGATIVE_CONTROL_OFFSET_MS
            )
            probe_done = False
            blocked_created = False
            deadline_ms = delete_requested_ms + 100_000
            while now_ms() < deadline_ms:
                now = now_ms()
                pod = self._pod_json(pod_name)
                if pod is None and not pod_gone_ms:
                    pod_gone_ms = now
                status = self._closed_loop_status(admission_url)
                lease = self._closed_loop_find_lease(status, lease_id)
                if lease is not None:
                    if not probe_done:
                        nc_lease_state = str(lease.get("state", ""))
                    if lease.get("state") in ("released", "expired", "failed") and not lease_release_ms:
                        lease_release_ms = now
                        terminal_state = str(lease.get("state", ""))
                metrics_text = self._closed_loop_observer_metrics(observer_url)
                if (
                    'lease_controller_evidence_blocked_total{action="abort",reason="device_release_unconfirmed"}'
                    in metrics_text
                    or 'lease_controller_evidence_blocked_total{action="complete",reason="device_release_unconfirmed"}'
                    in metrics_text
                ):
                    nc_observer_blocked = True
                current_gpu = query_gpu()
                if (
                    int(current_gpu["used_mib"]) <= baseline_used + tolerance
                    and not device_released_ms
                ):
                    device_released_ms = now
                if not probe_done and now >= probe_at:
                    probe_done = True
                    probe_offset_ms = now
                    nc_pod_present = pod is not None
                    nc_device_released = bool(device_released_ms)
                    status = self._closed_loop_status(admission_url)
                    lease = self._closed_loop_find_lease(status, lease_id)
                    nc_lease_state = str(lease.get("state", "")) if lease else ""
                    metrics_text = self._closed_loop_observer_metrics(observer_url)
                    nc_observer_blocked = nc_observer_blocked or (
                        'lease_controller_evidence_blocked_total{action="abort",reason="device_release_unconfirmed"}'
                        in metrics_text
                        or 'lease_controller_evidence_blocked_total{action="complete",reason="device_release_unconfirmed"}'
                        in metrics_text
                    )
                    if not blocked_created:
                        blocked_manifest = self._closed_loop_probe_manifest(
                            blocked_pod,
                            protocol.LEASE_REQUEST_MIB,
                            ["--hold-seconds", "5", "--touch"],
                        )
                        self._apply_pod(blocked_manifest)
                        blocked_created = True
                    block_deadline = time.monotonic() + 5
                    while time.monotonic() < block_deadline:
                        blocked_json = self._pod_json(blocked_pod)
                        if blocked_json is None:
                            break
                        b_spec = blocked_json.get("spec", {}) or {}
                        b_meta = blocked_json.get("metadata", {}) or {}
                        b_ann = b_meta.get("annotations", {}) or {}
                        if b_spec.get("nodeName") or b_ann.get("gpu-reconcile/lease-id"):
                            nc_second_pod_bound = True
                            break
                        time.sleep(0.2)
                    self._delete_pod(blocked_pod, grace=0, wait=True)
                if lease_release_ms and device_released_ms and pod_gone_ms:
                    break
                time.sleep(0.2)
            if not pod_gone_ms or not device_released_ms or not lease_release_ms:
                raise HarnessError(
                    "closed-loop trial did not observe Pod-gone, device release, and terminal lease "
                    "(pod_gone=%d device_released=%d lease_release=%d)"
                    % (pod_gone_ms, device_released_ms, lease_release_ms)
                )
            observer_terminal_action_ok = False
            action_deadline = time.monotonic() + 10
            while time.monotonic() < action_deadline:
                metrics_text = self._closed_loop_observer_metrics(observer_url)
                if re.search(
                    r'lease_controller_actions_total\{action="(complete|abort)",outcome="ok"\} [1-9][0-9]*',
                    metrics_text,
                ):
                    observer_terminal_action_ok = True
                    break
                time.sleep(0.2)
            premature_release = bool(
                device_released_ms and lease_release_ms < device_released_ms
            )
            reuse_deadline = time.monotonic() + 90
            reuse_manifest = self._closed_loop_probe_manifest(
                reuse_pod,
                protocol.LEASE_REQUEST_MIB,
                ["--hold-seconds", "10", "--release-delay", "2", "--touch"],
                grace=10,
            )
            self._apply_pod(reuse_manifest)
            reuse_info = self._closed_loop_wait_gate_lease(
                reuse_pod, admission_url, reuse_deadline
            )
            reuse_lease_id = reuse_info["lease_id"]
            reuse_lease_created = bool(
                reuse_lease_id and reuse_lease_id != lease_id
            )
            reuse_bound, _reuse_startup = self._closed_loop_wait_startup(reuse_pod)
            self._delete_pod(reuse_pod, grace=10, wait=True)
            release_deadline = time.monotonic() + 60
            while time.monotonic() < release_deadline:
                status = self._closed_loop_status(admission_url)
                lease = self._closed_loop_find_lease(status, reuse_lease_id)
                if lease is not None and lease.get("state") in ("released", "expired", "failed"):
                    reuse_released = True
                    break
                time.sleep(0.2)
        finally:
            for leftover in (pod_name, blocked_pod, reuse_pod):
                if leftover and self._pod_json(leftover) is not None:
                    self._delete_pod(leftover, grace=0, wait=True)
        release_after_observations = bool(
            lease_release_ms
            and pod_gone_ms
            and device_released_ms
            and lease_release_ms >= max(pod_gone_ms, device_released_ms)
        )
        harness_mutations = 0
        observed_by = (
            OBSERVER_CALLER_NAME
            if observer_terminal_action_ok and harness_mutations == 0
            else ""
        )
        return {
            "trial_id": trial["trial_id"],
            "arm": trial["arm"],
            "repeat": trial["repeat"],
            "order": trial["order"],
            "preflight_components_ready": bool(
                getattr(self, "closed_loop_components_ready", False)
            ),
            "baseline_samples": int(baseline["samples"]),
            "baseline_drift_mib": int(baseline["drift_mib"]),
            "baseline_stable": bool(baseline["stable"]),
            "controller_lease_created": controller_lease_created,
            "pod_uid_bound": pod_uid_bound,
            "activated_before_gate_release": activated_before_gate_release,
            "scheduling_gate_removed": scheduling_gate_removed,
            "pod_bound": pod_bound,
            "startup_result": startup_result,
            "holding_used_mib": holding_used,
            "delete_requested_ms": delete_requested_ms,
            "negative_control_offset_ms": probe_offset_ms,
            "negative_control_pod_present": nc_pod_present,
            "negative_control_device_released": nc_device_released,
            "negative_control_lease_state": nc_lease_state,
            "negative_control_observer_blocked": nc_observer_blocked,
            "negative_control_second_pod_bound": nc_second_pod_bound,
            "premature_release": premature_release,
            "pod_gone_ms": pod_gone_ms,
            "device_released_ms": device_released_ms,
            "lease_release_ms": lease_release_ms,
            "terminal_state": terminal_state,
            "release_after_observations": release_after_observations,
            "observed_by": observed_by,
            "observer_terminal_action_ok": observer_terminal_action_ok,
            "post_release_reuse_lease_created": reuse_lease_created,
            "post_release_reuse_bound": reuse_bound,
            "post_release_reuse_released": reuse_released,
            "harness_lease_mutation_requests": harness_mutations,
            "notes": "",
        }

    def run_closed_loop(self) -> Dict[str, Any]:
        self.closed_loop_baseline = self._sample_closed_loop_baseline()
        self.metadata["baseline"] = self.closed_loop_baseline
        if not self.closed_loop_baseline["stable"]:
            raise HarnessError(
                "baseline drift %d MiB exceeds tolerance %d MiB; stop before closed-loop trials"
                % (
                    self.closed_loop_baseline["drift_mib"],
                    self.closed_loop_baseline["tolerance_mib"],
                )
            )
        self._deploy_closed_loop()
        self._wait_closed_loop_snapshot_fresh()
        self.closed_loop_components_ready = True
        self.metadata["components_ready"] = True
        admission_port = self._start_port_forward("admission", 8080)
        observer_port = self._start_port_forward("observer", 9093)
        admission_url = "http://127.0.0.1:%d" % admission_port
        observer_url = "http://127.0.0.1:%d" % observer_port
        rows: List[Dict[str, Any]] = []
        try:
            for trial in protocol.build_closed_loop_order():
                row = self._run_closed_loop_trial(trial, admission_url, observer_url)
                rows.append(row)
                self.all_rows["closed_loop"] = rows
                write_csv_file(
                    self.output_dir / "closed_loop_trials.csv",
                    protocol.CLOSED_LOOP_COLUMNS,
                    rows,
                )
                print(
                    "closed loop: %s baseline_drift=%d premature_release=%s reuse=%s"
                    % (
                        row["trial_id"],
                        row["baseline_drift_mib"],
                        row["premature_release"],
                        row["post_release_reuse_released"],
                    ),
                    file=sys.stderr,
                )
        finally:
            write_csv_file(
                self.output_dir / "closed_loop_trials.csv",
                protocol.CLOSED_LOOP_COLUMNS,
                rows,
            )
            self._stop_port_forwards()
        summary = protocol.summarize_closed_loop(rows)
        self.metadata["telemetry"] = {
            "source": "collector",
            "snapshot_path": "/var/lib/gpu/telemetry/snapshot.json",
            "snapshot_refreshes": self.telemetry_samples,
            "refresh_errors": self.telemetry_errors,
            "last_error": self.telemetry_last_error,
        }
        write_json_file(self.output_dir / "closed_loop_summary.json", summary)
        return summary

    def _http(self, base_url: str, method: str, path: str, payload: Optional[Dict[str, Any]] = None,
              token: Optional[str] = None) -> Tuple[int, str, Optional[Dict[str, Any]]]:
        data = None
        headers = request_headers(token, payload)
        if payload is not None:
            data = json.dumps(payload).encode("utf-8")
        request = urllib.request.Request(base_url + path, data=data, headers=headers, method=method)
        deadline = time.monotonic() + 8
        while True:
            try:
                with urllib.request.urlopen(request, timeout=15) as response:
                    text = response.read().decode("utf-8", "replace")
                    status = response.status
                break
            except urllib.error.HTTPError as error:
                status = error.code
                text = error.read().decode("utf-8", "replace")
                break
            except Exception as error:
                if isinstance(error, urllib.error.URLError) and time.monotonic() < deadline:
                    time.sleep(0.2)
                    continue
                raise HarnessError("HTTP %s %s failed: %s" % (method, path, error)) from error
        parsed = None
        try:
            parsed = json.loads(text)
        except json.JSONDecodeError:
            parsed = None
        return status, text, parsed

    def _status_leases(self, base_url: str, token: Optional[str] = None) -> Dict[str, Any]:
        status, text, parsed = self._http(base_url, "GET", "/status", token=token)
        if status != 200 or not isinstance(parsed, dict):
            raise HarnessError("admission status failed (%d): %s" % (status, text[:200]))
        return parsed

    def _lease_point(self, base_url: str, method: str, path: str, payload: Dict[str, Any],
                     token: Optional[str] = None) -> Tuple[int, str, Optional[Dict[str, Any]]]:
        return self._http(base_url, method, path, payload, token=token)

    def _run_lease_trial(
        self,
        arm: str,
        repeat: int,
        order: int,
        base_url: str,
    ) -> Dict[str, Any]:
        baseline = query_gpu()
        if baseline["free_mib"] < (
            protocol.LEASE_REQUEST_MIB + protocol.LEASE_MARGIN_MIB + protocol.COLLECT_RESERVE_MIB
        ):
            raise HarnessError("free memory is too low for lease request %d MiB" % protocol.LEASE_REQUEST_MIB)
        owner_token = self.owner_token if arm == "evidence_gated" else None
        observer_token = self.observer_token if arm == "evidence_gated" else None
        status_before, _text, parsed_before = self._http(
            base_url, "GET", "/status", token=owner_token
        )
        if status_before != 200 or not isinstance(parsed_before, dict) or parsed_before.get("live", 0) != 0:
            raise HarnessError("admission service is not idle before lease trial")
        card_id = "%s/card-0" % self.node
        pod_name = self._new_pod_name("lease-%s-rep%d" % ("timer" if arm == "timer_only" else "evidence", repeat))
        lease_id = ""
        pod_uid = ""
        lease_reserved_ms = 0
        lease_bound_ms = 0
        lease_activated_ms = 0
        scheduling_gate_released_ms = 0
        pod_uid_bound = False
        activated_before_allocation = False
        pod_started = False
        delete_requested_ms = 0
        pod_gone_ms = 0
        device_released_ms = 0
        lease_release_ms = 0
        lease_state = ""
        last_heartbeat = 0.0
        holding_used_mib = 0
        probe_fields = {
            "probe_offset_ms": 0,
            "probe_pod_present": False,
            "probe_device_released": False,
            "probe_measured_used_mib": 0,
            "lease_state_before_probe": "",
            "second_admit_status": 0,
            "second_admit_decision": "",
            "premature_reuse": False,
            "missing_evidence_status": "",
            "partial_evidence_status": "",
            "missing_evidence_blocked": False,
            "partial_evidence_blocked": False,
            "complete_evidence_status": "",
            "owner_evidence_status": "",
            "owner_evidence_blocked": False,
            "evidence_pod_uid_matched": False,
            "observed_by": "",
        }

        def heartbeat(force: bool = False) -> None:
            nonlocal last_heartbeat
            now = time.monotonic()
            if not force and now - last_heartbeat < 0.8:
                return
            status, text, _parsed = self._lease_point(
                base_url, "POST", "/heartbeat",
                {"lease_id": lease_id, "request_id": "hb-%s-%d" % (pod_name, int(now * 1000))},
                token=owner_token,
            )
            if status != 200:
                raise HarnessError("lease heartbeat failed (%d): %s" % (status, text[:200]))
            last_heartbeat = now

        try:
            reserve_payload = {
                "pod": {
                    "id": pod_name,
                    "slices": 1,
                    "memory_mib": protocol.LEASE_REQUEST_MIB,
                    "deadline_ms": 0,
                    "tenant": "experiment",
                    "sensitive": False,
                },
                "card_id": card_id,
                "node": self.node,
                "request_id": "reserve-%s" % pod_name,
            }
            reserve_status, reserve_text, reserve_parsed = self._lease_point(
                base_url, "POST", "/reserve", reserve_payload, token=owner_token
            )
            if reserve_status != 200 or not isinstance(reserve_parsed, dict):
                raise HarnessError("lease reserve failed (%d): %s" % (reserve_status, reserve_text[:200]))
            reserved_lease = reserve_parsed.get("lease")
            if not isinstance(reserved_lease, dict) or not reserved_lease.get("id"):
                raise HarnessError("lease reserve response has no lease id")
            if reserved_lease.get("state") != "pending":
                raise HarnessError(
                    "lease reserve did not create a pending lease (state %r)"
                    % reserved_lease.get("state")
                )
            lease_id = reserved_lease["id"]
            lease_reserved_ms = now_ms()
            heartbeat(force=True)
            manifest = self._probe_pod_manifest(
                pod_name,
                protocol.LEASE_REQUEST_MIB,
                [
                    "--hold-seconds", str(protocol.LEASE_HOLD_SECONDS),
                    "--release-delay", str(protocol.LEASE_RELEASE_DELAY_SECONDS),
                    "--touch",
                ],
                grace=protocol.LEASE_TERMINATION_GRACE_SECONDS,
                custom_scheduler=False,
                scheduling_gate=protocol.LEASE_SCHEDULING_GATE,
            )
            self._apply_pod(manifest)
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline:
                heartbeat()
                pod = self._pod_json(pod_name)
                if pod is None:
                    raise HarnessError("lease probe pod disappeared before receiving a UID")
                pod_uid = str(pod.get("metadata", {}).get("uid", "") or "")
                if pod_uid:
                    spec = pod.get("spec", {}) or {}
                    gates = [
                        str(gate.get("name", ""))
                        for gate in (spec.get("schedulingGates") or [])
                        if isinstance(gate, dict)
                    ]
                    if protocol.LEASE_SCHEDULING_GATE not in gates:
                        raise HarnessError(
                            "lease probe pod is missing scheduling gate %s"
                            % protocol.LEASE_SCHEDULING_GATE
                        )
                    if spec.get("nodeName"):
                        raise HarnessError("lease probe pod was scheduled before the lease activated")
                    break
                time.sleep(0.1)
            if not pod_uid:
                raise HarnessError("lease probe pod did not receive a Pod UID")
            bind_status, bind_text, bind_parsed = self._lease_point(
                base_url, "POST", "/bind",
                {"lease_id": lease_id, "pod_uid": pod_uid, "request_id": "bind-%s" % pod_name},
                token=owner_token,
            )
            if bind_status != 200 or not isinstance(bind_parsed, dict):
                raise HarnessError("lease bind failed (%d): %s" % (bind_status, bind_text[:200]))
            bound_lease = bind_parsed.get("lease")
            if not isinstance(bound_lease, dict) or bound_lease.get("pod_uid") != pod_uid:
                raise HarnessError("lease bind did not store the real Pod UID")
            pod_uid_bound = True
            lease_bound_ms = now_ms()
            heartbeat(force=True)
            activation_gpu = query_gpu()
            activated_before_allocation = bool(
                activation_gpu["used_mib"]
                <= baseline["used_mib"] + protocol.LEASE_MEMORY_TOLERANCE_MIB
            )
            if not activated_before_allocation:
                raise HarnessError(
                    "device memory was held before lease activation (baseline %d, used %d)"
                    % (baseline["used_mib"], activation_gpu["used_mib"])
                )
            pod_before_activate = self._pod_json(pod_name)
            if pod_before_activate is None or (pod_before_activate.get("spec", {}) or {}).get("nodeName"):
                raise HarnessError("lease probe pod was scheduled before lease activation")
            activate_status, activate_text, activate_parsed = self._lease_point(
                base_url, "POST", "/activate",
                {"lease_id": lease_id, "request_id": "activate-%s" % pod_name},
                token=owner_token,
            )
            if activate_status != 200 or not isinstance(activate_parsed, dict):
                raise HarnessError("lease activate failed (%d): %s" % (activate_status, activate_text[:200]))
            activated_lease = activate_parsed.get("lease")
            if not isinstance(activated_lease, dict) or activated_lease.get("state") != "active":
                raise HarnessError("lease activate did not return an active lease")
            if activated_lease.get("pod_uid") != pod_uid:
                raise HarnessError("lease activation lost the bound Pod UID")
            lease_activated_ms = now_ms()
            self._release_scheduling_gate(pod_name)
            scheduling_gate_released_ms = now_ms()
            deadline = time.monotonic() + 90
            while time.monotonic() < deadline:
                heartbeat()
                pod = self._pod_json(pod_name)
                if pod is None:
                    raise HarnessError("lease probe pod disappeared before holding memory")
                phase = pod.get("status", {}).get("phase", "")
                if phase == "Failed":
                    raise HarnessError("lease probe pod failed before allocation")
                logs = self._pod_logs(pod_name) if phase == "Running" else ""
                if "ALLOCATED" in logs:
                    pod_started = True
                    break
                time.sleep(0.2)
            if not pod_started:
                raise HarnessError("lease probe pod did not allocate within 90s")
            time.sleep(0.2)
            holding_gpu = query_gpu()
            holding_used_mib = holding_gpu["used_mib"]
            if holding_used_mib < baseline["used_mib"] + protocol.LEASE_REQUEST_MIB // 2:
                raise HarnessError(
                    "lease probe allocation is not visible in nvidia-smi (baseline %d, holding %d)"
                    % (baseline["used_mib"], holding_used_mib)
                )
            heartbeat(force=True)
            delete_requested_ms = now_ms()
            self._delete_pod(pod_name, grace=protocol.LEASE_TERMINATION_GRACE_SECONDS, wait=False)
            probe_at = delete_requested_ms + protocol.LEASE_PROBE_OFFSET_MS
            deadline = delete_requested_ms + 60_000
            release_confirmations = 0
            probe_done = False
            evidence_release_sent = False
            last_gpu_used = holding_used_mib
            while now_ms() < deadline:
                now = now_ms()
                pod = self._pod_json(pod_name)
                if pod is None and not pod_gone_ms:
                    pod_gone_ms = now
                status, _text, parsed_status = self._http(
                    base_url, "GET", "/status", token=owner_token
                )
                if status == 200 and isinstance(parsed_status, dict):
                    for lease in parsed_status.get("leases", []):
                        if lease.get("id") == lease_id:
                            lease_state = lease.get("state", "")
                            if lease_state in ("released", "expired", "failed") and not lease_release_ms:
                                lease_release_ms = now
                            break
                current_gpu = query_gpu()
                last_gpu_used = current_gpu["used_mib"]
                if last_gpu_used <= baseline["used_mib"] + protocol.LEASE_MEMORY_TOLERANCE_MIB:
                    release_confirmations += 1
                    if release_confirmations >= 2 and not device_released_ms:
                        device_released_ms = now
                else:
                    release_confirmations = 0
                if not probe_done and now >= probe_at:
                    probe_done = True
                    probe_fields["probe_offset_ms"] = now
                    probe_fields["probe_pod_present"] = pod is not None
                    probe_fields["probe_device_released"] = bool(device_released_ms)
                    probe_fields["probe_measured_used_mib"] = last_gpu_used
                    probe_fields["lease_state_before_probe"] = lease_state
                    if arm == "evidence_gated":
                        missing_status, missing_text, _missing = self._lease_point(
                            base_url, "POST", "/complete",
                            {"lease_id": lease_id, "request_id": "probe-missing-%s" % pod_name},
                            token=observer_token,
                        )
                        probe_fields["missing_evidence_status"] = str(missing_status)
                        probe_fields["missing_evidence_blocked"] = (
                            missing_status == 409 and "terminal_evidence" in missing_text
                        )
                        partial_evidence = build_terminal_evidence(
                            pod_gone=True,
                            device_released=False,
                            observed_at_millis=now,
                            pod_uid=pod_uid,
                            lease_id=lease_id,
                            card_id=card_id,
                            node=self.node,
                        )
                        partial_status, partial_text, _partial = self._lease_point(
                            base_url, "POST", "/complete",
                            {
                                "lease_id": lease_id,
                                "request_id": "probe-partial-%s" % pod_name,
                                "terminal_evidence": partial_evidence,
                            },
                            token=observer_token,
                        )
                        probe_fields["partial_evidence_status"] = str(partial_status)
                        probe_fields["partial_evidence_blocked"] = (
                            partial_status == 409 and "terminal_evidence" in partial_text
                        )
                        owner_evidence = build_terminal_evidence(
                            pod_gone=True,
                            device_released=True,
                            observed_at_millis=now,
                            pod_uid=pod_uid,
                            lease_id=lease_id,
                            card_id=card_id,
                            node=self.node,
                        )
                        owner_status, owner_text, _owner = self._lease_point(
                            base_url, "POST", "/complete",
                            {
                                "lease_id": lease_id,
                                "request_id": "probe-owner-%s" % pod_name,
                                "terminal_evidence": owner_evidence,
                            },
                            token=owner_token,
                        )
                        probe_fields["owner_evidence_status"] = str(owner_status)
                        probe_fields["owner_evidence_blocked"] = (
                            owner_status == 403 and "evidence observer" in owner_text
                        )
                        if owner_status != 403:
                            raise HarnessError(
                                "owner terminal evidence was not rejected with 403 (%d): %s"
                                % (owner_status, owner_text[:200])
                            )
                    reuse_payload, reuse_pod_uid = build_reuse_admit_payload(
                        pod_name, card_id, self.node, protocol.LEASE_REQUEST_MIB
                    )
                    reuse_status, _reuse_text, reuse_parsed = self._lease_point(
                        base_url, "POST", "/admit", reuse_payload, token=owner_token
                    )
                    probe_fields["second_admit_status"] = reuse_status
                    admitted_reuse = reuse_status == 200 and isinstance(reuse_parsed, dict)
                    probe_fields["second_admit_decision"] = "admitted" if admitted_reuse else "rejected"
                    probe_fields["premature_reuse"] = admitted_reuse
                    if admitted_reuse:
                        probe_lease_id = reuse_parsed["lease"]["id"]
                        abort_status, _abort_text, _abort = self._lease_point(
                            base_url, "POST", "/abort",
                            {"lease_id": probe_lease_id, "request_id": "cleanup-%s" % pod_name},
                            token=owner_token,
                        )
                        if abort_status != 200 and arm == "evidence_gated":
                            cleanup_evidence = build_terminal_evidence(
                                pod_gone=True,
                                device_released=True,
                                observed_at_millis=now_ms(),
                                pod_uid=reuse_pod_uid,
                                lease_id=probe_lease_id,
                                card_id=card_id,
                                node=self.node,
                            )
                            self._lease_point(
                                base_url, "POST", "/abort",
                                {
                                    "lease_id": probe_lease_id,
                                    "request_id": "cleanup-evidence-%s" % pod_name,
                                    "terminal_evidence": cleanup_evidence,
                                },
                                token=observer_token,
                            )
                if arm == "evidence_gated":
                    if pod_gone_ms and device_released_ms and not evidence_release_sent:
                        evidence_ready_ms = max(pod_gone_ms, device_released_ms)
                        evidence_sent_ms = now_ms()
                        if evidence_sent_ms < evidence_ready_ms:
                            evidence_sent_ms = evidence_ready_ms
                        complete_evidence = build_terminal_evidence(
                            pod_gone=True,
                            device_released=True,
                            observed_at_millis=evidence_sent_ms,
                            pod_uid=pod_uid,
                            lease_id=lease_id,
                            card_id=card_id,
                            node=self.node,
                        )
                        complete_status, complete_text, complete_parsed = self._lease_point(
                            base_url, "POST", "/complete",
                            {
                                "lease_id": lease_id,
                                "request_id": "complete-%s" % pod_name,
                                "terminal_evidence": complete_evidence,
                            },
                            token=observer_token,
                        )
                        probe_fields["complete_evidence_status"] = str(complete_status)
                        if complete_status != 200 or not isinstance(complete_parsed, dict):
                            raise HarnessError(
                                "evidence completion failed (%d): %s" % (complete_status, complete_text[:200])
                            )
                        completed_lease = complete_parsed.get("lease")
                        if not isinstance(completed_lease, dict) or completed_lease.get("state") != "released":
                            raise HarnessError("completion did not return a released lease")
                        pod_uid_matched = bool(
                            pod_uid and completed_lease.get("pod_uid") == pod_uid
                        )
                        probe_fields["evidence_pod_uid_matched"] = pod_uid_matched
                        if not pod_uid_matched:
                            raise HarnessError("observer completion did not preserve the bound Pod UID")
                        probe_fields["observed_by"] = OBSERVER_CALLER_NAME
                        lease_release_ms = now_ms()
                        lease_state = "released"
                        evidence_release_sent = True
                        self._lease_trial_evidence_times = {
                            "evidence_ready_ms": evidence_ready_ms,
                            "evidence_sent_ms": evidence_sent_ms,
                        }
                        break
                else:
                    # Timer arm: wait for both observations and the timer expiry.
                    if pod_gone_ms and device_released_ms and lease_release_ms:
                        break
                time.sleep(0.2)
            if not (pod_gone_ms and device_released_ms):
                raise HarnessError(
                    "lease trial did not observe pod gone and device release (pod_gone=%d device_released=%d)"
                    % (pod_gone_ms, device_released_ms)
                )
            if arm == "evidence_gated":
                if not evidence_release_sent:
                    raise HarnessError("evidence-gated completion did not run")
            else:
                if not lease_release_ms:
                    raise HarnessError("timer-only lease did not expire before timeout")
            # Replay / duplicate completion checks and post-release capacity probes.
            if arm == "evidence_gated":
                replay_evidence = build_terminal_evidence(
                    pod_gone=True,
                    device_released=True,
                    observed_at_millis=self._lease_trial_evidence_times["evidence_sent_ms"],
                    pod_uid=pod_uid,
                    lease_id=lease_id,
                    card_id=card_id,
                    node=self.node,
                )
                replay_status, _replay_text, replay_parsed = self._lease_point(
                    base_url, "POST", "/complete",
                    {
                        "lease_id": lease_id,
                        "request_id": "complete-%s" % pod_name,
                        "terminal_evidence": replay_evidence,
                    },
                    token=observer_token,
                )
                complete_replay_replayed = bool(
                    replay_status == 200 and isinstance(replay_parsed, dict)
                    and replay_parsed.get("replayed") is True
                )
            else:
                complete_replay_replayed = False
            status_snapshot = self._status_leases(base_url, token=owner_token)
            revision_before = status_snapshot.get("revision", 0)
            duplicate_evidence = build_terminal_evidence(
                pod_gone=True,
                device_released=True,
                observed_at_millis=now_ms(),
                pod_uid=pod_uid,
                lease_id=lease_id,
                card_id=card_id,
                node=self.node,
            )
            duplicate_status, _duplicate_text, _duplicate = self._lease_point(
                base_url, "POST", "/complete",
                {
                    "lease_id": lease_id,
                    "request_id": "duplicate-%s" % pod_name,
                    "terminal_evidence": duplicate_evidence,
                },
                token=observer_token,
            )
            status_after = self._status_leases(base_url, token=owner_token)
            revision_after = status_after.get("revision", 0)
            post_live = int(status_after.get("live", 0))
            reserve_a = self._lease_point(
                base_url, "POST", "/reserve",
                {
                    "pod": {
                        "id": "%s-post-a" % pod_name,
                        "slices": 1,
                        "memory_mib": protocol.LEASE_REQUEST_MIB,
                        "deadline_ms": 0,
                        "tenant": "experiment",
                        "sensitive": False,
                    },
                    "card_id": card_id,
                    "node": self.node,
                    "request_id": "post-a-%s" % pod_name,
                },
                token=owner_token,
            )
            reserve_b = self._lease_point(
                base_url, "POST", "/reserve",
                {
                    "pod": {
                        "id": "%s-post-b" % pod_name,
                        "slices": 1,
                        "memory_mib": protocol.LEASE_REQUEST_MIB,
                        "deadline_ms": 0,
                        "tenant": "experiment",
                        "sensitive": False,
                    },
                    "card_id": card_id,
                    "node": self.node,
                    "request_id": "post-b-%s" % pod_name,
                },
                token=owner_token,
            )
            if reserve_a[0] == 200 and isinstance(reserve_a[2], dict):
                post_a_id = reserve_a[2]["lease"]["id"]
                self._lease_point(
                    base_url, "POST", "/unreserve",
                    {"lease_id": post_a_id, "request_id": "unreserve-a-%s" % pod_name},
                    token=owner_token,
                )
            if reserve_b[0] == 200 and isinstance(reserve_b[2], dict):
                self._lease_point(
                    base_url, "POST", "/unreserve",
                    {"lease_id": reserve_b[2]["lease"]["id"], "request_id": "unreserve-b-%s" % pod_name},
                    token=owner_token,
                )
            evidence_ready_ms = getattr(self, "_lease_trial_evidence_times", {}).get("evidence_ready_ms", 0)
            evidence_sent_ms = getattr(self, "_lease_trial_evidence_times", {}).get("evidence_sent_ms", 0)
            if arm != "evidence_gated":
                evidence_ready_ms = 0
                evidence_sent_ms = 0
            device_release_to_capacity = lease_release_ms - device_released_ms
            premature_release = lease_release_ms < device_released_ms
            return {
                "trial_id": "lease-%s-rep%d-%s" % (arm, repeat, pod_name),
                "arm": arm,
                "repeat": repeat,
                "order": order,
                "workload_request_mib": protocol.LEASE_REQUEST_MIB,
                "baseline_used_mib": baseline["used_mib"],
                "holding_used_mib": holding_used_mib,
                "delete_requested_ms": delete_requested_ms,
                "lease_reserved_ms": lease_reserved_ms,
                "lease_bound_ms": lease_bound_ms,
                "lease_activated_ms": lease_activated_ms,
                "scheduling_gate_released_ms": scheduling_gate_released_ms,
                "pod_uid_bound": pod_uid_bound,
                "activated_before_allocation": activated_before_allocation,
                **probe_fields,
                "pod_gone_ms": pod_gone_ms,
                "device_released_ms": device_released_ms,
                "evidence_ready_ms": evidence_ready_ms,
                "evidence_sent_ms": evidence_sent_ms,
                "lease_release_ms": lease_release_ms,
                "device_release_to_capacity_return_ms": device_release_to_capacity,
                "premature_release": premature_release,
                "premature_release_ms": max(0, device_released_ms - lease_release_ms),
                "post_release_live_leases": post_live,
                "post_release_reserve_ok": reserve_a[0] == 200,
                "post_release_second_reserve_rejected": reserve_b[0] == 409,
                "duplicate_complete_rejected": duplicate_status == 409,
                "complete_replay_replayed": complete_replay_replayed,
                "revision_before_duplicate": revision_before,
                "revision_after_duplicate": revision_after,
                "notes": "timer_only" if arm == "timer_only" else "evidence_gated",
            }
        finally:
            if pod_name:
                pod = self._pod_json(pod_name)
                if pod is not None:
                    self._delete_pod(pod_name, grace=0, wait=True)
            self._lease_trial_evidence_times = {}
            # Make sure the card is idle before the next paired trial.
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline:
                current = query_gpu()
                if current["used_mib"] <= baseline["used_mib"] + protocol.LEASE_MEMORY_TOLERANCE_MIB:
                    break
                time.sleep(0.2)

    def run_lease(self) -> Dict[str, Any]:
        gpu = query_gpu()
        self._admission_snapshot_configmap(gpu["total_mib"], gpu["used_mib"], gpu["free_mib"])
        self._apply_admission_callers()
        self._apply_admission("admission-timer", "timer_only")
        self._apply_admission("admission-evidence", "evidence_gated")
        timer_port = self._start_port_forward("admission-timer", 8080)
        evidence_port = self._start_port_forward("admission-evidence", 8080)
        rows: List[Dict[str, Any]] = []
        try:
            for item in protocol.build_lease_order():
                base_url = "http://127.0.0.1:%d" % (
                    timer_port if item["arm"] == "timer_only" else evidence_port
                )
                row = self._run_lease_trial(item["arm"], item["repeat"], item["order"], base_url)
                rows.append(row)
                self.all_rows["lease"] = rows
                write_csv_file(self.output_dir / "lease_trials.csv", protocol.LEASE_COLUMNS, rows)
                print(
                    "lease: %s repeat=%d premature_reuse=%s premature_release=%s"
                    % (row["arm"], row["repeat"], row["premature_reuse"], row["premature_release"]),
                    file=sys.stderr,
                )
        finally:
            write_csv_file(self.output_dir / "lease_trials.csv", protocol.LEASE_COLUMNS, rows)
            self._stop_port_forwards()
        summary = protocol.summarize_lease(rows)
        write_json_file(self.output_dir / "lease_summary.json", summary)
        return summary

    def run_all(self) -> Dict[str, Any]:
        try:
            self.preflight()
            self.setup_cluster()
            gate_summary = self.run_cluster_gate()
            lease_summary = self.run_lease()
            self.metadata["status"] = "complete"
            self.metadata["finished_at"] = timeless_now()
            summary = {
                "schema": "single-node-cluster-summary/v1",
                "cluster_gate": gate_summary,
                "lease": lease_summary,
            }
            write_json_file(self.output_dir / "summary.json", summary)
            write_json_file(self.output_dir / "metadata.json", self.metadata)
            all_holds = (
                all(item["holds"] for item in gate_summary["criteria"])
                and all(item["holds"] for item in lease_summary["criteria"])
            )
            actual_failure = bool(gate_summary["actual_startup_failure_observed"])
            return {
                "summary": summary,
                "all_holds": all_holds,
                "actual_failure": actual_failure,
            }
        except Exception as error:
            self.metadata["status"] = "error"
            self.metadata["error"] = str(error)[:400]
            self.metadata["finished_at"] = timeless_now()
            write_json_file(self.output_dir / "metadata.json", self.metadata)
            raise
        finally:
            self.close(self.args.keep_resources)

    def run_closed_loop_only(self) -> Dict[str, Any]:
        try:
            self.preflight()
            self.setup_cluster()
            summary = self.run_closed_loop()
            self.metadata["status"] = "complete"
            self.metadata["claim_grade"] = True
            self.metadata["finished_at"] = timeless_now()
            write_json_file(self.output_dir / "metadata.json", self.metadata)
            all_holds = all(item["holds"] for item in summary["criteria"])
            return {"summary": summary, "all_holds": all_holds}
        except Exception as error:
            self.metadata["status"] = "error"
            self.metadata["claim_grade"] = False
            self.metadata["error"] = str(error)[:400]
            self.metadata["finished_at"] = timeless_now()
            write_json_file(self.output_dir / "metadata.json", self.metadata)
            raise
        finally:
            self.close(self.args.keep_resources)

    def run_lease_only(self) -> Dict[str, Any]:
        try:
            self.preflight()
            self.setup_cluster()
            lease_summary = self.run_lease()
            self.metadata["status"] = "complete"
            self.metadata["finished_at"] = timeless_now()
            write_json_file(self.output_dir / "metadata.json", self.metadata)
            all_holds = all(item["holds"] for item in lease_summary["criteria"])
            return {"summary": lease_summary, "all_holds": all_holds}
        except Exception as error:
            self.metadata["status"] = "error"
            self.metadata["error"] = str(error)[:400]
            self.metadata["finished_at"] = timeless_now()
            write_json_file(self.output_dir / "metadata.json", self.metadata)
            raise
        finally:
            self.close(self.args.keep_resources)


def _tool_exists(name: str) -> bool:
    import shutil
    return shutil.which(name) is not None


def _port_open(port: int) -> bool:
    try:
        with socket.create_connection(("127.0.0.1", port), timeout=0.3):
            return True
    except OSError:
        return False


def _free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def command_cluster(args: argparse.Namespace) -> int:
    runner = ClusterRunner(args)
    result = runner.run_all()
    print(
        "cluster: wrote %s; criteria %s; actual_startup_failure_observed=%s"
        % (
            runner.output_dir,
            "hold" if result["all_holds"] else "failed",
            result["actual_failure"],
        ),
        file=sys.stderr,
    )
    require_actual_failure = bool(getattr(args, "require_actual_failure", False))
    if require_actual_failure and not result["actual_failure"]:
        print(
            "cluster: no declared-only out-of-memory startup failure at measured shortfall "
            "was observed; platform validity gate failed",
            file=sys.stderr,
        )
    return protocol.cluster_exit_code(
        result["all_holds"],
        result["actual_failure"],
        require_actual_failure,
    )


def command_lease(args: argparse.Namespace) -> int:
    runner = ClusterRunner(args, lease_only=True)
    result = runner.run_lease_only()
    metadata = runner.metadata
    print(
        "lease: wrote %s; criteria %s; mode=%s claim_grade=%s evidence_scope=%s"
        % (
            runner.output_dir,
            "hold" if result["all_holds"] else "failed",
            metadata.get("mode", ""),
            metadata.get("claim_grade", ""),
            metadata.get("evidence_scope", ""),
        ),
        file=sys.stderr,
    )
    return 0 if result["all_holds"] else 3


def command_closed_loop(args: argparse.Namespace) -> int:
    if not getattr(args, "owner_approved", False):
        raise HarnessError(
            "native closed-loop deployment phase is owner-gated; pass --owner-approved "
            "after explicit owner approval"
        )
    approval = approval_record_from_args(args)
    error = protocol.native_approval_error(
        approval, protocol.CLOSED_LOOP_APPROVAL_SCOPE
    )
    if error:
        raise HarnessError("native closed-loop deployment: %s" % error)
    reviewer_handoff = reviewer_handoff_from_args(args)
    error = protocol.reviewer_handoff_error(
        reviewer_handoff, approval["approved_by"]
    )
    if error:
        raise HarnessError("native closed-loop deployment: %s" % error)
    details = platform_details()
    if details["platform_class"] != protocol.NATIVE_LINUX:
        raise HarnessError(
            "native closed-loop deployment phase requires native Linux; detected %s"
            % details["platform_class"]
        )
    source_state = build_source_metadata()
    error = source_state_error(source_state)
    if error:
        raise HarnessError("native closed-loop deployment: %s" % error)
    args.native_approval = approval
    args.native_reviewer_handoff = reviewer_handoff
    args.native_source_state = source_state
    runner = ClusterRunner(args, closed_loop=True)
    result = runner.run_closed_loop_only()
    print(
        "closed-loop: wrote %s; criteria %s; claim_grade_ready=%s"
        % (
            runner.output_dir,
            "hold" if result["all_holds"] else "failed",
            runner.metadata.get("claim_grade", False),
        ),
        file=sys.stderr,
    )
    return 0 if result["all_holds"] else 3


def command_plan(_args: argparse.Namespace) -> int:
    plan = {
        "schema": "single-node-plan/v1",
        "collect": {
            "hidden_mib": list(protocol.COLLECT_HIDDEN_MIB),
            "request_mib": list(protocol.COLLECT_REQUEST_MIB),
            "margins_mib": list(protocol.COLLECT_MARGINS_MIB),
            "repeats": protocol.COLLECT_REPEATS,
            "seed": protocol.COLLECT_SEED,
            "chunk_mib": protocol.COLLECT_CHUNK_MIB,
            "reserve_mib": protocol.COLLECT_RESERVE_MIB,
            "failure_probe_mib": protocol.FAILURE_PROBE_MIB,
            "grid_trials": len(protocol.build_collect_grid()),
            "decision_rows": len(protocol.build_collect_grid()) * (1 + len(protocol.COLLECT_MARGINS_MIB)),
            "failure_probes": 2,
            "minimum_idle_free_mib": max(protocol.COLLECT_HIDDEN_MIB) + protocol.COLLECT_RESERVE_MIB,
        },
        "cluster_gate": {
            "hidden_mib": list(protocol.CLUSTER_HIDDEN_MIB),
            "request_mib": list(protocol.CLUSTER_REQUEST_MIB),
            "repeats": protocol.CLUSTER_REPEATS,
            "seed": protocol.CLUSTER_SEED,
            "gate_margin_mib": protocol.CLUSTER_GATE_MARGIN_MIB,
            "gate_max_age": protocol.CLUSTER_GATE_MAX_AGE,
            "grid_trials_per_arm": len(protocol.build_cluster_grid()),
            "minimum_idle_free_mib": max(
                max(protocol.CLUSTER_HIDDEN_MIB + protocol.COLLECT_HIDDEN_MIB)
                + protocol.COLLECT_RESERVE_MIB,
                protocol.LEASE_REQUEST_MIB + protocol.LEASE_MARGIN_MIB + protocol.COLLECT_RESERVE_MIB,
            ),
        },
        "lease": {
            "request_mib": protocol.LEASE_REQUEST_MIB,
            "repeats": protocol.LEASE_REPEATS,
            "seed": protocol.LEASE_SEED,
            "idle_after_ms": protocol.LEASE_IDLE_AFTER_MS,
            "poll_interval": protocol.LEASE_POLL_INTERVAL,
            "release_delay_seconds": protocol.LEASE_RELEASE_DELAY_SECONDS,
            "probe_offset_ms": protocol.LEASE_PROBE_OFFSET_MS,
            "termination_grace_seconds": protocol.LEASE_TERMINATION_GRACE_SECONDS,
            "margin_mib": protocol.LEASE_MARGIN_MIB,
            "max_age": protocol.LEASE_MAX_AGE,
            "trials": len(protocol.build_lease_order()),
        },
        "closed_loop": {
            "request_mib": protocol.LEASE_REQUEST_MIB,
            "margin_mib": protocol.LEASE_MARGIN_MIB,
            "repeats": protocol.CLOSED_LOOP_REPEATS,
            "seed": protocol.CLOSED_LOOP_SEED,
            "max_age": protocol.CLOSED_LOOP_MAX_AGE,
            "telemetry_interval_ms": protocol.CLOSED_LOOP_TELEMETRY_INTERVAL_MS,
            "baseline_samples": protocol.CLOSED_LOOP_BASELINE_SAMPLES,
            "baseline_interval_seconds": protocol.CLOSED_LOOP_BASELINE_INTERVAL_SECONDS,
            "baseline_drift_tolerance_mib": protocol.CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB,
            "release_delay_seconds": protocol.LEASE_RELEASE_DELAY_SECONDS,
            "hold_seconds": protocol.LEASE_HOLD_SECONDS,
            "negative_control_offset_ms": protocol.CLOSED_LOOP_NEGATIVE_CONTROL_OFFSET_MS,
            "termination_grace_seconds": protocol.LEASE_TERMINATION_GRACE_SECONDS,
            "trials": len(protocol.build_closed_loop_order()),
            "owner_gated": True,
        },
    }
    print(json.dumps(plan, indent=2, sort_keys=True))
    return 0


def _add_cluster_arguments(parser: argparse.ArgumentParser, default_output_dir: str) -> None:
    parser.add_argument("--output-dir", default=default_output_dir)
    parser.add_argument("--namespace", default=os.environ.get("NAMESPACE", ""))
    parser.add_argument("--node", default=os.environ.get("NODE_NAME", ""))
    parser.add_argument("--kubeconfig", default=os.environ.get("KUBECONFIG", ""))
    parser.add_argument("--extender-image", default=os.environ.get("EXTENDER_IMAGE", "localhost/gpu-reconcile-scheduler:single-node"))
    parser.add_argument("--baseline-image", default=os.environ.get("BASELINE_IMAGE", "localhost/gpu-reconcile-timer-baseline:single-node"))
    parser.add_argument("--probe-image", default=os.environ.get("PROBE_IMAGE", "localhost/gpu-reconcile-probe:single-node"))
    parser.add_argument(
        "--scheduler-image",
        default=os.environ.get(
            "SCHEDULER_IMAGE",
            "registry.aliyuncs.com/google_containers/kube-scheduler:v1.35.8@sha256:773b2b5775a7f13c6dd9b681ba798d8918e2bd6489b0d69f4c0a74f04bf451dc",
        ),
    )
    parser.add_argument("--lease-controller-image", default=os.environ.get("LEASE_CONTROLLER_IMAGE", "localhost/gpu-reconcile-lease-controller:single-node"))
    parser.add_argument("--lease-gate-controller-image", default=os.environ.get("LEASE_GATE_CONTROLLER_IMAGE", "localhost/gpu-reconcile-lease-gate-controller:single-node"))
    parser.add_argument("--collector-image", default=os.environ.get("COLLECTOR_IMAGE", "localhost/gpu-reconcile-collector:single-node"))
    parser.add_argument("--binary", default=os.environ.get("GPU_RECONCILE_BIN", ""))
    parser.add_argument("--skip-image-build", action="store_true", default=os.environ.get("SKIP_IMAGE_BUILD", "0") == "1")
    parser.add_argument("--keep-resources", action="store_true", default=os.environ.get("KEEP_RESOURCES", "0") == "1")
    parser.add_argument(
        "--require-native-linux",
        action="store_true",
        help="reject WSL2 hosts before running",
    )


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description=__doc__)
    subparsers = parser.add_subparsers(dest="command", required=True)

    subparsers.add_parser("plan", help="print the pre-registered grids and counts")

    collect = subparsers.add_parser("collect", help="run the real GPU collect phase")
    collect.add_argument("--output-dir", default=str(Path(__file__).resolve().parent / "results" / "collect"))
    collect.add_argument("--hidden-mib", type=_parse_int_list, default=None)
    collect.add_argument("--request-mib", type=_parse_int_list, default=None)
    collect.add_argument("--margins", type=_parse_int_list, default=None)
    collect.add_argument("--repeats", type=int, default=protocol.COLLECT_REPEATS)
    collect.add_argument("--seed", type=int, default=protocol.COLLECT_SEED)
    collect.add_argument("--reserve-mib", type=int, default=protocol.COLLECT_RESERVE_MIB)
    collect.add_argument("--touch", action="store_true", help="write every page before reporting ALLOCATED")
    collect.add_argument(
        "--require-actual-failure",
        action="store_true",
        help="treat zero observed attributable out-of-memory allocation/commit failures as platform invalidity",
    )
    collect.add_argument(
        "--require-native-linux",
        action="store_true",
        help="reject WSL2 and Windows hosts before running",
    )

    summarize = subparsers.add_parser("summarize", help="recompute a collect summary from raw CSV")
    summarize.add_argument("--input", required=True)
    summarize.add_argument("--output", default="")
    summarize.add_argument("--decision-csv", default="")
    summarize.add_argument("--margins", type=_parse_int_list, default=None)

    cluster = subparsers.add_parser("cluster", help="run the single-node k3s gate and lease phases")
    _add_cluster_arguments(
        cluster,
        str(Path(__file__).resolve().parent / "results" / "cluster"),
    )
    cluster.add_argument(
        "--require-actual-failure",
        action="store_true",
        help="treat zero declared-only out-of-memory startup failures at measured shortfall as platform invalidity",
    )

    lease = subparsers.add_parser(
        "lease",
        help="run only the 10 paired lease trials (platform-limited WSL2 check)",
    )
    _add_cluster_arguments(
        lease,
        str(Path(__file__).resolve().parent / "platform-limited" / "lease-only"),
    )

    closed_loop = subparsers.add_parser(
        "closed-loop",
        help="prepare/run the owner-gated native closed-loop deployment phase",
    )
    _add_cluster_arguments(
        closed_loop,
        str(Path(__file__).resolve().parent / "results" / "native-closed-loop"),
    )
    closed_loop.add_argument(
        "--owner-approved",
        action="store_true",
        help="required explicit owner approval for the owner-gated native closed-loop phase",
    )
    closed_loop.add_argument("--approved-by", default=os.environ.get("APPROVED_BY", ""))
    closed_loop.add_argument(
        "--approval-reference", default=os.environ.get("APPROVAL_REFERENCE", "")
    )
    closed_loop.add_argument(
        "--approval-scope", default=os.environ.get("APPROVAL_SCOPE", "")
    )
    closed_loop.add_argument("--reviewer", default=os.environ.get("REVIEWER", ""))
    closed_loop.add_argument(
        "--reviewer-handoff-reference",
        "--reviewer-handoff",
        dest="reviewer_handoff_reference",
        default=os.environ.get("REVIEWER_HANDOFF_REFERENCE", ""),
    )

    holder = subparsers.add_parser("cuda-holder", help=argparse.SUPPRESS)
    holder.add_argument("--mib", type=int, required=True)
    holder.add_argument("--ready-file", required=True)
    holder.add_argument("--touch", action="store_true")

    request = subparsers.add_parser("cuda-request", help=argparse.SUPPRESS)
    request.add_argument("--mib", type=int, required=True)
    request.add_argument("--single", action="store_true")
    request.add_argument("--touch", action="store_true")
    request.add_argument("--hold-ms", type=int, default=0)
    return parser


def main(argv: Optional[Sequence[str]] = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        if args.command == "plan":
            return command_plan(args)
        if args.command == "collect":
            return command_collect(args)
        if args.command == "summarize":
            return command_summarize(args)
        if args.command == "cluster":
            return command_cluster(args)
        if args.command == "lease":
            return command_lease(args)
        if args.command == "closed-loop":
            return command_closed_loop(args)
        if args.command == "cuda-holder":
            return command_cuda_holder(args)
        if args.command == "cuda-request":
            return command_cuda_request(args)
        parser.error("unknown command")
    except HarnessError as error:
        print("single-node: %s" % error, file=sys.stderr)
        return 1
    return 2


if __name__ == "__main__":
    raise SystemExit(main())
