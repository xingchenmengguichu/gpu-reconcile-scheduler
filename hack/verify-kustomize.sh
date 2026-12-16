#!/usr/bin/env bash
# Render the kustomize base and overlays without a cluster and check the
# admission deployment contract: single replica, Recreate rollout, journal and
# audit PVC paths, trusted snapshot mount, auth Secret wiring, and component
# labels. Requires kubectl; skips with a notice when kubectl is unavailable.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
export MSYS_NO_PATHCONV=1
export MSYS2_ARG_CONV_EXCL='*'

if ! command -v kubectl >/dev/null 2>&1; then
  echo "kustomize: kubectl is unavailable; render checks skipped"
  exit 0
fi

fail() {
  echo "kustomize: $1" >&2
  exit 1
}

render() {
  kubectl kustomize "$1"
}

base="$(render deploy/kustomize/base)"
grep -q 'app.kubernetes.io/component: extender' <<<"$base" || fail "base extender component label missing"
grep -q 'path: /readyz' <<<"$base" || fail "base extender readiness probe missing"

dev="$(render deploy/kustomize/overlay/dev)"
grep -q 'namespace: gpu-reconcile-system' <<<"$dev" || fail "dev overlay namespace missing"

admission="$(render deploy/kustomize/overlay/dev-admission)"
grep -q '/usr/local/bin/gpu-reconcile-scheduler' <<<"$admission" || fail "admission binary command missing"
grep -q -- '- serve' <<<"$admission" || fail "admission serve subcommand missing"
grep -q 'type: Recreate' <<<"$admission" || fail "admission strategy must be Recreate"
grep -q 'replicas: 1' <<<"$admission" || fail "admission replicas must be 1"
grep -q -- '-journal=/var/lib/gpu-reconcile/leases.json' <<<"$admission" || fail "admission journal flag missing"
grep -q -- '-audit-log=/var/lib/gpu-reconcile/events.jsonl' <<<"$admission" || fail "admission audit log flag missing"
grep -q -- '-audit-max-bytes=104857600' <<<"$admission" || fail "admission audit rotation threshold missing"
grep -q -- '-audit-backups=5' <<<"$admission" || fail "admission audit rotation backup count missing"
grep -q -- '-telemetry-snapshot=/etc/gpu-reconcile/telemetry/snapshot.json' <<<"$admission" || fail "admission snapshot flag missing"
grep -q -- '-retention=24h' <<<"$admission" || fail "admission retention flag missing"
grep -q 'name: ADMISSION_AUTH_TOKEN' <<<"$admission" || fail "admission auth env missing"
grep -q 'name: gpu-reconcile-scheduler-admission-auth' <<<"$admission" || fail "admission auth secret reference missing"
grep -q 'kind: PersistentVolumeClaim' <<<"$admission" || fail "admission PVC missing"
grep -q 'claimName: gpu-reconcile-scheduler-admission-data' <<<"$admission" || fail "admission PVC claim missing"
grep -q 'mountPath: /var/lib/gpu-reconcile' <<<"$admission" || fail "admission PVC mount missing"
grep -q 'mountPath: /etc/gpu-reconcile/telemetry' <<<"$admission" || fail "admission snapshot mount missing"
grep -q 'name: gpu-reconcile-scheduler-admission-snapshot' <<<"$admission" || fail "admission snapshot configmap missing"
grep -q 'app.kubernetes.io/component: admission' <<<"$admission" || fail "admission component label missing"
grep -q 'readOnlyRootFilesystem: true' <<<"$admission" || fail "admission read-only root filesystem missing"
grep -q 'runAsNonRoot: true' <<<"$admission" || fail "admission non-root security context missing"
if grep -q 'app.kubernetes.io/component: extender' <<<"$admission"; then
  fail "admission overlay must not render extender resources"
fi
if grep -q -- '-admin-addr' <<<"$admission"; then
  fail "admission overlay must not render the extender admin listener"
fi

echo "kustomize: render fixtures passed"
