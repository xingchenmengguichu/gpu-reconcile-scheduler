#!/usr/bin/env bash
# Platform-limited functional runner for WSL2.
#
# WSL2 GPU passthrough runs through the Windows WDDM driver and can overcommit
# GPU memory past measured free memory. This runner therefore never claims
# out-of-memory prevention and never runs a claim-grade collect or gate grid.
# It runs three platform-limited stages in fixed order: read-only preflight,
# k3s GPU smoke with a unique namespace, and the lease-only admission flow. Any
# failed stage exits nonzero without writing a manifest, so a partial run
# cannot be mistaken for a passed platform-limited check. Partial output stays
# on disk for inspection. Cleanup removes only the unique smoke namespace and
# the runner temporary directory.
#
# Environment:
#   OUTPUT_ROOT  fresh output directory (default:
#                experiments/single-node/platform-limited/wsl2-<UTC timestamp>)
#   PYTHON_BIN   Python 3 interpreter (default: python3)
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
python_bin="${PYTHON_BIN:-python3}"

fail() {
  printf 'run-wsl-platform-limited: %s\n' "$*" >&2
  exit 1
}

# This runner is never claim-grade; ignore an inherited native requirement.
unset REQUIRE_NATIVE_LINUX

host_system="$(uname -s 2>/dev/null || true)"
if [ "$host_system" != "Linux" ]; then
  fail "host OS is ${host_system:-unknown}; run inside the WSL2 Linux distribution, not Windows (platform-limited WSL2 check only)"
fi
kernel_release="$(uname -r 2>/dev/null || true)"
kernel_lower="$(printf '%s' "$kernel_release" | tr '[:upper:]' '[:lower:]')"
if [[ "$kernel_lower" != *microsoft* ]] && [ -z "${WSL_DISTRO_NAME:-}" ]; then
  fail "native Linux kernel detected (${kernel_release:-unknown}); this runner is only for WSL2 platform-limited checks (no claim-grade result)"
fi
host_machine="$(uname -m 2>/dev/null || true)"

if [[ "$python_bin" == */* ]]; then
  if [ ! -x "$python_bin" ]; then
    fail "Python interpreter is not executable: $python_bin"
  fi
elif ! command -v "$python_bin" >/dev/null 2>&1; then
  fail "Python 3 interpreter not found: $python_bin (set PYTHON_BIN to override)"
fi

cd "$root"

if ! command -v git >/dev/null 2>&1; then
  fail "git not found; a platform-limited run requires a tracked repository"
fi
if ! git_commit="$(git -C "$root" rev-parse HEAD 2>/dev/null | tr -d '\r')" || [ -z "$git_commit" ]; then
  fail "cannot determine git commit; a platform-limited run requires a tracked repository"
fi
if ! tracked_status="$(git -C "$root" status --porcelain --untracked-files=no 2>/dev/null | tr -d '\r')"; then
  fail "cannot inspect tracked files with git status"
fi
if [ -n "$tracked_status" ]; then
  fail "tracked files are dirty; commit or revert them before a platform-limited run"
fi
tracked_tree="clean"

utc_stamp="$(date -u +%Y%m%dT%H%M%SZ)"
started_at_utc="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
if [ -n "${OUTPUT_ROOT:-}" ]; then
  output_root="$OUTPUT_ROOT"
else
  output_root="experiments/single-node/platform-limited/wsl2-$utc_stamp"
fi

if ! "$python_bin" - "$root" "$output_root" <<'PY'
import os
import sys

root = os.path.realpath(sys.argv[1])
target = os.path.realpath(sys.argv[2])
active_results = os.path.realpath(
    os.path.join(root, "experiments", "single-node", "results")
)
target_key = os.path.normcase(target)
active_key = os.path.normcase(active_results)
try:
    inside = os.path.commonpath([target_key, active_key]) == active_key
except ValueError:
    inside = False
if inside:
    raise SystemExit(1)
PY
then
  fail "output directory is inside experiments/single-node/results; platform-limited WSL2 output must not be written to active results (choose a fresh OUTPUT_ROOT)"
fi

manifest_path="$output_root/manifest.json"
if [ -e "$output_root" ] || [ -e "$manifest_path" ]; then
  fail "output directory already exists: $output_root; choose a fresh OUTPUT_ROOT to avoid mixing runs"
fi

temporary_dir="$(mktemp -d)"
smoke_namespace="gpu-reconcile-wsl-smoke-$(date -u +%Y%m%d%H%M%S)-$$"
smoke_namespace_used="0"
cleanup_smoke_namespace() {
  if [ "$smoke_namespace_used" = "1" ]; then
    smoke_namespace_used="0"
    if command -v kubectl >/dev/null 2>&1; then
      kubectl delete namespace "$smoke_namespace" --ignore-not-found --timeout=60s >/dev/null 2>&1 || true
    fi
  fi
}
cleanup() {
  local status=$?
  set +e
  cleanup_smoke_namespace
  rm -rf "$temporary_dir"
  exit "$status"
}
trap cleanup EXIT

mkdir -p "$output_root"

redact_hostnames="$(
  {
    hostname 2>/dev/null || true
    uname -n 2>/dev/null || true
  } | tr -d '\r' | awk 'NF' | sort -u
)"
redact_nodes="$(
  {
    if [ -n "${NODE_NAME:-}" ]; then
      printf '%s\n' "$NODE_NAME"
    fi
  } | tr -d '\r' | awk 'NF' | sort -u
)"

archive_transcript() {
  local stage="$1"
  local raw_log="$2"
  local transcript_dir="$output_root/transcripts"
  local output_path="$transcript_dir/$stage.log"
  mkdir -p "$transcript_dir"
  if ! RUN_REDACT_HOSTNAMES="$redact_hostnames" \
    RUN_REDACT_NODES="$redact_nodes" \
    "$python_bin" - "$raw_log" "$output_path" <<'PYREDACT'
import os
import re
import sys
from pathlib import Path

source = Path(sys.argv[1])
target = Path(sys.argv[2])
text = source.read_text(encoding="utf-8", errors="replace")


def redact_terms(value, variable, marker):
    terms = sorted(
        {
            term.strip()
            for term in os.environ.get(variable, "").splitlines()
            if term.strip()
        },
        key=len,
        reverse=True,
    )
    for term in terms:
        value = value.replace(term, marker)
    return value


text = redact_terms(text, "RUN_REDACT_HOSTNAMES", "<host>")
text = redact_terms(text, "RUN_REDACT_NODES", "<node>")
text = re.sub(
    r"\b(?:GPU-)?[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b",
    "<uuid>",
    text,
)
text = re.sub(r"\b(?:\d{1,3}\.){3}\d{1,3}\b", "<ip>", text)
text = re.sub(r"(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+", "Bearer <redacted>", text)
text = re.sub(
    r"(?i)\b(token|password|secret)\b(\s*[:=]\s*)[A-Za-z0-9._~+/=-]+",
    r"\1\2<redacted>",
    text,
)
text = re.sub(r"(?<!sha256:)\b[0-9a-f]{32,}\b", "<redacted>", text)
target.write_text(text, encoding="utf-8")
PYREDACT
  then
    fail "failed to sanitize $stage transcript; stopping without writing a platform-limited result"
  fi
  printf 'run-wsl-platform-limited: archived sanitized transcript %s\n' "$output_path"
}

# Capture the pre-run baseline before any stage changes device memory. The
# host identity uses `uname -s`, `uname -r`, and `uname -m`; `uname -a` would
# also include the hostname. Raw preflight and smoke console logs are not
# written under OUTPUT_ROOT because they can include node names; they stay on
# the terminal and in temporary files that are removed on exit. The GPU query
# names only index, model, memory, and driver version, never a UUID.
gpu_rows=""
gpu_available="0"
if gpu_rows="$(nvidia-smi --query-gpu=index,name,memory.total,memory.used,memory.free,driver_version --format=csv,noheader,nounits 2>/dev/null)"; then
  gpu_available="1"
  gpu_rows="$(printf '%s' "$gpu_rows" | tr -d '\r')"
fi

python_version="$("$python_bin" -c 'import platform; print(platform.python_version())' 2>/dev/null || true)"
if [ -z "$python_version" ]; then
  python_version="unavailable"
fi
go_version="unavailable"
if command -v go >/dev/null 2>&1; then
  go_version="$(go version 2>/dev/null | head -n 1 | tr -d '\r' || true)"
  if [ -z "$go_version" ]; then
    go_version="unavailable"
  fi
fi

if ! RUN_STARTED_AT="$started_at_utc" \
  RUN_HOST_SYSTEM="$host_system" \
  RUN_KERNEL_RELEASE="$kernel_release" \
  RUN_HOST_MACHINE="$host_machine" \
  RUN_PYTHON_VERSION="$python_version" \
  RUN_GO_VERSION="$go_version" \
  RUN_GIT_COMMIT="$git_commit" \
  RUN_TRACKED_TREE="$tracked_tree" \
  RUN_GPU_AVAILABLE="$gpu_available" \
  RUN_GPU_ROWS="$gpu_rows" \
  "$python_bin" - "$output_root/environment.json" "$root" <<'PY'
import hashlib
import json
import os
import sys
from pathlib import Path

script_files = [
    ("run_wsl_platform_limited.sh", "experiments/single-node/env/run_wsl_platform_limited.sh"),
    ("run_native_linux.sh", "experiments/single-node/env/run_native_linux.sh"),
    ("run_native_closed_loop.sh", "experiments/single-node/env/run_native_closed_loop.sh"),
    ("preflight.sh", "experiments/single-node/env/preflight.sh"),
    ("harness.py", "experiments/single-node/harness.py"),
    ("single_node.py", "experiments/single-node/single_node.py"),
    ("k3s_gpu_smoke.sh", "experiments/k3s-gpu-smoke/run.sh"),
]


def sha256_file(path):
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


root = Path(sys.argv[2])
scripts = {}
for name, relative_path in script_files:
    path = root / relative_path
    scripts[name] = {
        "path": relative_path,
        "sha256": sha256_file(path) if path.is_file() else "missing",
    }

gpu_rows = [
    line for line in os.environ.get("RUN_GPU_ROWS", "").splitlines() if line.strip()
]
provenance_scripts = {
    relative_path: scripts[name]["sha256"] if scripts[name]["sha256"] != "missing" else "missing"
    for name, relative_path in script_files
}
environment = {
    "schema": "wsl2-platform-limited-environment/v1",
    "captured_at_utc": os.environ["RUN_STARTED_AT"],
    "platform_class": "wsl2",
    "claim_grade": False,
    "evidence_scope": "platform-limited-wsl2",
    "host": {
        "system": os.environ["RUN_HOST_SYSTEM"],
        "release": os.environ["RUN_KERNEL_RELEASE"],
        "machine": os.environ["RUN_HOST_MACHINE"],
        "uname": "%s %s %s"
        % (
            os.environ["RUN_HOST_SYSTEM"],
            os.environ["RUN_KERNEL_RELEASE"],
            os.environ["RUN_HOST_MACHINE"],
        ),
    },
    "python_version": os.environ.get("RUN_PYTHON_VERSION", "unavailable"),
    "go_version": os.environ.get("RUN_GO_VERSION", "unavailable"),
    "git_commit": os.environ.get("RUN_GIT_COMMIT", "unavailable"),
    "provenance": {
        "git_commit": os.environ.get("RUN_GIT_COMMIT", "unavailable"),
        "tracked_tree": os.environ.get("RUN_TRACKED_TREE", "dirty"),
        "scripts": provenance_scripts,
    },
    "gpu_baseline": {
        "query": "index,name,memory.total,memory.used,memory.free,driver_version",
        "format": "csv,noheader,nounits",
        "available": os.environ.get("RUN_GPU_AVAILABLE") == "1",
        "rows": gpu_rows,
    },
    "scripts": scripts,
}
output_path = Path(sys.argv[1])
output_path.parent.mkdir(parents=True, exist_ok=True)
output_path.write_text(
    json.dumps(environment, indent=2, sort_keys=True) + "\n", encoding="utf-8"
)
PY
then
  fail "failed to capture environment metadata with $python_bin"
fi

printf 'run-wsl-platform-limited: stage 1/3 preflight\n'
preflight_log="$temporary_dir/preflight.log"
preflight_status=0
(
  unset REQUIRE_NATIVE_LINUX
  PYTHON_BIN="$python_bin" bash experiments/single-node/env/preflight.sh
) >"$preflight_log" 2>&1 || preflight_status=$?
cat "$preflight_log"
archive_transcript preflight "$preflight_log"
if [ "$preflight_status" -ne 0 ]; then
  printf 'run-wsl-platform-limited: preflight failed with exit %d; stopping before k3s GPU smoke and lease; partial output kept at %s (platform-limited WSL2, not claim-grade)\n' "$preflight_status" "$output_root" >&2
  exit "$preflight_status"
fi
printf 'run-wsl-platform-limited: preflight passed\n'

printf 'run-wsl-platform-limited: stage 2/3 k3s GPU smoke\n'
smoke_log="$temporary_dir/k3s-gpu-smoke.log"
smoke_status=0
smoke_namespace_used="1"
REQUIRE_K3S_GPU=1 NAMESPACE="$smoke_namespace" KEEP_RESOURCES=0 KEEP_TEMP=0 \
  bash experiments/k3s-gpu-smoke/run.sh >"$smoke_log" 2>&1 || smoke_status=$?
cat "$smoke_log"
archive_transcript k3s-gpu-smoke "$smoke_log"
if [ "$smoke_status" -ne 0 ]; then
  printf 'run-wsl-platform-limited: k3s GPU smoke failed with exit %d; stopping before lease; partial output kept at %s (platform-limited WSL2, not claim-grade)\n' "$smoke_status" "$output_root" >&2
  exit "$smoke_status"
fi
if ! grep -Fq 'k3s-gpu-smoke: passed' "$smoke_log"; then
  printf 'run-wsl-platform-limited: k3s GPU smoke exited 0 without the passed marker; stopping before lease; partial output kept at %s (platform-limited WSL2, not claim-grade)\n' "$output_root" >&2
  exit 1
fi
cleanup_smoke_namespace
printf 'run-wsl-platform-limited: k3s GPU smoke passed\n'

printf 'run-wsl-platform-limited: stage 3/3 lease\n'
lease_log="$temporary_dir/lease.log"
lease_status=0
(
  unset REQUIRE_NATIVE_LINUX
  "$python_bin" experiments/single-node/harness.py lease --output-dir "$output_root/lease"
) >"$lease_log" 2>&1 || lease_status=$?
cat "$lease_log"
archive_transcript lease "$lease_log"
if [ "$lease_status" -ne 0 ]; then
  printf 'run-wsl-platform-limited: lease failed with exit %d; partial output kept at %s/lease (platform-limited WSL2, not claim-grade)\n' "$lease_status" "$output_root" >&2
  exit "$lease_status"
fi
printf 'run-wsl-platform-limited: lease passed\n'

finished_at_utc="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
printf 'run-wsl-platform-limited: writing manifest and SHA256SUMS\n'
set +e
RUN_STARTED_AT="$started_at_utc" \
RUN_FINISHED_AT="$finished_at_utc" \
"$python_bin" - "$output_root" <<'PY'
import hashlib
import json
import os
import sys
from pathlib import Path

output_root = Path(sys.argv[1])
environment_path = output_root / "environment.json"
environment = json.loads(environment_path.read_text(encoding="utf-8"))
manifest = {
    "schema": "wsl2-platform-limited-run/v1",
    "status": "passed",
    "platform_class": "wsl2",
    "claim_grade": False,
    "evidence_scope": "platform-limited-wsl2",
    "oom_prevention_claimed": False,
    "active_results_allowed": False,
    "paper_evidence_allowed": False,
    "usage_note": (
        "Platform-limited WSL2 functional check only; it validates the k3s "
        "GPU smoke and lease flow, not out-of-memory prevention. Do not use "
        "this output as active results or paper evidence."
    ),
    "started_at_utc": os.environ["RUN_STARTED_AT"],
    "finished_at_utc": os.environ["RUN_FINISHED_AT"],
    "environment_file": "environment.json",
    "environment": environment,
    "provenance": environment.get("provenance", {}),
    "stages": [
        {
            "name": "preflight",
            "status": "passed",
            "exit_code": 0,
            "transcript": "transcripts/preflight.log",
        },
        {
            "name": "k3s_gpu_smoke",
            "status": "passed",
            "exit_code": 0,
            "transcript": "transcripts/k3s-gpu-smoke.log",
        },
        {
            "name": "lease",
            "status": "passed",
            "exit_code": 0,
            "output": "lease",
            "transcript": "transcripts/lease.log",
        },
    ],
    "checksums_file": "SHA256SUMS",
    "checksums_exclude": ["manifest.json", "SHA256SUMS"],
}


def sha256_file(path):
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


excluded = {"manifest.json", "SHA256SUMS"}
files = []
for path in output_root.rglob("*"):
    if not path.is_file():
        continue
    relative_path = path.relative_to(output_root).as_posix()
    if relative_path in excluded:
        continue
    files.append((relative_path, path))
files.sort()
expected = {relative_path: sha256_file(path) for relative_path, path in files}
checksum_lines = [
    "%s  %s" % (expected[relative_path], relative_path)
    for relative_path, _ in files
]
checksum_path = output_root / "SHA256SUMS"
checksum_path.write_text("\n".join(checksum_lines) + "\n", encoding="utf-8")

observed = {}
for line in checksum_path.read_text(encoding="utf-8").splitlines():
    if not line:
        continue
    digest, separator, relative_path = line.partition("  ")
    if not separator:
        raise SystemExit("sha256: malformed checksum line")
    observed[relative_path] = digest
if observed != expected:
    raise SystemExit("sha256: checksum list does not match hashed files")
for relative_path, digest in sorted(observed.items()):
    path = output_root / relative_path
    if sha256_file(path) != digest:
        raise SystemExit("sha256: verification failed for %s" % relative_path)
if environment_path.relative_to(output_root).as_posix() not in observed:
    raise SystemExit("sha256: environment.json is not covered")

manifest_path = output_root / "manifest.json"
manifest_path.write_text(
    json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8"
)
print("sha256: verified %d files" % len(observed))
PY
manifest_status=$?
set -e
if [ "$manifest_status" -ne 0 ]; then
  printf 'run-wsl-platform-limited: manifest or checksum verification failed; the run is not a platform-limited pass\n' >&2
  exit "$manifest_status"
fi

printf 'run-wsl-platform-limited: PASSED (platform-limited WSL2 functional check; claim_grade=false; not active results or paper evidence)\n'
printf 'run-wsl-platform-limited: output root: %s\n' "$output_root"
printf 'run-wsl-platform-limited: manifest: %s/manifest.json\n' "$output_root"
printf 'Next commands:\n'
printf '  cat "%s/manifest.json"\n' "$output_root"
printf '  (cd "%s" && sha256sum -c SHA256SUMS)\n' "$output_root"
printf '  find "%s/lease" -maxdepth 2 -type f\n' "$output_root"
printf '  kubectl get namespaces -o name | grep "gpu-reconcile-wsl-smoke-" || true\n'
