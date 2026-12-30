#!/usr/bin/env bash
# Self-test for run_wsl_platform_limited.sh. It copies the runner into a
# temporary repository with fake preflight, harness, and k3s smoke scripts,
# and uses fake uname, kubectl, git, nvidia-smi, go, wsl, and hostname commands.
# It needs no GPU, no cluster, and no real harness. It never touches the host
# GPU or Kubernetes.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
runner_source="$here/run_wsl_platform_limited.sh"

test_python=""
if command -v python3 >/dev/null 2>&1 && python3 -c 'import sys' >/dev/null 2>&1; then
  test_python="$(command -v python3)"
elif command -v python >/dev/null 2>&1 && python -c 'import sys' >/dev/null 2>&1; then
  test_python="$(command -v python)"
fi
if [ -z "$test_python" ]; then
  echo "test-run-wsl-platform-limited: Python 3 is required" >&2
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
cp "$runner_source" "$fake_repo/experiments/single-node/env/run_wsl_platform_limited.sh"
chmod +x "$fake_repo/experiments/single-node/env/run_wsl_platform_limited.sh"
printf '# fake native Linux runner\n' >"$fake_repo/experiments/single-node/env/run_native_linux.sh"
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
  "${FAKE_NODE_MARKER:-fake-node-01}" \
  "${FAKE_HOST_MARKER:-fake-host-name}" \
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
namespace="${NAMESPACE:-}"
printf 'smoke require_k3s_gpu=%s namespace=%s keep_resources=%s keep_temp=%s\n' \
  "${REQUIRE_K3S_GPU:-}" "$namespace" "${KEEP_RESOURCES:-}" "${KEEP_TEMP:-}" >> "${FAKE_LOG:?}"
case "$namespace" in
  gpu-reconcile-wsl-smoke-*) ;;
  *)
    printf 'k3s-gpu-smoke: fake unexpected namespace: %s\n' "$namespace" >&2
    exit 1
    ;;
esac
printf 'k3s-gpu-smoke: node=%s host=%s uuid=%s ip=%s auth=Bearer %s token=%s\n' \
  "${FAKE_NODE_MARKER:-fake-node-01}" \
  "${FAKE_HOST_MARKER:-fake-host-name}" \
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
log_path = os.environ.get("FAKE_LOG")
if log_path:
    with open(log_path, "a", encoding="utf-8") as handle:
        handle.write(
            "harness %s args=%s require_native_linux=%s\n"
            % (
                args[0] if args else "",
                " ".join(args),
                os.environ.get("REQUIRE_NATIVE_LINUX", ""),
            )
        )
if not args or args[0] != "lease":
    sys.stderr.write("fake harness: only lease is allowed\n")
    raise SystemExit(1)
if len(args) != 3 or args[1] != "--output-dir":
    sys.stderr.write("fake harness: unexpected lease arguments\n")
    raise SystemExit(1)
output_dir = Path(args[2])
if output_dir.name != "lease":
    sys.stderr.write("fake harness: unexpected output directory\n")
    raise SystemExit(1)
output_dir.mkdir(parents=True, exist_ok=True)
(output_dir / "fake_lease.txt").write_text("fake lease\n", encoding="utf-8")
fail_spec = os.environ.get("FAKE_LEASE_FAIL", "")
if fail_spec:
    code = int(fail_spec)
    (output_dir / "partial.json").write_text(
        json.dumps({"stage": "lease", "status": "failed", "exit": code}) + "\n",
        encoding="utf-8",
    )
    sys.stderr.write("fake harness: lease failed with exit %d\n" % code)
    raise SystemExit(code)
(output_dir / "metadata.json").write_text(
    json.dumps(
        {"command": "lease", "platform_class": "wsl2", "claim_grade": False},
        sort_keys=True,
    )
    + "\n",
    encoding="utf-8",
)
print(
    "fake harness: lease node=%s host=%s uuid=%s ip=%s auth=Bearer %s token=%s"
    % (
        os.environ.get("FAKE_NODE_MARKER", "fake-node-01"),
        os.environ.get("FAKE_HOST_MARKER", "fake-host-name"),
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
  -r) printf '%s\n' "${FAKE_UNAME_R:-6.6.87.2-microsoft-standard-WSL2}" ;;
  -m) printf '%s\n' "${FAKE_UNAME_M:-x86_64}" ;;
  *) printf '%s\n' "${FAKE_UNAME_S:-Linux} ${FAKE_UNAME_R:-6.6.87.2-microsoft-standard-WSL2} ${FAKE_UNAME_M:-x86_64}" ;;
esac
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
  *"rev-parse HEAD"*)
    if [ "${FAKE_GIT_NO_COMMIT:-0}" = "1" ]; then
      printf 'fatal: fake git repository unavailable\n' >&2
      exit 128
    fi
    printf '%s\n' "${FAKE_GIT_COMMIT:-0123456789abcdef0123456789abcdef01234567}"
    ;;
  *"status --porcelain --untracked-files=no"*)
    if [ "${FAKE_GIT_STATUS_FAIL:-0}" = "1" ]; then
      printf 'fatal: fake git status failed\n' >&2
      exit 128
    fi
    if [ "${FAKE_GIT_DIRTY:-0}" = "1" ]; then
      printf ' M experiments/single-node/harness.py\n'
    fi
    ;;
  *)
    printf 'fake-git: unexpected arguments: %s\n' "$*" >&2
    exit 2
    ;;
esac
SH

cat >"$fakebin/go" <<'SH'
#!/usr/bin/env bash
if [ "${1:-}" = "version" ]; then
  printf 'go version go1.24.0 fake/linux\n'
  exit 0
fi
printf 'fake-go: unexpected arguments: %s\n' "$*" >&2
exit 1
SH

cat >"$fakebin/kubectl" <<'SH'
#!/usr/bin/env bash
printf 'kubectl %s\n' "$*" >> "${FAKE_LOG:?}"
if [ "${1:-}" = "delete" ] && [ "${2:-}" = "namespace" ] && [ "$#" -eq 5 ] \
  && [ "${4:-}" = "--ignore-not-found" ] && [ "${5:-}" = "--timeout=60s" ]; then
  case "${3:-}" in
    gpu-reconcile-wsl-smoke-*) exit 0 ;;
  esac
fi
printf 'unexpected-kubectl %s\n' "$*" >> "${FAKE_LOG:?}"
exit 2
SH

cat >"$fakebin/wsl" <<'SH'
#!/usr/bin/env bash
printf 'wsl %s\n' "$*" >> "${FAKE_LOG:?}"
printf 'fake-wsl: must not be invoked\n' >&2
exit 1
SH

cat >"$fakebin/hostname" <<'SH'
#!/usr/bin/env bash
printf 'fake-host-name\n'
SH

chmod +x "$fakebin/uname" "$fakebin/nvidia-smi" "$fakebin/git" "$fakebin/go" \
  "$fakebin/kubectl" "$fakebin/wsl" "$fakebin/hostname"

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
    "WSL_DISTRO_NAME=Ubuntu"
    "REQUIRE_NATIVE_LINUX="
    "FAKE_LOG=$fake_log"
    "FAKE_UNAME_S=Linux"
    "FAKE_UNAME_R=6.6.87.2-microsoft-standard-WSL2"
    "FAKE_UNAME_M=x86_64"
    "FAKE_GPU_CSV=0, Fake GPU, 8188, 1000, 7188, 566.24"
    "FAKE_NVIDIA_FAIL=0"
    "FAKE_GIT_COMMIT=0123456789abcdef0123456789abcdef01234567"
    "FAKE_GIT_DIRTY=0"
    "FAKE_GIT_NO_COMMIT=0"
    "FAKE_GIT_STATUS_FAIL=0"
    "FAKE_PREFLIGHT_FAIL=0"
    "FAKE_SMOKE_FAIL=0"
    "FAKE_SMOKE_NO_MARKER=0"
    "FAKE_LEASE_FAIL="
    "FAKE_NODE_MARKER=fake-node-01"
    "FAKE_HOST_MARKER=fake-host-name"
    "NODE_NAME=fake-node-01"
  )
  local entry
  for entry in "$@"; do
    env_args+=("$entry")
  done
  set +e
  last_output="$("$env_bin" "${env_args[@]}" bash \
    "$fake_repo/experiments/single-node/env/run_wsl_platform_limited.sh" 2>&1)"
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

smoke_namespace() {
  sed -nE 's/^smoke .*namespace=([^ ]+).*$/\1/p' "$fake_log" | head -n 1
}

expect_namespace_cleanup() {
  local label="$1" namespace="$2"
  if [ -z "$namespace" ]; then
    bad "$label: smoke namespace was not recorded"
    return
  fi
  if [ "$namespace" = "gpu-reconcile-system" ]; then
    bad "$label: smoke reused the default namespace"
    return
  fi
  if grep -Fxq -- "kubectl delete namespace $namespace --ignore-not-found --timeout=60s" "$fake_log"; then
    ok "$label cleans up the unique smoke namespace"
  else
    bad "$label: missing namespace cleanup for $namespace"
    cat "$fake_log" >&2
  fi
}

expect_no_forbidden_commands() {
  local label="$1"
  if grep -Eq '^(wsl|hostname) |unexpected-kubectl|systemctl|prune|uninstall|unregister' "$fake_log"; then
    bad "$label: forbidden command recorded"
    cat "$fake_log" >&2
  else
    ok "$label"
  fi
}

expect_no_private_markers() {
  local label="$1" directory="$2"
  if grep -R -I -F -l \
    -e "fake-node-01" \
    -e "fake-host-name" \
    -e "123e4567-e89b-12d3-a456-426614174000" \
    -e "203.0.113.10" \
    -e "fake-bearer-secret" \
    -e "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" \
    "$directory" >/dev/null 2>&1; then
    bad "$label: private marker leaked into output files"
  else
    ok "$label keeps private markers out of output files"
  fi
}

if bash -n "$runner_source"; then
  ok "run_wsl_platform_limited.sh syntax"
else
  bad "run_wsl_platform_limited.sh syntax"
fi

if grep -Eq 'SKIP_K3S_SMOKE' "$runner_source"; then
  bad "run_wsl_platform_limited.sh contains a skip-as-pass switch"
else
  ok "run_wsl_platform_limited.sh has no skip-as-pass switch"
fi
if grep -Eq 'apt(-get)?[[:space:]]+install|dnf[[:space:]]+install|yum[[:space:]]+install|systemctl[[:space:]]+(start|stop|restart|enable|disable)|k3s[[:space:]]+server|unregister|uninstall|prune|port-forward|--all' "$runner_source"; then
  bad "run_wsl_platform_limited.sh contains a system change or broad cleanup command"
else
  ok "run_wsl_platform_limited.sh contains no system change or broad cleanup command"
fi
if grep -Eq 'REQUIRE_NATIVE_LINUX=1|--require-native-linux' "$runner_source"; then
  bad "run_wsl_platform_limited.sh requires native Linux"
else
  ok "run_wsl_platform_limited.sh never requires native Linux"
fi
if grep -Eq 'harness\.py[[:space:]]+(collect|cluster)' "$runner_source"; then
  bad "run_wsl_platform_limited.sh can run a claim-grade harness command"
else
  ok "run_wsl_platform_limited.sh only invokes the lease harness command"
fi

reset_log
native_output="$tmp/out/native"
run_runner "OUTPUT_ROOT=$native_output" "FAKE_UNAME_R=6.8.0-generic" "WSL_DISTRO_NAME="
expect_failure "native Linux host rejected"
expect_output "native Linux host rejected" "WSL2"
expect_output "native Linux host rejected" "only for WSL2 platform-limited checks"
if [ -e "$native_output" ]; then
  bad "native Linux rejection creates no output directory"
else
  ok "native Linux rejection creates no output directory"
fi
if [ -s "$fake_log" ]; then
  bad "native Linux rejection stops before preflight"
else
  ok "native Linux rejection stops before preflight"
fi

reset_log
windows_output="$tmp/out/windows"
run_runner "OUTPUT_ROOT=$windows_output" "FAKE_UNAME_S=MSYS_NT-10.0"
expect_failure "Windows host rejected"
expect_output "Windows host rejected" "host OS is MSYS_NT-10.0"
expect_output "Windows host rejected" "not Windows"
if [ -e "$windows_output" ]; then
  bad "Windows rejection creates no output directory"
else
  ok "Windows rejection creates no output directory"
fi
if [ -s "$fake_log" ]; then
  bad "Windows rejection stops before preflight"
else
  ok "Windows rejection stops before preflight"
fi

reset_log
existing_output="$tmp/out/existing"
mkdir -p "$existing_output"
printf 'old run\n' >"$existing_output/old.txt"
run_runner "OUTPUT_ROOT=$existing_output"
expect_failure "existing output directory refused"
expect_output "existing output directory refused" "already exists"
if [ "$(cat "$existing_output/old.txt")" = "old run" ] \
  && [ ! -e "$existing_output/manifest.json" ] \
  && [ ! -e "$existing_output/SHA256SUMS" ]; then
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
active_results_output="$fake_repo/experiments/single-node/results/bad-run"
run_runner "OUTPUT_ROOT=$active_results_output"
expect_failure "active results output refused"
expect_output "active results output refused" "experiments/single-node/results"
expect_output "active results output refused" "active results"
if [ -e "$active_results_output" ]; then
  bad "active results refusal creates no output directory"
else
  ok "active results refusal creates no output directory"
fi
if [ -s "$fake_log" ]; then
  bad "active results refusal stops before preflight"
else
  ok "active results refusal stops before preflight"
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
preflight_output="$tmp/out/preflight-fail"
run_runner "OUTPUT_ROOT=$preflight_output" "FAKE_PREFLIGHT_FAIL=1"
expect_failure "preflight failure stops the run"
expect_exit_status "preflight failure preserves preflight exit" 1
expect_output "preflight failure" "preflight failed with exit 1"
expect_output "preflight failure" "platform-limited WSL2, not claim-grade"
expect_log_pattern "preflight failure runs preflight without native requirement" '^preflight require_native_linux= python_bin_set=1$'
expect_no_log_pattern "preflight failure stops before smoke" '^smoke '
expect_no_log_pattern "preflight failure stops before lease" '^harness lease '
if [ -f "$preflight_output/environment.json" ] \
  && [ ! -e "$preflight_output/manifest.json" ] \
  && [ ! -e "$preflight_output/SHA256SUMS" ] \
  && [ ! -e "$preflight_output/lease" ]; then
  ok "preflight failure preserves partial environment output only"
else
  bad "preflight failure preserves partial environment output only"
fi

reset_log
smoke_output="$tmp/out/smoke-fail"
run_runner "OUTPUT_ROOT=$smoke_output" "FAKE_SMOKE_FAIL=1"
expect_failure "k3s GPU smoke failure stops the run"
expect_exit_status "k3s GPU smoke failure preserves the exit code" 1
expect_output "k3s GPU smoke failure" "k3s GPU smoke failed with exit 1"
expect_output "k3s GPU smoke failure" "platform-limited WSL2, not claim-grade"
expect_log_order "k3s GPU smoke failure log order" \
  "preflight require_native_linux= python_bin_set=1" \
  "smoke require_k3s_gpu=1"
expect_log_pattern "k3s GPU smoke failure uses a unique namespace" '^smoke require_k3s_gpu=1 namespace=gpu-reconcile-wsl-smoke-[0-9]+-[0-9]+ keep_resources=0 keep_temp=0$'
expect_no_log_pattern "k3s GPU smoke failure stops before lease" '^harness '
smoke_fail_namespace="$(smoke_namespace)"
expect_namespace_cleanup "k3s GPU smoke failure" "$smoke_fail_namespace"
expect_no_forbidden_commands "k3s GPU smoke failure cleanup scope"
if [ -f "$smoke_output/environment.json" ] \
  && [ ! -e "$smoke_output/manifest.json" ] \
  && [ ! -e "$smoke_output/SHA256SUMS" ] \
  && [ ! -e "$smoke_output/lease" ]; then
  ok "k3s GPU smoke failure preserves partial output without manifest"
else
  bad "k3s GPU smoke failure preserves partial output without manifest"
fi

reset_log
no_marker_output="$tmp/out/smoke-no-marker"
run_runner "OUTPUT_ROOT=$no_marker_output" "FAKE_SMOKE_NO_MARKER=1"
expect_failure "k3s GPU smoke without passed marker rejected"
expect_exit_status "k3s GPU smoke without passed marker exits 1" 1
expect_output "k3s GPU smoke without passed marker" "without the passed marker"
expect_output "k3s GPU smoke without passed marker" "not claim-grade"
expect_no_log_pattern "k3s GPU smoke without passed marker stops before lease" '^harness '
expect_namespace_cleanup "k3s GPU smoke without passed marker" "$(smoke_namespace)"
if [ ! -e "$no_marker_output/manifest.json" ] && [ ! -e "$no_marker_output/SHA256SUMS" ]; then
  ok "k3s GPU smoke without passed marker writes no manifest or checksums"
else
  bad "k3s GPU smoke without passed marker writes no manifest or checksums"
fi

reset_log
lease_output="$tmp/out/lease-fail"
run_runner "OUTPUT_ROOT=$lease_output" "FAKE_LEASE_FAIL=3"
expect_failure "lease failure stops the run"
expect_exit_status "lease failure preserves the exit code" 3
expect_output "lease failure" "lease failed with exit 3"
expect_output "lease failure" "platform-limited WSL2, not claim-grade"
expect_log_order "lease failure ran preflight, smoke, and lease in order" \
  "preflight require_native_linux= python_bin_set=1" \
  "smoke require_k3s_gpu=1" \
  "harness lease args=lease --output-dir "
expect_log_pattern "lease failure cleans up the smoke namespace before lease" '^kubectl delete namespace gpu-reconcile-wsl-smoke-'
expect_log_pattern "lease failure runs lease without native requirement" '^harness lease args=lease --output-dir .*/lease require_native_linux=$'
expect_no_log_pattern "lease failure stops before any claim-grade harness command" '^harness (collect|cluster) '
expect_no_forbidden_commands "lease failure cleanup scope"
if [ -f "$lease_output/environment.json" ] \
  && [ -f "$lease_output/lease/partial.json" ] \
  && [ -f "$lease_output/lease/fake_lease.txt" ] \
  && [ ! -e "$lease_output/manifest.json" ] \
  && [ ! -e "$lease_output/SHA256SUMS" ]; then
  ok "lease failure preserves environment and partial lease output"
else
  bad "lease failure preserves environment and partial lease output"
fi

reset_log
success_output="$tmp/out/success"
run_runner "OUTPUT_ROOT=$success_output"
expect_success "full platform-limited pipeline"
expect_output "full platform-limited pipeline" "run-wsl-platform-limited: PASSED"
expect_output "full platform-limited pipeline" "claim_grade=false"
expect_output "full platform-limited pipeline" "sha256: verified"
expect_log_order "full pipeline stage order and cleanup" \
  "preflight require_native_linux= python_bin_set=1" \
  "smoke require_k3s_gpu=1" \
  "kubectl delete namespace gpu-reconcile-wsl-smoke-" \
  "harness lease args=lease --output-dir "
expect_log_pattern "full pipeline preflight has no native requirement" '^preflight require_native_linux= python_bin_set=1$'
expect_log_pattern "full pipeline smoke requests GPU smoke without keeping resources" '^smoke require_k3s_gpu=1 namespace=gpu-reconcile-wsl-smoke-[0-9]+-[0-9]+ keep_resources=0 keep_temp=0$'
expect_log_pattern "full pipeline lease arguments" '^harness lease args=lease --output-dir .*/lease require_native_linux=$'
expect_no_log_pattern "full pipeline never runs claim-grade harness commands" '^harness (collect|cluster) '
expect_namespace_cleanup "full pipeline" "$(smoke_namespace)"
expect_no_forbidden_commands "full pipeline cleanup scope"

if [ -f "$success_output/manifest.json" ] \
  && [ -f "$success_output/SHA256SUMS" ] \
  && [ -f "$success_output/environment.json" ] \
  && [ -f "$success_output/lease/fake_lease.txt" ] \
  && [ -f "$success_output/lease/metadata.json" ]; then
  ok "success writes manifest, environment, SHA256SUMS, and lease output"
else
  bad "success writes manifest, environment, SHA256SUMS, and lease output"
fi
expect_no_private_markers "full pipeline" "$success_output"

if verify_output="$("$test_python" - "$success_output" <<'PY' 2>&1
import hashlib
import json
import sys
from pathlib import Path

root = Path(sys.argv[1])
manifest = json.loads((root / "manifest.json").read_text(encoding="utf-8"))
if manifest.get("schema") != "wsl2-platform-limited-run/v1":
    raise SystemExit("unexpected manifest schema")
if manifest.get("status") != "passed":
    raise SystemExit("manifest is not passed")
if manifest.get("platform_class") != "wsl2":
    raise SystemExit("manifest platform_class is not wsl2")
if manifest.get("claim_grade") is not False:
    raise SystemExit("manifest is not explicitly not claim-grade")
if manifest.get("evidence_scope") != "platform-limited-wsl2":
    raise SystemExit("manifest evidence scope is unexpected")
if manifest.get("oom_prevention_claimed") is not False:
    raise SystemExit("manifest claims out-of-memory prevention")
if manifest.get("active_results_allowed") is not False:
    raise SystemExit("manifest allows active results use")
if manifest.get("paper_evidence_allowed") is not False:
    raise SystemExit("manifest allows paper evidence use")
usage_note = manifest.get("usage_note", "")
for needle in ("out-of-memory prevention", "active results", "paper evidence"):
    if needle not in usage_note:
        raise SystemExit("usage note is missing %s" % needle)
stage_names = [
    stage.get("name") for stage in manifest.get("stages", []) if isinstance(stage, dict)
]
if stage_names != ["preflight", "k3s_gpu_smoke", "lease"]:
    raise SystemExit("unexpected stage list: %s" % stage_names)
for stage in manifest.get("stages", []):
    if stage.get("status") != "passed" or stage.get("exit_code") != 0:
        raise SystemExit("unexpected stage status or exit code: %s" % stage)
if manifest["stages"][-1].get("output") != "lease":
    raise SystemExit("lease stage output is missing")
environment_file = json.loads(
    (root / "environment.json").read_text(encoding="utf-8")
)
if manifest.get("environment") != environment_file:
    raise SystemExit("manifest environment differs from environment.json")
if environment_file.get("schema") != "wsl2-platform-limited-environment/v1":
    raise SystemExit("unexpected environment schema")
if environment_file.get("platform_class") != "wsl2":
    raise SystemExit("environment platform_class is not wsl2")
if environment_file.get("claim_grade") is not False:
    raise SystemExit("environment is not explicitly not claim-grade")
if environment_file.get("evidence_scope") != "platform-limited-wsl2":
    raise SystemExit("environment evidence scope is unexpected")
host = environment_file["host"]
if host.get("system") != "Linux":
    raise SystemExit("host system was not recorded as Linux")
if host.get("release") != "6.6.87.2-microsoft-standard-WSL2":
    raise SystemExit("kernel release was not recorded")
if host.get("machine") != "x86_64":
    raise SystemExit("host machine was not recorded")
if environment_file.get("python_version") in ("", "unavailable", None):
    raise SystemExit("python version was not recorded")
if environment_file.get("go_version") != "go version go1.24.0 fake/linux":
    raise SystemExit("go version was not recorded")
provenance = environment_file.get("provenance")
if not isinstance(provenance, dict):
    raise SystemExit("environment provenance is missing")
if provenance.get("git_commit") != "0123456789abcdef0123456789abcdef01234567":
    raise SystemExit("provenance git_commit was not recorded")
if provenance.get("tracked_tree") != "clean":
    raise SystemExit("provenance tracked_tree is not clean")
if manifest.get("provenance") != provenance:
    raise SystemExit("manifest provenance differs from environment provenance")
provenance_scripts = provenance.get("scripts") or {}
for relative_path in (
    "experiments/single-node/env/run_wsl_platform_limited.sh",
    "experiments/single-node/env/run_native_linux.sh",
    "experiments/single-node/env/run_native_closed_loop.sh",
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
if "Fake GPU" not in "\n".join(environment_file["gpu_baseline"]["rows"]):
    raise SystemExit("GPU baseline rows are missing")
scripts = environment_file["scripts"]
for name in (
    "run_wsl_platform_limited.sh",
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
for marker in (
    "fake-node-01",
    "fake-host-name",
    "123e4567-e89b-12d3-a456-426614174000",
    "203.0.113.10",
    "fake-bearer-secret",
    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    "gpu-reconcile-system",
):
    if marker in serialized:
        raise SystemExit("private marker leaked into manifest: %s" % marker)
for absent_stage in ("canary", "collect", "cluster"):
    if (root / absent_stage).exists():
        raise SystemExit("claim-grade stage output exists: %s" % absent_stage)
lease_metadata = json.loads(
    (root / "lease" / "metadata.json").read_text(encoding="utf-8")
)
if lease_metadata.get("platform_class") != "wsl2":
    raise SystemExit("lease metadata platform_class is unexpected")
if lease_metadata.get("claim_grade") is not False:
    raise SystemExit("lease metadata is not explicitly not claim-grade")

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
    "lease/fake_lease.txt",
    "lease/metadata.json",
    "transcripts/preflight.log",
    "transcripts/k3s-gpu-smoke.log",
    "transcripts/lease.log",
}
if not required <= set(listed):
    raise SystemExit("expected output files are not covered: %s" % required)
for transcript in (
    "transcripts/preflight.log",
    "transcripts/k3s-gpu-smoke.log",
    "transcripts/lease.log",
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
                "%s is missing redaction marker %s" % (transcript, marker)
            )
if "manifest.json" in listed or "SHA256SUMS" in listed:
    raise SystemExit("manifest or checksum file is self-listed")
PY
)"; then
  ok "manifest and SHA256SUMS verified independently"
else
  bad "manifest and SHA256SUMS verification failed"
  printf '%s\n' "$verify_output" >&2
fi

reset_log
native_ignored_output="$tmp/out/native-requirement-ignored"
run_runner "OUTPUT_ROOT=$native_ignored_output" "REQUIRE_NATIVE_LINUX=1"
expect_success "inherited native requirement is ignored"
expect_log_pattern "inherited native requirement leaves preflight without native flag" '^preflight require_native_linux= python_bin_set=1$'
expect_log_pattern "inherited native requirement leaves lease without native flag" '^harness lease args=lease --output-dir .*/lease require_native_linux=$'
expect_no_log_pattern "inherited native requirement never reaches a stage" 'require_native_linux=1'
if grep -Fq '"claim_grade": false' "$native_ignored_output/manifest.json"; then
  ok "inherited native requirement still writes a not-claim-grade manifest"
else
  bad "inherited native requirement still writes a not-claim-grade manifest"
fi

reset_log
kernel_only_output="$tmp/out/kernel-only"
run_runner "OUTPUT_ROOT=$kernel_only_output" "WSL_DISTRO_NAME="
expect_success "WSL2 microsoft kernel accepted without WSL_DISTRO_NAME"
expect_output "WSL2 microsoft kernel accepted" "run-wsl-platform-limited: PASSED"
if [ -f "$kernel_only_output/manifest.json" ] && [ ! -e "$kernel_only_output/canary" ]; then
  ok "WSL2 microsoft kernel acceptance writes only platform-limited output"
else
  bad "WSL2 microsoft kernel acceptance writes only platform-limited output"
fi

reset_log
platform_root="$fake_repo/experiments/single-node/platform-limited"
rm -rf "$platform_root"
run_runner
expect_success "default output root"
platform_output="$(find "$platform_root" -mindepth 1 -maxdepth 1 -type d -name 'wsl2-*' | head -n 1 || true)"
if [ -n "$platform_output" ] \
  && [ -f "$platform_output/environment.json" ] \
  && [ -f "$platform_output/manifest.json" ] \
  && [ -f "$platform_output/SHA256SUMS" ]; then
  ok "default output root is under platform-limited with manifest and checksums"
else
  bad "default output root is under platform-limited with manifest and checksums"
fi
default_name="$(basename "${platform_output:-missing}")"
case "$default_name" in
  wsl2-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z)
    ok "default output root uses platform-limited/wsl2-<UTC> form"
    ;;
  *)
    bad "default output root uses platform-limited/wsl2-<UTC> form (got $default_name)"
    ;;
esac

printf '\ntest-run-wsl-platform-limited: %d passed, %d failed\n' "$record_pass" "$record_fail"
if [ "$record_fail" -gt 0 ]; then
  printf 'test-run-wsl-platform-limited: FAILED\n' >&2
  exit 1
fi
printf 'test-run-wsl-platform-limited: PASSED\n'
