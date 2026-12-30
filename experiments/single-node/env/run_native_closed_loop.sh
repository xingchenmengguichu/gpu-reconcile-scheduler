#!/usr/bin/env bash
# Owner-gated native closed-loop deployment runner.
#
# This runner is prepared but not executed in the repository. It requires
# explicit owner approval and a native Linux single-GPU host. It runs the
# read-only preflight, the production closed-loop deployment phase through the
# harness, and the post-run renderer/handoff check in fixed order, then writes
# manifest.json and SHA256SUMS. Any failed stage exits nonzero without a
# manifest, so a partial run cannot be mistaken for a claim-grade result.
# Sanitized preflight, closed-loop, and handoff transcripts are archived under
# OUTPUT_ROOT/transcripts with node names, hostnames, UUIDs, IP addresses, and
# token-shaped values redacted.
#
# Environment:
#   OUTPUT_ROOT  fresh output directory (default:
#                experiments/single-node/results/native-closed-loop-<UTC>)
#   PYTHON_BIN   Python 3 interpreter (default: python3)
#   OWNER_APPROVED_NATIVE_CLOSED_LOOP=1 is equivalent to --owner-approved.
#   APPROVED_BY, APPROVAL_REFERENCE, APPROVAL_SCOPE record the owner approval;
#   APPROVAL_SCOPE must be native-linux-closed-loop.
#   REVIEWER and REVIEWER_HANDOFF_REFERENCE record separate reviewer handoff
#   fields; the reviewer must differ from approved_by (no self-attestation).
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
python_bin="${PYTHON_BIN:-python3}"
owner_approved="${OWNER_APPROVED_NATIVE_CLOSED_LOOP:-0}"
approved_by="${APPROVED_BY:-}"
approval_reference="${APPROVAL_REFERENCE:-}"
approval_scope="${APPROVAL_SCOPE:-}"
reviewer="${REVIEWER:-}"
reviewer_handoff_reference="${REVIEWER_HANDOFF_REFERENCE:-}"

fail() {
  printf 'run-native-closed-loop: %s\n' "$*" >&2
  exit 1
}

while (( $# > 0 )); do
  case "$1" in
    --owner-approved)
      owner_approved="1"
      shift
      ;;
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

if [ "$owner_approved" != "1" ]; then
  fail "owner-gated native closed-loop phase requires explicit owner approval (pass --owner-approved or set OWNER_APPROVED_NATIVE_CLOSED_LOOP=1); no run started"
fi
if [ -z "$approved_by" ] || [ -z "$approval_reference" ] || [ -z "$approval_scope" ]; then
  fail "owner-gated native closed-loop phase requires recorded approval fields (--approved-by, --approval-reference, --approval-scope or matching environment variables); no run started"
fi
if [ "$approval_scope" != "native-linux-closed-loop" ]; then
  fail "native closed-loop approval scope '$approval_scope' does not match 'native-linux-closed-loop'; no run started"
fi
if [ -z "$reviewer" ] || [ -z "$reviewer_handoff_reference" ]; then
  fail "native closed-loop run requires a separate reviewer handoff (--reviewer and --reviewer-handoff-reference or matching environment variables); no run started"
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
  output_root="experiments/single-node/results/native-closed-loop-$utc_stamp"
fi

manifest_path="$output_root/manifest.json"
if [ -e "$output_root" ] || [ -e "$manifest_path" ]; then
  fail "output directory already exists: $output_root; choose a fresh OUTPUT_ROOT to avoid mixing runs"
fi

temporary_dir="$(mktemp -d)"
cleanup() { rm -rf "$temporary_dir"; }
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
  printf 'run-native-closed-loop: archived sanitized transcript %s\n' "$output_path"
}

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
    ("run_native_closed_loop.sh", "experiments/single-node/env/run_native_closed_loop.sh"),
    ("run_native_linux.sh", "experiments/single-node/env/run_native_linux.sh"),
    ("run_wsl_platform_limited.sh", "experiments/single-node/env/run_wsl_platform_limited.sh"),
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
    "schema": "native-closed-loop-environment/v1",
    "phase": "native-closed-loop",
    "captured_at_utc": os.environ["RUN_STARTED_AT"],
    "platform_class": "native-linux",
    "evidence_scope": "native-linux",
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
    "deployment_contract": {
        "declared_source": "static-capacity",
        "journal": "persistent",
        "max_live_leases_per_card": 1,
        "webhook_scheduler_enrollment": True,
        "collector_snapshot": "shared-atomic",
        "release_source": "collector-snapshot",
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

printf 'run-native-closed-loop: stage 1/3 preflight\n'
preflight_log="$temporary_dir/preflight.log"
preflight_status=0
REQUIRE_NATIVE_LINUX=1 PYTHON_BIN="$python_bin" \
  bash experiments/single-node/env/preflight.sh >"$preflight_log" 2>&1 || preflight_status=$?
cat "$preflight_log"
archive_transcript preflight "$preflight_log"
if [ "$preflight_status" -ne 0 ]; then
  printf 'run-native-closed-loop: preflight failed with exit %d; stopping before the closed-loop phase; partial output kept at %s (no claim-grade result)\n' "$preflight_status" "$output_root" >&2
  exit "$preflight_status"
fi
printf 'run-native-closed-loop: preflight passed\n'

printf 'run-native-closed-loop: stage 2/3 closed-loop deployment\n'
closed_loop_log="$temporary_dir/closed-loop.log"
closed_loop_status=0
"$python_bin" experiments/single-node/harness.py closed-loop \
  --output-dir "$output_root/closed-loop" \
  --owner-approved \
  --approved-by "$approved_by" \
  --approval-reference "$approval_reference" \
  --approval-scope "$approval_scope" \
  --reviewer "$reviewer" \
  --reviewer-handoff-reference "$reviewer_handoff_reference" \
  --require-native-linux >"$closed_loop_log" 2>&1 || closed_loop_status=$?
cat "$closed_loop_log"
archive_transcript closed-loop "$closed_loop_log"
if [ "$closed_loop_status" -ne 0 ]; then
  case "$closed_loop_status" in
    3) detail="pre-registered closed-loop criteria failed" ;;
    1) detail="a precondition or measurement error occurred" ;;
    *) detail="unexpected harness failure" ;;
  esac
  printf 'run-native-closed-loop: closed-loop phase failed with exit %d (%s); stopping before handoff; partial output kept at %s/closed-loop (no claim-grade result)\n' "$closed_loop_status" "$detail" "$output_root" >&2
  exit "$closed_loop_status"
fi
printf 'run-native-closed-loop: closed-loop deployment passed\n'

printf 'run-native-closed-loop: stage 3/3 handoff check\n'
handoff_log="$temporary_dir/handoff.log"
handoff_status=0
"$python_bin" experiments/single-node/render_results.py \
  --closed-loop-dir "$output_root/closed-loop" >"$handoff_log" 2>&1 || handoff_status=$?
cat "$handoff_log"
archive_transcript handoff "$handoff_log"
if [ "$handoff_status" -ne 0 ]; then
  printf 'run-native-closed-loop: handoff check failed with exit %d; partial output kept at %s/closed-loop (no claim-grade result)\n' "$handoff_status" "$output_root" >&2
  exit "$handoff_status"
fi
printf 'run-native-closed-loop: handoff check passed\n'

finished_at_utc="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
printf 'run-native-closed-loop: writing manifest and SHA256SUMS\n'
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
environment = json.loads(
    (output_root / "environment.json").read_text(encoding="utf-8")
)
manifest = {
    "schema": "native-closed-loop-run/v1",
    "phase": "native-closed-loop",
    "status": "passed",
    "claim_grade": True,
    "platform_class": "native-linux",
    "evidence_scope": "native-linux",
    "started_at_utc": os.environ["RUN_STARTED_AT"],
    "finished_at_utc": os.environ["RUN_FINISHED_AT"],
    "environment_file": "environment.json",
    "environment": environment,
    "provenance": environment.get("provenance", {}),
    "approval": environment.get("approval", {}),
    "reviewer_handoff": environment.get("reviewer_handoff", {}),
    "source": environment.get("source", {}),
    "deployment_contract": environment.get("deployment_contract", {}),
    "stages": [
        {
            "name": "preflight",
            "status": "passed",
            "transcript": "transcripts/preflight.log",
        },
        {
            "name": "closed_loop",
            "status": "passed",
            "output": "closed-loop",
            "transcript": "transcripts/closed-loop.log",
        },
        {
            "name": "handoff",
            "status": "passed",
            "transcript": "transcripts/handoff.log",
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
if "environment.json" not in observed:
    raise SystemExit("sha256: environment.json is not covered")

(output_root / "manifest.json").write_text(
    json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8"
)
print("sha256: verified %d files" % len(observed))
PY
manifest_status=$?
set -e
if [ "$manifest_status" -ne 0 ]; then
  printf 'run-native-closed-loop: manifest or checksum verification failed; no claim-grade result\n' >&2
  exit "$manifest_status"
fi

printf 'run-native-closed-loop: PASSED\n'
printf 'run-native-closed-loop: output root: %s\n' "$output_root"
printf 'run-native-closed-loop: manifest: %s/manifest.json\n' "$output_root"
printf 'Next commands:\n'
printf '  cat "%s/manifest.json"\n' "$output_root"
printf '  (cd "%s" && sha256sum -c SHA256SUMS)\n' "$output_root"
printf '  python3 -m json.tool "%s/closed-loop/closed_loop_summary.json"\n' "$output_root"
