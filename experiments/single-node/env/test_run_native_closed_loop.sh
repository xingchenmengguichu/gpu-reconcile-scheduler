#!/usr/bin/env bash
# Self-test for run_native_closed_loop.sh. It copies the runner into a
# temporary repository with fake preflight, harness, and handoff commands, and
# uses fake uname, hostname, kubectl, nvidia-smi, and git commands. It needs no
# GPU, no cluster, and no real harness. It never touches the host GPU or
# Kubernetes.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
runner_source="$here/run_native_closed_loop.sh"

test_python=""
if command -v python3 >/dev/null 2>&1 && python3 -c 'import sys' >/dev/null 2>&1; then
  test_python="$(command -v python3)"
elif command -v python >/dev/null 2>&1 && python -c 'import sys' >/dev/null 2>&1; then
  test_python="$(command -v python)"
fi
if [ -z "$test_python" ]; then
  echo "test-run-native-closed-loop: Python 3 is required" >&2
  exit 1
fi

tmp="$(mktemp -d)"
cleanup() { rm -rf "$tmp"; }
trap cleanup EXIT

record_pass=0
record_fail=0
ok() { printf 'ok - %s\n' "$1"; record_pass=$((record_pass + 1)); }
bad() { printf 'not ok - %s\n' "$1" >&2; record_fail=$((record_fail + 1)); }

fake_repo="$tmp/repo"
mkdir -p "$fake_repo/experiments/single-node/env" "$fake_repo/experiments/k3s-gpu-smoke"
cp "$runner_source" "$fake_repo/experiments/single-node/env/run_native_closed_loop.sh"
chmod +x "$fake_repo/experiments/single-node/env/run_native_closed_loop.sh"
printf '# fake native Linux runner\n' >"$fake_repo/experiments/single-node/env/run_native_linux.sh"
printf '# fake WSL runner\n' >"$fake_repo/experiments/single-node/env/run_wsl_platform_limited.sh"
printf '# fake protocol module\n' >"$fake_repo/experiments/single-node/single_node.py"
printf '# fake k3s GPU smoke\n' >"$fake_repo/experiments/k3s-gpu-smoke/run.sh"

cat >"$fake_repo/experiments/single-node/env/preflight.sh" <<'SH'
#!/usr/bin/env bash
printf 'preflight require_native_linux=%s python_bin_set=%s\n' \
  "${REQUIRE_NATIVE_LINUX:-}" \
  "$([ -n "${PYTHON_BIN:-}" ] && printf 1 || printf 0)" >> "${FAKE_LOG:?}"
printf 'preflight: node=%s host=%s uuid=%s ip=%s auth=Bearer %s token=%s\n' \
  "${FAKE_NODE_NAME:-fake-node-01}" \
  "${FAKE_HOSTNAME:-fake-host-02}" \
  "GPU-123e4567-e89b-12d3-a456-426614174000" \
  "203.0.113.10" \
  "fake-bearer-secret" \
  "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
if [ "${FAKE_PREFLIGHT_FAIL:-0}" = "1" ]; then
  printf 'preflight: FAILED (fake)\n' >&2
  exit 1
fi
printf 'preflight: PASSED (fake)\n'
SH

cat >"$fake_repo/experiments/single-node/harness.py" <<'PY'
import json
import os
import sys
from pathlib import Path

args = sys.argv[1:]
log_path = os.environ.get("FAKE_LOG")
if log_path:
    with open(log_path, "a", encoding="utf-8") as handle:
        handle.write("harness closed-loop args=%s\n" % " ".join(args))
if not args or args[0] != "closed-loop":
    sys.stderr.write("fake harness: only closed-loop is allowed\n")
    raise SystemExit(1)
required = [
    "--owner-approved",
    "--require-native-linux",
    "--output-dir",
    "--approved-by",
    "--approval-reference",
    "--approval-scope",
    "--reviewer",
    "--reviewer-handoff-reference",
]
missing = [flag for flag in required if flag not in args]
if missing:
    sys.stderr.write("fake harness: missing %s\n" % ", ".join(missing))
    raise SystemExit(1)
for flag in (
    "--approved-by",
    "--approval-reference",
    "--approval-scope",
    "--reviewer",
    "--reviewer-handoff-reference",
):
    if not args[args.index(flag) + 1]:
        sys.stderr.write("fake harness: empty %s\n" % flag)
        raise SystemExit(1)
if "--output-dir" not in args:
    raise SystemExit(1)
output_dir = Path(args[args.index("--output-dir") + 1])
if output_dir.name != "closed-loop":
    sys.stderr.write("fake harness: unexpected output directory\n")
    raise SystemExit(1)
output_dir.mkdir(parents=True, exist_ok=True)
(output_dir / "fake_closed_loop.txt").write_text("fake closed loop\n", encoding="utf-8")
(output_dir / "metadata.json").write_text(
    json.dumps(
        {
            "schema": "single-node-closed-loop-metadata/v1",
            "kind": "closed-loop",
            "mode": "native-closed-loop",
            "claim_grade": True,
            "platform_class": "native-linux",
            "evidence_scope": "native-linux",
            "status": "complete",
        },
        sort_keys=True,
    )
    + "\n",
    encoding="utf-8",
)
print(
    "fake harness: closed-loop node=%s host=%s uuid=%s ip=%s auth=Bearer %s token=%s"
    % (
        os.environ.get("FAKE_NODE_NAME", "fake-node-01"),
        os.environ.get("FAKE_HOSTNAME", "fake-host-02"),
        "GPU-123e4567-e89b-12d3-a456-426614174000",
        "203.0.113.10",
        "fake-bearer-secret",
        "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    )
)
if os.environ.get("FAKE_HARNESS_FAIL"):
    code = int(os.environ["FAKE_HARNESS_FAIL"])
    (output_dir / "partial.json").write_text(
        json.dumps({"stage": "closed-loop", "status": "failed", "exit": code}) + "\n",
        encoding="utf-8",
    )
    sys.stderr.write("fake harness: closed-loop failed with exit %d\n" % code)
    raise SystemExit(code)
PY

cat >"$fake_repo/experiments/single-node/render_results.py" <<'PY'
import os
import sys
from pathlib import Path

args = sys.argv[1:]
log_path = os.environ.get("FAKE_LOG")
if log_path:
    with open(log_path, "a", encoding="utf-8") as handle:
        handle.write("handoff args=%s\n" % " ".join(args))
if "--closed-loop-dir" not in args:
    sys.stderr.write("fake renderer: missing --closed-loop-dir\n")
    raise SystemExit(1)
directory = Path(args[args.index("--closed-loop-dir") + 1])
if not (directory / "fake_closed_loop.txt").is_file():
    sys.stderr.write("fake renderer: closed-loop output missing\n")
    raise SystemExit(1)
print(
    "fake handoff: node=%s host=%s uuid=%s ip=%s auth=Bearer %s token=%s"
    % (
        os.environ.get("FAKE_NODE_NAME", "fake-node-01"),
        os.environ.get("FAKE_HOSTNAME", "fake-host-02"),
        "GPU-123e4567-e89b-12d3-a456-426614174000",
        "203.0.113.10",
        "fake-bearer-secret",
        "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    )
)
if os.environ.get("FAKE_HANDOFF_FAIL"):
    code = int(os.environ["FAKE_HANDOFF_FAIL"])
    sys.stderr.write("fake renderer: handoff failed with exit %d\n" % code)
    raise SystemExit(code)
PY
chmod +x "$fake_repo/experiments/single-node/env/preflight.sh"

fakebin="$tmp/bin"
mkdir -p "$fakebin"

cat >"$fakebin/uname" <<'SH'
#!/usr/bin/env bash
case "${1:-}" in
  -s) printf '%s\n' "${FAKE_UNAME_S:-Linux}" ;;
  -n) printf '%s\n' "${FAKE_HOSTNAME:-fake-host-02}" ;;
  -r) printf '%s\n' "${FAKE_UNAME_R:-6.8.0-generic}" ;;
  -m) printf '%s\n' "${FAKE_UNAME_M:-x86_64}" ;;
  *) printf '%s\n' "${FAKE_UNAME_S:-Linux} ${FAKE_UNAME_R:-6.8.0-generic} ${FAKE_UNAME_M:-x86_64}" ;;
esac
SH

cat >"$fakebin/hostname" <<'SH'
#!/usr/bin/env bash
printf '%s\n' "${FAKE_HOSTNAME:-fake-host-02}"
SH

cat >"$fakebin/kubectl" <<'SH'
#!/usr/bin/env bash
if [ "${1:-}" = "get" ] && [ "${2:-}" = "nodes" ]; then
  printf '%s\n' "${FAKE_NODE_NAME:-fake-node-01}"
  exit 0
fi
printf 'fake-kubectl: unexpected arguments: %s\n' "$*" >&2
exit 1
SH

cat >"$fakebin/nvidia-smi" <<'SH'
#!/usr/bin/env bash
if [ "${FAKE_NVIDIA_FAIL:-0}" = "1" ]; then
  printf 'fake-nvidia-smi: query failed\n' >&2
  exit 1
fi
for argument in "$@"; do
  case "$argument" in
    *uuid*|*UUID*)
      printf 'fake-nvidia-smi: UUID fields are not allowed\n' >&2
      exit 1
      ;;
  esac
done
printf '%s\n' "${FAKE_GPU_CSV:-0, Fake GPU, 8188, 1000, 7188, 566.24}"
SH

cat >"$fakebin/git" <<'SH'
#!/usr/bin/env bash
case "$*" in
  *"rev-parse HEAD^{tree}"*)
    if [ "${FAKE_GIT_NO_TREE:-0}" = "1" ]; then
      printf 'fatal: fake git tree unavailable\n' >&2
      exit 128
    fi
    printf '%s\n' "${FAKE_GIT_TREE:-fedcba9876543210fedcba9876543210fedcba98}"
    ;;
  *"rev-parse HEAD"*)
    if [ "${FAKE_GIT_NO_COMMIT:-0}" = "1" ]; then
      printf 'fatal: fake git repository unavailable\n' >&2
      exit 128
    fi
    printf '%s\n' "${FAKE_GIT_COMMIT:-0123456789abcdef0123456789abcdef01234567}"
    ;;
  *"status --porcelain --untracked-files=all"*)
    if [ "${FAKE_GIT_STATUS_FAIL:-0}" = "1" ]; then
      printf 'fatal: fake git status failed\n' >&2
      exit 128
    fi
    if [ "${FAKE_GIT_DIRTY:-0}" = "1" ]; then
      printf ' M experiments/single-node/harness.py\n'
    fi
    if [ "${FAKE_GIT_UNTRACKED:-0}" = "1" ]; then
      printf '?? experiments/single-node/untracked-source.py\n'
    fi
    ;;
  *"archive --format=tar"*)
    if [ "${FAKE_GIT_ARCHIVE_FAIL:-0}" = "1" ]; then
      printf 'fatal: fake git archive failed\n' >&2
      exit 128
    fi
    printf 'fake-source-archive'
    ;;
  *)
    printf 'fake-git: unexpected arguments: %s\n' "$*" >&2
    exit 2
    ;;
esac
SH
chmod +x "$fakebin/uname" "$fakebin/hostname" "$fakebin/kubectl" "$fakebin/nvidia-smi" "$fakebin/git"

fake_log="$tmp/fake.log"
: >"$fake_log"
reset_log() { : >"$fake_log"; }

env_bin="/usr/bin/env"
if [ ! -x "$env_bin" ]; then
  env_bin="$(command -v env)"
fi

last_output=""
last_status=0
run_runner() {
  local -a env_args=(
    "PATH=$fakebin:$PATH"
    "PYTHON_BIN=$test_python"
    "OUTPUT_ROOT="
    "WSL_DISTRO_NAME="
    "OWNER_APPROVED_NATIVE_CLOSED_LOOP=0"
    "FAKE_LOG=$fake_log"
    "FAKE_UNAME_S=Linux"
    "FAKE_UNAME_R=6.8.0-generic"
    "FAKE_UNAME_M=x86_64"
    "FAKE_GPU_CSV=0, Fake GPU, 8188, 1000, 7188, 566.24"
    "FAKE_NVIDIA_FAIL=0"
    "FAKE_GIT_COMMIT=0123456789abcdef0123456789abcdef01234567"
    "FAKE_GIT_DIRTY=0"
    "FAKE_GIT_UNTRACKED=0"
    "FAKE_GIT_NO_TREE=0"
    "FAKE_GIT_ARCHIVE_FAIL=0"
    "APPROVED_BY=owner-approver"
    "APPROVAL_REFERENCE=owner-approval-001"
    "APPROVAL_SCOPE=native-linux-closed-loop"
    "REVIEWER=reviewer-name"
    "REVIEWER_HANDOFF_REFERENCE=review-001"
    "FAKE_GIT_NO_COMMIT=0"
    "FAKE_GIT_STATUS_FAIL=0"
    "FAKE_PREFLIGHT_FAIL=0"
    "FAKE_HARNESS_FAIL="
    "FAKE_HANDOFF_FAIL="
    "FAKE_NODE_NAME=fake-node-01"
    "FAKE_HOSTNAME=fake-host-02"
  )
  local entry
  local -a runner_args=()
  for entry in "$@"; do
    case "$entry" in
      --*) runner_args+=("$entry") ;;
      *) env_args+=("$entry") ;;
    esac
  done
  set +e
  last_output="$("$env_bin" "${env_args[@]}" bash \
    "$fake_repo/experiments/single-node/env/run_native_closed_loop.sh" "${runner_args[@]}" 2>&1)"
  last_status=$?
  set -e
}

expect_success() {
  local label="$1"
  if [ "$last_status" -eq 0 ]; then
    ok "$label (exit 0)"
  else
    bad "$label: expected exit 0, got $last_status"
    printf '%s\n' "$last_output" >&2
  fi
}

expect_failure() {
  local label="$1"
  if [ "$last_status" -ne 0 ]; then
    ok "$label (exit $last_status)"
  else
    bad "$label: expected a nonzero exit, got 0"
    printf '%s\n' "$last_output" >&2
  fi
}

expect_exit_status() {
  local label="$1" expected="$2"
  if [ "$last_status" -eq "$expected" ]; then
    ok "$label (exit $expected)"
  else
    bad "$label: expected exit $expected, got $last_status"
    printf '%s\n' "$last_output" >&2
  fi
}

expect_output() {
  local label="$1" needle="$2"
  case "$last_output" in
    *"$needle"*)
      ok "$label reports: $needle"
      ;;
    *)
      bad "$label is missing: $needle"
      printf '%s\n' "$last_output" >&2
      ;;
  esac
}

expect_log_pattern() {
  local label="$1" pattern="$2"
  if grep -Eq -- "$pattern" "$fake_log"; then
    ok "$label"
  else
    bad "$label: log does not match $pattern"
    cat "$fake_log" >&2
  fi
}

expect_no_private_markers() {
  local label="$1" directory="$2"
  if [ ! -d "$directory" ]; then
    bad "$label: missing directory $directory"
    return
  fi
  if grep -RIl \
    -e 'fake-node-01' \
    -e 'fake-host-02' \
    -e '123e4567-e89b-12d3-a456-426614174000' \
    -e '203.0.113.10' \
    -e 'fake-bearer-secret' \
    -e '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef' \
    "$directory" 2>/dev/null | head -n 1 | grep -q .; then
    bad "$label: raw identifier leaked"
  else
    ok "$label"
  fi
}

if bash -n "$runner_source"; then
  ok "run_native_closed_loop.sh syntax"
else
  bad "run_native_closed_loop.sh syntax"
fi
if grep -Eq 'apt(-get)?[[:space:]]+install|dnf[[:space:]]+install|yum[[:space:]]+install|systemctl[[:space:]]+(start|stop|restart|enable|disable)|k3s[[:space:]]+server' "$runner_source"; then
  bad "run_native_closed_loop.sh contains a system install or service command"
else
  ok "run_native_closed_loop.sh contains no system install or service command"
fi

reset_log
unapproved_output="$tmp/out/unapproved"
run_runner "OUTPUT_ROOT=$unapproved_output"
expect_failure "missing owner approval rejected"
expect_output "missing owner approval rejected" "owner-gated"
expect_output "missing owner approval rejected" "no run started"
if [ -e "$unapproved_output" ] || [ -s "$fake_log" ]; then
  bad "owner-gate rejection creates no output or stage log"
else
  ok "owner-gate rejection creates no output or stage log"
fi

reset_log
wsl_output="$tmp/out/wsl"
run_runner "--owner-approved" "OUTPUT_ROOT=$wsl_output" "FAKE_UNAME_R=6.6.87.2-microsoft-standard-WSL2"
expect_failure "WSL2 rejected"
expect_output "WSL2 rejected" "native Linux"
if [ -e "$wsl_output" ]; then
  bad "WSL2 rejection creates no output directory"
else
  ok "WSL2 rejection creates no output directory"
fi

reset_log
dirty_output="$tmp/out/dirty"
run_runner "--owner-approved" "OUTPUT_ROOT=$dirty_output" "FAKE_GIT_DIRTY=1"
expect_failure "dirty tracked tree rejected"
expect_output "dirty tracked tree rejected" "tracked files are dirty"
if [ -e "$dirty_output" ]; then
  bad "dirty tracked tree rejection creates no output directory"
else
  ok "dirty tracked tree rejection creates no output directory"
fi

reset_log
untracked_output="$tmp/out/untracked"
run_runner "--owner-approved" "OUTPUT_ROOT=$untracked_output" "FAKE_GIT_UNTRACKED=1"
expect_failure "untracked non-ignored source files rejected"
expect_output "untracked non-ignored source files rejected" "untracked source files"
if [ -e "$untracked_output" ]; then
  bad "untracked source rejection creates no output directory"
else
  ok "untracked source rejection creates no output directory"
fi

reset_log
missing_tree_output="$tmp/out/missing-tree"
run_runner "--owner-approved" "OUTPUT_ROOT=$missing_tree_output" "FAKE_GIT_NO_TREE=1"
expect_failure "missing source tree rejected"
expect_output "missing source tree rejected" "cannot determine source tree hash"
if [ -e "$missing_tree_output" ]; then
  bad "missing source tree rejection creates no output directory"
else
  ok "missing source tree rejection creates no output directory"
fi

reset_log
archive_fail_output="$tmp/out/archive-fail"
run_runner "--owner-approved" "OUTPUT_ROOT=$archive_fail_output" "FAKE_GIT_ARCHIVE_FAIL=1"
expect_failure "source archive hash failure rejected"
expect_output "source archive hash failure rejected" "cannot compute source archive hash"
if [ -e "$archive_fail_output" ]; then
  bad "source archive failure creates no output directory"
else
  ok "source archive failure creates no output directory"
fi

for case_spec in \
  "approved-by|APPROVED_BY=|approval fields" \
  "approval-reference|APPROVAL_REFERENCE=|approval fields" \
  "approval-scope|APPROVAL_SCOPE=|approval fields" \
  "wrong-scope|APPROVAL_SCOPE=native-linux-claim-grade|does not match" \
  "reviewer|REVIEWER=|reviewer handoff" \
  "reviewer-handoff|REVIEWER_HANDOFF_REFERENCE=|reviewer handoff" \
  "self-reviewer|REVIEWER=OWNER-APPROVER|separate from approved_by"; do
  IFS='|' read -r case_name override needle <<<"$case_spec"
  reset_log
  refusal_output="$tmp/out/refusal-$case_name"
  run_runner "--owner-approved" "OUTPUT_ROOT=$refusal_output" "$override"
  expect_failure "missing or invalid $case_name rejected"
  expect_output "missing or invalid $case_name rejected" "$needle"
  if [ -e "$refusal_output" ]; then
    bad "$case_name rejection creates no output directory"
  else
    ok "$case_name rejection creates no output directory"
  fi
  if [ -s "$fake_log" ]; then
    bad "$case_name rejection stops before preflight"
  else
    ok "$case_name rejection stops before preflight"
  fi
done

reset_log
existing_output="$tmp/out/existing"
mkdir -p "$existing_output"
printf 'old run\n' >"$existing_output/old.txt"
run_runner "--owner-approved" "OUTPUT_ROOT=$existing_output"
expect_failure "existing output directory refused"
expect_output "existing output directory refused" "already exists"
if [ ! -e "$existing_output/manifest.json" ]; then
  ok "existing output directory is not modified into a run"
else
  bad "existing output directory is not modified into a run"
fi

reset_log
preflight_output="$tmp/out/preflight-fail"
run_runner "--owner-approved" "OUTPUT_ROOT=$preflight_output" "FAKE_PREFLIGHT_FAIL=1"
expect_failure "preflight failure stops the run"
expect_exit_status "preflight failure preserves preflight exit" 1
expect_output "preflight failure" "preflight failed with exit 1"
expect_output "preflight failure" "no claim-grade result"
expect_log_pattern "preflight failure passes native requirement" '^preflight require_native_linux=1 python_bin_set=1$'
if [ -f "$preflight_output/transcripts/preflight.log" ] && [ ! -e "$preflight_output/manifest.json" ]; then
  ok "preflight failure archives a sanitized transcript without a manifest"
else
  bad "preflight failure archives a sanitized transcript without a manifest"
fi
expect_no_private_markers "preflight failure output" "$preflight_output"

reset_log
harness_output="$tmp/out/harness-fail"
run_runner "--owner-approved" "OUTPUT_ROOT=$harness_output" "FAKE_HARNESS_FAIL=3"
expect_failure "closed-loop failure stops the run"
expect_exit_status "closed-loop failure preserves exit 3" 3
expect_output "closed-loop failure" "closed-loop phase failed with exit 3"
expect_output "closed-loop failure" "no claim-grade result"
expect_log_pattern "closed-loop failure runs preflight then harness" '^preflight require_native_linux=1 python_bin_set=1$'
if [ -f "$harness_output/closed-loop/partial.json" ] && [ ! -e "$harness_output/manifest.json" ]; then
  ok "closed-loop failure preserves partial output without a manifest"
else
  bad "closed-loop failure preserves partial output without a manifest"
fi
expect_no_private_markers "closed-loop failure output" "$harness_output"

reset_log
handoff_output="$tmp/out/handoff-fail"
run_runner "--owner-approved" "OUTPUT_ROOT=$handoff_output" "FAKE_HANDOFF_FAIL=2"
expect_failure "handoff failure stops the run"
expect_exit_status "handoff failure preserves exit 2" 2
expect_output "handoff failure" "handoff check failed with exit 2"
expect_output "handoff failure" "no claim-grade result"
if [ -f "$handoff_output/transcripts/closed-loop.log" ] && [ -f "$handoff_output/transcripts/handoff.log" ] && [ ! -e "$handoff_output/manifest.json" ]; then
  ok "handoff failure archives sanitized transcripts without a manifest"
else
  bad "handoff failure archives sanitized transcripts without a manifest"
fi
expect_no_private_markers "handoff failure output" "$handoff_output"

reset_log
success_output="$tmp/out/success"
run_runner "--owner-approved" "OUTPUT_ROOT=$success_output"
expect_success "full owner-approved closed-loop pipeline"
expect_output "full owner-approved closed-loop pipeline" "run-native-closed-loop: PASSED"
expect_output "full owner-approved closed-loop pipeline" "sha256: verified"
expect_log_pattern "full pipeline preflight requirement" '^preflight require_native_linux=1 python_bin_set=1$'
expect_log_pattern "full pipeline harness arguments" '^harness closed-loop args=closed-loop --output-dir .*/closed-loop --owner-approved --approved-by owner-approver --approval-reference owner-approval-001 --approval-scope native-linux-closed-loop --reviewer reviewer-name --reviewer-handoff-reference review-001 --require-native-linux$'
expect_log_pattern "full pipeline handoff arguments" '^handoff args=--closed-loop-dir .*/closed-loop$'
if [ -f "$success_output/manifest.json" ] && [ -f "$success_output/SHA256SUMS" ] && [ -f "$success_output/environment.json" ]; then
  ok "success writes manifest, environment, and SHA256SUMS"
else
  bad "success writes manifest, environment, and SHA256SUMS"
fi
expect_no_private_markers "success output" "$success_output"

if verify_output="$("$test_python" - "$success_output" <<'PY' 2>&1
import hashlib
import json
import sys
from pathlib import Path

root = Path(sys.argv[1])
manifest = json.loads((root / "manifest.json").read_text(encoding="utf-8"))
if manifest.get("schema") != "native-closed-loop-run/v1":
    raise SystemExit("unexpected manifest schema")
if manifest.get("phase") != "native-closed-loop":
    raise SystemExit("unexpected manifest phase")
if manifest.get("status") != "passed" or manifest.get("claim_grade") is not True:
    raise SystemExit("manifest is not a passed claim-grade run")
if manifest.get("platform_class") != "native-linux" or manifest.get("evidence_scope") != "native-linux":
    raise SystemExit("manifest platform scope is unexpected")
stage_names = [
    stage.get("name") for stage in manifest.get("stages", []) if isinstance(stage, dict)
]
if stage_names != ["preflight", "closed_loop", "handoff"]:
    raise SystemExit("unexpected stage list: %s" % stage_names)
stages_by_name = {
    stage.get("name"): stage
    for stage in manifest.get("stages", [])
    if isinstance(stage, dict)
}
for stage_name, transcript in (
    ("preflight", "transcripts/preflight.log"),
    ("closed_loop", "transcripts/closed-loop.log"),
    ("handoff", "transcripts/handoff.log"),
):
    if stages_by_name[stage_name].get("transcript") != transcript:
        raise SystemExit("%s transcript was not recorded in manifest" % stage_name)
if stages_by_name["closed_loop"].get("output") != "closed-loop":
    raise SystemExit("closed_loop output path is missing")
environment_file = json.loads((root / "environment.json").read_text(encoding="utf-8"))
if manifest.get("environment") != environment_file:
    raise SystemExit("manifest environment differs from environment.json")
if environment_file.get("schema") != "native-closed-loop-environment/v1":
    raise SystemExit("unexpected environment schema")
if environment_file.get("phase") != "native-closed-loop":
    raise SystemExit("unexpected environment phase")
if environment_file.get("platform_class") != "native-linux":
    raise SystemExit("environment platform scope is unexpected")
provenance = environment_file.get("provenance")
if not isinstance(provenance, dict):
    raise SystemExit("environment provenance is missing")
if provenance.get("git_commit") != "0123456789abcdef0123456789abcdef01234567":
    raise SystemExit("provenance git_commit was not recorded")
if provenance.get("tracked_tree") != "clean":
    raise SystemExit("provenance tracked_tree is not clean")
expected_approval = {
    "approved_by": "owner-approver",
    "approval_reference": "owner-approval-001",
    "approval_scope": "native-linux-closed-loop",
}
if environment_file.get("approval") != expected_approval:
    raise SystemExit("environment approval record is incomplete")
if manifest.get("approval") != expected_approval:
    raise SystemExit("manifest approval record is incomplete")
expected_reviewer = {
    "reviewer": "reviewer-name",
    "handoff_reference": "review-001",
    "self_attestation": False,
}
if environment_file.get("reviewer_handoff") != expected_reviewer:
    raise SystemExit("environment reviewer handoff is incomplete")
if manifest.get("reviewer_handoff") != expected_reviewer:
    raise SystemExit("manifest reviewer handoff is incomplete")
expected_source = {
    "commit": "0123456789abcdef0123456789abcdef01234567",
    "tree": "fedcba9876543210fedcba9876543210fedcba98",
    "archive_sha256": hashlib.sha256(b"fake-source-archive").hexdigest(),
}
if environment_file.get("source") != expected_source:
    raise SystemExit("environment source record is incomplete: %r" % environment_file.get("source"))
if manifest.get("source") != expected_source:
    raise SystemExit("manifest source record is incomplete")
expected_contract = {
    "declared_source": "static-capacity",
    "journal": "persistent",
    "max_live_leases_per_card": 1,
    "webhook_scheduler_enrollment": True,
    "collector_snapshot": "shared-atomic",
    "release_source": "collector-snapshot",
}
if environment_file.get("deployment_contract") != expected_contract:
    raise SystemExit("environment deployment contract is incomplete")
if manifest.get("deployment_contract") != expected_contract:
    raise SystemExit("manifest deployment contract is incomplete")
provenance_scripts = provenance.get("scripts") or {}
for relative_path in (
    "experiments/single-node/env/run_native_closed_loop.sh",
    "experiments/single-node/env/run_native_linux.sh",
    "experiments/single-node/env/run_wsl_platform_limited.sh",
    "experiments/single-node/env/preflight.sh",
    "experiments/single-node/harness.py",
    "experiments/single-node/single_node.py",
    "experiments/k3s-gpu-smoke/run.sh",
):
    digest = provenance_scripts.get(relative_path, "")
    if len(digest) != 64 or any(character not in "0123456789abcdef" for character in digest):
        raise SystemExit("bad provenance script hash for %s" % relative_path)
if environment_file["gpu_baseline"]["available"] is not True:
    raise SystemExit("GPU baseline was not captured")
serialized = json.dumps(manifest)
for marker in (
    "fake-node-01",
    "fake-host-02",
    "123e4567-e89b-12d3-a456-426614174000",
    "203.0.113.10",
    "fake-bearer-secret",
    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
):
    if marker in serialized:
        raise SystemExit("private marker leaked into manifest: %s" % marker)
for transcript in (
    "transcripts/preflight.log",
    "transcripts/closed-loop.log",
    "transcripts/handoff.log",
):
    text = (root / transcript).read_text(encoding="utf-8")
    for marker in (
        "node=<node>",
        "host=<host>",
        "uuid=<uuid>",
        "ip=<ip>",
        "auth=Bearer <redacted>",
        "token=<redacted>",
    ):
        if marker not in text:
            raise SystemExit("%s is missing redaction marker %s" % (transcript, marker))
listed = {}
for line in (root / "SHA256SUMS").read_text(encoding="utf-8").splitlines():
    if not line:
        continue
    digest, separator, relative_path = line.partition("  ")
    if not separator:
        raise SystemExit("malformed SHA256SUMS line")
    listed[relative_path] = digest
excluded = {"manifest.json", "SHA256SUMS"}
disk = {}
for path in root.rglob("*"):
    if not path.is_file():
        continue
    relative_path = path.relative_to(root).as_posix()
    if relative_path in excluded:
        continue
    disk[relative_path] = hashlib.sha256(path.read_bytes()).hexdigest()
if listed != disk:
    raise SystemExit("SHA256SUMS does not cover the exact output file set")
required = {
    "environment.json",
    "transcripts/preflight.log",
    "transcripts/closed-loop.log",
    "transcripts/handoff.log",
    "closed-loop/fake_closed_loop.txt",
    "closed-loop/metadata.json",
}
if not required <= set(listed):
    raise SystemExit("expected output files are not covered: %s" % required)
if "manifest.json" in listed or "SHA256SUMS" in listed:
    raise SystemExit("manifest or checksum file is self-listed")
PY
)"; then
  ok "manifest, transcripts, and SHA256SUMS verified independently"
else
  bad "manifest, transcripts, and SHA256SUMS verification failed"
  printf '%s\n' "$verify_output" >&2
fi

reset_log
env_approval_output="$tmp/out/env-approval"
run_runner "OUTPUT_ROOT=$env_approval_output" "OWNER_APPROVED_NATIVE_CLOSED_LOOP=1"
expect_success "owner approval through environment"
expect_output "owner approval through environment" "run-native-closed-loop: PASSED"

reset_log
results_root="$fake_repo/experiments/single-node/results"
rm -rf "$results_root"
run_runner "--owner-approved"
expect_success "default output root"
default_output="$(find "$results_root" -mindepth 1 -maxdepth 1 -type d -name 'native-closed-loop-*' | head -n 1 || true)"
if [ -n "$default_output" ] && [ -f "$default_output/manifest.json" ]; then
  ok "default output root is under results with a manifest"
else
  bad "default output root is under results with a manifest"
fi
default_name="$(basename "${default_output:-missing}")"
case "$default_name" in
  native-closed-loop-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z)
    ok "default output root uses the UTC timestamp form"
    ;;
  *)
    bad "default output root uses the UTC timestamp form (got $default_name)"
    ;;
esac

printf '\ntest-run-native-closed-loop: %d passed, %d failed\n' "$record_pass" "$record_fail"
if [ "$record_fail" -gt 0 ]; then
  printf 'test-run-native-closed-loop: FAILED\n' >&2
  exit 1
fi
printf 'test-run-native-closed-loop: PASSED\n'
