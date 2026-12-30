#!/usr/bin/env bash
# Claim-grade single-node runner for a native Linux GPU host.
#
# Runs the read-only preflight, the GPU touch canary, the k3s GPU smoke, the
# full collect phase, and the cluster phase in fixed order. It never installs
# packages, starts or stops services, or changes host configuration. The
# harness and smoke script manage their own disposable cluster objects. Any
# failed stage exits nonzero without writing a manifest, so a run with a failed
# gate cannot be mistaken for a claim-grade result. Partial output stays on
# disk for inspection. Sanitized preflight and k3s GPU smoke transcripts are
# written under OUTPUT_ROOT/transcripts with node names, hostnames, UUIDs, IP
# addresses, and token-shaped values redacted. WSL2 is rejected; there is no
# skip-as-pass path.
#
# Environment:
#   OUTPUT_ROOT  fresh output directory (default:
#                experiments/single-node/results/native-linux-<UTC timestamp>)
#   PYTHON_BIN   Python 3 interpreter (default: python3)
#   APPROVED_BY, APPROVAL_REFERENCE, APPROVAL_SCOPE record the owner approval;
#   APPROVAL_SCOPE must be native-linux-claim-grade.
#   REVIEWER and REVIEWER_HANDOFF_REFERENCE record separate reviewer handoff
#   fields; the reviewer must differ from approved_by (no self-attestation).
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
python_bin="${PYTHON_BIN:-python3}"
approved_by="${APPROVED_BY:-}"
approval_reference="${APPROVAL_REFERENCE:-}"
approval_scope="${APPROVAL_SCOPE:-}"
reviewer="${REVIEWER:-}"
reviewer_handoff_reference="${REVIEWER_HANDOFF_REFERENCE:-}"

fail() {
  printf 'run-native-linux: %s\n' "$*" >&2
  exit 1
}

while (( $# > 0 )); do
  case "$1" in
    --approved-by)
      [ $# -ge 2 ] || fail "--approved-by requires a value"
      approved_by="$2"
      shift 2
      ;;
    --approved-by=*)
      approved_by="${1#*=}"
      shift
      ;;
    --approval-reference)
      [ $# -ge 2 ] || fail "--approval-reference requires a value"
      approval_reference="$2"
      shift 2
      ;;
    --approval-reference=*)
      approval_reference="${1#*=}"
      shift
      ;;
    --approval-scope)
      [ $# -ge 2 ] || fail "--approval-scope requires a value"
      approval_scope="$2"
      shift 2
      ;;
    --approval-scope=*)
      approval_scope="${1#*=}"
      shift
      ;;
    --reviewer)
      [ $# -ge 2 ] || fail "--reviewer requires a value"
      reviewer="$2"
      shift 2
      ;;
    --reviewer=*)
      reviewer="${1#*=}"
      shift
      ;;
    --reviewer-handoff|--reviewer-handoff-reference)
      [ $# -ge 2 ] || fail "--reviewer-handoff-reference requires a value"
      reviewer_handoff_reference="$2"
      shift 2
      ;;
    --reviewer-handoff=*|--reviewer-handoff-reference=*)
      reviewer_handoff_reference="${1#*=}"
      shift
      ;;
    *)
      fail "unknown argument: $1"
      ;;
  esac
done

if [ -z "$approved_by" ] || [ -z "$approval_reference" ] || [ -z "$approval_scope" ]; then
  fail "owner-gated native Linux claim-grade run requires recorded approval fields (--approved-by, --approval-reference, --approval-scope or matching environment variables); no run started"
fi
if [ "$approval_scope" != "native-linux-claim-grade" ]; then
  fail "native Linux claim-grade approval scope '$approval_scope' does not match 'native-linux-claim-grade'; no run started"
fi
if [ -z "$reviewer" ] || [ -z "$reviewer_handoff_reference" ]; then
  fail "native Linux claim-grade run requires a separate reviewer handoff (--reviewer and --reviewer-handoff-reference or matching environment variables); no run started"
fi
if [ "${reviewer,,}" = "${approved_by,,}" ]; then
  fail "reviewer handoff must be separate from approved_by (no self-attestation); no run started"
fi

host_system="$(uname -s 2>/dev/null || true)"
if [ "$host_system" != "Linux" ]; then
  fail "host OS is ${host_system:-unknown}; a native Linux GPU host is required (no claim-grade result)"
fi
kernel_release="$(uname -r 2>/dev/null || true)"
kernel_lower="$(printf '%s' "$kernel_release" | tr '[:upper:]' '[:lower:]')"
if [[ "$kernel_lower" == *microsoft* ]] || [ -n "${WSL_DISTRO_NAME:-}" ]; then
  fail "WSL or Microsoft kernel detected (${kernel_release:-unknown}); a native Linux GPU host is required (no claim-grade result)"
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
  fail "git not found; a claim-grade run requires a clean source repository"
fi
if ! git_commit="$(git -C "$root" rev-parse HEAD 2>/dev/null | tr -d '\r')" || [ -z "$git_commit" ]; then
  fail "cannot determine git commit; a claim-grade run requires a tracked repository"
fi
if ! repo_status="$(git -C "$root" status --porcelain --untracked-files=all 2>/dev/null | tr -d '\r')"; then
  fail "cannot inspect source files with git status"
fi
if [ -n "$repo_status" ]; then
  if printf '%s\n' "$repo_status" | grep -qv '^?? '; then
    fail "tracked files are dirty; commit or revert them before a claim-grade run"
  fi
  fail "untracked source files are present; remove or commit them before a claim-grade run"
fi
tracked_tree="clean"
if ! git_tree="$(git -C "$root" rev-parse 'HEAD^{tree}' 2>/dev/null | tr -d '\r')" || [ -z "$git_tree" ]; then
  fail "cannot determine source tree hash; a claim-grade run requires a complete tracked repository"
fi
if ! source_archive_sha256="$(
  git -C "$root" archive --format=tar "$git_commit" 2>/dev/null | \
    "$python_bin" -c 'import hashlib, sys
data = sys.stdin.buffer.read()
if not data:
    raise SystemExit(1)
print(hashlib.sha256(data).hexdigest())'
)"; then
  fail "cannot compute source archive hash; a claim-grade run requires a complete tracked repository"
fi

utc_stamp="$(date -u +%Y%m%dT%H%M%SZ)"
started_at_utc="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
if [ -n "${OUTPUT_ROOT:-}" ]; then
  output_root="$OUTPUT_ROOT"
else
  output_root="experiments/single-node/results/native-linux-$utc_stamp"
fi

manifest_path="$output_root/manifest.json"
if [ -e "$output_root" ] || [ -e "$manifest_path" ]; then
  fail "output directory already exists: $output_root; choose a fresh OUTPUT_ROOT to avoid mixing runs"
fi

temporary_dir="$(mktemp -d)"
cleanup() { rm -rf "$temporary_dir"; }
trap cleanup EXIT

mkdir -p "$output_root"

# Collect redaction terms before any stage runs. Node names and hostnames are
# never written to the output tree; they are only used to sanitize transcripts.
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
    if command -v kubectl >/dev/null 2>&1; then
      kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' \
        --request-timeout=10s 2>/dev/null || true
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
    "$python_bin" - "$raw_log" "$output_path" <<'PY'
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
PY
  then
    fail "failed to sanitize $stage transcript; stopping without writing a claim-grade result"
  fi
  printf 'run-native-linux: archived sanitized transcript %s\n' "$output_path"
}

# Capture the pre-run baseline before any stage changes device memory. The
# host identity uses `uname -s`, `uname -r`, and `uname -m`; `uname -a` would
# also include the hostname. Preflight and smoke console output stays on the
# terminal and in temporary files removed on exit; only the sanitized copies
# under transcripts/ are archived. The GPU query names only index, model,
# memory, and driver version, never a UUID.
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

if ! RUN_STARTED_AT="$started_at_utc" \
  RUN_HOST_SYSTEM="$host_system" \
  RUN_KERNEL_RELEASE="$kernel_release" \
  RUN_HOST_MACHINE="$host_machine" \
  RUN_PYTHON_VERSION="$python_version" \
  RUN_GIT_COMMIT="$git_commit" \
  RUN_GIT_TREE="$git_tree" \
  RUN_SOURCE_ARCHIVE_SHA256="$source_archive_sha256" \
  RUN_TRACKED_TREE="$tracked_tree" \
  RUN_APPROVED_BY="$approved_by" \
  RUN_APPROVAL_REFERENCE="$approval_reference" \
  RUN_APPROVAL_SCOPE="$approval_scope" \
  RUN_REVIEWER="$reviewer" \
  RUN_REVIEWER_HANDOFF_REFERENCE="$reviewer_handoff_reference" \
  RUN_GPU_AVAILABLE="$gpu_available" \
  RUN_GPU_ROWS="$gpu_rows" \
  "$python_bin" - "$output_root/environment.json" "$root" <<'PY'
import hashlib
import json
import os
import sys
from pathlib import Path

script_files = [
    ("run_native_linux.sh", "experiments/single-node/env/run_native_linux.sh"),
    ("run_wsl_platform_limited.sh", "experiments/single-node/env/run_wsl_platform_limited.sh"),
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
    "schema": "native-linux-environment/v1",
    "captured_at_utc": os.environ["RUN_STARTED_AT"],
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
    "git_commit": os.environ.get("RUN_GIT_COMMIT", "unavailable"),
    "approval": {
        "approved_by": os.environ.get("RUN_APPROVED_BY", ""),
        "approval_reference": os.environ.get("RUN_APPROVAL_REFERENCE", ""),
        "approval_scope": os.environ.get("RUN_APPROVAL_SCOPE", ""),
    },
    "reviewer_handoff": {
        "reviewer": os.environ.get("RUN_REVIEWER", ""),
        "handoff_reference": os.environ.get("RUN_REVIEWER_HANDOFF_REFERENCE", ""),
        "self_attestation": False,
    },
    "source": {
        "commit": os.environ.get("RUN_GIT_COMMIT", "unavailable"),
        "tree": os.environ.get("RUN_GIT_TREE", "unavailable"),
        "archive_sha256": os.environ.get("RUN_SOURCE_ARCHIVE_SHA256", "unavailable"),
    },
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

printf 'run-native-linux: stage 1/5 preflight\n'
preflight_log="$temporary_dir/preflight.log"
preflight_status=0
REQUIRE_NATIVE_LINUX=1 PYTHON_BIN="$python_bin" \
  bash experiments/single-node/env/preflight.sh >"$preflight_log" 2>&1 || preflight_status=$?
cat "$preflight_log"
archive_transcript preflight "$preflight_log"
if [ "$preflight_status" -ne 0 ]; then
  printf 'run-native-linux: preflight failed with exit %d; stopping before every GPU and cluster stage; partial output kept at %s (no claim-grade result)\n' "$preflight_status" "$output_root" >&2
  exit "$preflight_status"
fi
printf 'run-native-linux: preflight passed\n'

printf 'run-native-linux: stage 2/5 touch canary\n'
canary_log="$temporary_dir/touch-canary.log"
canary_status=0
"$python_bin" experiments/single-node/harness.py collect \
  --output-dir "$output_root/canary" \
  --hidden-mib 0,4096 \
  --request-mib 6144 \
  --margins 512 \
  --repeats 3 \
  --touch \
  --require-actual-failure \
  --require-native-linux >"$canary_log" 2>&1 || canary_status=$?
cat "$canary_log"
archive_transcript touch-canary "$canary_log"
if [ "$canary_status" -ne 0 ]; then
  case "$canary_status" in
    4) canary_detail="no actual out-of-memory failure observed; the platform is invalid for the OOM claim" ;;
    3) canary_detail="valid rows were written but a pre-registered criterion failed" ;;
    1) canary_detail="a precondition or measurement error occurred" ;;
    *) canary_detail="unexpected harness failure" ;;
  esac
  printf 'run-native-linux: touch canary failed with exit %d (%s); stopping before k3s smoke, collect, and cluster; partial output kept at %s/canary (no claim-grade result)\n' "$canary_status" "$canary_detail" "$output_root" >&2
  exit "$canary_status"
fi
printf 'run-native-linux: touch canary passed\n'

printf 'run-native-linux: stage 3/5 k3s GPU smoke\n'
smoke_log="$temporary_dir/k3s-gpu-smoke.log"
smoke_status=0
REQUIRE_K3S_GPU=1 bash experiments/k3s-gpu-smoke/run.sh >"$smoke_log" 2>&1 || smoke_status=$?
cat "$smoke_log"
archive_transcript k3s-gpu-smoke "$smoke_log"
if [ "$smoke_status" -ne 0 ]; then
  printf 'run-native-linux: k3s GPU smoke failed with exit %d; stopping before collect and cluster; partial output kept at %s (no claim-grade result)\n' "$smoke_status" "$output_root" >&2
  exit "$smoke_status"
fi
if ! grep -Fq 'k3s-gpu-smoke: passed' "$smoke_log"; then
  printf 'run-native-linux: k3s GPU smoke exited 0 without the passed marker; stopping before collect and cluster; partial output kept at %s (no claim-grade result)\n' "$output_root" >&2
  exit 1
fi
printf 'run-native-linux: k3s GPU smoke passed\n'

printf 'run-native-linux: stage 4/5 collect\n'
collect_log="$temporary_dir/collect.log"
collect_status=0
"$python_bin" experiments/single-node/harness.py collect \
  --output-dir "$output_root/collect" \
  --touch \
  --require-actual-failure \
  --require-native-linux >"$collect_log" 2>&1 || collect_status=$?
cat "$collect_log"
archive_transcript collect "$collect_log"
if [ "$collect_status" -ne 0 ]; then
  case "$collect_status" in
    4) collect_detail="no actual out-of-memory failure observed; the platform is invalid for the OOM claim" ;;
    3) collect_detail="valid rows were written but a pre-registered criterion failed" ;;
    1) collect_detail="a precondition or measurement error occurred" ;;
    *) collect_detail="unexpected harness failure" ;;
  esac
  printf 'run-native-linux: collect failed with exit %d (%s); stopping before cluster; partial output kept at %s/collect (no claim-grade result)\n' "$collect_status" "$collect_detail" "$output_root" >&2
  exit "$collect_status"
fi
printf 'run-native-linux: collect passed\n'

printf 'run-native-linux: stage 5/5 cluster\n'
cluster_log="$temporary_dir/cluster.log"
cluster_status=0
"$python_bin" experiments/single-node/harness.py cluster \
  --output-dir "$output_root/cluster" \
  --require-actual-failure \
  --require-native-linux >"$cluster_log" 2>&1 || cluster_status=$?
cat "$cluster_log"
archive_transcript cluster "$cluster_log"
if [ "$cluster_status" -ne 0 ]; then
  case "$cluster_status" in
    4) cluster_detail="no declared-only out-of-memory startup failure at measured shortfall was observed; the platform is invalid for the OOM claim" ;;
    3) cluster_detail="valid rows were written but a pre-registered criterion failed" ;;
    1) cluster_detail="a precondition or measurement error occurred" ;;
    *) cluster_detail="unexpected harness failure" ;;
  esac
  printf 'run-native-linux: cluster failed with exit %d (%s); partial output kept at %s/cluster (no claim-grade result)\n' "$cluster_status" "$cluster_detail" "$output_root" >&2
  exit "$cluster_status"
fi
printf 'run-native-linux: cluster passed\n'

finished_at_utc="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
printf 'run-native-linux: writing manifest and SHA256SUMS\n'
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
    "schema": "native-linux-run/v1",
    "status": "passed",
    "claim_grade": True,
    "started_at_utc": os.environ["RUN_STARTED_AT"],
    "finished_at_utc": os.environ["RUN_FINISHED_AT"],
    "environment_file": "environment.json",
    "environment": environment,
    "provenance": environment.get("provenance", {}),
    "approval": environment.get("approval", {}),
    "reviewer_handoff": environment.get("reviewer_handoff", {}),
    "source": environment.get("source", {}),
    "stages": [
        {
            "name": "preflight",
            "status": "passed",
            "transcript": "transcripts/preflight.log",
        },
        {
            "name": "touch_canary",
            "status": "passed",
            "output": "canary",
            "transcript": "transcripts/touch-canary.log",
        },
        {
            "name": "k3s_gpu_smoke",
            "status": "passed",
            "transcript": "transcripts/k3s-gpu-smoke.log",
        },
        {
            "name": "collect",
            "status": "passed",
            "output": "collect",
            "transcript": "transcripts/collect.log",
        },
        {
            "name": "cluster",
            "status": "passed",
            "output": "cluster",
            "transcript": "transcripts/cluster.log",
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
  printf 'run-native-linux: manifest or checksum verification failed; no claim-grade result\n' >&2
  exit "$manifest_status"
fi

printf 'run-native-linux: PASSED\n'
printf 'run-native-linux: output root: %s\n' "$output_root"
printf 'run-native-linux: manifest: %s/manifest.json\n' "$output_root"
printf 'Next commands:\n'
printf '  cat "%s/manifest.json"\n' "$output_root"
printf '  (cd "%s" && sha256sum -c SHA256SUMS)\n' "$output_root"
printf '  python3 -m json.tool "%s/collect/summary.json"\n' "$output_root"
printf '  python3 -m json.tool "%s/cluster/summary.json"\n' "$output_root"
printf '  kubectl get namespaces -o name | grep "gpu-reconcile-single-node-" || true\n'
