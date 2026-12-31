#!/usr/bin/env bash
# Local, dependency-free tests for deploy/active-loop/bootstrap.sh and
# preflight.sh. They use temporary directories, openssl, python, and a fake
# kubectl; no cluster, container runtime, Helm, or kind is required.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$REPO_ROOT"

BOOTSTRAP="$SCRIPT_DIR/bootstrap.sh"
PREFLIGHT="$SCRIPT_DIR/preflight.sh"

if command -v python >/dev/null 2>&1 && python -c 'import sys' >/dev/null 2>&1; then
  PYTHON=python
elif command -v python3 >/dev/null 2>&1 && python3 -c 'import sys' >/dev/null 2>&1; then
  PYTHON=python3
else
  echo "test: python is required" >&2
  exit 2
fi
command -v openssl >/dev/null 2>&1 || {
  echo "test: openssl is required" >&2
  exit 2
}

TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "$TMP_ROOT"' EXIT

passed=0
failed=0

pass() {
  passed=$((passed + 1))
}

fail() {
  failed=$((failed + 1))
  echo "test: FAIL: $*" >&2
}

assert_contains() {
  local file="$1" needle="$2" description="$3"
  if grep -Fq -- "$needle" "$file"; then
    pass
  else
    fail "$description: missing '$needle' in $file"
  fi
}

assert_not_contains() {
  local file="$1" needle="$2" description="$3"
  if grep -Fq -- "$needle" "$file"; then
    fail "$description: unexpected '$needle' in $file"
  else
    pass
  fi
}

run_bootstrap_generate() {
  bash "$BOOTSTRAP" generate "$@"
}

# 1. Shell syntax.
bash -n "$BOOTSTRAP" && pass || fail "bootstrap.sh syntax"
bash -n "$PREFLIGHT" && pass || fail "preflight.sh syntax"
bash -n "$0" && pass || fail "test.sh syntax"

# 2. Full generation with scheduler manifests and all explicit options.
DIGEST="sha256:$(printf 'a%.0s' $(seq 1 64))"
SCHEDULER_IMAGE="registry.k8s.io/kube-scheduler:v1.35.8@sha256:$(printf 'b%.0s' $(seq 1 64))"
OUT="$TMP_ROOT/out"
STDOUT="$TMP_ROOT/generate.stdout"
STDERR="$TMP_ROOT/generate.stderr"
if run_bootstrap_generate \
  --namespace gpu-reconcile-system \
  --release gpu-reconcile-scheduler \
  --node node-a \
  --card node-a/card-0 \
  --scheduler-name gpu-reconcile-scheduler \
  --scheduler-image "$SCHEDULER_IMAGE" \
  --output-dir "$OUT" \
  --telemetry-host-path /var/lib/gpu-reconcile/telemetry \
  --journal-pvc active-loop-journal \
  --webhook-object-selector-label gpu-reconcile/webhook-inject=true \
  --image-repository ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler \
  --extender-digest "$DIGEST" \
  --lease-controller-digest "$DIGEST" \
  --lease-gate-controller-digest "$DIGEST" \
  --collector-digest "$DIGEST" \
  >"$STDOUT" 2>"$STDERR"; then
  pass
else
  fail "bootstrap generate failed: $(cat "$STDERR")"
fi

for file in \
  callers.json owner-token observer-token reader-token ca.crt webhook.crt webhook.key \
  credentials-secret.yaml webhook-tls-secret.yaml values-active-loop.yaml \
  scheduler/scheduler-config.yaml scheduler/scheduler-rbac.yaml scheduler/scheduler-deployment.yaml; do
  if [ -f "$OUT/$file" ]; then pass; else fail "missing generated file $file"; fi
done

# 3. Output permissions: assert POSIX modes when the filesystem exposes them.
probe="$TMP_ROOT/perm-probe"
: >"$probe"
chmod 600 "$probe"
if [ "$(stat -c '%a' "$probe" 2>/dev/null || true)" = "600" ]; then
  [ "$(stat -c '%a' "$OUT")" = "700" ] && pass || fail "output directory is not mode 0700"
  while IFS= read -r file; do
    [ "$(stat -c '%a' "$file")" = "600" ] && pass || fail "generated file $file is not mode 0600"
  done < <(find "$OUT" -type f | sort)
  [ "$(stat -c '%a' "$OUT/scheduler")" = "700" ] && pass || fail "scheduler directory is not mode 0700"
else
  echo "test: note: filesystem does not expose POSIX modes; checking chmod calls in bootstrap.sh"
  assert_contains "$BOOTSTRAP" 'chmod 700 "$output_dir"' "bootstrap must set output directory mode"
  assert_contains "$BOOTSTRAP" 'chmod 600' "bootstrap must set file mode"
  pass
fi

# 4. Tokens are present, distinct, role-mapped, and absent from output.
for token_name in owner-token observer-token reader-token; do
  token="$(cat "$OUT/$token_name")"
  if [ -n "$token" ]; then pass; else fail "$token_name is empty"; fi
  assert_not_contains "$STDOUT" "$token" "stdout"
  assert_not_contains "$STDERR" "$token" "stderr"
  assert_not_contains "$OUT/values-active-loop.yaml" "$token" "values"
done
assert_not_contains "$STDOUT" 'PRIVATE KEY-----' "stdout"
assert_not_contains "$STDERR" 'PRIVATE KEY-----' "stderr"

if OUT_DIR="$OUT" "$PYTHON" - <<'PY'
import json
import os
import pathlib

out = pathlib.Path(os.environ["OUT_DIR"])
document = json.loads((out / "callers.json").read_text(encoding="utf-8"))
callers = document.get("callers", [])
assert len(callers) >= 3
by_name = {caller["name"]: caller for caller in callers}
owner = (out / "owner-token").read_text(encoding="utf-8").strip()
observer = (out / "observer-token").read_text(encoding="utf-8").strip()
reader = (out / "reader-token").read_text(encoding="utf-8").strip()
assert len({owner, observer, reader}) == 3
assert by_name["owner"]["token"] == owner
assert not by_name["owner"].get("evidence_observer") and not by_name["owner"].get("read_only")
assert by_name["observer"]["token"] == observer and by_name["observer"].get("evidence_observer") is True
assert by_name["reader"]["token"] == reader and by_name["reader"].get("read_only") is True
PY
then pass; else fail "callers.json roles or token files are inconsistent"; fi

# 5. Secret YAMLs carry base64 data matching the generated files.
if OUT_DIR="$OUT" "$PYTHON" - <<'PY'
import base64
import pathlib
import os

out = pathlib.Path(os.environ["OUT_DIR"])
text = (out / "credentials-secret.yaml").read_text(encoding="utf-8")
assert "kind: Secret" in text
assert "type: Opaque" in text
for key, source in (
    ("callers.json", "callers.json"),
    ("owner-token", "owner-token"),
    ("observer-token", "observer-token"),
    ("reader-token", "reader-token"),
):
    line = f"  {key}: "
    assert line in text, key
    value = text.split(line, 1)[1].splitlines()[0].strip()
    assert base64.b64decode(value) == (out / source).read_bytes(), key

text = (out / "webhook-tls-secret.yaml").read_text(encoding="utf-8")
assert "kind: Secret" in text
assert "type: kubernetes.io/tls" in text
for key, source in (("tls.crt", "webhook.crt"), ("tls.key", "webhook.key")):
    line = f"  {key}: "
    assert line in text, key
    value = text.split(line, 1)[1].splitlines()[0].strip()
    assert base64.b64decode(value) == (out / source).read_bytes(), key
PY
then pass; else fail "credential or webhook Secret YAML is inconsistent"; fi

# 6. Certificate SANs, CA chain, and key match.
for host in \
  gpu-reconcile-scheduler-lease-gate-controller.gpu-reconcile-system.svc \
  gpu-reconcile-scheduler-lease-gate-controller.gpu-reconcile-system.svc.cluster.local; do
  if openssl x509 -in "$OUT/webhook.crt" -noout -checkhost "$host" >/dev/null 2>&1; then
    pass
  else
    fail "webhook certificate does not cover $host"
  fi
done
openssl verify -CAfile "$OUT/ca.crt" "$OUT/webhook.crt" >/dev/null 2>&1 && pass || fail "webhook cert is not signed by ca.crt"
cert_pub="$(openssl x509 -in "$OUT/webhook.crt" -noout -pubkey 2>/dev/null | openssl dgst -sha256 2>/dev/null || true)"
key_pub="$(openssl pkey -in "$OUT/webhook.key" -pubout 2>/dev/null | openssl dgst -sha256 2>/dev/null || true)"
[ -n "$cert_pub" ] && [ "$cert_pub" = "$key_pub" ] && pass || fail "webhook key does not match certificate"

# 7. Values file fields and CA bundle.
VALUES="$OUT/values-active-loop.yaml"
for expected in \
  'activeLoop:' \
  'enabled: true' \
  'namespace: "gpu-reconcile-system"' \
  'node: "node-a"' \
  'card: "node-a/card-0"' \
  'schedulerName: "gpu-reconcile-scheduler"' \
  'existingSecret: "gpu-reconcile-scheduler-credentials"' \
  'existingSecret: "gpu-reconcile-scheduler-webhook-tls"' \
  'hostPath: "/var/lib/gpu-reconcile/telemetry"' \
  'existingClaim: "active-loop-journal"' \
  'marginMiB: 512' \
  'maxLiveLeasesPerCard: 1' \
  'failurePolicy: Fail' \
  'gpu-reconcile/webhook-inject' \
  'caBundle: "'; do
  assert_contains "$VALUES" "$expected" "values"
done
assert_not_contains "$VALUES" "REPLACE_ME_" "values with supplied digests"
if OUT_DIR="$OUT" "$PYTHON" - <<'PY'
import base64
import os
import pathlib

out = pathlib.Path(os.environ["OUT_DIR"])
text = (out / "values-active-loop.yaml").read_text(encoding="utf-8")
line = [item for item in text.splitlines() if item.strip().startswith("caBundle:")][0]
bundle = line.split("caBundle:", 1)[1].strip().strip('"')
assert base64.b64decode(bundle) == (out / "ca.crt").read_bytes()
for digest in (
    "sha256:" + "a" * 64,
):
    assert text.count(digest) >= 4, digest
PY
then pass; else fail "values caBundle or image digests are inconsistent"; fi

# 8. Scheduler manifests and security context.
CONFIG="$OUT/scheduler/scheduler-config.yaml"
DEPLOYMENT="$OUT/scheduler/scheduler-deployment.yaml"
RBAC="$OUT/scheduler/scheduler-rbac.yaml"
for expected in \
  'kind: KubeSchedulerConfiguration' \
  'schedulerName: gpu-reconcile-scheduler' \
  'urlPrefix: "http://gpu-reconcile-scheduler.gpu-reconcile-system.svc.cluster.local:8080/extender"' \
  'filterVerb: "filter"' \
  'managedResources:' \
  'name: nvidia.com/gpu' \
  'name: nvidia.com/gpumem' \
  'ignoredByScheduler: true' \
  'leaderElect: false' \
  'tokenFile: /var/run/secrets/kubernetes.io/serviceaccount/token'; do
  assert_contains "$CONFIG" "$expected" "scheduler config"
done
assert_not_contains "$CONFIG" '@@' "scheduler config"
for expected in \
  'name: active-loop-scheduler' \
  '--leader-elect=false' \
  '--authentication-kubeconfig=/etc/scheduler/kubeconfig' \
  "$SCHEDULER_IMAGE" \
  'runAsNonRoot: true' \
  'runAsUser: 65532' \
  'readOnlyRootFilesystem: true' \
  'allowPrivilegeEscalation: false' \
  'seccompProfile:' \
  'type: RuntimeDefault' \
  'drop:' \
  '- ALL'; do
  assert_contains "$DEPLOYMENT" "$expected" "scheduler deployment"
done
assert_not_contains "$DEPLOYMENT" '@@' "scheduler deployment"
for expected in \
  'kind: ServiceAccount' \
  'kind: ClusterRole' \
  'kind: ClusterRoleBinding' \
  'apiGroups: ["resource.k8s.io"]' \
  'resourceclaims' \
  'resourceclaimtemplates' \
  'resourceslices' \
  'deviceclasses' \
  'resourceclaims/status' \
  'verbs: ["update", "patch"]' \
  'pods/binding' \
  'tokenreviews' \
  'subjectaccessreviews' \
  'name: system:kube-scheduler'; do
  assert_contains "$RBAC" "$expected" "scheduler RBAC"
done
assert_not_contains "$RBAC" '@@' "scheduler RBAC"
assert_not_contains "$RBAC" '  - secrets' "scheduler RBAC minimal permissions"

# 8b. Multi-card generation: multi-card values without --card, DRA flags,
# per-card baselines, baseline file support, and validation failures.
MULTI="$TMP_ROOT/multi"
MULTI_STDOUT="$TMP_ROOT/multi.stdout"
MULTI_STDERR="$TMP_ROOT/multi.stderr"
if run_bootstrap_generate \
  --namespace gpu-reconcile-system \
  --release gpu-reconcile-scheduler \
  --node node-a \
  --multi-card \
  --device-class ci-gpu \
  --dra-driver-name dra.ci.example \
  --claim-prefix ci-claim \
  --baseline-card gpu-0 \
  --baseline-card gpu-1 \
  --baseline-used-mib 64 \
  --baseline-used-slices 1 \
  --scheduler-image "$SCHEDULER_IMAGE" \
  --output-dir "$MULTI" \
  --telemetry-host-path /var/lib/gpu-reconcile/telemetry \
  --journal-pvc active-loop-journal \
  --extender-digest "$DIGEST" \
  --lease-controller-digest "$DIGEST" \
  --lease-gate-controller-digest "$DIGEST" \
  --collector-digest "$DIGEST" \
  >"$MULTI_STDOUT" 2>"$MULTI_STDERR"; then
  pass
else
  fail "multi-card generate failed: $(cat "$MULTI_STDERR")"
fi
MULTI_VALUES="$MULTI/values-active-loop.yaml"
for expected in \
  'multiCard:' \
  'enabled: true' \
  'deviceClass: "ci-gpu"' \
  'driverName: "dra.ci.example"' \
  'claimPrefix: "ci-claim"' \
  'card: ""' \
  'deviceReleaseBaselines:' \
  '"gpu-0":' \
  '"gpu-1":' \
  'used_mib: 64' \
  'used_slices: 1'; do
  assert_contains "$MULTI_VALUES" "$expected" "multi-card values"
done
assert_contains "$MULTI_STDOUT" 'multi-card: enabled (deviceClass=ci-gpu driverName=dra.ci.example claimPrefix=ci-claim)' "multi-card summary"
assert_contains "$MULTI/scheduler/scheduler-rbac.yaml" 'resourceclaims/status' "multi-card scheduler RBAC"
assert_contains "$MULTI/scheduler/scheduler-rbac.yaml" 'verbs: ["update", "patch"]' "multi-card scheduler RBAC"

MULTI_EMPTY="$TMP_ROOT/multi-empty"
if run_bootstrap_generate \
  --namespace gpu-reconcile-system \
  --release gpu-reconcile-scheduler \
  --node node-a \
  --multi-card \
  --scheduler-image "$SCHEDULER_IMAGE" \
  --output-dir "$MULTI_EMPTY" \
  --telemetry-host-path /var/lib/gpu-reconcile/telemetry \
  --skip-scheduler \
  >/dev/null 2>"$TMP_ROOT/multi-empty.stderr"; then
  pass
else
  fail "multi-card generate without baselines failed: $(cat "$TMP_ROOT/multi-empty.stderr")"
fi
assert_contains "$MULTI_EMPTY/values-active-loop.yaml" 'deviceReleaseBaselines: {}' "empty multi-card baselines"
assert_contains "$MULTI_EMPTY/values-active-loop.yaml" 'deviceClass: "gpu-reconcile"' "default multi-card device class"
assert_contains "$MULTI_EMPTY/values-active-loop.yaml" 'driverName: "dra.gpu-reconcile.io"' "default multi-card driver"
assert_contains "$MULTI_EMPTY/values-active-loop.yaml" 'claimPrefix: "gpu-reconcile"' "default multi-card claim prefix"
assert_not_contains "$MULTI_EMPTY/values-active-loop.yaml" 'card: "node-a/card-0"' "multi-card values omit single card"

BASELINE_FILE="$TMP_ROOT/baselines.json"
cat >"$BASELINE_FILE" <<'EOF'
{"cards":{"gpu-0":{"used_mib":16,"used_slices":2,"uuid":"GPU-0","pci_address":"0000:01:00.0"}}}
EOF
MULTI_FILE="$TMP_ROOT/multi-file"
if run_bootstrap_generate \
  --namespace gpu-reconcile-system \
  --release gpu-reconcile-scheduler \
  --node node-a \
  --multi-card \
  --baseline-file "$BASELINE_FILE" \
  --scheduler-image "$SCHEDULER_IMAGE" \
  --output-dir "$MULTI_FILE" \
  --telemetry-host-path /var/lib/gpu-reconcile/telemetry \
  --skip-scheduler \
  >/dev/null 2>"$TMP_ROOT/multi-file.stderr"; then
  pass
else
  fail "multi-card baseline-file generate failed: $(cat "$TMP_ROOT/multi-file.stderr")"
fi
for expected in \
  '"gpu-0":' \
  'used_mib: 16' \
  'used_slices: 2' \
  'uuid: "GPU-0"' \
  'pci_address: "0000:01:00.0"'; do
  assert_contains "$MULTI_FILE/values-active-loop.yaml" "$expected" "baseline-file values"
done

expect_multi_generate_failure() {
  local description="$1" expected="$2"
  shift 2
  local stderr_file="$TMP_ROOT/multi-failure.stderr"
  if run_bootstrap_generate "$@" >/dev/null 2>"$stderr_file"; then
    fail "$description unexpectedly succeeded"
  else
    if grep -Fq -- "$expected" "$stderr_file"; then
      pass
    else
      fail "$description error missing '$expected': $(cat "$stderr_file")"
    fi
  fi
}
expect_multi_generate_failure "multi-card with card" "--card is only valid for single-card mode" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --card node-a/card-0 --multi-card \
  --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$TMP_ROOT/fail-multi-card" --skip-scheduler
expect_multi_generate_failure "multi-card option without multi-card" "--multi-card is required for multi-card options" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --card node-a/card-0 \
  --device-class ci-gpu --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$TMP_ROOT/fail-device-class" --skip-scheduler
expect_multi_generate_failure "invalid multi-card claim prefix" "invalid --claim-prefix" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --multi-card --claim-prefix Bad_Prefix \
  --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$TMP_ROOT/fail-claim-prefix" --skip-scheduler
expect_multi_generate_failure "baseline file and card conflict" "--baseline-file and --baseline-card are mutually exclusive" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --multi-card \
  --baseline-file "$BASELINE_FILE" --baseline-card gpu-0 \
  --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$TMP_ROOT/fail-baseline-conflict" --skip-scheduler
expect_multi_generate_failure "missing baseline file" "--baseline-file not found" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --multi-card \
  --baseline-file "$TMP_ROOT/missing-baselines.json" \
  --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$TMP_ROOT/fail-baseline-file" --skip-scheduler
BAD_BASELINE_FILE="$TMP_ROOT/bad-baselines.json"
printf '{"gpu-0":{"used_mib":"many"}}' >"$BAD_BASELINE_FILE"
expect_multi_generate_failure "invalid baseline file" "invalid --baseline-file" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --multi-card \
  --baseline-file "$BAD_BASELINE_FILE" \
  --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$TMP_ROOT/fail-baseline-content" --skip-scheduler

# 9. Alternate generation: skip scheduler, use telemetry PVC, custom scheduler
# name, release name that needs the chart suffix, and digest placeholders.
ALT="$TMP_ROOT/alt"
ALT_STDOUT="$TMP_ROOT/alt.stdout"
ALT_STDERR="$TMP_ROOT/alt.stderr"
if run_bootstrap_generate \
  --namespace active-loop-ns \
  --release demo \
  --node node-b \
  --card node-b/card-1 \
  --scheduler-name custom-scheduler \
  --output-dir "$ALT" \
  --telemetry-pvc telemetry-pvc \
  --skip-scheduler \
  >"$ALT_STDOUT" 2>"$ALT_STDERR"; then
  pass
else
  fail "--skip-scheduler generation failed: $(cat "$ALT_STDERR")"
fi
[ ! -d "$ALT/scheduler" ] && pass || fail "scheduler manifests were generated with --skip-scheduler"
assert_contains "$ALT/values-active-loop.yaml" 'existingClaim: "telemetry-pvc"' "telemetry PVC values"
assert_contains "$ALT/values-active-loop.yaml" 'hostPath: ""' "telemetry PVC values"
assert_contains "$ALT/values-active-loop.yaml" 'schedulerName: "custom-scheduler"' "custom scheduler name"
assert_contains "$ALT/values-active-loop.yaml" 'existingSecret: "demo-gpu-reconcile-scheduler-credentials"' "derived fullname"
assert_contains "$ALT/values-active-loop.yaml" 'REPLACE_ME_EXTENDER_DIGEST' "digest placeholder"
assert_contains "$ALT_STDERR" 'warning: --extender-digest not set' "digest placeholder warning"

# 10. Error paths are actionable and do not create output.
expect_generate_failure() {
  local description="$1"
  shift
  local stderr_file="$TMP_ROOT/failure.stderr"
  if run_bootstrap_generate "$@" >/dev/null 2>"$stderr_file"; then
    fail "$description unexpectedly succeeded"
  else
    if [ -s "$stderr_file" ]; then pass; else fail "$description produced no error message"; fi
  fi
  cat "$stderr_file" >>"$TMP_ROOT/failures.log"
}
expect_generate_failure "missing scheduler image" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --card node-a/card-0 \
  --output-dir "$TMP_ROOT/fail-no-image"
expect_generate_failure "both telemetry sources" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --card node-a/card-0 \
  --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$TMP_ROOT/fail-both-telemetry" \
  --telemetry-host-path /var/lib/gpu-reconcile/telemetry --telemetry-pvc telemetry-pvc
expect_generate_failure "non-empty output dir" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --card node-a/card-0 \
  --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$OUT"
expect_generate_failure "unpinned scheduler image" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --card node-a/card-0 \
  --scheduler-image registry.k8s.io/kube-scheduler:v1.35.8 --output-dir "$TMP_ROOT/fail-unpinned"
expect_generate_failure "conflicting scheduler flags" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --card node-a/card-0 \
  --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$TMP_ROOT/fail-flags" --scheduler --skip-scheduler
expect_generate_failure "malformed digest" \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --card node-a/card-0 \
  --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$TMP_ROOT/fail-digest" --extender-digest sha256:short
assert_contains "$TMP_ROOT/failures.log" '--scheduler-image is required' "missing image error"
assert_contains "$TMP_ROOT/failures.log" 'mutually exclusive' "mutual exclusion error"
assert_contains "$TMP_ROOT/failures.log" 'not empty' "non-empty output error"
assert_contains "$TMP_ROOT/failures.log" 'digest-pinned' "unpinned image error"
assert_contains "$TMP_ROOT/failures.log" 'sha256:<64 lowercase hex>' "digest error"

# 11. Preflight with fake kubectl. Build cluster objects from the generated
# output and mutate copies for negative cases.
FAKE_BIN="$TMP_ROOT/fake-bin"
mkdir -p "$FAKE_BIN"
cat >"$FAKE_BIN/kubectl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
echo "$*" >> "${FAKE_KUBECTL_LOG:?}"
args=("$@")
namespace=""
if [ "${args[0]:-}" = "-n" ]; then
  namespace="${args[1]:-}"
  args=("${args[@]:2}")
fi
verb="${args[0]:-}"
kind="${args[1]:-}"
name="${args[2]:-}"
if [ "$name" = "-o" ] || [ -z "$name" ]; then
  name="list"
fi
if [ "$verb" != "get" ]; then
  echo "fake kubectl: write verb $verb" >&2
  exit 99
fi
scope="${namespace:-cluster}"
file="${FAKE_KUBE_DIR:?}/${kind}-${scope}-${name}.json"
if [ ! -f "$file" ]; then
  echo "NotFound: ${kind} ${name}" >&2
  exit 1
fi
cat "$file"
EOF
chmod +x "$FAKE_BIN/kubectl"
FAKE_KUBECTL="$FAKE_BIN/kubectl"

make_fake_cluster() {
  local out="$1" fake="$2" release="$3" namespace="$4" node="$5"
  mkdir -p "$fake"
  FAKE_OUT="$out" FAKE_DIR="$fake" RELEASE="$release" NAMESPACE="$namespace" NODE="$node" "$PYTHON" - <<'PY'
import base64
import json
import os
import pathlib

out = pathlib.Path(os.environ["FAKE_OUT"])
fake = pathlib.Path(os.environ["FAKE_DIR"])
release = os.environ["RELEASE"]
namespace = os.environ["NAMESPACE"]
node = os.environ["NODE"]
chart = "gpu-reconcile-scheduler"
fullname = release if chart in release else f"{release}-{chart}"
fullname = fullname[:63].rstrip("-")


def encoded(name):
    return base64.b64encode((out / name).read_bytes()).decode()


def write(kind, scope, name, payload):
    (fake / f"{kind}-{scope}-{name}.json").write_text(json.dumps(payload), encoding="utf-8")


write("namespace", "cluster", namespace, {"metadata": {"name": namespace}})
write("node", "cluster", node, {"metadata": {"name": node}})
write("secret", namespace, f"{fullname}-credentials", {
    "metadata": {"name": f"{fullname}-credentials", "namespace": namespace},
    "data": {
        "callers.json": encoded("callers.json"),
        "owner-token": encoded("owner-token"),
        "observer-token": encoded("observer-token"),
        "reader-token": encoded("reader-token"),
    },
})
write("secret", namespace, f"{fullname}-webhook-tls", {
    "metadata": {"name": f"{fullname}-webhook-tls", "namespace": namespace},
    "data": {
        "tls.crt": encoded("webhook.crt"),
        "tls.key": encoded("webhook.key"),
    },
})
write("deployment", namespace, "active-loop-scheduler", {
    "metadata": {"name": "active-loop-scheduler", "namespace": namespace},
    "spec": {"replicas": 1},
    "status": {"availableReplicas": 1, "readyReplicas": 1},
})
write("pvc", namespace, "active-loop-journal", {
    "metadata": {"name": "active-loop-journal", "namespace": namespace},
    "status": {"phase": "Bound"},
})
PY
}

FAKE_MAIN="$TMP_ROOT/fake-main"
make_fake_cluster "$OUT" "$FAKE_MAIN" gpu-reconcile-scheduler gpu-reconcile-system node-a
KUBECTL_LOG="$TMP_ROOT/kubectl.log"
: >"$KUBECTL_LOG"

run_preflight() {
  local fake="$1"
  shift
  : >"$KUBECTL_LOG"
  KUBECTL="$FAKE_KUBECTL" FAKE_KUBE_DIR="$fake" FAKE_KUBECTL_LOG="$KUBECTL_LOG" \
    bash "$PREFLIGHT" "$@"
}

assert_preflight_ok() {
  local description="$1" fake="$2"
  shift 2
  local stdout_file="$TMP_ROOT/preflight.stdout"
  local stderr_file="$TMP_ROOT/preflight.stderr"
  if run_preflight "$fake" "$@" >"$stdout_file" 2>"$stderr_file"; then
    pass
  else
    fail "$description failed: $(cat "$stderr_file")"
  fi
  if grep -Eq '^(get |-n [^ ]+ get )' "$KUBECTL_LOG" && ! grep -Eqv '^(get |-n [^ ]+ get )' "$KUBECTL_LOG"; then
    pass
  else
    fail "$description issued non-read kubectl calls: $(cat "$KUBECTL_LOG")"
  fi
}

expect_preflight_fail() {
  local description="$1" expected="$2" fake="$3"
  shift 3
  local stderr_file="$TMP_ROOT/preflight.stderr"
  if run_preflight "$fake" "$@" >/dev/null 2>"$stderr_file"; then
    fail "$description unexpectedly passed"
  else
    if grep -Fq -- "$expected" "$stderr_file"; then
      pass
    else
      fail "$description error missing '$expected': $(cat "$stderr_file")"
    fi
  fi
  if grep -Eqv '^(get |-n [^ ]+ get )' "$KUBECTL_LOG" 2>/dev/null; then
    fail "$description issued non-read kubectl calls: $(cat "$KUBECTL_LOG")"
  else
    pass
  fi
}

# Positive: values-derived namespace/node/secret names and hostPath reminder.
POS_OUT="$TMP_ROOT/preflight-positive.stdout"
if run_preflight "$FAKE_MAIN" --release gpu-reconcile-scheduler --output-dir "$OUT" >"$POS_OUT" 2>"$TMP_ROOT/preflight-positive.stderr"; then
  pass
else
  fail "positive preflight failed: $(cat "$TMP_ROOT/preflight-positive.stderr")"
fi
assert_contains "$POS_OUT" 'manual check required' "hostPath manual check"
assert_contains "$POS_OUT" 'UID/GID 65532' "hostPath manual check"
assert_contains "$POS_OUT" 'all read-only checks passed' "positive preflight summary"
assert_not_contains "$POS_OUT" 'multi-card checks passed' "single-card preflight multi-card boundary"
if grep -Eqv '^(get |-n [^ ]+ get )' "$KUBECTL_LOG"; then
  fail "positive preflight issued non-read kubectl calls"
else
  pass
fi

# Positive: skip scheduler check allows reusing an existing scheduler.
FAKE_NO_SCHEDULER="$TMP_ROOT/fake-no-scheduler"
cp -R "$FAKE_MAIN" "$FAKE_NO_SCHEDULER"
rm -f "$FAKE_NO_SCHEDULER/deployment-gpu-reconcile-system-active-loop-scheduler.json"
assert_preflight_ok "preflight with --skip-scheduler-check" "$FAKE_NO_SCHEDULER" \
  --release gpu-reconcile-scheduler --output-dir "$OUT" --skip-scheduler-check

# Positive: telemetry PVC bound.
FAKE_PVC="$TMP_ROOT/fake-pvc"
cp -R "$FAKE_MAIN" "$FAKE_PVC"
PVC_FILE="$FAKE_PVC/pvc-gpu-reconcile-system-telemetry-pvc.json"
"$PYTHON" - "$PVC_FILE" <<'PY'
import json, pathlib, sys
pathlib.Path(sys.argv[1]).write_text(json.dumps({
    "metadata": {"name": "telemetry-pvc", "namespace": "gpu-reconcile-system"},
    "status": {"phase": "Bound"},
}), encoding="utf-8")
PY
assert_preflight_ok "preflight with bound telemetry PVC" "$FAKE_PVC" \
  --release gpu-reconcile-scheduler --output-dir "$OUT" --telemetry-pvc telemetry-pvc

# Negative: namespace and node.
FAKE="$TMP_ROOT/fake-no-namespace"
cp -R "$FAKE_MAIN" "$FAKE"
rm -f "$FAKE/namespace-cluster-gpu-reconcile-system.json"
expect_preflight_fail "missing namespace" "namespace gpu-reconcile-system not found" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$OUT"

FAKE="$TMP_ROOT/fake-no-node"
cp -R "$FAKE_MAIN" "$FAKE"
rm -f "$FAKE/node-cluster-node-a.json"
expect_preflight_fail "missing node" "node node-a not found" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$OUT"

# Negative: credentials Secret missing key and role mismatch.
FAKE="$TMP_ROOT/fake-missing-key"
cp -R "$FAKE_MAIN" "$FAKE"
"$PYTHON" - "$FAKE/secret-gpu-reconcile-system-gpu-reconcile-scheduler-credentials.json" <<'PY'
import json, pathlib, sys
path = pathlib.Path(sys.argv[1])
data = json.loads(path.read_text(encoding="utf-8"))
del data["data"]["owner-token"]
path.write_text(json.dumps(data), encoding="utf-8")
PY
expect_preflight_fail "credentials Secret missing key" "missing data keys: owner-token" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$OUT"

FAKE="$TMP_ROOT/fake-bad-role"
cp -R "$FAKE_MAIN" "$FAKE"
"$PYTHON" - "$FAKE/secret-gpu-reconcile-system-gpu-reconcile-scheduler-credentials.json" <<'PY'
import base64, json, pathlib, sys
path = pathlib.Path(sys.argv[1])
secret = json.loads(path.read_text(encoding="utf-8"))
callers = json.loads(base64.b64decode(secret["data"]["callers.json"]))
for caller in callers["callers"]:
    if caller.get("name") == "observer":
        del caller["evidence_observer"]
secret["data"]["callers.json"] = base64.b64encode(json.dumps(callers).encode()).decode()
path.write_text(json.dumps(secret), encoding="utf-8")
PY
expect_preflight_fail "credentials Secret role mismatch" "evidence_observer" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$OUT"

FAKE="$TMP_ROOT/fake-bad-token"
cp -R "$FAKE_MAIN" "$FAKE"
"$PYTHON" - "$FAKE/secret-gpu-reconcile-system-gpu-reconcile-scheduler-credentials.json" <<'PY'
import base64, json, pathlib, sys
path = pathlib.Path(sys.argv[1])
secret = json.loads(path.read_text(encoding="utf-8"))
secret["data"]["reader-token"] = base64.b64encode(b"wrong-reader-token").decode()
path.write_text(json.dumps(secret), encoding="utf-8")
PY
expect_preflight_fail "credentials Secret token mismatch" "read_only" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$OUT"

# Negative: local callers.json differs from the Secret.
MISMATCH_OUT="$TMP_ROOT/out-mismatch"
cp -R "$OUT" "$MISMATCH_OUT"
printf 'x' >>"$MISMATCH_OUT/owner-token"
expect_preflight_fail "local token mismatch" "differs from local" "$FAKE_MAIN" \
  --release gpu-reconcile-scheduler --output-dir "$MISMATCH_OUT"

# Negative: SAN coverage and CA match use fresh generated certificates.
ALT_RELEASE_OUT="$TMP_ROOT/out-other-release"
run_bootstrap_generate \
  --namespace gpu-reconcile-system --release other-release --node node-a --card node-a/card-0 \
  --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$ALT_RELEASE_OUT" \
  --telemetry-host-path /var/lib/gpu-reconcile/telemetry >/dev/null 2>&1
FAKE="$TMP_ROOT/fake-bad-san"
cp -R "$FAKE_MAIN" "$FAKE"
"$PYTHON" - "$FAKE/secret-gpu-reconcile-system-gpu-reconcile-scheduler-webhook-tls.json" "$ALT_RELEASE_OUT" <<'PY'
import base64, json, pathlib, sys
secret_path = pathlib.Path(sys.argv[1])
out = pathlib.Path(sys.argv[2])
secret = json.loads(secret_path.read_text(encoding="utf-8"))
secret["data"]["tls.crt"] = base64.b64encode((out / "webhook.crt").read_bytes()).decode()
secret["data"]["tls.key"] = base64.b64encode((out / "webhook.key").read_bytes()).decode()
secret_path.write_text(json.dumps(secret), encoding="utf-8")
PY
expect_preflight_fail "certificate SAN mismatch" "does not cover" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$OUT"

SAME_SAN_OUT="$TMP_ROOT/out-same-san-new-ca"
run_bootstrap_generate \
  --namespace gpu-reconcile-system --release gpu-reconcile-scheduler --node node-a --card node-a/card-0 \
  --scheduler-image "$SCHEDULER_IMAGE" --output-dir "$SAME_SAN_OUT" \
  --telemetry-host-path /var/lib/gpu-reconcile/telemetry >/dev/null 2>&1
FAKE="$TMP_ROOT/fake-bad-ca"
cp -R "$FAKE_MAIN" "$FAKE"
"$PYTHON" - "$FAKE/secret-gpu-reconcile-system-gpu-reconcile-scheduler-webhook-tls.json" "$SAME_SAN_OUT" <<'PY'
import base64, json, pathlib, sys
secret_path = pathlib.Path(sys.argv[1])
out = pathlib.Path(sys.argv[2])
secret = json.loads(secret_path.read_text(encoding="utf-8"))
secret["data"]["tls.crt"] = base64.b64encode((out / "webhook.crt").read_bytes()).decode()
secret["data"]["tls.key"] = base64.b64encode((out / "webhook.key").read_bytes()).decode()
secret_path.write_text(json.dumps(secret), encoding="utf-8")
PY
expect_preflight_fail "certificate CA mismatch" "not signed by the expected CA" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$OUT"

# Negative: values caBundle does not match the local CA certificate.
CA_MISMATCH_OUT="$TMP_ROOT/out-bad-ca-bundle"
cp -R "$OUT" "$CA_MISMATCH_OUT"
bundle="$("$PYTHON" -c 'import base64, sys; print(base64.b64encode(open(sys.argv[1], "rb").read()).decode())' "$SAME_SAN_OUT/ca.crt")"
"$PYTHON" - "$CA_MISMATCH_OUT/values-active-loop.yaml" "$bundle" <<'PY'
import pathlib, sys
path = pathlib.Path(sys.argv[1])
lines = path.read_text(encoding="utf-8").splitlines()
for index, line in enumerate(lines):
    if line.strip().startswith("caBundle:"):
        lines[index] = f'      caBundle: "{sys.argv[2]}"'
        break
path.write_bytes(("\n".join(lines) + "\n").encode("utf-8"))
PY
expect_preflight_fail "values caBundle mismatch" "does not match" "$FAKE_MAIN" \
  --release gpu-reconcile-scheduler --output-dir "$CA_MISMATCH_OUT"

# Negative: scheduler Deployment missing and unavailable.
FAKE="$TMP_ROOT/fake-no-deployment"
cp -R "$FAKE_MAIN" "$FAKE"
rm -f "$FAKE/deployment-gpu-reconcile-system-active-loop-scheduler.json"
expect_preflight_fail "missing scheduler deployment" "scheduler Deployment active-loop-scheduler not found" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$OUT"

FAKE="$TMP_ROOT/fake-scheduler-unavailable"
cp -R "$FAKE_MAIN" "$FAKE"
"$PYTHON" - "$FAKE/deployment-gpu-reconcile-system-active-loop-scheduler.json" <<'PY'
import json, pathlib, sys
path = pathlib.Path(sys.argv[1])
deployment = json.loads(path.read_text(encoding="utf-8"))
deployment["status"] = {"availableReplicas": 0, "readyReplicas": 0, "conditions": []}
path.write_text(json.dumps(deployment), encoding="utf-8")
PY
expect_preflight_fail "unavailable scheduler deployment" "is not available" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$OUT"

# Negative: telemetry PVC pending/missing and journal PVC missing.
FAKE="$TMP_ROOT/fake-pvc-pending"
cp -R "$FAKE_PVC" "$FAKE"
"$PYTHON" - "$FAKE/pvc-gpu-reconcile-system-telemetry-pvc.json" <<'PY'
import json, pathlib, sys
path = pathlib.Path(sys.argv[1])
pvc = json.loads(path.read_text(encoding="utf-8"))
pvc["status"] = {"phase": "Pending"}
path.write_text(json.dumps(pvc), encoding="utf-8")
PY
expect_preflight_fail "telemetry PVC pending" "telemetry PersistentVolumeClaim telemetry-pvc is not Bound" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$OUT" --telemetry-pvc telemetry-pvc

FAKE="$TMP_ROOT/fake-journal-missing"
cp -R "$FAKE_MAIN" "$FAKE"
rm -f "$FAKE/pvc-gpu-reconcile-system-active-loop-journal.json"
expect_preflight_fail "journal PVC missing" "journal PersistentVolumeClaim active-loop-journal not found" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$OUT" --journal-pvc active-loop-journal

# 12. Multi-card preflight checks with fake DRA objects.
make_fake_multicard() {
  local fake="$1" source="$2" out="$3"
  cp -R "$source" "$fake"
  FAKE_DIR="$fake" OUT_DIR="$out" "$PYTHON" - <<'PY'
import json
import os
import pathlib

fake = pathlib.Path(os.environ["FAKE_DIR"])
out = pathlib.Path(os.environ["OUT_DIR"])


def write(kind, scope, name, payload):
    (fake / f"{kind}-{scope}-{name}.json").write_text(json.dumps(payload), encoding="utf-8")


def encoded(name):
    import base64
    return base64.b64encode((out / name).read_bytes()).decode()


write(
    "secret",
    "gpu-reconcile-system",
    "gpu-reconcile-scheduler-credentials",
    {
        "metadata": {
            "name": "gpu-reconcile-scheduler-credentials",
            "namespace": "gpu-reconcile-system",
        },
        "data": {
            "callers.json": encoded("callers.json"),
            "owner-token": encoded("owner-token"),
            "observer-token": encoded("observer-token"),
            "reader-token": encoded("reader-token"),
        },
    },
)
write(
    "secret",
    "gpu-reconcile-system",
    "gpu-reconcile-scheduler-webhook-tls",
    {
        "metadata": {
            "name": "gpu-reconcile-scheduler-webhook-tls",
            "namespace": "gpu-reconcile-system",
        },
        "data": {
            "tls.crt": encoded("webhook.crt"),
            "tls.key": encoded("webhook.key"),
        },
    },
)


for crd in (
    "resourceclaims.resource.k8s.io",
    "resourceslices.resource.k8s.io",
    "deviceclasses.resource.k8s.io",
):
    write("crd", "cluster", crd, {"metadata": {"name": crd}, "kind": "CustomResourceDefinition"})
write("deviceclass", "cluster", "ci-gpu", {"metadata": {"name": "ci-gpu"}, "kind": "DeviceClass"})
write(
    "resourceslices",
    "cluster",
    "list",
    {
        "items": [
            {
                "metadata": {"name": "slice-0"},
                "spec": {
                    "driver": "dra.ci.example",
                    "nodeName": "node-a",
                    "devices": [{"name": "gpu-0"}, {"name": "gpu-1"}],
                },
            }
        ]
    },
)
PY
}

FAKE_MULTI="$TMP_ROOT/fake-multi"
make_fake_multicard "$FAKE_MULTI" "$FAKE_MAIN" "$MULTI"
MULTI_POS_OUT="$TMP_ROOT/preflight-multi.stdout"
MULTI_POS_ERR="$TMP_ROOT/preflight-multi.stderr"
: >"$KUBECTL_LOG"
if run_preflight "$FAKE_MULTI" --release gpu-reconcile-scheduler --output-dir "$MULTI" >"$MULTI_POS_OUT" 2>"$MULTI_POS_ERR"; then
  pass
else
  fail "multi-card preflight failed: $(cat "$MULTI_POS_ERR")"
fi
for expected in \
  'observer baselines cover 2 card(s): gpu-0, gpu-1' \
  'DRA CRDs are present' \
  'DeviceClass ci-gpu exists' \
  'DRA driver dra.ci.example publishes 1 ResourceSlice(s) with 2 device(s) for node node-a' \
  'manual check required' \
  'does not validate real NVIDIA DRA' \
  'generated scheduler RBAC includes resourceclaims/status update/patch' \
  'multi-card checks passed' \
  'all read-only checks passed'; do
  assert_contains "$MULTI_POS_OUT" "$expected" "multi-card preflight"
done
if grep -Eqv '^(get |-n [^ ]+ get )' "$KUBECTL_LOG"; then
  fail "multi-card preflight issued non-read kubectl calls: $(cat "$KUBECTL_LOG")"
else
  pass
fi

FAKE="$TMP_ROOT/fake-multi-no-crd"
make_fake_multicard "$FAKE" "$FAKE_MAIN" "$MULTI"
rm -f "$FAKE/crd-cluster-resourceclaims.resource.k8s.io.json"
expect_preflight_fail "multi-card missing CRD" "multi-card DRA requires CRD resourceclaims.resource.k8s.io" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$MULTI"

FAKE="$TMP_ROOT/fake-multi-no-deviceclass"
make_fake_multicard "$FAKE" "$FAKE_MAIN" "$MULTI"
rm -f "$FAKE/deviceclass-cluster-ci-gpu.json"
expect_preflight_fail "multi-card missing DeviceClass" "DeviceClass ci-gpu not found" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$MULTI"

FAKE="$TMP_ROOT/fake-multi-no-driver"
make_fake_multicard "$FAKE" "$FAKE_MAIN" "$MULTI"
"$PYTHON" - "$FAKE/resourceslices-cluster-list.json" <<'PY'
import json, pathlib, sys
path = pathlib.Path(sys.argv[1])
payload = json.loads(path.read_text(encoding="utf-8"))
payload["items"][0]["spec"]["driver"] = "other.driver.example"
path.write_text(json.dumps(payload), encoding="utf-8")
PY
expect_preflight_fail "multi-card missing driver" "no ResourceSlice advertises DRA driver dra.ci.example" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$MULTI"

FAKE="$TMP_ROOT/fake-multi-wrong-node"
make_fake_multicard "$FAKE" "$FAKE_MAIN" "$MULTI"
"$PYTHON" - "$FAKE/resourceslices-cluster-list.json" <<'PY'
import json, pathlib, sys
path = pathlib.Path(sys.argv[1])
payload = json.loads(path.read_text(encoding="utf-8"))
payload["items"][0]["spec"]["nodeName"] = "node-b"
path.write_text(json.dumps(payload), encoding="utf-8")
PY
expect_preflight_fail "multi-card driver on wrong node" "no ResourceSlice for node node-a advertises DRA driver dra.ci.example" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$MULTI"

FAKE_EMPTY="$TMP_ROOT/fake-multi-empty-baselines"
make_fake_multicard "$FAKE_EMPTY" "$FAKE_MAIN" "$MULTI_EMPTY"
expect_preflight_fail "multi-card empty baselines" "activeLoop.observer.deviceReleaseBaselines is empty" "$FAKE_EMPTY" \
  --release gpu-reconcile-scheduler --output-dir "$MULTI_EMPTY"

BAD_BASELINES_OUT="$TMP_ROOT/out-multi-bad-baselines"
cp -R "$MULTI" "$BAD_BASELINES_OUT"
FAKE_BAD_BASELINES="$TMP_ROOT/fake-multi-bad-baselines"
make_fake_multicard "$FAKE_BAD_BASELINES" "$FAKE_MAIN" "$BAD_BASELINES_OUT"
"$PYTHON" - "$BAD_BASELINES_OUT/values-active-loop.yaml" <<'PY'
import pathlib, sys
path = pathlib.Path(sys.argv[1])
lines = path.read_text(encoding="utf-8").splitlines()
for index, line in enumerate(lines):
    if line.strip().startswith("used_mib:"):
        indent = line[: len(line) - len(line.lstrip())]
        lines[index] = f"{indent}used_mib: many"
        break
path.write_bytes(("\n".join(lines) + "\n").encode("utf-8"))
PY
expect_preflight_fail "multi-card invalid baseline value" "activeLoop.observer.deviceReleaseBaselines.gpu-0.used_mib must be a non-negative integer" "$FAKE_BAD_BASELINES" \
  --release gpu-reconcile-scheduler --output-dir "$BAD_BASELINES_OUT"

NO_SCHED_OUT="$TMP_ROOT/out-multi-no-scheduler"
cp -R "$MULTI" "$NO_SCHED_OUT"
rm -rf "$NO_SCHED_OUT/scheduler"
FAKE_NO_SCHED="$TMP_ROOT/fake-multi-no-scheduler"
make_fake_multicard "$FAKE_NO_SCHED" "$FAKE_MAIN" "$NO_SCHED_OUT"
NO_SCHED_STDOUT="$TMP_ROOT/preflight-multi-existing-scheduler.stdout"
if run_preflight "$FAKE_NO_SCHED" --release gpu-reconcile-scheduler --output-dir "$NO_SCHED_OUT" --skip-scheduler-check >"$NO_SCHED_STDOUT" 2>"$TMP_ROOT/preflight-multi-existing-scheduler.stderr"; then
  pass
else
  fail "multi-card preflight with existing scheduler failed: $(cat "$TMP_ROOT/preflight-multi-existing-scheduler.stderr")"
fi
assert_contains "$NO_SCHED_STDOUT" 'existing scheduler profile/RBAC' "multi-card existing scheduler manual check"
assert_contains "$NO_SCHED_STDOUT" 'preflight cannot verify an external scheduler configuration' "multi-card existing scheduler boundary"

BAD_RBAC_OUT="$TMP_ROOT/out-multi-bad-rbac"
cp -R "$MULTI" "$BAD_RBAC_OUT"
"$PYTHON" - "$BAD_RBAC_OUT/scheduler/scheduler-rbac.yaml" <<'PY'
import pathlib, sys
path = pathlib.Path(sys.argv[1])
text = path.read_text(encoding="utf-8")
old = """  - apiGroups: ["resource.k8s.io"]
    resources: ["resourceclaims/status"]
    verbs: ["update", "patch"]
"""
assert old in text
path.write_bytes(text.replace(old, "").encode("utf-8"))
PY
FAKE="$TMP_ROOT/fake-multi-bad-rbac"
make_fake_multicard "$FAKE" "$FAKE_MAIN" "$MULTI"
expect_preflight_fail "multi-card scheduler RBAC missing status permissions" "lacks resourceclaims/status update/patch" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$BAD_RBAC_OUT"

BAD_PROFILE_OUT="$TMP_ROOT/out-multi-bad-profile"
cp -R "$MULTI" "$BAD_PROFILE_OUT"
"$PYTHON" - "$BAD_PROFILE_OUT/scheduler/scheduler-config.yaml" <<'PY'
import pathlib, sys
path = pathlib.Path(sys.argv[1])
text = path.read_text(encoding="utf-8")
assert "schedulerName: gpu-reconcile-scheduler" in text
path.write_bytes(text.replace("schedulerName: gpu-reconcile-scheduler", "schedulerName: other-scheduler").encode("utf-8"))
PY
FAKE="$TMP_ROOT/fake-multi-bad-profile"
make_fake_multicard "$FAKE" "$FAKE_MAIN" "$MULTI"
expect_preflight_fail "multi-card scheduler profile mismatch" "does not define schedulerName: gpu-reconcile-scheduler" "$FAKE" \
  --release gpu-reconcile-scheduler --output-dir "$BAD_PROFILE_OUT"

echo "test: deploy/active-loop passed=$passed failed=$failed"
if [ "$failed" -ne 0 ]; then
  exit 1
fi
