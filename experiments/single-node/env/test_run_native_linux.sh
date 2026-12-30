#!/usr/bin/env bash
# Self-test for run_native_linux.sh. It copies the runner into a temporary
# repository with fake preflight, harness, and k3s smoke scripts, and uses fake
# uname and nvidia-smi commands. It needs no GPU, no cluster, and no real
# harness. It never touches the host GPU or Kubernetes.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
runner_source="$here/run_native_linux.sh"

test_python=""
if command -v python3 >/dev/null 2>&1 && python3 -c 'import sys' >/dev/null 2>&1; then
  test_python="$(command -v python3)"
elif command -v python >/dev/null 2>&1 && python -c 'import sys' >/dev/null 2>&1; then
  test_python="$(command -v python)"
fi
if [ -z "$test_python" ]; then
  echo "test-run-native-linux: Python 3 is required" >&2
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
cp "$runner_source" "$fake_repo/experiments/single-node/env/run_native_linux.sh"
chmod +x "$fake_repo/experiments/single-node/env/run_native_linux.sh"
printf '# fake WSL platform-limited runner\n' >"$fake_repo/experiments/single-node/env/run_wsl_platform_limited.sh"
printf '# fake native closed-loop runner\n' >"$fake_repo/experiments/single-node/env/run_native_closed_loop.sh"
printf '# fake protocol module\n' >"$fake_repo/experiments/single-node/single_node.py"

cat >"$fake_repo/experiments/single-node/env/preflight.sh" <<'SH'
#!/usr/bin/env bash
python_bin_set=0
if [ -n "${PYTHON_BIN:-}" ]; then
  python_bin_set=1
fi
printf 'preflight require_native_linux=%s python_bin_set=%s\n' "${REQUIRE_NATIVE_LINUX:-}" "$python_bin_set" >> "${FAKE_LOG:?}"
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

cat >"$fake_repo/experiments/k3s-gpu-smoke/run.sh" <<'SH'
#!/usr/bin/env bash
printf 'smoke require_k3s_gpu=%s\n' "${REQUIRE_K3S_GPU:-}" >> "${FAKE_LOG:?}"
printf 'k3s-gpu-smoke: node=%s host=%s uuid=%s ip=%s auth=Bearer %s token=%s\n' \
  "${FAKE_NODE_NAME:-fake-node-01}" \
  "${FAKE_HOSTNAME:-fake-host-02}" \
  "GPU-123e4567-e89b-12d3-a456-426614174000" \
  "203.0.113.10" \
  "fake-bearer-secret" \
  "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
if [ "${FAKE_SMOKE_FAIL:-0}" = "1" ]; then
  printf 'k3s-gpu-smoke: fake failure\n' >&2
  exit 1
fi
if [ "${FAKE_SMOKE_NO_MARKER:-0}" = "1" ]; then
  printf 'k3s-gpu-smoke: finished without marker\n'
  exit 0
fi
printf 'k3s-gpu-smoke: passed\n'
SH

cat >"$fake_repo/experiments/single-node/harness.py" <<'PY'
import json
import os
import sys
from pathlib import Path

args = sys.argv[1:]
if not args:
    sys.stderr.write("fake harness: missing command\n")
    raise SystemExit(1)
command = args[0]
output_dir = None
if "--output-dir" in args:
    index = args.index("--output-dir")
    if index + 1 < len(args):
        output_dir = args[index + 1]
if output_dir is None:
    sys.stderr.write("fake harness: missing --output-dir\n")
    raise SystemExit(1)
output_path = Path(output_dir)
stage = "canary" if command == "collect" and output_path.name == "canary" else command
log_path = os.environ.get("FAKE_LOG")
if log_path:
    with open(log_path, "a", encoding="utf-8") as handle:
        handle.write("harness %s args=%s\n" % (stage, " ".join(args)))

output_path.mkdir(parents=True, exist_ok=True)
(output_path / ("fake_%s.txt" % stage)).write_text(
    "fake %s\n" % stage, encoding="utf-8"
)

required = ["--require-native-linux", "--require-actual-failure"]
if command == "collect":
    required.append("--touch")
if stage == "canary":
    required += [
        "--hidden-mib",
        "0,4096",
        "--request-mib",
        "6144",
        "--margins",
        "512",
        "--repeats",
        "3",
    ]
missing = [flag for flag in required if flag not in args]
if missing:
    sys.stderr.write("fake harness: %s missing %s\n" % (stage, ", ".join(missing)))
    raise SystemExit(1)

fail_spec = os.environ.get("FAKE_HARNESS_FAIL", "")
if fail_spec:
    fail_stage, _, code_text = fail_spec.partition(":")
    if fail_stage == stage:
        code = int(code_text or "1")
        (output_path / "partial.json").write_text(
            json.dumps({"stage": stage, "status": "failed", "exit": code}) + "\n",
            encoding="utf-8",
        )
        sys.stderr.write("fake harness: %s failed with exit %d\n" % (stage, code))
        raise SystemExit(code)
print(
    "fake harness: %s node=%s host=%s uuid=%s ip=%s auth=Bearer %s token=%s"
    % (
        stage,
        os.environ.get("FAKE_NODE_NAME", "fake-node-01"),
        os.environ.get("FAKE_HOSTNAME", "fake-host-02"),
        "GPU-123e4567-e89b-12d3-a456-426614174000",
        "203.0.113.10",
        "fake-bearer-secret",
        "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    )
)
PY
chmod +x "$fake_repo/experiments/single-node/env/preflight.sh" "$fake_repo/experiments/k3s-gpu-smoke/run.sh"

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
    "FAKE_LOG=$fake_log"
    "FAKE_UNAME_S=Linux"
    "FAKE_UNAME_R=6.8.0-generic"
    "FAKE_UNAME_M=x86_64"
    "FAKE_GPU_CSV=0, Fake GPU, 8188, 1000, 7188, 566.24"
    "FAKE_NVIDIA_FAIL=0"
    "FAKE_GIT_COMMIT=0123456789abcdef0123456789abcdef01234567"
    "FAKE_GIT_DIRTY=0"
    "FAKE_GIT_UNTRACKED=0"
    "FAKE_GIT_NO_COMMIT=0"
    "FAKE_GIT_NO_TREE=0"
    "FAKE_GIT_ARCHIVE_FAIL=0"
    "FAKE_GIT_STATUS_FAIL=0"
    "APPROVED_BY=owner-approver"
    "APPROVAL_REFERENCE=owner-approval-001"
    "APPROVAL_SCOPE=native-linux-claim-grade"
    "REVIEWER=reviewer-name"
    "REVIEWER_HANDOFF_REFERENCE=review-001"
    "FAKE_PREFLIGHT_FAIL=0"
    "FAKE_SMOKE_FAIL=0"
    "FAKE_SMOKE_NO_MARKER=0"
    "FAKE_HARNESS_FAIL="
    "FAKE_NODE_NAME=fake-node-01"
    "FAKE_HOSTNAME=fake-host-02"
  )
  local entry
  for entry in "$@"; do
    env_args+=("$entry")
  done
  set +e
  last_output="$("$env_bin" "${env_args[@]}" bash \
    "$fake_repo/experiments/single-node/env/run_native_linux.sh" 2>&1)"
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

expect_file_contains() {
  local label="$1" path="$2" needle="$3"
  if [ -f "$path" ] && grep -Fq -- "$needle" "$path"; then
    ok "$label"
  else
    bad "$label: missing $needle in $path"
  fi
}

expect_file_not_contains() {
  local label="$1" path="$2" needle="$3"
  if [ -f "$path" ] && ! grep -Fq -- "$needle" "$path"; then
    ok "$label"
  else
    bad "$label: found $needle in $path"
  fi
}

expect_no_marker_leaks() {
  local label="$1" directory="$2" hit
  if [ ! -d "$directory" ]; then
    bad "$label: missing directory $directory"
    return
  fi
  hit="$(grep -RIl -F \
    -e 'fake-node-01' \
    -e 'fake-host-02' \
    -e '123e4567-e89b-12d3-a456-426614174000' \
    -e '203.0.113.10' \
    -e 'fake-bearer-secret' \
    -e '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef' \
    "$directory" 2>/dev/null | head -n 1 || true)"
  if [ -n "$hit" ]; then
    bad "$label: raw identifier leaked in $hit"
  else
    ok "$label"
  fi
}

log_line_number() {
  local line_number
  line_number="$(grep -nF -- "$1" "$fake_log" | head -n 1 | cut -d: -f1 || true)"
  printf '%s' "$line_number"
}

expect_log_order() {
  local label="$1"
  shift
  local previous=0 pattern line failed=0
  for pattern in "$@"; do
    line="$(log_line_number "$pattern")"
    if [ -z "$line" ] || [ "$line" -le "$previous" ]; then
      failed=1
    fi
    previous="${line:-0}"
  done
  if [ "$failed" -eq 0 ]; then
    ok "$label"
  else
    bad "$label: missing or out-of-order stage log"
    cat "$fake_log" >&2
  fi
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

expect_no_log_pattern() {
  local label="$1" pattern="$2"
  if grep -Eq -- "$pattern" "$fake_log"; then
    bad "$label: log unexpectedly matches $pattern"
    cat "$fake_log" >&2
  else
    ok "$label"
  fi
}

if bash -n "$runner_source"; then
  ok "run_native_linux.sh syntax"
else
  bad "run_native_linux.sh syntax"
fi

if grep -Eq 'SKIP_K3S_SMOKE' "$runner_source"; then
  bad "run_native_linux.sh contains a skip-as-pass switch"
else
  ok "run_native_linux.sh has no skip-as-pass switch"
fi
if grep -Eq 'apt(-get)?[[:space:]]+install|dnf[[:space:]]+install|yum[[:space:]]+install|systemctl[[:space:]]+(start|stop|restart|enable|disable)|k3s[[:space:]]+server' "$runner_source"; then
  bad "run_native_linux.sh contains a system install or service command"
else
  ok "run_native_linux.sh contains no system install or service command"
fi

reset_log
wsl_output="$tmp/out/wsl"
run_runner "OUTPUT_ROOT=$wsl_output" "FAKE_UNAME_R=6.6.87.2-microsoft-standard-WSL2" "WSL_DISTRO_NAME=Ubuntu"
expect_failure "WSL2 microsoft kernel rejected"
expect_output "WSL2 microsoft kernel rejected" "WSL"
if [ -e "$wsl_output" ]; then
  bad "WSL2 rejection did not create an output directory"
else
  ok "WSL2 rejection creates no output directory"
fi
if [ -s "$fake_log" ]; then
  bad "WSL2 rejection stopped before preflight"
else
  ok "WSL2 rejection stops before preflight"
fi

reset_log
wsl_env_output="$tmp/out/wsl-env"
run_runner "OUTPUT_ROOT=$wsl_env_output" "FAKE_UNAME_R=6.8.0-generic" "WSL_DISTRO_NAME=Ubuntu"
expect_failure "WSL_DISTRO_NAME rejected"
expect_output "WSL_DISTRO_NAME rejected" "WSL"
if [ -e "$wsl_env_output" ]; then
  bad "WSL_DISTRO_NAME rejection creates no output directory"
else
  ok "WSL_DISTRO_NAME rejection creates no output directory"
fi

reset_log
other_output="$tmp/out/non-linux"
run_runner "OUTPUT_ROOT=$other_output" "FAKE_UNAME_S=MSYS_NT-10.0"
expect_failure "non-Linux host rejected"
expect_output "non-Linux host rejected" "native Linux GPU host"
if [ -e "$other_output" ]; then
  bad "non-Linux rejection creates no output directory"
else
  ok "non-Linux rejection creates no output directory"
fi

reset_log
existing_output="$tmp/out/existing"
mkdir -p "$existing_output"
printf 'old run\n' >"$existing_output/old.txt"
run_runner "OUTPUT_ROOT=$existing_output"
expect_failure "existing output directory refused"
expect_output "existing output directory refused" "already exists"
if [ "$(cat "$existing_output/old.txt")" = "old run" ] && [ ! -e "$existing_output/manifest.json" ]; then
  ok "existing output directory was not modified"
else
  bad "existing output directory was not modified"
fi
if [ -s "$fake_log" ]; then
  bad "existing output directory refusal stops before preflight"
else
  ok "existing output directory refusal stops before preflight"
fi

reset_log
dirty_output="$tmp/out/dirty"
run_runner "OUTPUT_ROOT=$dirty_output" "FAKE_GIT_DIRTY=1"
expect_failure "dirty tracked tree fails closed"
expect_output "dirty tracked tree fails closed" "tracked files are dirty"
if [ -e "$dirty_output" ]; then
  bad "dirty tracked tree rejection creates no output directory"
else
  ok "dirty tracked tree rejection creates no output directory"
fi
if [ -s "$fake_log" ]; then
  bad "dirty tracked tree rejection stops before preflight"
else
  ok "dirty tracked tree rejection stops before preflight"
fi

reset_log
missing_commit_output="$tmp/out/missing-commit"
run_runner "OUTPUT_ROOT=$missing_commit_output" "FAKE_GIT_NO_COMMIT=1"
expect_failure "missing git commit fails closed"
expect_output "missing git commit fails closed" "cannot determine git commit"
if [ -e "$missing_commit_output" ]; then
  bad "missing git commit rejection creates no output directory"
else
  ok "missing git commit rejection creates no output directory"
fi

reset_log
untracked_output="$tmp/out/untracked"
run_runner "OUTPUT_ROOT=$untracked_output" "FAKE_GIT_UNTRACKED=1"
expect_failure "untracked non-ignored source files fail closed"
expect_output "untracked non-ignored source files fail closed" "untracked source files"
if [ -e "$untracked_output" ]; then
  bad "untracked source rejection creates no output directory"
else
  ok "untracked source rejection creates no output directory"
fi
if [ -s "$fake_log" ]; then
  bad "untracked source rejection stops before preflight"
else
  ok "untracked source rejection stops before preflight"
fi

reset_log
missing_tree_output="$tmp/out/missing-tree"
run_runner "OUTPUT_ROOT=$missing_tree_output" "FAKE_GIT_NO_TREE=1"
expect_failure "missing source tree fails closed"
expect_output "missing source tree fails closed" "cannot determine source tree hash"
if [ -e "$missing_tree_output" ]; then
  bad "missing source tree rejection creates no output directory"
else
  ok "missing source tree rejection creates no output directory"
fi

reset_log
archive_fail_output="$tmp/out/archive-fail"
run_runner "OUTPUT_ROOT=$archive_fail_output" "FAKE_GIT_ARCHIVE_FAIL=1"
expect_failure "source archive hash failure fails closed"
expect_output "source archive hash failure fails closed" "cannot compute source archive hash"
if [ -e "$archive_fail_output" ]; then
  bad "source archive failure creates no output directory"
else
  ok "source archive failure creates no output directory"
fi

for case_spec in \
  "approved-by|APPROVED_BY=|approval fields" \
  "approval-reference|APPROVAL_REFERENCE=|approval fields" \
  "approval-scope|APPROVAL_SCOPE=|approval fields" \
  "wrong-scope|APPROVAL_SCOPE=native-linux-closed-loop|does not match" \
  "reviewer|REVIEWER=|reviewer handoff" \
  "reviewer-handoff|REVIEWER_HANDOFF_REFERENCE=|reviewer handoff" \
  "self-reviewer|REVIEWER=OWNER-APPROVER|separate from approved_by"; do
  IFS='|' read -r case_name override needle <<<"$case_spec"
  reset_log
  refusal_output="$tmp/out/refusal-$case_name"
  run_runner "OUTPUT_ROOT=$refusal_output" "$override"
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
default_results="$fake_repo/experiments/single-node/results"
rm -rf "$default_results"
run_runner "FAKE_PREFLIGHT_FAIL=1"
expect_failure "preflight failure stops the run"
expect_exit_status "preflight failure preserves preflight exit" 1
expect_output "preflight failure" "preflight failed with exit 1"
expect_output "preflight failure" "no claim-grade result"
expect_log_pattern "preflight failure passes native Linux requirement" '^preflight require_native_linux=1 python_bin_set=1$'
expect_no_log_pattern "preflight failure stops before harness" '^harness '
expect_no_log_pattern "preflight failure stops before smoke" '^smoke '
default_output="$(find "$default_results" -mindepth 1 -maxdepth 1 -type d -name 'native-linux-*' | head -n 1 || true)"
if [ -n "$default_output" ] && [ -f "$default_output/environment.json" ] && [ ! -e "$default_output/manifest.json" ]; then
  ok "preflight failure keeps default-named partial output"
else
  bad "preflight failure keeps default-named partial output"
fi
if [ -n "$default_output" ]; then
  if [ ! -e "$default_output/manifest.json" ] && [ ! -e "$default_output/SHA256SUMS" ]; then
    ok "preflight failure writes no manifest or checksums"
  else
    bad "preflight failure writes no manifest or checksums"
  fi
  expect_file_contains "preflight failure archives sanitized preflight transcript" "$default_output/transcripts/preflight.log" "node=<node>"
  expect_file_contains "preflight failure transcript redacts host" "$default_output/transcripts/preflight.log" "host=<host>"
  expect_file_contains "preflight failure transcript redacts UUID" "$default_output/transcripts/preflight.log" "uuid=<uuid>"
  expect_file_contains "preflight failure transcript redacts IP" "$default_output/transcripts/preflight.log" "ip=<ip>"
  expect_file_not_contains "preflight failure transcript has no raw node name" "$default_output/transcripts/preflight.log" "fake-node-01"
  expect_no_marker_leaks "preflight failure output has no raw identifiers" "$default_output"
fi
default_name="$(basename "${default_output:-missing}")"
case "$default_name" in
  native-linux-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z)
    ok "default output root uses the UTC timestamp form"
    ;;
  *)
    bad "default output root uses the UTC timestamp form (got $default_name)"
    ;;
esac

for code in 1 3 4; do
  reset_log
  canary_output="$tmp/out/canary-$code"
  run_runner "OUTPUT_ROOT=$canary_output" "FAKE_HARNESS_FAIL=canary:$code"
  expect_exit_status "touch canary exit $code preserves the exit code" "$code"
  expect_output "touch canary exit $code" "touch canary failed with exit $code"
  expect_output "touch canary exit $code" "no claim-grade result"
  expect_log_pattern "touch canary exit $code ran canary" '^harness canary args=collect --output-dir .*--hidden-mib 0,4096 --request-mib 6144 --margins 512 --repeats 3 --touch --require-actual-failure --require-native-linux$'
  expect_no_log_pattern "touch canary exit $code stops before smoke" '^smoke '
  expect_no_log_pattern "touch canary exit $code stops before collect" '^harness collect '
  expect_no_log_pattern "touch canary exit $code stops before cluster" '^harness cluster '
  if [ -f "$canary_output/canary/partial.json" ] && [ -f "$canary_output/environment.json" ]; then
    ok "touch canary exit $code preserves partial output"
  else
    bad "touch canary exit $code preserves partial output"
  fi
  if [ ! -e "$canary_output/manifest.json" ] && [ ! -e "$canary_output/SHA256SUMS" ]; then
    ok "touch canary exit $code writes no manifest or checksums"
  else
    bad "touch canary exit $code writes no manifest or checksums"
  fi
done

reset_log
smoke_output="$tmp/out/smoke-fail"
run_runner "OUTPUT_ROOT=$smoke_output" "FAKE_SMOKE_FAIL=1"
expect_failure "k3s GPU smoke failure stops the run"
expect_exit_status "k3s GPU smoke failure preserves the exit code" 1
expect_output "k3s GPU smoke failure" "k3s GPU smoke failed with exit 1"
expect_output "k3s GPU smoke failure" "no claim-grade result"
expect_log_pattern "k3s GPU smoke failure ran canary" '^harness canary args=collect --output-dir '
expect_log_pattern "k3s GPU smoke failure ran smoke with requirement" '^smoke require_k3s_gpu=1$'
expect_no_log_pattern "k3s GPU smoke failure stops before collect" '^harness collect '
expect_no_log_pattern "k3s GPU smoke failure stops before cluster" '^harness cluster '
if [ -f "$smoke_output/canary/fake_canary.txt" ] && [ ! -e "$smoke_output/manifest.json" ]; then
  ok "k3s GPU smoke failure preserves earlier output"
else
  bad "k3s GPU smoke failure preserves earlier output"
fi
if [ ! -e "$smoke_output/manifest.json" ] && [ ! -e "$smoke_output/SHA256SUMS" ]; then
  ok "k3s GPU smoke failure writes no manifest or checksums"
else
  bad "k3s GPU smoke failure writes no manifest or checksums"
fi
expect_file_contains "k3s GPU smoke failure archives sanitized smoke transcript" "$smoke_output/transcripts/k3s-gpu-smoke.log" "node=<node>"
expect_file_contains "k3s GPU smoke failure transcript redacts host" "$smoke_output/transcripts/k3s-gpu-smoke.log" "host=<host>"
expect_file_contains "k3s GPU smoke failure transcript redacts UUID" "$smoke_output/transcripts/k3s-gpu-smoke.log" "uuid=<uuid>"
expect_file_contains "k3s GPU smoke failure transcript redacts IP" "$smoke_output/transcripts/k3s-gpu-smoke.log" "ip=<ip>"
expect_file_contains "k3s GPU smoke failure transcript redacts bearer token" "$smoke_output/transcripts/k3s-gpu-smoke.log" "auth=Bearer <redacted>"
expect_file_contains "k3s GPU smoke failure transcript redacts token assignment" "$smoke_output/transcripts/k3s-gpu-smoke.log" "token=<redacted>"
expect_file_not_contains "k3s GPU smoke failure transcript has no raw node name" "$smoke_output/transcripts/k3s-gpu-smoke.log" "fake-node-01"
expect_no_marker_leaks "k3s GPU smoke failure output has no raw identifiers" "$smoke_output"

reset_log
no_marker_output="$tmp/out/smoke-no-marker"
run_runner "OUTPUT_ROOT=$no_marker_output" "FAKE_SMOKE_NO_MARKER=1"
expect_failure "k3s GPU smoke without passed marker rejected"
expect_exit_status "k3s GPU smoke without passed marker exits 1" 1
expect_output "k3s GPU smoke without passed marker" "without the passed marker"
expect_output "k3s GPU smoke without passed marker" "no claim-grade result"
expect_no_log_pattern "k3s GPU smoke without passed marker stops before collect" '^harness collect '
if [ ! -e "$no_marker_output/manifest.json" ] && [ ! -e "$no_marker_output/SHA256SUMS" ]; then
  ok "k3s GPU smoke without passed marker writes no manifest or checksums"
else
  bad "k3s GPU smoke without passed marker writes no manifest or checksums"
fi
expect_file_contains "k3s GPU smoke without passed marker archives sanitized transcript" "$no_marker_output/transcripts/k3s-gpu-smoke.log" "node=<node>"
expect_no_marker_leaks "k3s GPU smoke without passed marker has no raw identifiers" "$no_marker_output"

reset_log
collect_output="$tmp/out/collect-fail"
run_runner "OUTPUT_ROOT=$collect_output" "FAKE_HARNESS_FAIL=collect:4"
expect_failure "collect failure stops the run"
expect_exit_status "collect failure preserves the platform-invalid exit code" 4
expect_output "collect failure" "collect failed with exit 4"
expect_output "collect failure" "no claim-grade result"
expect_log_order "collect failure log order" \
  "preflight require_native_linux=1 python_bin_set=1" \
  "harness canary args=" \
  "smoke require_k3s_gpu=1" \
  "harness collect args="
expect_no_log_pattern "collect failure stops before cluster" '^harness cluster '
if [ -f "$collect_output/collect/partial.json" ] && [ ! -e "$collect_output/manifest.json" ] && [ ! -e "$collect_output/SHA256SUMS" ]; then
  ok "collect failure preserves partial output"
else
  bad "collect failure preserves partial output"
fi
expect_no_marker_leaks "collect failure output has no raw identifiers" "$collect_output"

reset_log
cluster_output="$tmp/out/cluster-fail"
run_runner "OUTPUT_ROOT=$cluster_output" "FAKE_HARNESS_FAIL=cluster:3"
expect_failure "cluster failure stops the run"
expect_exit_status "cluster failure preserves the exit code" 3
expect_output "cluster failure" "cluster failed with exit 3"
expect_output "cluster failure" "no claim-grade result"
expect_log_order "cluster failure ran every previous stage" \
  "preflight require_native_linux=1 python_bin_set=1" \
  "harness canary args=" \
  "smoke require_k3s_gpu=1" \
  "harness collect args=" \
  "harness cluster args="
if [ -f "$cluster_output/cluster/partial.json" ] && [ ! -e "$cluster_output/manifest.json" ] && [ ! -e "$cluster_output/SHA256SUMS" ]; then
  ok "cluster failure preserves partial output"
else
  bad "cluster failure preserves partial output"
fi
expect_no_marker_leaks "cluster failure output has no raw identifiers" "$cluster_output"

reset_log
success_output="$tmp/out/success"
run_runner "OUTPUT_ROOT=$success_output"
expect_success "full claim-grade pipeline"
expect_output "full claim-grade pipeline" "run-native-linux: PASSED"
expect_output "full claim-grade pipeline" "sha256: verified"
expect_log_order "full pipeline stage order" \
  "preflight require_native_linux=1 python_bin_set=1" \
  "harness canary args=" \
  "smoke require_k3s_gpu=1" \
  "harness collect args=" \
  "harness cluster args="
expect_log_pattern "full pipeline canary flags" '^harness canary args=collect --output-dir .*--hidden-mib 0,4096 --request-mib 6144 --margins 512 --repeats 3 --touch --require-actual-failure --require-native-linux$'
expect_log_pattern "full pipeline collect flags" '^harness collect args=collect --output-dir .*--touch --require-actual-failure --require-native-linux$'
expect_log_pattern "full pipeline cluster flags" '^harness cluster args=cluster --output-dir .*--require-actual-failure --require-native-linux$'

if [ -f "$success_output/manifest.json" ] && [ -f "$success_output/SHA256SUMS" ] && [ -f "$success_output/environment.json" ]; then
  ok "success writes manifest, environment, and SHA256SUMS"
else
  bad "success writes manifest, environment, and SHA256SUMS"
fi

if verify_output="$("$test_python" - "$success_output" <<'PY' 2>&1
import hashlib
import json
import sys
from pathlib import Path

root = Path(sys.argv[1])
manifest = json.loads((root / "manifest.json").read_text(encoding="utf-8"))
if manifest.get("schema") != "native-linux-run/v1":
    raise SystemExit("unexpected manifest schema")
if manifest.get("status") != "passed" or manifest.get("claim_grade") is not True:
    raise SystemExit("manifest is not a passed claim-grade run")
stage_names = [
    stage.get("name") for stage in manifest.get("stages", []) if isinstance(stage, dict)
]
if stage_names != ["preflight", "touch_canary", "k3s_gpu_smoke", "collect", "cluster"]:
    raise SystemExit("unexpected stage list: %s" % stage_names)
stages_by_name = {
    stage.get("name"): stage
    for stage in manifest.get("stages", [])
    if isinstance(stage, dict)
}
for stage_name, transcript in (
    ("preflight", "transcripts/preflight.log"),
    ("touch_canary", "transcripts/touch-canary.log"),
    ("k3s_gpu_smoke", "transcripts/k3s-gpu-smoke.log"),
    ("collect", "transcripts/collect.log"),
    ("cluster", "transcripts/cluster.log"),
):
    if stages_by_name[stage_name].get("transcript") != transcript:
        raise SystemExit("%s transcript was not recorded in manifest" % stage_name)
environment_file = json.loads(
    (root / "environment.json").read_text(encoding="utf-8")
)
if manifest.get("environment") != environment_file:
    raise SystemExit("manifest environment differs from environment.json")
if environment_file["host"]["system"] != "Linux":
    raise SystemExit("host system was not recorded as Linux")
if environment_file["host"]["release"] != "6.8.0-generic":
    raise SystemExit("kernel release was not recorded")
if environment_file["host"]["machine"] != "x86_64":
    raise SystemExit("host machine was not recorded")
provenance = environment_file.get("provenance")
if not isinstance(provenance, dict):
    raise SystemExit("environment provenance is missing")
if provenance.get("git_commit") != "0123456789abcdef0123456789abcdef01234567":
    raise SystemExit("provenance git_commit was not recorded")
if provenance.get("tracked_tree") != "clean":
    raise SystemExit("provenance tracked_tree is not clean")
if manifest.get("provenance") != provenance:
    raise SystemExit("manifest provenance differs from environment provenance")
expected_approval = {
    "approved_by": "owner-approver",
    "approval_reference": "owner-approval-001",
    "approval_scope": "native-linux-claim-grade",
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
provenance_scripts = provenance.get("scripts") or {}
for relative_path in (
    "experiments/single-node/harness.py",
    "experiments/single-node/single_node.py",
    "experiments/single-node/env/run_native_linux.sh",
    "experiments/single-node/env/run_wsl_platform_limited.sh",
    "experiments/single-node/env/run_native_closed_loop.sh",
    "experiments/single-node/env/preflight.sh",
    "experiments/k3s-gpu-smoke/run.sh",
):
    digest = provenance_scripts.get(relative_path, "")
    if len(digest) != 64 or any(character not in "0123456789abcdef" for character in digest):
        raise SystemExit("bad provenance script hash for %s" % relative_path)
if environment_file["gpu_baseline"]["available"] is not True:
    raise SystemExit("GPU baseline was not captured")
if "Fake GPU" not in "\n".join(environment_file["gpu_baseline"]["rows"]):
    raise SystemExit("GPU baseline rows are missing")
scripts = environment_file["scripts"]
for name in (
    "run_native_linux.sh",
    "run_wsl_platform_limited.sh",
    "run_native_closed_loop.sh",
    "preflight.sh",
    "harness.py",
    "single_node.py",
    "k3s_gpu_smoke.sh",
):
    digest = (scripts.get(name) or {}).get("sha256", "")
    if len(digest) != 64 or any(character not in "0123456789abcdef" for character in digest):
        raise SystemExit("bad script hash for %s" % name)
serialized = json.dumps(manifest)
if str(root) in serialized:
    raise SystemExit("output path leaked into manifest")
if "uuid" in serialized.lower():
    raise SystemExit("UUID-shaped field leaked into manifest")
for stage_name, transcript in (
    ("preflight", "transcripts/preflight.log"),
    ("touch_canary", "transcripts/touch-canary.log"),
    ("k3s_gpu_smoke", "transcripts/k3s-gpu-smoke.log"),
    ("collect", "transcripts/collect.log"),
    ("cluster", "transcripts/cluster.log"),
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
            raise SystemExit(
                "%s transcript is missing redaction marker %s"
                % (stage_name, marker)
            )
private_markers = (
    "fake-node-01",
    "fake-host-02",
    "123e4567-e89b-12d3-a456-426614174000",
    "203.0.113.10",
    "fake-bearer-secret",
    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
)
for path in root.rglob("*"):
    if not path.is_file():
        continue
    text = path.read_text(encoding="utf-8", errors="replace")
    for marker in private_markers:
        if marker in text:
            raise SystemExit(
                "raw identifier leaked into %s" % path.relative_to(root).as_posix()
            )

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
    "transcripts/touch-canary.log",
    "transcripts/k3s-gpu-smoke.log",
    "transcripts/collect.log",
    "transcripts/cluster.log",
    "canary/fake_canary.txt",
    "collect/fake_collect.txt",
    "cluster/fake_cluster.txt",
}
if not required <= set(listed):
    raise SystemExit("expected output files are not covered: %s" % required)
if "manifest.json" in listed or "SHA256SUMS" in listed:
    raise SystemExit("manifest or checksum file is self-listed")
PY
)"; then
  ok "manifest and SHA256SUMS verified independently"
else
  bad "manifest and SHA256SUMS verification failed"
  printf '%s\n' "$verify_output" >&2
fi

printf '\ntest-run-native-linux: %d passed, %d failed\n' "$record_pass" "$record_fail"
if [ "$record_fail" -gt 0 ]; then
  printf 'test-run-native-linux: FAILED\n' >&2
  exit 1
fi
printf 'test-run-native-linux: PASSED\n'
