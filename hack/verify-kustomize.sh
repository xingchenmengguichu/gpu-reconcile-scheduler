#!/usr/bin/env bash
# Render the legacy admission-only kustomize base and overlays without a
# cluster and check the admission deployment contract: single replica, Recreate
# rollout, journal and audit PVC paths, trusted snapshot mount, auth Secret
# wiring, and component labels. The shared-token overlay is a legacy render
# sample; the supported active-loop installer is the Helm chart activeLoop
# profile, not kustomize. Requires kubectl; missing kubectl fails explicitly.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
export MSYS_NO_PATHCONV=1
export MSYS2_ARG_CONV_EXCL='*'

if ! command -v kubectl >/dev/null 2>&1; then
  echo "kustomize: kubectl is required but unavailable" >&2
  exit 1
fi

fail() {
  echo "kustomize: $1" >&2
  exit 1
}

check_security_context() {
  local py=python
  if ! "$py" -c 'import sys' >/dev/null 2>&1; then
    py=python3
  fi
  if ! "$py" -c 'import yaml' >/dev/null 2>&1; then
    fail "python with PyYAML is required for securityContext checks"
  fi
  "$py" hack/check_security_context.py "$@" || fail "rendered securityContext assertions failed"
}

render() {
  kubectl kustomize "$1"
}

base="$(render deploy/kustomize/base)"
grep -q 'app.kubernetes.io/component: extender' <<<"$base" || fail "base extender component label missing"
grep -q 'path: /readyz' <<<"$base" || fail "base extender readiness probe missing"
grep -q 'type: Recreate' <<<"$base" || fail "base extender strategy must be Recreate"

dev="$(render deploy/kustomize/overlay/dev)"
grep -q 'namespace: gpu-reconcile-system' <<<"$dev" || fail "dev overlay namespace missing"

admin_overlay="$(render deploy/kustomize/overlay/dev-admin)"
grep -q -- '-config=/etc/gpu-reconcile/config.json' <<<"$admin_overlay" || fail "admin overlay config flag missing"
grep -q -- '-admin-addr=:9091' <<<"$admin_overlay" || fail "admin overlay admin listener flag missing"
grep -q -- '-admin-tls-cert=/etc/extender-admin-tls/tls.crt' <<<"$admin_overlay" || fail "admin overlay TLS cert flag missing"
grep -q -- '-admin-tls-key=/etc/extender-admin-tls/tls.key' <<<"$admin_overlay" || fail "admin overlay TLS key flag missing"
grep -q 'name: EXTENDER_ADMIN_TOKEN' <<<"$admin_overlay" || fail "admin overlay admin token env missing"
grep -q 'name: gpu-reconcile-scheduler-admin' <<<"$admin_overlay" || fail "admin overlay admin token secret missing"
grep -q 'secretName: gpu-reconcile-scheduler-admin-tls' <<<"$admin_overlay" || fail "admin overlay TLS secret missing"
grep -q 'name: gpu-reconcile-scheduler-extender-config' <<<"$admin_overlay" || fail "admin overlay config ConfigMap missing"
grep -q '"config_version": "v1"' <<<"$admin_overlay" || fail "admin overlay config JSON missing"
grep -q 'containerPort: 9091' <<<"$admin_overlay" || fail "admin overlay admin container port missing"
grep -q 'port: 9091' <<<"$admin_overlay" || fail "admin overlay admin service port missing"
grep -q 'app.kubernetes.io/component: extender' <<<"$admin_overlay" || fail "admin overlay extender component label missing"
if grep -q 'app.kubernetes.io/component: admission' <<<"$admin_overlay"; then
  fail "admin overlay must not render admission resources"
fi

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
grep -q -- '-operation-timeout=5s' <<<"$admission" || fail "admission operation timeout flag missing"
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

hardened="$(render deploy/kustomize/overlay/dev-admission-hardened)"
grep -q -- '-auth-config=/etc/gpu-reconcile/auth/callers.json' <<<"$hardened" || fail "hardened overlay auth-config flag missing"
grep -q 'name: admission-auth-config' <<<"$hardened" || fail "hardened overlay auth-config volume/mount missing"
grep -q 'secretName: gpu-reconcile-scheduler-admission-auth-config' <<<"$hardened" || fail "hardened overlay auth-config secret missing"
if grep -q 'name: ADMISSION_AUTH_TOKEN' <<<"$hardened"; then
  fail "hardened overlay must not set ADMISSION_AUTH_TOKEN"
fi
grep -q -- '-tls-cert=/etc/gpu-reconcile/tls/tls.crt' <<<"$hardened" || fail "hardened overlay TLS cert flag missing"
grep -q -- '-tls-key=/etc/gpu-reconcile/tls/tls.key' <<<"$hardened" || fail "hardened overlay TLS key flag missing"
grep -q 'secretName: gpu-reconcile-scheduler-admission-tls' <<<"$hardened" || fail "hardened overlay TLS secret missing"
grep -q 'scheme: HTTPS' <<<"$hardened" || fail "hardened overlay probe scheme missing"
grep -q 'prometheus.io/scheme: https' <<<"$hardened" || fail "hardened overlay Prometheus scheme annotation missing"

# Kustomize is explicitly a legacy admission-only sample; the supported
# active-loop installer is the Helm chart activeLoop profile.
kustomize_readme="$(cat deploy/kustomize/admission/README.md)"
for expected in \
  'legacy, admission-only' \
  'supported active-loop installer' \
  'Helm chart `activeLoop` profile' \
  'rejects shared-token authentication' \
  'closed-loop installation claim'; do
  grep -Fq -- "$expected" <<<"$kustomize_readme" || fail "kustomize README missing boundary statement: $expected"
done
legacy_renders="$base$dev$admin_overlay$admission$hardened"
for forbidden in \
  'kind: MutatingWebhookConfiguration' \
  'lease-gate-controller' \
  'app.kubernetes.io/component: observer' \
  'activeLoop'; do
  if grep -Fq "$forbidden" <<<"$legacy_renders"; then
    fail "legacy kustomize renders must not include active-loop resource $forbidden"
  fi
done

tmp="$(mktemp -d ./.kustomize-fixture.XXXXXX)"
trap 'rm -rf "$tmp"' EXIT
printf '%s\n' "$base" >"$tmp/base.yaml"
printf '%s\n' "$dev" >"$tmp/dev.yaml"
printf '%s\n' "$admin_overlay" >"$tmp/admin.yaml"
printf '%s\n' "$admission" >"$tmp/admission.yaml"
printf '%s\n' "$hardened" >"$tmp/hardened.yaml"
check_security_context "$tmp/base.yaml" "$tmp/dev.yaml" "$tmp/admin.yaml" "$tmp/admission.yaml" "$tmp/hardened.yaml"

echo "kustomize: render fixtures passed"
