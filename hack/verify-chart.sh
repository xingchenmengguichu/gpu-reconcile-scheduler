#!/usr/bin/env bash
# Render the Helm chart with the fixtures that lock the configuration contract:
# no hardcoded margin/max-age flags, a writable admin telemetry directory, a
# collector security-context override, single-writer admission mode with a PVC,
# and a single job label shared by the ServiceMonitor and PrometheusRule.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
# Keep POSIX paths in --set values intact when run from Git Bash on Windows.
export MSYS_NO_PATHCONV=1
export MSYS2_ARG_CONV_EXCL='*'

if ! command -v helm >/dev/null 2>&1; then
  echo "chart: helm is required but unavailable" >&2
  exit 1
fi

chart="deploy/helm/gpu-reconcile-scheduler"
fail() {
  echo "chart: $1" >&2
  exit 1
}
render() {
  helm template gpu-reconcile-scheduler "$chart" --kube-version 1.35.0 "$@"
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

default="$(render)"
if grep -qE -- '(-margin-mib=|(^|[[:space:]])-max-age=)' <<<"$default"; then
  fail "default render must not hardcode margin or max-age flags"
fi
if grep -qE -- '(-reconcile-enabled=|-require-telemetry=|-interference-weight=|-gap-weight=|-packing-weight=|-form-policy=|-ownership-file=|-admin-auth-config=|-runtime-config-file=|-admin-client-ca=|-client-ca=|-declared-max-age-millis=|-require-freshness=|-allow-no-max-age=|-require-fresh-activation=|-require-activation-window=|-require-terminal-evidence=|-evidence-max-age=|-require-slice-accounting=)' <<<"$default"; then
  fail "default render must not hardcode extender override flags"
fi
if grep -q 'name: runtime-config' <<<"$default"; then
  fail "default render must not mount runtime-config"
fi
if grep -q 'admin-auth-config' <<<"$default"; then
  fail "default render must not mount admin auth config"
fi
grep -q 'type: Recreate' <<<"$default" || fail "extender Deployment must use Recreate rollout"
if grep -q -- '-rate-limit-' <<<"$default"; then
  fail "default render must omit -rate-limit flags"
fi
for forbidden in 'kind: MutatingWebhookConfiguration' 'lease-gate-controller' 'app.kubernetes.io/component: observer' 'activeLoop'; do
  if grep -Fq "$forbidden" <<<"$default"; then
    fail "default render must not include activeLoop resource $forbidden"
  fi
done

ownership="$(render --set ownership.file=/etc/gpu/ownership.json)"
grep -q -- '-ownership-file=/etc/gpu/ownership.json' <<<"$ownership" || fail "extender ownership file flag missing"
ownership_clean="$(render --set ownership.file=/etc/gpu/./ownership.json)"
grep -q -- '-ownership-file=/etc/gpu/ownership.json' <<<"$ownership_clean" || fail "ownership file path was not cleaned"

cfg="$(render --set config.existingConfigMap=extender-config)"
grep -q -- '-config=/etc/gpu-reconcile/config.json' <<<"$cfg" || fail "config flag missing"
if grep -q -- '-margin-mib=' <<<"$cfg"; then
  fail "config render overrides the config file margin with a flag"
fi

extender_values="$(render \
  --set extender.reconcileEnabled=true \
  --set extender.marginMiB=256 \
  --set extender.maxAge=5s \
  --set extender.requireTelemetry=true \
  --set extender.formPolicy=strict \
  --set extender.weights.interference=2 \
  --set extender.weights.gap=0 \
  --set extender.weights.packing=0.25)"
for expected in \
  '-reconcile-enabled=true' \
  '-margin-mib=256' \
  '-max-age=5s' \
  '-require-telemetry=true' \
  '-form-policy=strict' \
  '-interference-weight=2' \
  '-gap-weight=0' \
  '-packing-weight=0.25'; do
  grep -q -- "$expected" <<<"$extender_values" || fail "extender value flag $expected missing"
done
extender_override="$(render --set config.existingConfigMap=extender-config --set extender.marginMiB=256)"
grep -q -- '-config=/etc/gpu-reconcile/config.json' <<<"$extender_override" || fail "config flag missing with extender override"
grep -q -- '-margin-mib=256' <<<"$extender_override" || fail "extender.marginMiB flag must render with config file"
if grep -q -- '-reconcile-enabled=' <<<"$extender_override"; then
  fail "unset extender.reconcileEnabled must not render a flag"
fi
if render --set extender.maxAge= >/dev/null 2>&1; then
  :
else
  fail "extender.maxAge empty must not be rejected"
fi
if render --set extender.reconcileEnabled=false >/dev/null 2>&1; then
  fail "extender.reconcileEnabled=false must be rejected"
fi
if render --set extender.allowNoMaxAge=true >/dev/null 2>&1; then
  fail "extender.allowNoMaxAge=true must be rejected"
fi
for age in 0 0s 0ms 0m0s 0h0m0s -1s -1; do
  if render --set "extender.maxAge=$age" >/dev/null 2>&1; then
    fail "extender.maxAge=$age must be rejected as non-positive"
  fi
done
if render --set extender.marginMiB=-1 >/dev/null 2>&1; then
  fail "extender.marginMiB must reject negative values"
fi
if render --set extender.formPolicy=bogus >/dev/null 2>&1; then
  fail "extender.formPolicy must reject unknown values"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set extender.marginMiB=256 >/dev/null 2>&1; then
  fail "admission mode must reject extender.* overrides"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set extender.formPolicy=strict >/dev/null 2>&1; then
  fail "admission mode must reject extender.formPolicy"
fi
extender_freshness="$(render \
  --set extender.maxAge=5s \
  --set extender.declaredMaxAgeMillis=2000 \
  --set extender.requireFreshness=true \
  --set extender.requireSliceAccounting=true)"
for expected in \
  '-declared-max-age-millis=2000' \
  '-require-freshness=true' \
  '-require-slice-accounting=true'; do
  grep -q -- "$expected" <<<"$extender_freshness" || fail "extender freshness flag $expected missing"
done
if render --set extender.declaredMaxAgeMillis=-1 >/dev/null 2>&1; then
  fail "extender.declaredMaxAgeMillis must reject negative values"
fi
if render --set extender.requireFreshness=true --set extender.maxAge=0 >/dev/null 2>&1; then
  fail "extender.requireFreshness must reject zero maxAge without allowNoMaxAge"
fi
if render --set extender.requireFreshness=true --set extender.maxAge=5s --set extender.reconcileEnabled=false >/dev/null 2>&1; then
  fail "extender.requireFreshness must reject disabled reconcile"
fi
if render --set extender.requireSliceAccounting=true --set extender.reconcileEnabled=false >/dev/null 2>&1; then
  fail "extender.requireSliceAccounting must reject disabled reconcile"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set extender.declaredMaxAgeMillis=2000 >/dev/null 2>&1; then
  fail "admission mode must reject extender.declaredMaxAgeMillis"
fi

tmp="$(mktemp -d ./.chart-fixture.XXXXXX)"
fake_api_pid=""
cleanup() {
  if [[ -n "$fake_api_pid" ]]; then
    kill "$fake_api_pid" 2>/dev/null || true
    wait "$fake_api_pid" 2>/dev/null || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT
cat >"$tmp/extra.yaml" <<'EOF'
extraArgs:
  - -margin-mib=256
  - -max-age=5s
EOF
extra="$(render -f "$tmp/extra.yaml")"
grep -q -- '-margin-mib=256' <<<"$extra" || fail "extraArgs margin not rendered"
grep -q -- '-max-age=5s' <<<"$extra" || fail "extraArgs max-age not rendered"

admin="$(render --set admin.enabled=true --set admin.existingSecret=ci-admin)"
grep -q -- '-admin-addr=:9091' <<<"$admin" || fail "admin address missing"
grep -q -- '-telemetry-dir=/var/lib/gpu-reconcile/telemetry' <<<"$admin" || fail "admin telemetry dir flag missing"
grep -q 'name: telemetry-admin' <<<"$admin" || fail "admin telemetry volume missing"
grep -q 'emptyDir: {}' <<<"$admin" || fail "admin telemetry emptyDir missing"

dir="$(render --set admin.enabled=true --set admin.existingSecret=ci-admin --set telemetry.snapshotDir=/var/lib/telemetry)"
grep -q -- '-telemetry-dir=/var/lib/telemetry' <<<"$dir" || fail "snapshotDir not passed"
if grep -q -- '-telemetry-dir=/var/lib/gpu-reconcile/telemetry' <<<"$dir"; then
  fail "duplicate telemetry-dir flags"
fi

path="$(render --set admin.enabled=true --set admin.existingSecret=ci-admin --set telemetry.snapshotPath=/etc/snapshot.json)"
grep -q -- '-telemetry-snapshot=/etc/snapshot.json' <<<"$path" || fail "snapshotPath not passed"
if grep -q -- '-telemetry-dir=' <<<"$path"; then
  fail "telemetry-dir must not be set together with snapshotPath"
fi

collector="$(render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set collector.enabled=true \
  --set collector.image.repository=registry.example/collector \
  --set collector.image.tag=v1 \
  --set collector.securityContext.readOnlyRootFilesystem=false)"
grep -q 'image: "registry.example/collector:v1"' <<<"$collector" || fail "collector image override not rendered"

if collector_missing_image="$(render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set collector.enabled=true 2>&1)"; then
  fail "collector.enabled without an explicit image must fail to render"
fi
grep -q 'collector.image.repository' <<<"$collector_missing_image" || fail "collector missing-image error must name collector.image.repository"
if render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set collector.enabled=true \
  --set collector.image.repository=registry.example/collector >/dev/null 2>&1; then
  fail "collector.enabled without collector.image.tag must fail to render"
fi
if render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set collector.enabled=true \
  --set collector.image.tag=v1 >/dev/null 2>&1; then
  fail "collector.enabled without collector.image.repository must fail to render"
fi
grep -q 'readOnlyRootFilesystem: false' <<<"$collector" || fail "collector security override not rendered"
grep -q 'runAsNonRoot: true' <<<"$collector" || fail "collector runAsNonRoot missing"
grep -q 'runAsUser: 65532' <<<"$collector" || fail "collector runAsUser missing"
grep -q 'type: RuntimeDefault' <<<"$collector" || fail "collector seccomp profile missing"

collector_ca="$(render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set collector.enabled=true \
  --set collector.image.repository=registry.example/collector \
  --set collector.image.tag=v1 \
  --set collector.pushCA=/etc/ssl/custom-ca.pem)"
grep -q -- '-push-ca "/etc/ssl/custom-ca.pem"' <<<"$collector_ca" || fail "collector push CA flag missing"
if render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set telemetry.snapshotPath=/etc/snapshot.json \
  --set collector.enabled=true \
  --set collector.image.repository=registry.example/collector \
  --set collector.image.tag=v1 >/dev/null 2>&1; then
  fail "collector with default admin pushURL must reject telemetry.snapshotPath"
fi
collector_dir="$(render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set telemetry.snapshotDir=/var/lib/telemetry \
  --set collector.enabled=true \
  --set collector.image.repository=registry.example/collector \
  --set collector.image.tag=v1)"
grep -q -- '-telemetry-dir=/var/lib/telemetry' <<<"$collector_dir" || fail "collector with writable snapshotDir must render telemetry-dir"

admin_tls="$(render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set admin.tls.enabled=true --set admin.tls.secretName=ci-admin-tls)"
grep -q -- '-admin-tls-cert=/etc/extender-admin-tls/tls.crt' <<<"$admin_tls" || fail "admin TLS cert flag missing"
grep -q -- '-admin-tls-key=/etc/extender-admin-tls/tls.key' <<<"$admin_tls" || fail "admin TLS key flag missing"
grep -q 'secretName: ci-admin-tls' <<<"$admin_tls" || fail "admin TLS secret missing"
grep -q 'name: admin-tls' <<<"$admin_tls" || fail "admin TLS volume mount missing"

admin_collector="$(render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set admin.tls.enabled=true --set admin.tls.secretName=ci-admin-tls \
  --set collector.enabled=true \
  --set collector.image.repository=registry.example/collector \
  --set collector.image.tag=v1 \
  --set collector.pushCA=/etc/ssl/custom-ca.pem)"
grep -q 'https://gpu-reconcile-scheduler:9091/admin/telemetry' <<<"$admin_collector" || fail "collector default push URL did not switch to https with admin TLS"
grep -q -- '-push-ca "/etc/ssl/custom-ca.pem"' <<<"$admin_collector" || fail "collector push CA flag missing with admin TLS"
if render --set admin.tls.enabled=true --set admin.tls.secretName=ci-admin-tls >/dev/null 2>&1; then
  fail "admin TLS must require admin.enabled=true"
fi
if render --set admin.enabled=true --set admin.existingSecret=ci-admin --set admin.tls.enabled=true >/dev/null 2>&1; then
  fail "admin TLS must require admin.tls.secretName"
fi

admin_ingest="$(render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set admin.ingestTokenKey=ingest-token \
  --set collector.enabled=true \
  --set collector.image.repository=registry.example/collector \
  --set collector.image.tag=v1)"
grep -q 'EXTENDER_ADMIN_INGEST_TOKEN' <<<"$admin_ingest" || fail "admin ingest token env not rendered"
grep -q 'key: ingest-token' <<<"$admin_ingest" || fail "collector/admin ingest key not rendered"
grep -q -- '-push-token-env EXTENDER_ADMIN_INGEST_TOKEN' <<<"$admin_ingest" || fail "collector push token env not switched to ingest token"
if render --set admin.ingestTokenKey=ingest-token >/dev/null 2>&1; then
  fail "admin.ingestTokenKey must require admin.enabled=true"
fi

admin_auth="$(render --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth)"
grep -q -- '-admin-auth-config=/etc/gpu-reconcile/admin-auth/identities.json' <<<"$admin_auth" || fail "admin auth config flag missing"
grep -q 'name: admin-auth-config' <<<"$admin_auth" || fail "admin auth config volume or mount missing"
grep -q 'secretName: ci-admin-auth' <<<"$admin_auth" || fail "admin auth config secret reference missing"
grep -q 'readOnly: true' <<<"$admin_auth" || fail "admin auth config mount must be read-only"
if grep -q 'EXTENDER_ADMIN_TOKEN' <<<"$admin_auth"; then
  fail "admin auth config mode must not render EXTENDER_ADMIN_TOKEN"
fi
if grep -q 'EXTENDER_ADMIN_INGEST_TOKEN' <<<"$admin_auth"; then
  fail "admin auth config mode must not render the ingest token env"
fi
admin_auth_custom="$(render \
  --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth \
  --set admin.authConfigKey=named.json \
  --set admin.authConfigMountPath=/etc/gpu/admin-auth/)"
grep -q -- '-admin-auth-config=/etc/gpu/admin-auth/named.json' <<<"$admin_auth_custom" || fail "custom admin auth config key/path not rendered"
grep -q 'mountPath: /etc/gpu/admin-auth' <<<"$admin_auth_custom" || fail "custom admin auth config mountPath was not cleaned"
if render --set admin.authConfigSecret=ci-admin-auth >/dev/null 2>&1; then
  fail "admin.authConfigSecret must require admin.enabled=true"
fi
if render --set admin.enabled=true --set admin.existingSecret=ci-admin --set admin.authConfigSecret=ci-admin-auth >/dev/null 2>&1; then
  fail "admin.authConfigSecret and admin.existingSecret must be mutually exclusive"
fi
if render --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth --set admin.ingestTokenKey=ingest-token >/dev/null 2>&1; then
  fail "admin.ingestTokenKey must be rejected with admin.authConfigSecret"
fi
if render --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth --set admin.tokenKey=custom >/dev/null 2>&1; then
  fail "admin.tokenKey override must be rejected with admin.authConfigSecret"
fi
if render --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth --set admin.authConfigKey= >/dev/null 2>&1; then
  fail "admin.authConfigSecret must require admin.authConfigKey"
fi
if render --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth --set admin.authConfigKey=../identities.json >/dev/null 2>&1; then
  fail "admin.authConfigSecret must reject a key with a path separator"
fi
if render --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth --set admin.authConfigMountPath=relative/path >/dev/null 2>&1; then
  fail "admin.authConfigMountPath must be absolute"
fi
if render --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth --set admin.authConfigMountPath=/etc/extender-admin-tls --set admin.tls.enabled=true --set admin.tls.secretName=ci-admin-tls >/dev/null 2>&1; then
  fail "admin.authConfigMountPath must not collide with the admin TLS mount"
fi
if render --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth --set admin.authConfigMountPath=/etc/extender-tls --set tls.enabled=true --set tls.secretName=ci-tls >/dev/null 2>&1; then
  fail "admin.authConfigMountPath must not collide with the API TLS mount"
fi
if render --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth --set admin.authConfigMountPath=/var/lib/gpu-reconcile/telemetry >/dev/null 2>&1; then
  fail "admin.authConfigMountPath must not collide with admin.telemetryDir"
fi

runtime_config="$(render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set admin.runtimeConfigFile=/var/lib/gpu-reconcile/runtime-config/runtime-config.json)"
grep -q -- '-runtime-config-file=/var/lib/gpu-reconcile/runtime-config/runtime-config.json' <<<"$runtime_config" || fail "runtime config file flag missing"
grep -q 'name: runtime-config' <<<"$runtime_config" || fail "runtime config volume or mount missing"
grep -q 'mountPath: /var/lib/gpu-reconcile/runtime-config' <<<"$runtime_config" || fail "runtime config mount path missing"
grep -q 'claimName: gpu-reconcile-scheduler-runtime-config' <<<"$runtime_config" || fail "runtime config PVC claim missing"
grep -q 'kind: PersistentVolumeClaim' <<<"$runtime_config" || fail "runtime config PVC not rendered"
grep -q 'helm.sh/resource-policy: keep' <<<"$runtime_config" || fail "runtime config PVC keep policy missing"
runtime_config_existing="$(render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set admin.runtimeConfigFile=/var/lib/gpu-reconcile/runtime-config/runtime-config.json \
  --set admin.runtimeConfig.existingClaim=ci-runtime-config)"
grep -q 'claimName: ci-runtime-config' <<<"$runtime_config_existing" || fail "existing runtime config claim not rendered"
if grep -q 'kind: PersistentVolumeClaim' <<<"$runtime_config_existing"; then
  fail "existing runtime config claim must not create a PVC"
fi
if render --set admin.runtimeConfigFile=/var/lib/gpu-reconcile/runtime-config/runtime-config.json >/dev/null 2>&1; then
  fail "admin.runtimeConfigFile must require admin.enabled=true"
fi
if render --set admin.enabled=true --set admin.existingSecret=ci-admin --set admin.runtimeConfigFile=/tmp/runtime-config.json >/dev/null 2>&1; then
  fail "admin.runtimeConfigFile must be under admin.runtimeConfig.mountPath"
fi
if render --set admin.enabled=true --set admin.existingSecret=ci-admin --set admin.runtimeConfigFile=relative.json >/dev/null 2>&1; then
  fail "admin.runtimeConfigFile must be absolute"
fi
if render --set admin.enabled=true --set admin.existingSecret=ci-admin --set admin.runtimeConfigFile=/var/lib/gpu-reconcile/runtime-config/runtime.json --set admin.runtimeConfig.mountPath=relative >/dev/null 2>&1; then
  fail "admin.runtimeConfig.mountPath must be absolute"
fi
if render --set admin.enabled=true --set admin.existingSecret=ci-admin --set admin.runtimeConfigFile=/var/lib/gpu-reconcile/telemetry/runtime.json --set admin.runtimeConfig.mountPath=/var/lib/gpu-reconcile/telemetry >/dev/null 2>&1; then
  fail "admin.runtimeConfig.mountPath must not collide with admin.telemetryDir"
fi

admin_client_ca="$(render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set admin.tls.enabled=true --set admin.tls.secretName=ci-admin-tls \
  --set admin.tls.clientCASecret=ci-admin-client-ca)"
grep -q -- '-admin-client-ca=/etc/extender-admin-client-ca/ca.crt' <<<"$admin_client_ca" || fail "admin client CA flag missing"
grep -q 'name: admin-client-ca' <<<"$admin_client_ca" || fail "admin client CA volume or mount missing"
grep -q 'mountPath: /etc/extender-admin-client-ca' <<<"$admin_client_ca" || fail "admin client CA mount path missing"
grep -q 'secretName: ci-admin-client-ca' <<<"$admin_client_ca" || fail "admin client CA secret missing"
if render --set admin.enabled=true --set admin.existingSecret=ci-admin --set admin.tls.clientCASecret=ci-admin-client-ca >/dev/null 2>&1; then
  fail "admin.tls.clientCASecret must require admin.tls.enabled=true"
fi
if render --set admin.enabled=true --set admin.existingSecret=ci-admin --set admin.tls.enabled=true --set admin.tls.secretName=ci-admin-tls --set admin.tls.clientCASecret=ci-admin-client-ca --set admin.tls.clientCAMountPath=relative >/dev/null 2>&1; then
  fail "admin.tls.clientCAMountPath must be absolute"
fi
if render --set admin.enabled=true --set admin.existingSecret=ci-admin --set admin.tls.enabled=true --set admin.tls.secretName=ci-admin-tls --set admin.tls.clientCASecret=ci-admin-client-ca --set admin.tls.clientCAKey=../ca.crt >/dev/null 2>&1; then
  fail "admin.tls.clientCAKey must be a single file name"
fi
if render --set admin.enabled=true --set admin.existingSecret=ci-admin --set admin.tls.enabled=true --set admin.tls.secretName=ci-admin-tls --set admin.tls.clientCASecret=ci-admin-client-ca --set admin.tls.clientCAMountPath=/etc/extender-admin-tls >/dev/null 2>&1; then
  fail "admin.tls.clientCAMountPath must not collide with admin TLS mount"
fi
admin_auth_collector="$(render \
  --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth \
  --set collector.enabled=true \
  --set collector.existingSecret=ci-collector-token \
  --set collector.image.repository=registry.example/collector \
  --set collector.image.tag=v1)"
grep -q 'name: ci-collector-token' <<<"$admin_auth_collector" || fail "collector token secret missing in admin auth config mode"
if render \
  --set admin.enabled=true --set admin.authConfigSecret=ci-admin-auth \
  --set collector.enabled=true \
  --set collector.image.repository=registry.example/collector \
  --set collector.image.tag=v1 >/dev/null 2>&1; then
  fail "collector with admin.authConfigSecret must require collector.existingSecret"
fi

monitor_tls="$(render \
  --set tls.enabled=true --set tls.secretName=ci-tls \
  --set observability.serviceMonitor.enabled=true \
  --set observability.serviceMonitor.tlsConfig.ca.secret.name=ci-ca)"
grep -q 'scheme: https' <<<"$monitor_tls" || fail "ServiceMonitor TLS scheme missing"
grep -q 'tlsConfig:' <<<"$monitor_tls" || fail "ServiceMonitor tlsConfig missing"
grep -q 'name: ci-ca' <<<"$monitor_tls" || fail "ServiceMonitor CA secret missing"

admission="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token)"
grep -q 'command:.*serve' <<<"$admission" || fail "admission serve command missing"
if grep -q -- '-form-policy=' <<<"$admission"; then
  fail "default admission render must omit -form-policy"
fi
if grep -q -- '-ownership-file=' <<<"$admission"; then
  fail "default admission render must omit -ownership-file"
fi
admission_ownership="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set ownership.file=/etc/gpu/ownership.json)"
grep -q -- '-ownership-file=/etc/gpu/ownership.json' <<<"$admission_ownership" || fail "admission ownership file flag missing"
if grep -q -- '-rate-limit-' <<<"$admission"; then
  fail "default admission render must omit -rate-limit flags"
fi
admission_rate_limited="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.rateLimit.perSecond=2.5 --set admission.rateLimit.burst=4)"
grep -q -- '-rate-limit-per-second=2.5' <<<"$admission_rate_limited" || fail "admission rate limit per-second flag missing"
grep -q -- '-rate-limit-burst=4' <<<"$admission_rate_limited" || fail "admission rate limit burst flag missing"
admission_rate_burst_only="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.rateLimit.burst=3)"
grep -q -- '-rate-limit-per-second=0' <<<"$admission_rate_burst_only" || fail "admission burst-only rate limit missing zero per-second flag"
grep -q -- '-rate-limit-burst=3' <<<"$admission_rate_burst_only" || fail "admission burst-only rate limit burst flag missing"
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set admission.allowUnauthenticated=true --set admission.rateLimit.perSecond=1 --set admission.rateLimit.burst=1 >/dev/null 2>&1; then
  fail "admission.rateLimit must require authenticated callers"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.rateLimit.perSecond=-1 --set admission.rateLimit.burst=1 >/dev/null 2>&1; then
  fail "admission.rateLimit must reject negative perSecond"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.rateLimit.perSecond=1 >/dev/null 2>&1; then
  fail "admission.rateLimit must require positive burst when enabled"
fi
if render --set admission.rateLimit.perSecond=1 --set admission.rateLimit.burst=1 >/dev/null 2>&1; then
  fail "extender mode must reject admission.rateLimit"
fi
admission_strict="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.formPolicy=strict)"
grep -q -- '-form-policy=strict' <<<"$admission_strict" || fail "admission.formPolicy=strict flag missing"
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.formPolicy=bogus >/dev/null 2>&1; then
  fail "admission.formPolicy must reject unknown values"
fi
admission_freshness="$(render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set admission.maxAge=5s \
  --set admission.declaredMaxAgeMillis=2000 \
  --set admission.requireFreshness=true \
  --set admission.requireFreshActivation=true \
  --set admission.requireActivationWindow=true \
  --set admission.requireTerminalEvidence=true \
  --set admission.requireSliceAccounting=true)"
for expected in \
  '-declared-max-age-millis=2000' \
  '-require-freshness=true' \
  '-require-fresh-activation=true' \
  '-require-activation-window=true' \
  '-require-terminal-evidence=true' \
  '-require-slice-accounting=true'; do
  grep -q -- "$expected" <<<"$admission_freshness" || fail "admission freshness flag $expected missing"
done
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.declaredMaxAgeMillis=-1 >/dev/null 2>&1; then
  fail "admission.declaredMaxAgeMillis must reject negative values"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.requireFreshness=true --set admission.maxAge=0 >/dev/null 2>&1; then
  fail "admission.requireFreshness must reject zero maxAge without allowNoMaxAge"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.allowNoMaxAge=true >/dev/null 2>&1; then
  fail "admission.allowNoMaxAge=true must be rejected"
fi
for age in 0 0s 0ms 0m0s 0h0m0s -1s -1; do
  if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set "admission.maxAge=$age" >/dev/null 2>&1; then
    fail "admission.maxAge=$age must be rejected as non-positive"
  fi
done
grep -q 'type: Recreate' <<<"$admission" || fail "admission strategy must be Recreate"
grep -q -- '-journal=/var/lib/gpu-reconcile/leases.json' <<<"$admission" || fail "admission journal flag missing"
grep -q -- '-telemetry-snapshot=/etc/gpu/snapshot.json' <<<"$admission" || fail "admission snapshot flag missing"
grep -q -- '-retention=24h' <<<"$admission" || fail "admission retention flag missing"
grep -q -- '-operation-timeout=5s' <<<"$admission" || fail "admission operation timeout flag missing"
grep -q -- '-audit-log=/var/lib/gpu-reconcile/events.jsonl' <<<"$admission" || fail "admission audit log flag missing"
grep -q -- '-audit-max-bytes=104857600' <<<"$admission" || fail "admission audit rotation threshold missing"
grep -q -- '-audit-backups=5' <<<"$admission" || fail "admission audit rotation backup count missing"
grep -q -- 'ADMISSION_AUTH_TOKEN' <<<"$admission" || fail "admission auth env missing"
grep -q 'name: admission-data' <<<"$admission" || fail "admission data volume missing"
grep -q 'claimName: gpu-reconcile-scheduler-admission' <<<"$admission" || fail "admission PVC claim missing"
grep -q 'kind: PersistentVolumeClaim' <<<"$admission" || fail "admission PVC not rendered"
grep -q 'helm.sh/resource-policy: keep' <<<"$admission" || fail "admission PVC keep policy missing"
grep -q 'app.kubernetes.io/component: admission' <<<"$admission" || fail "admission component label missing"

claim="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set admission.persistence.existingClaim=ci-claim --set auth.existingSecret=ci-admission-token)"
grep -q 'claimName: ci-claim' <<<"$claim" || fail "existing admission claim not rendered"
if grep -q 'kind: PersistentVolumeClaim' <<<"$claim"; then
  fail "existing admission claim must not create a PVC"
fi

dir_snapshot="$(render --set admission.enabled=true --set admission.telemetry.snapshotDir=/etc/gpu/snapshots --set auth.existingSecret=ci-admission-token)"
grep -q -- '-telemetry-dir=/etc/gpu/snapshots' <<<"$dir_snapshot" || fail "admission snapshot directory flag missing"

if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set admission.journalPath=/tmp/leases.json >/dev/null 2>&1; then
  fail "admission mode must reject a journal path outside the PVC mount"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set admission.journalPath=/var/lib/gpu-reconcile/../etc/leases.json >/dev/null 2>&1; then
  fail "admission mode must clean and reject a journal path escaping the PVC mount"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set admission.auditLog=/tmp/events.jsonl >/dev/null 2>&1; then
  fail "admission mode must reject an audit log path outside the PVC mount"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set admission.auditLog=/var/lib/gpu-reconcile/../events.jsonl >/dev/null 2>&1; then
  fail "admission mode must clean and reject an audit log path escaping the PVC mount"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set admission.auditLog=/var/lib/gpu-reconcile/leases.json >/dev/null 2>&1; then
  fail "admission mode must reject auditLog equal to journalPath"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set admission.auditLog=/var/lib/gpu-reconcile/leases.json.lock >/dev/null 2>&1; then
  fail "admission mode must reject auditLog colliding with the journal writer lock"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set admission.auditLog=/var/lib/gpu-reconcile/leases.json.restore-in-progress >/dev/null 2>&1; then
  fail "admission mode must reject auditLog colliding with the journal restore marker"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set admission.journalPath=/var/lib/gpu-reconcile/events.jsonl.1 >/dev/null 2>&1; then
  fail "admission mode must reject a journal path in the audit segment namespace"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-token --set admission.journalPath=/etc/gpu/snapshot.json >/dev/null 2>&1; then
  fail "admission mode must reject journalPath equal to telemetry.snapshotPath"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/var/lib/gpu-reconcile/events.jsonl --set auth.existingSecret=ci-token >/dev/null 2>&1; then
  fail "admission mode must reject snapshotPath equal to auditLog"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/var/lib/gpu-reconcile/events.jsonl.1 --set auth.existingSecret=ci-token >/dev/null 2>&1; then
  fail "admission mode must reject a snapshot path in the audit segment namespace"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/var/lib/gpu-reconcile/leases.json.lock --set auth.existingSecret=ci-token >/dev/null 2>&1; then
  fail "admission mode must reject a snapshot path colliding with the journal writer lock"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set admission.authConfigSecret=ci-callers --set admission.authConfigMountPath=/var/lib/gpu-reconcile --set admission.authConfigKey=leases.json >/dev/null 2>&1; then
  fail "admission mode must reject authConfig path equal to journalPath"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu-reconcile/auth/callers.json --set admission.authConfigSecret=ci-callers >/dev/null 2>&1; then
  fail "admission mode must reject snapshotPath equal to mounted authConfig path"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set admission.authConfigSecret=ci-callers --set admission.authConfigKey=../leases.json >/dev/null 2>&1; then
  fail "admission mode must reject an authConfigKey containing path separators"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotDir=/var/lib/gpu-reconcile --set auth.existingSecret=ci-token >/dev/null 2>&1; then
  fail "admission mode must reject snapshotDir containing the json journal path"
fi
cleaned="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/./snapshot.json --set auth.existingSecret=ci-admission-token --set admission.journalPath=/var/lib/gpu-reconcile/./leases.json --set admission.auditLog=/var/lib/gpu-reconcile/./events.jsonl)"
grep -q -- '-journal=/var/lib/gpu-reconcile/leases.json' <<<"$cleaned" || fail "admission journal path was not cleaned"
grep -q -- '-audit-log=/var/lib/gpu-reconcile/events.jsonl' <<<"$cleaned" || fail "admission audit log path was not cleaned"
grep -q -- '-telemetry-snapshot=/etc/gpu/snapshot.json' <<<"$cleaned" || fail "admission telemetry snapshot path was not cleaned"
no_audit="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.auditLog=)"
if grep -q -- '-audit-log=' <<<"$no_audit"; then
  fail "empty admission.auditLog should not pass -audit-log"
fi
if grep -q -- '-audit-max-bytes=' <<<"$no_audit"; then
  fail "empty admission.auditLog should not pass rotation flags"
fi
no_rotation="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.auditMaxBytes=0)"
grep -q -- '-audit-log=/var/lib/gpu-reconcile/events.jsonl' <<<"$no_rotation" || fail "audit log flag missing with rotation disabled"
if grep -q -- '-audit-max-bytes=' <<<"$no_rotation"; then
  fail "zero admission.auditMaxBytes should not pass rotation flags"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.auditMaxBytes=-1 >/dev/null 2>&1; then
  fail "admission mode must reject negative auditMaxBytes"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.auditBackups=0 >/dev/null 2>&1; then
  fail "admission mode must reject zero auditBackups when rotation is enabled"
fi
compressed_audit="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.auditCompress=true)"
grep -q -- '-audit-compress=true' <<<"$compressed_audit" || fail "admission audit compression flag missing"
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.auditCompress=true --set admission.auditMaxBytes=0 >/dev/null 2>&1; then
  fail "admission mode must reject auditCompress without positive auditMaxBytes"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.auditCompress=true --set admission.auditLog= >/dev/null 2>&1; then
  fail "admission mode must reject auditCompress without auditLog"
fi
callers="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set admission.authConfigSecret=ci-callers)"
grep -q -- '-auth-config=/etc/gpu-reconcile/auth/callers.json' <<<"$callers" || fail "admission auth-config flag missing"
grep -q 'name: admission-auth-config' <<<"$callers" || fail "admission auth-config volume or mount missing"
grep -q 'secretName: ci-callers' <<<"$callers" || fail "admission auth-config secret reference missing"
if grep -q 'ADMISSION_AUTH_TOKEN' <<<"$callers"; then
  fail "admission auth-config mode must not set ADMISSION_AUTH_TOKEN"
fi
custom_callers="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set admission.authConfigSecret=ci-callers --set admission.authConfigKey=named.json --set admission.authConfigMountPath=/etc/gpu/auth/)"
grep -q -- '-auth-config=/etc/gpu/auth/named.json' <<<"$custom_callers" || fail "custom auth-config key/path not rendered"
grep -q 'mountPath: /etc/gpu/auth' <<<"$custom_callers" || fail "custom auth-config mountPath was not cleaned"
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set admission.authConfigSecret=ci-callers --set admission.authConfigMountPath=/var/lib/gpu-reconcile >/dev/null 2>&1; then
  fail "admission mode must reject authConfigMountPath equal to the persistence mount"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set admission.authConfigSecret=ci-callers --set admission.authConfigMountPath=/var/lib/gpu-reconcile/auth >/dev/null 2>&1; then
  fail "admission mode must reject authConfigMountPath nested under the persistence mount"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set admission.authConfigSecret=ci-callers --set admission.authConfigMountPath=/etc/extender-tls --set tls.enabled=true --set tls.secretName=ci-tls >/dev/null 2>&1; then
  fail "admission mode must reject authConfigMountPath colliding with TLS mount"
fi
cleaned_mounts="$(render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set admission.authConfigSecret=ci-callers --set admission.persistence.mountPath=/var/lib/gpu-reconcile/./data --set admission.journalPath=/var/lib/gpu-reconcile/data/leases.json --set admission.auditLog=/var/lib/gpu-reconcile/data/events.jsonl --set admission.authConfigMountPath=/etc/gpu/./auth)"
grep -q 'mountPath: /var/lib/gpu-reconcile/data' <<<"$cleaned_mounts" || fail "admission persistence mountPath was not cleaned"
grep -q -- '-auth-config=/etc/gpu/auth/callers.json' <<<"$cleaned_mounts" || fail "cleaned auth-config flag missing"
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.authConfigSecret=ci-callers >/dev/null 2>&1; then
  fail "admission mode must reject both auth.existingSecret and admission.authConfigSecret"
fi
if render --set admission.authConfigSecret=ci-callers >/dev/null 2>&1; then
  fail "extender mode must reject admission.authConfigSecret"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set admission.authConfigSecret=ci-callers --set admission.authConfigKey= >/dev/null 2>&1; then
  fail "admission mode must reject an empty authConfigKey"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json >/dev/null 2>&1; then
  fail "admission mode must require auth or explicit unauthenticated opt-in"
fi
if render --set admission.enabled=true --set admin.enabled=true >/dev/null 2>&1; then
  fail "admission mode must reject admin.enabled"
fi

admission_client_ca="$(render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set tls.enabled=true --set tls.secretName=ci-tls \
  --set tls.clientCASecret=ci-admission-client-ca)"
grep -q -- '-client-ca=/etc/gpu-reconcile/tls-client-ca/ca.crt' <<<"$admission_client_ca" || fail "admission client CA flag missing"
grep -q 'name: admission-client-ca' <<<"$admission_client_ca" || fail "admission client CA volume or mount missing"
grep -q 'mountPath: /etc/gpu-reconcile/tls-client-ca' <<<"$admission_client_ca" || fail "admission client CA mount path missing"
grep -q 'secretName: ci-admission-client-ca' <<<"$admission_client_ca" || fail "admission client CA secret missing"
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set tls.clientCASecret=ci-admission-client-ca >/dev/null 2>&1; then
  fail "tls.clientCASecret must require tls.enabled=true"
fi
if render --set tls.enabled=true --set tls.secretName=ci-tls --set tls.clientCASecret=ci-admission-client-ca >/dev/null 2>&1; then
  fail "tls.clientCASecret must be rejected in extender mode"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set tls.enabled=true --set tls.secretName=ci-tls --set tls.clientCASecret=ci-admission-client-ca --set tls.clientCAMountPath=/etc/extender-tls >/dev/null 2>&1; then
  fail "tls.clientCAMountPath must not collide with admission TLS mount"
fi
if render --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set tls.enabled=true --set tls.secretName=ci-tls --set tls.clientCASecret=ci-admission-client-ca --set tls.clientCAKey=../ca.crt >/dev/null 2>&1; then
  fail "tls.clientCAKey must be a single file name"
fi
if render --set admission.enabled=true --set admission.etcd.enabled=true --set admission.etcd.prefix=ci --set admission.etcd.endpoints[0]=https://etcd:2379 --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.auditLog= --set tls.enabled=true --set tls.secretName=ci-tls --set tls.clientCASecret=ci-admission-client-ca >/dev/null 2>&1; then
  fail "tls.clientCASecret must be rejected in admission.etcd mode"
fi
etcd_req=(
  --set admission.enabled=true
  --set admission.etcd.enabled=true
  --set admission.etcd.prefix=ci-admission
  --set admission.etcd.replicas=2
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json
  --set auth.existingSecret=ci-admission-token
  --set admission.auditLog=
)
etcd="$(render "${etcd_req[@]}" \
  --set 'admission.etcd.endpoints[0]=https://etcd-0:2379' \
  --set 'admission.etcd.endpoints[1]=https://etcd-1:2379')"
grep -Fq 'command: ["/usr/local/bin/serve-etcd"]' <<<"$etcd" || fail "admission etcd command missing"
if grep -Fq 'command: ["/usr/local/bin/gpu-reconcile-scheduler", "serve"]' <<<"$etcd"; then
  fail "admission etcd mode must not use the file serve command"
fi
grep -Fq 'replicas: 2' <<<"$etcd" || fail "admission etcd replica count missing"
grep -Fq -- '-etcd-endpoints=https://etcd-0:2379,https://etcd-1:2379' <<<"$etcd" || fail "admission etcd endpoints flag missing"
grep -Fq -- '-etcd-prefix=ci-admission' <<<"$etcd" || fail "admission etcd prefix flag missing"
grep -Fq -- '-etcd-ttl=10s' <<<"$etcd" || fail "admission etcd TTL flag missing"
grep -Fq -- '-telemetry-snapshot=/etc/gpu/snapshot.json' <<<"$etcd" || fail "admission etcd snapshot flag missing"
if grep -Fq -- '-form-policy=' <<<"$etcd"; then
  fail "default admission etcd render must omit -form-policy"
fi
if grep -Fq -- '-ownership-file=' <<<"$etcd"; then
  fail "default admission etcd render must omit -ownership-file"
fi
etcd_ownership="$(render "${etcd_req[@]}" \
  --set 'admission.etcd.endpoints[0]=https://etcd-0:2379' \
  --set ownership.file=/etc/gpu/ownership.json)"
grep -Fq -- '-ownership-file=/etc/gpu/ownership.json' <<<"$etcd_ownership" || fail "admission etcd ownership file flag missing"
if grep -Fq -- '-rate-limit-' <<<"$etcd"; then
  fail "default admission etcd render must omit -rate-limit flags"
fi
etcd_rate_limited="$(render "${etcd_req[@]}" \
  --set 'admission.etcd.endpoints[0]=https://etcd-0:2379' \
  --set admission.rateLimit.perSecond=5 \
  --set admission.rateLimit.burst=10)"
grep -Fq -- '-rate-limit-per-second=5' <<<"$etcd_rate_limited" || fail "admission etcd rate limit per-second flag missing"
grep -Fq -- '-rate-limit-burst=10' <<<"$etcd_rate_limited" || fail "admission etcd rate limit burst flag missing"
etcd_strict="$(render "${etcd_req[@]}" \
  --set 'admission.etcd.endpoints[0]=https://etcd-0:2379' \
  --set admission.formPolicy=strict \
  --set admission.declaredMaxAgeMillis=2000 \
  --set admission.requireFreshness=true \
  --set admission.requireFreshActivation=true \
  --set admission.requireActivationWindow=true \
  --set admission.requireTerminalEvidence=true \
  --set admission.requireSliceAccounting=true)"
for expected in \
  '-form-policy=strict' \
  '-declared-max-age-millis=2000' \
  '-require-freshness=true' \
  '-require-fresh-activation=true' \
  '-require-activation-window=true' \
  '-require-terminal-evidence=true' \
  '-require-slice-accounting=true'; do
  grep -Fq -- "$expected" <<<"$etcd_strict" || fail "admission etcd strict flag $expected missing"
done
if grep -Fq -- '-require-terminal-evidence=' <<<"$etcd"; then
  fail "default admission etcd render must omit strict flags"
fi
grep -Fq 'readinessProbe:' <<<"$etcd" || fail "admission etcd readiness probe missing"
grep -Fq 'ADMISSION_AUTH_TOKEN' <<<"$etcd" || fail "admission etcd API auth env missing"
if grep -Fq -- '-etcd-holder=' <<<"$etcd"; then
  fail "admission etcd mode must omit a static holder by default"
fi
for forbidden in '-journal=' '-audit-log=' '-audit-max-bytes=' '-audit-backups=' '-audit-compress='; do
  if grep -Fq -- "$forbidden" <<<"$etcd"; then
    fail "admission etcd mode must not render $forbidden"
  fi
done
for forbidden in 'kind: PersistentVolumeClaim' 'name: admission-data' 'claimName:' 'livenessProbe:'; do
  if grep -Fq "$forbidden" <<<"$etcd"; then
    fail "admission etcd mode must not render $forbidden"
  fi
done

etcd_tls="$(render "${etcd_req[@]}" \
  --set 'admission.etcd.endpoints[0]=https://etcd-0:2379' \
  --set admission.etcd.tls.enabled=true \
  --set admission.etcd.tls.existingSecret=ci-etcd-tls \
  --set admission.etcd.auth.existingSecret=ci-etcd-auth)"
grep -Fq -- '-etcd-ca=/etc/gpu-reconcile/etcd-tls/ca.crt' <<<"$etcd_tls" || fail "admission etcd CA flag missing"
grep -Fq -- '-etcd-cert=/etc/gpu-reconcile/etcd-tls/tls.crt' <<<"$etcd_tls" || fail "admission etcd cert flag missing"
grep -Fq -- '-etcd-key=/etc/gpu-reconcile/etcd-tls/tls.key' <<<"$etcd_tls" || fail "admission etcd key flag missing"
grep -Fq 'name: admission-etcd-tls' <<<"$etcd_tls" || fail "admission etcd TLS volume missing"
grep -Fq 'mountPath: /etc/gpu-reconcile/etcd-tls' <<<"$etcd_tls" || fail "admission etcd TLS mount missing"
grep -Fq 'secretName: ci-etcd-tls' <<<"$etcd_tls" || fail "admission etcd TLS secret missing"
grep -Fq 'name: ETCD_USERNAME' <<<"$etcd_tls" || fail "admission etcd username env missing"
grep -Fq 'name: ETCD_PASSWORD' <<<"$etcd_tls" || fail "admission etcd password env missing"
grep -Fq 'key: username' <<<"$etcd_tls" || fail "admission etcd username key missing"
grep -Fq 'key: password' <<<"$etcd_tls" || fail "admission etcd password key missing"

etcd_single="$(render "${etcd_req[@]}" \
  --set 'admission.etcd.endpoints[0]=https://etcd-0:2379' \
  --set admission.etcd.replicas=1 \
  --set admission.etcd.holder=ci-static)"
grep -Fq -- '-etcd-holder=ci-static' <<<"$etcd_single" || fail "admission etcd single-replica static holder not rendered"

if render --set admission.etcd.enabled=true --set admission.etcd.prefix=ci --set admission.etcd.endpoints[0]=https://etcd:2379 --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci >/dev/null 2>&1; then
  fail "admission etcd mode must require admission.enabled=true"
fi
if render "${etcd_req[@]}" >/dev/null 2>&1; then
  fail "admission etcd mode must require endpoints"
fi
if render "${etcd_req[@]}" --set 'admission.etcd.endpoints[0]=https://etcd:2379' --set admission.etcd.prefix= >/dev/null 2>&1; then
  fail "admission etcd mode must require a prefix"
fi
if render "${etcd_req[@]}" --set 'admission.etcd.endpoints[0]=https://etcd:2379' --set admission.etcd.replicas=0 >/dev/null 2>&1; then
  fail "admission etcd mode must reject replicas=0"
fi
if render "${etcd_req[@]}" --set 'admission.etcd.endpoints[0]=https://etcd:2379' --set admission.etcd.holder=ci-static >/dev/null 2>&1; then
  fail "admission etcd mode must reject a static holder with replicas > 1"
fi
if render "${etcd_req[@]}" --set 'admission.etcd.endpoints[0]=https://etcd:2379' --set admission.auditLog=/var/lib/gpu-reconcile/events.jsonl >/dev/null 2>&1; then
  fail "admission etcd mode must reject a non-empty auditLog"
fi
if render "${etcd_req[@]}" --set 'admission.etcd.endpoints[0]=https://etcd:2379' --set admission.etcd.tls.enabled=true >/dev/null 2>&1; then
  fail "admission etcd TLS must require a Secret"
fi
if render "${etcd_req[@]}" --set 'admission.etcd.endpoints[0]=https://etcd:2379' --set admission.etcd.auth.existingSecret=ci-etcd --set admission.etcd.auth.usernameKey= >/dev/null 2>&1; then
  fail "admission etcd auth must require credential key names"
fi
if render "${etcd_req[@]}" --set 'admission.etcd.endpoints[0]=https://etcd:2379' --set admission.telemetry.snapshotPath= >/dev/null 2>&1; then
  fail "admission etcd mode must require a snapshot source"
fi
if render "${etcd_req[@]}" --set 'admission.etcd.endpoints[0]=https://etcd:2379' --set admission.telemetry.snapshotDir=/etc/gpu/snapshots >/dev/null 2>&1; then
  fail "admission etcd mode must reject snapshotPath and snapshotDir together"
fi

# Multi-replica etcd availability: PDB and non-blocking preferred separation by
# default; single-replica, file, and legacy modes render none of them.
for forbidden in 'kind: PodDisruptionBudget' 'podAntiAffinity:' 'topologySpreadConstraints:'; do
  if grep -Fq "$forbidden" <<<"$default"; then
    fail "default extender render must not include $forbidden"
  fi
  if grep -Fq "$forbidden" <<<"$admission"; then
    fail "admission file render must not include $forbidden"
  fi
done
grep -Fq 'kind: PodDisruptionBudget' <<<"$etcd" || fail "multi-replica admission etcd PDB missing"
grep -Fq 'minAvailable: 1' <<<"$etcd" || fail "multi-replica admission etcd PDB minAvailable missing"
grep -Fq 'preferredDuringSchedulingIgnoredDuringExecution:' <<<"$etcd" || fail "multi-replica admission etcd preferred anti-affinity missing"
grep -Fq 'topologySpreadConstraints:' <<<"$etcd" || fail "multi-replica admission etcd topology spread missing"
grep -Fq 'whenUnsatisfiable: ScheduleAnyway' <<<"$etcd" || fail "multi-replica admission etcd topology spread must be non-blocking by default"
grep -Fq 'topologyKey: kubernetes.io/hostname' <<<"$etcd" || fail "multi-replica admission etcd topology key missing"

etcd_single_availability="$(render "${etcd_req[@]}" \
  --set 'admission.etcd.endpoints[0]=https://etcd-0:2379' \
  --set admission.etcd.replicas=1)"
for forbidden in 'kind: PodDisruptionBudget' 'podAntiAffinity:' 'topologySpreadConstraints:'; do
  if grep -Fq "$forbidden" <<<"$etcd_single_availability"; then
    fail "single-replica admission etcd render must not include $forbidden"
  fi
done

etcd_hard_separation="$(render "${etcd_req[@]}" \
  --set 'admission.etcd.endpoints[0]=https://etcd-0:2379' \
  --set admission.etcd.replicas=3 \
  --set admission.etcd.availability.podDisruptionBudget.minAvailable=2 \
  --set admission.etcd.availability.podAntiAffinity.mode=required \
  --set admission.etcd.availability.podAntiAffinity.topologyKey=topology.kubernetes.io/zone \
  --set admission.etcd.availability.topologySpread.whenUnsatisfiable=DoNotSchedule \
  --set admission.etcd.availability.topologySpread.maxSkew=2 \
  --set admission.etcd.availability.topologySpread.topologyKey=topology.kubernetes.io/zone)"
grep -Fq 'minAvailable: 2' <<<"$etcd_hard_separation" || fail "admission etcd PDB minAvailable override missing"
grep -Fq 'requiredDuringSchedulingIgnoredDuringExecution:' <<<"$etcd_hard_separation" || fail "admission etcd required anti-affinity opt-in missing"
grep -Fq 'whenUnsatisfiable: DoNotSchedule' <<<"$etcd_hard_separation" || fail "admission etcd DoNotSchedule opt-in missing"
grep -Fq 'maxSkew: 2' <<<"$etcd_hard_separation" || fail "admission etcd topology spread maxSkew override missing"
grep -Fq 'topologyKey: topology.kubernetes.io/zone' <<<"$etcd_hard_separation" || fail "admission etcd topology key override missing"
if grep -Fq 'preferredDuringSchedulingIgnoredDuringExecution:' <<<"$etcd_hard_separation"; then
  fail "admission etcd required anti-affinity must replace preferred"
fi

etcd_no_availability="$(render "${etcd_req[@]}" \
  --set 'admission.etcd.endpoints[0]=https://etcd-0:2379' \
  --set admission.etcd.availability.podDisruptionBudget.enabled=false \
  --set admission.etcd.availability.podAntiAffinity.enabled=false \
  --set admission.etcd.availability.topologySpread.enabled=false)"
for forbidden in 'kind: PodDisruptionBudget' 'podAntiAffinity:' 'topologySpreadConstraints:'; do
  if grep -Fq "$forbidden" <<<"$etcd_no_availability"; then
    fail "disabled admission etcd availability must not include $forbidden"
  fi
done

for invalid in \
  'admission.etcd.availability.podDisruptionBudget.minAvailable=0' \
  'admission.etcd.availability.podDisruptionBudget.minAvailable=2' \
  'admission.etcd.availability.podDisruptionBudget.minAvailable=one' \
  'admission.etcd.availability.podAntiAffinity.mode=soft' \
  'admission.etcd.availability.podAntiAffinity.topologyKey=' \
  'admission.etcd.availability.topologySpread.whenUnsatisfiable=Maybe' \
  'admission.etcd.availability.topologySpread.maxSkew=0' \
  'admission.etcd.availability.topologySpread.topologyKey='; do
  if render "${etcd_req[@]}" \
    --set 'admission.etcd.endpoints[0]=https://etcd:2379' \
    --set "$invalid" >/dev/null 2>&1; then
    fail "admission etcd availability must reject $invalid"
  fi
done

mon="$(render --set observability.serviceMonitor.enabled=true --set observability.prometheusRule.enabled=true)"
grep -q 'jobLabel: app.kubernetes.io/component' <<<"$mon" || fail "service monitor jobLabel missing"
grep -q 'app.kubernetes.io/component: extender' <<<"$mon" || fail "service component label missing"
grep -q 'up{job="extender"} == 0' <<<"$mon" || fail "prometheus rule job label does not match"

mon_admission="$(render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set observability.serviceMonitor.enabled=true \
  --set observability.prometheusRule.enabled=true)"
grep -q 'app.kubernetes.io/component: admission' <<<"$mon_admission" || fail "admission component label missing"
grep -q 'up{job="admission"} == 0' <<<"$mon_admission" || fail "admission down rule job label does not match"
grep -q 'admission_errors_total' <<<"$mon_admission" || fail "admission error-rate rule missing"
if grep -q 'up{job="extender"} == 0' <<<"$mon_admission"; then
  fail "admission mode must not render extender down rule"
fi
for rule in \
  scheduler:extender_request_rate:5m \
  scheduler:extender_error_ratio:5m \
  scheduler:reconcile_reject_ratio:5m \
  scheduler:admission_request_rate:5m \
  scheduler:admission_error_ratio:5m; do
  grep -q "record: $rule" <<<"$mon" || fail "extender-mode PrometheusRule is missing recording rule $rule"
  grep -q "record: $rule" <<<"$mon_admission" || fail "admission-mode PrometheusRule is missing recording rule $rule"
done

if grep -q 'ReservationControllerDown' <<<"$mon"; then
  fail "reservation rules must not render when the controller is disabled"
fi

rc_req=(
  --set admission.enabled=true
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json
  --set auth.existingSecret=ci-admission-token
  --set reservationController.enabled=true
  --set reservationController.image.repository=registry.example/reservation-controller
  --set reservationController.image.tag=v1
  --set reservationController.inputsConfigMap=ci-reservation-inputs
)
rc="$(render "${rc_req[@]}" \
  --set reservationController.createWorkloads=true \
  --set reservationController.attributeDomain=gpu.example.io \
  --set reservationController.deviceType=real-gpu \
  --set 'reservationController.allowedPodImages={registry.example/app@sha256:abc}' \
  --set reservationController.tls.enabled=true \
  --set reservationController.tls.existingSecret=ci-rc-tls \
  --set reservationController.serviceMonitorTLSConfig.ca.secret.name=ci-rc-ca \
  --set observability.serviceMonitor.enabled=true \
  --set observability.prometheusRule.enabled=true \
  --set networkPolicy.enabled=true)"
grep -Fq 'type: Recreate' <<<"$rc" || fail "reservation-controller rollout must use Recreate"
grep -Fq 'helm.sh/resource-policy: keep' <<<"$rc" || fail "reservation-controller PVC keep policy missing"
grep -Fq 'fsGroup: 65532' <<<"$rc" || fail "reservation-controller fsGroup missing"
grep -Fq -- 'path: /readyz' <<<"$rc" || fail "reservation-controller readiness probe missing"
grep -Fq -- '-metrics-tls-cert=/etc/gpu-reconcile/control-tls/tls.crt' <<<"$rc" || fail "reservation-controller TLS cert flag missing"
grep -Fq -- '-metrics-tls-key=/etc/gpu-reconcile/control-tls/tls.key' <<<"$rc" || fail "reservation-controller TLS key flag missing"
grep -Fq -- '-attribute-domain=gpu.example.io' <<<"$rc" || fail "reservation-controller attribute domain missing"
grep -Fq -- '-device-type=real-gpu' <<<"$rc" || fail "reservation-controller device type missing"
grep -Fq -- '-allowed-pod-images=registry.example/app@sha256:abc' <<<"$rc" || fail "reservation-controller allowed image list missing"
grep -Fq 'name: ci-reservation-inputs' <<<"$rc" || fail "reservation-controller input ConfigMap missing"
grep -Fq 'resources: ["nodes"]' <<<"$rc" || fail "reservation-controller node RBAC missing"
grep -Fq 'port: 9092' <<<"$rc" || fail "reservation-controller metrics NetworkPolicy port missing"
grep -Fq 'ReservationControllerDown' <<<"$rc" || fail "reservation-controller alert rule missing"
grep -Fq 'name: ci-rc-ca' <<<"$rc" || fail "reservation-controller ServiceMonitor CA secret missing"

rc_state="$(render "${rc_req[@]}" \
  --set reservationController.inputsConfigMap= \
  --set reservationController.allowStateVolumeInputs=true)"
if grep -Fq 'name: inputs' <<<"$rc_state"; then
  fail "reservation-controller state-volume inputs must not mount a ConfigMap"
fi
if render "${rc_req[@]}" --set reservationController.inputsConfigMap= >/dev/null 2>&1; then
  fail "reservation-controller must require inputsConfigMap or state-volume inputs"
fi
if render "${rc_req[@]}" --set admission.enabled=false >/dev/null 2>&1; then
  fail "reservation-controller must require admission or an explicit admissionURL"
fi
rc_url="$(render "${rc_req[@]}" \
  --set admission.enabled=false \
  --set reservationController.admissionURL=http://admission.example:8080)"
grep -Fq -- '-admission-url=http://admission.example:8080' <<<"$rc_url" || fail "reservation-controller explicit admission URL missing"
if render "${rc_req[@]}" --set reservationController.tls.enabled=true >/dev/null 2>&1; then
  fail "reservation-controller TLS must require a Secret"
fi
if render "${rc_req[@]}" --set reservationController.createWorkloads=true --set reservationController.deviceMapFile= >/dev/null 2>&1; then
  fail "reservation-controller createWorkloads must require a device map"
fi
rc_optin="$(render "${rc_req[@]}" \
  --set reservationController.holdSafePlanning=true \
  --set reservationController.strictHardEnd=true)"
grep -Fq -- '-hold-safe-planning' <<<"$rc_optin" || fail "reservation-controller hold-safe-planning flag missing"
grep -Fq -- '-strict-hard-end' <<<"$rc_optin" || fail "reservation-controller strict-hard-end flag missing"
admission_terminal="$(render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set admission.requireTerminalEvidence=true)"
grep -Fq -- '-require-terminal-evidence=true' <<<"$admission_terminal" || fail "admission require-terminal-evidence flag missing"
grep -Fq -- '-evidence-max-age=30s' <<<"$admission_terminal" || fail "admission evidence-max-age default missing"
admission_evidence="$(render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set admission.evidenceMaxAge=45s)"
grep -Fq -- '-evidence-max-age=45s' <<<"$admission_evidence" || fail "admission evidence-max-age override missing"
if render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set admission.evidenceMaxAge=0s >/dev/null 2>&1; then
  fail "admission.evidenceMaxAge must reject zero"
fi
etcd_admission_terminal="$(render "${etcd_req[@]}" --set 'admission.etcd.endpoints[0]=https://etcd:2379' --set admission.requireTerminalEvidence=true)"
grep -Fq -- '-require-terminal-evidence=true' <<<"$etcd_admission_terminal" || fail "admission etcd require-terminal-evidence flag missing"
grep -Fq -- '-evidence-max-age=30s' <<<"$etcd_admission_terminal" || fail "admission etcd evidence-max-age flag missing"
if render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set admission.requireTerminalEvidence=true \
  --set leaseController.enabled=true \
  --set leaseController.image.repository=registry.example/lease-controller \
  --set leaseController.image.tag=ci \
  --set leaseController.requireTerminalEvidence=false >/dev/null 2>&1; then
  fail "admission.requireTerminalEvidence with leaseController enabled must require leaseController.requireTerminalEvidence=true"
fi

collector_clean="$(render \
  --set admin.enabled=true --set admin.existingSecret=ci-admin \
  --set collector.enabled=true \
  --set collector.image.repository=registry.example/collector \
  --set collector.image.tag=v1)"
lease_controller="$(render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set leaseController.enabled=true \
  --set leaseController.image.repository=registry.example/lease-controller \
  --set leaseController.image.tag=ci \
  --set leaseController.admissionExistingSecret=ci-admission-token \
  --set leaseController.requireTerminalEvidence=true)"
for expected in \
  'app.kubernetes.io/component: lease-controller' \
  '-role=owner' \
  '-require-terminal-evidence=true' \
  '-metrics-addr=0.0.0.0:9093' \
  'kind: ClusterRoleBinding' \
  'readOnlyRootFilesystem: true' \
  'name: ADMISSION_TOKEN'; do
  grep -Fq -- "$expected" <<<"$lease_controller" || fail "lease-controller fixture missing $expected"
done
lease_observer="$(render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set leaseController.enabled=true \
  --set leaseController.role=observer \
  --set leaseController.image.repository=registry.example/lease-controller \
  --set leaseController.image.tag=ci \
  --set leaseController.admissionExistingSecret=ci-observer-token \
  --set leaseController.leaseReadExistingSecret=ci-read-token \
  --set leaseController.deviceReleaseSnapshot=/var/lib/gpu-reconcile/telemetry/telemetry.json \
  --set leaseController.requireTerminalEvidence=true)"
for expected in \
  '-role=observer' \
  '-require-terminal-evidence=true' \
  '-device-release-snapshot=/var/lib/gpu-reconcile/telemetry/telemetry.json' \
  '-lease-read-url=http://gpu-reconcile-scheduler:8080' \
  '-lease-read-token-env=ADMISSION_READ_TOKEN' \
  'name: ADMISSION_OBSERVER_TOKEN' \
  'name: ADMISSION_READ_TOKEN' \
  'key: read-token'; do
  grep -Fq -- "$expected" <<<"$lease_observer" || fail "lease-observer fixture missing $expected"
done
lease_observer_custom="$(render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set leaseController.enabled=true \
  --set leaseController.role=observer \
  --set leaseController.image.repository=registry.example/lease-controller \
  --set leaseController.image.tag=ci \
  --set leaseController.admissionExistingSecret=ci-observer-token \
  --set leaseController.leaseReadExistingSecret=ci-read-token \
  --set leaseController.leaseReadURL=http://reader.example:8080 \
  --set leaseController.leaseReadTokenEnv=CUSTOM_READ_TOKEN \
  --set leaseController.leaseReadTokenKey=reader-key \
  --set leaseController.leaseReadCA=/etc/gpu-reconcile/read-ca.pem \
  --set leaseController.deviceReleaseSnapshot=/var/lib/gpu-reconcile/telemetry/telemetry.json \
  --set leaseController.requireTerminalEvidence=true)"
for expected in \
  '-lease-read-url=http://reader.example:8080' \
  '-lease-read-token-env=CUSTOM_READ_TOKEN' \
  '-lease-read-ca=/etc/gpu-reconcile/read-ca.pem' \
  'name: CUSTOM_READ_TOKEN' \
  'key: reader-key'; do
  grep -Fq -- "$expected" <<<"$lease_observer_custom" || fail "lease-observer custom fixture missing $expected"
done
if render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set leaseController.enabled=true \
  --set leaseController.role=observer \
  --set leaseController.image.repository=registry.example/lease-controller \
  --set leaseController.image.tag=ci \
  --set leaseController.admissionExistingSecret=ci-observer-token \
  --set leaseController.deviceReleaseSnapshot=/var/lib/gpu-reconcile/telemetry/telemetry.json >/dev/null 2>&1; then
  fail "lease-controller observer role must require leaseReadExistingSecret"
fi
if render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set leaseController.enabled=true \
  --set leaseController.role=observer \
  --set leaseController.image.repository=registry.example/lease-controller \
  --set leaseController.image.tag=ci >/dev/null 2>&1; then
  fail "lease-controller observer role must require deviceReleaseSnapshot"
fi
if render --set leaseController.enabled=true --set leaseController.image.repository=registry.example/lease-controller --set leaseController.image.tag=ci >/dev/null 2>&1; then
  fail "lease-controller must require admission or an explicit admissionURL"
fi
placement_controller="$(render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set placementController.enabled=true \
  --set placementController.image.repository=registry.example/placement-controller \
  --set placementController.image.tag=ci \
  --set placementController.admissionExistingSecret=ci-admission-token \
  --set placementController.inputsConfigMap=ci-placement-inputs \
  --set placementController.requestFile=/etc/gpu-reconcile/placement/request.json \
  --set placementController.telemetrySnapshot=/etc/gpu-reconcile/placement/snapshot.json \
  --set placementController.deviceMapFile=/etc/gpu-reconcile/placement/device-map.json \
  --set placementController.createPod=true)"
for expected in \
  'app.kubernetes.io/component: placement-controller' \
  'kind: Job' \
  '-create-pod=true' \
  'name: ci-placement-inputs' \
  'readOnlyRootFilesystem: true'; do
  grep -Fq -- "$expected" <<<"$placement_controller" || fail "placement-controller fixture missing $expected"
done
if render --set placementController.enabled=true --set placementController.image.repository=registry.example/placement-controller --set placementController.image.tag=ci >/dev/null 2>&1; then
  fail "placement-controller must require request/snapshot/device-map inputs"
fi
# Active-loop profile: all five components, digest-pinned images, named
# callers, persistent journal, webhook TLS/CA/namespace selector, strict
# lease-aware flags, shared atomic telemetry volume, and fail-closed validation.
active_digest="sha256:$(printf 'a%.0s' {1..64})"
active_loop_base_req=(
  --set activeLoop.enabled=true
  --set activeLoop.node=node-a
  --set activeLoop.card=gpu-0
  --set activeLoop.credentials.existingSecret=ci-active-credentials
  --set activeLoop.leaseGateController.webhook.tls.existingSecret=ci-webhook-tls
  --set activeLoop.leaseGateController.webhook.caBundle=Y2ktY2EtYnVuZGxl
  --set image.digest="$active_digest"
  --set leaseController.image.repository=registry.example/lease-controller
  --set leaseController.image.digest="$active_digest"
  --set leaseGateController.image.repository=registry.example/lease-gate-controller
  --set leaseGateController.image.digest="$active_digest"
  --set collector.image.repository=registry.example/collector
  --set collector.image.digest="$active_digest"
)
active_loop_req=(
  "${active_loop_base_req[@]}"
  --set activeLoop.telemetry.hostPath=/var/lib/gpu-reconcile/telemetry
)
active_loop="$(render "${active_loop_req[@]}")"
active_loop_repeat="$(render "${active_loop_req[@]}")"
active_loop_webhook_path="$(render "${active_loop_req[@]}" \
  --set activeLoop.leaseGateController.webhook.path=/mutate)"
active_loop_collector_changed="$(render "${active_loop_req[@]}" \
  --set activeLoop.collector.interval=10s)"
active_loop_collector_interval_minutes="$(render "${active_loop_req[@]}" \
  --set activeLoop.collector.interval=1m30s)"
active_loop_exempt="$(render "${active_loop_req[@]}" \
  --set 'activeLoop.leaseGateController.webhook.exemptNamespaces={kube-system, monitoring-system}')"
active_loop_exempt_duplicate="$(render "${active_loop_req[@]}" \
  --set 'activeLoop.leaseGateController.webhook.exemptNamespaces={kube-system, kube-system, monitoring-system}')"
active_loop_observer_override="$(render "${active_loop_req[@]}" \
  --set activeLoop.observer.deviceReleaseSource=allocator \
  --set activeLoop.observer.deviceReleaseSnapshot=/var/lib/gpu-reconcile/telemetry/observer-snapshot.json)"
active_loop_gate_metrics="$(render "${active_loop_req[@]}" \
  --set leaseGateController.metricsPort=9194)"
if grep -q -- '-webhook-exempt-namespaces=' <<<"$active_loop"; then
  fail "default activeLoop render must omit -webhook-exempt-namespaces"
fi
grep -Fq -- '-webhook-exempt-namespaces=kube-system,monitoring-system' <<<"$active_loop_exempt" || fail "activeLoop exemptNamespaces flag missing or not normalized"
if grep -Fq -- '-webhook-exempt-namespaces=kube-system, monitoring-system' <<<"$active_loop_exempt"; then
  fail "activeLoop exemptNamespaces flag must be comma-separated without spaces"
fi
grep -Fq -- '-webhook-exempt-namespaces=kube-system,monitoring-system' <<<"$active_loop_exempt_duplicate" || fail "activeLoop duplicate exempt namespaces must collapse like runtime validation"
grep -Fq -- '-device-release-source=static-capacity' <<<"$active_loop" || fail "activeLoop observer default device release source missing"
grep -Fq -- '-device-release-source=allocator' <<<"$active_loop_observer_override" || fail "activeLoop observer deviceReleaseSource override not rendered"
grep -Fq -- '-declared-source "static-capacity"' <<<"$active_loop_observer_override" || fail "observer source override must not change collector declared source"
if [[ "$active_loop" != "$active_loop_repeat" ]]; then
  fail "activeLoop render must be deterministic for identical values"
fi
grep -Fq 'path: /mutate' <<<"$active_loop_webhook_path" || fail "activeLoop explicit /mutate webhook path not rendered"
grep -Fq 'checksum/collector-config:' <<<"$active_loop" || fail "activeLoop collector DaemonSet must carry checksum/collector-config annotation"
active_loop_checksum="$(grep -F -- 'checksum/collector-config:' <<<"$active_loop" | head -n1)"
repeat_checksum="$(grep -F -- 'checksum/collector-config:' <<<"$active_loop_repeat" | head -n1)"
changed_checksum="$(grep -F -- 'checksum/collector-config:' <<<"$active_loop_collector_changed" | head -n1)"
if [[ "$active_loop_checksum" != "$repeat_checksum" ]]; then
  fail "activeLoop collector checksum must be stable for identical values"
fi
if [[ "$active_loop_checksum" == "$changed_checksum" ]]; then
  fail "activeLoop collector checksum must change when collector values change"
fi
grep -Fq 'sleep 10' <<<"$active_loop_collector_changed" || fail "activeLoop collector interval override missing from script"
if grep -Fq 'sleep 10s' <<<"$active_loop_collector_changed"; then
  fail "activeLoop collector interval must render integer seconds"
fi
grep -Fq 'sleep 90' <<<"$active_loop_collector_interval_minutes" || fail "activeLoop 1m30s interval must render sleep 90"
if grep -Fq 'sleep 1m30s' <<<"$active_loop_collector_interval_minutes"; then
  fail "activeLoop 1m30s interval must not render the raw duration"
fi
grep -Fq -- '-metrics-addr=0.0.0.0:9194' <<<"$active_loop_gate_metrics" || fail "activeLoop gate metrics port override missing"
grep -Fq 'prometheus.io/port: "9194"' <<<"$active_loop_gate_metrics" || fail "activeLoop gate metrics scrape annotation override missing"
grep -Fq 'prometheus.io/path: "/metrics"' <<<"$active_loop_gate_metrics" || fail "activeLoop gate metrics scrape path missing"
grep -Fq 'containerPort: 9194' <<<"$active_loop_gate_metrics" || fail "activeLoop gate metrics container port override missing"
grep -Fq 'port: 9194' <<<"$active_loop_gate_metrics" || fail "activeLoop gate metrics Service port override missing"
for expected in \
  'kind: MutatingWebhookConfiguration' \
  'kind: PersistentVolumeClaim' \
  'kind: DaemonSet' \
  'name: gpu-reconcile-scheduler-admission' \
  'name: gpu-reconcile-scheduler-lease-gate-controller' \
  'name: gpu-reconcile-scheduler-observer' \
  'name: gpu-reconcile-scheduler-collector' \
  'helm.sh/resource-policy: keep' \
  'ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler@sha256:' \
  'registry.example/lease-controller@sha256:' \
  'registry.example/lease-gate-controller@sha256:' \
  'registry.example/collector@sha256:' \
  '-addr=:8080' \
  '-journal=/var/lib/gpu-reconcile/journal/leases.json' \
  '-telemetry-snapshot=/var/lib/gpu-reconcile/telemetry/snapshot.json' \
  '-margin-mib=512' \
  '-max-age=30s' \
  '-declared-max-age-millis=30000' \
  '-require-freshness=true' \
  '-require-fresh-activation=true' \
  '-require-terminal-evidence=true' \
  '-evidence-max-age=30s' \
  '-max-live-leases-per-card=1' \
  '-auth-config=/etc/gpu-reconcile/auth/callers.json' \
  '-audit-log=/var/lib/gpu-reconcile/journal/events.jsonl' \
  '-lease-admission-url=http://gpu-reconcile-scheduler-admission:8080' \
  '-lease-token-env=ADMISSION_LEASE_TOKEN' \
  '-require-lease' \
  '-require-telemetry=true' \
  '-admission-token-env=ADMISSION_TOKEN' \
  '-node=node-a' \
  '-card=gpu-0' \
  '-namespace=default' \
  '-webhook-scheduler-name=gpu-reconcile-scheduler' \
  '-webhook-enforce-scheduler=true' \
  '-unscheduled-timeout=5m' \
  '-webhook-listen=:9443' \
  '-webhook-cert=/etc/webhook-tls/tls.crt' \
  '-webhook-key=/etc/webhook-tls/tls.key' \
  '-metrics-addr=0.0.0.0:9094' \
  'prometheus.io/port: "9094"' \
  '-role=observer' \
  '-admission-token-env=ADMISSION_OBSERVER_TOKEN' \
  '-lease-read-url=http://gpu-reconcile-scheduler-admission:8080' \
  '-lease-read-token-env=ADMISSION_READ_TOKEN' \
  '-device-release-snapshot=/var/lib/gpu-reconcile/telemetry/snapshot.json' \
  '-device-release-source=static-capacity' \
  '-device-release-max-age=30s' \
  '-device-release-baseline-used-mib=0' \
  '-device-release-baseline-used-slices=0' \
  '-metrics-addr=0.0.0.0:9093' \
  'nvidia-smi --query-gpu=index,memory.total,memory.used,memory.free,uuid,pci.bus_id' \
  '-declared-source "static-capacity"' \
  '-output "/var/lib/gpu-reconcile/telemetry/snapshot.json"' \
  'caBundle: Y2ktY2EtYnVuZGxl' \
  'failurePolicy: Fail' \
  'sideEffects: None' \
  'reinvocationPolicy: Never' \
  'admissionReviewVersions: ["v1"]' \
  'namespaceSelector:' \
  'kubernetes.io/metadata.name: "default"' \
  'key: owner-token' \
  'key: observer-token' \
  'key: reader-token' \
  'secretName: ci-webhook-tls' \
  'readOnly: true' \
  'verbs: ["get", "list", "watch", "patch", "delete"]' \
  'maxUnavailable: 0' \
  'type: Recreate' \
  'path: /readyz' \
  'path: /healthz'; do
  grep -Fq -- "$expected" <<<"$active_loop" || fail "activeLoop fixture missing $expected"
done
if grep -Fq 'ADMISSION_AUTH_TOKEN' <<<"$active_loop"; then
  fail "activeLoop admission must not render the legacy shared token environment"
fi
if grep -Fq 'kind: Secret' <<<"$active_loop"; then
  fail "activeLoop must reference existing Secrets and never render plaintext Secret objects"
fi
if grep -Fq -- '-push-url' <<<"$active_loop"; then
  fail "activeLoop collector must write the shared snapshot volume, not push to admin"
fi
telemetry_mounts="$(grep -Fc 'path: /var/lib/gpu-reconcile/telemetry' <<<"$active_loop" || true)"
if [[ "$telemetry_mounts" -lt 4 ]]; then
  fail "activeLoop shared telemetry hostPath must be mounted by admission, extender, observer, and collector"
fi

active_loop_custom="$(render "${active_loop_req[@]}" \
  --namespace active-loop-ns \
  --set activeLoop.admission.persistence.existingClaim=ci-journal \
  --set activeLoop.telemetry.existingClaim=ci-telemetry \
  --set activeLoop.telemetry.hostPath= \
  --set 'activeLoop.leaseGateController.webhook.exemptionLabel=gpu-reconcile.io/exempt=true')"
for expected in \
  'claimName: ci-journal' \
  'claimName: ci-telemetry' \
  '-webhook-exemption-label=gpu-reconcile.io/exempt=true' \
  'namespace: active-loop-ns' \
  'kubernetes.io/metadata.name: "active-loop-ns"'; do
  grep -Fq -- "$expected" <<<"$active_loop_custom" || fail "activeLoop custom fixture missing $expected"
done
if grep -Fq 'kind: PersistentVolumeClaim' <<<"$active_loop_custom"; then
  fail "activeLoop existing claims must not render a PVC"
fi
if grep -Fq 'hostPath:' <<<"$active_loop_custom"; then
  fail "activeLoop existing telemetry claim must not render hostPath"
fi

active_loop_claim="$(render "${active_loop_base_req[@]}" \
  --set activeLoop.telemetry.existingClaim=ci-telemetry)"
grep -Fq 'claimName: ci-telemetry' <<<"$active_loop_claim" || fail "activeLoop existingClaim-only telemetry fixture missing claim"
if grep -Fq 'hostPath:' <<<"$active_loop_claim"; then
  fail "activeLoop existingClaim-only telemetry fixture must not render hostPath"
fi

cat >"$tmp/active-loop-webhook.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: default
      objectSelector:
        matchLabels:
          gpu-reconcile/webhook-inject: "true"
EOF
active_loop_selectors="$(render "${active_loop_req[@]}" -f "$tmp/active-loop-webhook.yaml")"
for expected in \
  'kubernetes.io/metadata.name: default' \
  'gpu-reconcile/webhook-inject: "true"'; do
  grep -Fq -- "$expected" <<<"$active_loop_selectors" || fail "activeLoop webhook selector fixture missing $expected"
done

cat >"$tmp/selector-expression-values.yaml" <<'EOF'
activeLoop:
  namespace: active-loop-ns
  leaseGateController:
    webhook:
      namespaceSelector:
        matchExpressions:
          - key: kubernetes.io/metadata.name
            operator: In
            values: ["active-loop-ns", "kube-system"]
EOF
active_loop_selector_expression="$(render "${active_loop_req[@]}" \
  --set 'activeLoop.leaseGateController.webhook.exemptNamespaces={kube-system}' \
  -f "$tmp/selector-expression-values.yaml")"

script_chart="$tmp/chart-script-variant"
cp -R "$chart" "$script_chart"
python - "$script_chart/templates/_helpers.tpl" <<'PY'
from pathlib import Path
import sys

path = Path(sys.argv[1])
data = path.read_bytes()
old = b"# and observer. Failures are logged and retried on the next interval."
new = b"# and observer. Failures are logged once and retried on the next interval."
assert data.count(old) == 1, "collector script template line not found exactly once"
path.write_bytes(data.replace(old, new, 1))
PY
active_loop_script_changed="$(helm template gpu-reconcile-scheduler "$script_chart" --kube-version 1.35.0 "${active_loop_req[@]}")"

active_loop_dcgm="$(render "${active_loop_req[@]}" \
  --set activeLoop.collector.source=dcgm \
  --set activeLoop.collector.dcgmURL=http://dcgm.example:9400/metrics \
  --set activeLoop.collector.dcgmTokenExistingSecret=ci-dcgm \
  --set activeLoop.collector.dcgmCA=/etc/gpu/dcgm-ca.pem)"
for expected in \
  '-dcgm-url "http://dcgm.example:9400/metrics"' \
  '-dcgm-token-env DCGM_HTTP_TOKEN' \
  '-dcgm-ca "/etc/gpu/dcgm-ca.pem"' \
  'name: ci-dcgm' \
  'key: token'; do
  grep -Fq -- "$expected" <<<"$active_loop_dcgm" || fail "activeLoop dcgm fixture missing $expected"
done

active_loop_allocator="$(render "${active_loop_req[@]}" \
  --set activeLoop.telemetry.declaredSource=allocator \
  --set activeLoop.collector.declaredFile=/etc/gpu/declared.json)"
for expected in \
  '-declared-source "allocator"' \
  '-declared-file "/etc/gpu/declared.json"' \
  '-device-release-source=allocator'; do
  grep -Fq -- "$expected" <<<"$active_loop_allocator" || fail "activeLoop allocator fixture missing $expected"
done

# Experimental multi-card DRA mode and optional read-only panel fixtures.
active_loop_multi_req=(
  "${active_loop_base_req[@]}"
  --set activeLoop.card=
  --set activeLoop.multiCard.enabled=true
  --set activeLoop.multiCard.deviceMapExistingConfigMap=ci-device-map
  --set activeLoop.telemetry.hostPath=/var/lib/gpu-reconcile/telemetry
)
active_loop_multi="$(render "${active_loop_multi_req[@]}")"
active_loop_multi_node="$(render "${active_loop_multi_req[@]}" \
  --set activeLoop.node= \
  --set activeLoop.multiNode.enabled=true \
  --set activeLoop.multiNode.nodeZones.node-a=zone-a \
  --set activeLoop.multiNode.nodeZones.node-b=zone-b)"
active_loop_multi_baselines="$(render "${active_loop_multi_req[@]}" \
  --set activeLoop.multiCard.deviceClass=ci-gpu \
  --set activeLoop.multiCard.driverName=dra.ci.example \
  --set activeLoop.multiCard.attributeDomain=ci.example.io \
  --set activeLoop.multiCard.claimPrefix=ci-claim \
  --set 'activeLoop.observer.deviceReleaseBaselines.gpu-0.used_mib=128' \
  --set 'activeLoop.observer.deviceReleaseBaselines.gpu-0.used_slices=1' \
  --set 'activeLoop.observer.deviceReleaseBaselines.gpu-0.uuid=GPU-ci-0' \
  --set 'activeLoop.observer.deviceReleaseBaselines.gpu-0.pci_address=0000:01:00.0' \
  --set 'activeLoop.observer.deviceReleaseBaselines.gpu-1.used_mib=0')"
active_loop_panel="$(render "${active_loop_req[@]}" --set activeLoop.panel.enabled=true)"
active_loop_panel_custom="$(render "${active_loop_req[@]}" \
  --set activeLoop.panel.enabled=true \
  --set activeLoop.panel.port=8081 \
  --set activeLoop.panel.timeout=7s \
  --set activeLoop.panel.readerTokenKey=panel-reader \
  --set 'activeLoop.panel.components.admission=http://admission.example:8080')"
for forbidden in \
  '-multi-card' \
  '-claim-driver=' \
  '-claim-device-class=' \
  '-claim-attribute-domain=' \
  '-claim-prefix=' \
  '-device-release-baseline-file=' \
  'observer-baselines' \
  'app.kubernetes.io/component: panel' \
  'gpu-reconcile-scheduler-panel'; do
  if grep -Fq -- "$forbidden" <<<"$active_loop"; then
    fail "default single-card activeLoop render must not include $forbidden"
  fi
done
grep -Fq -- '-card=gpu-0' <<<"$active_loop" || fail "single-card activeLoop render must keep -card=gpu-0"
grep -Fq -- '-multi-card' <<<"$active_loop_multi" || fail "multiCard gate controller must receive -multi-card"
grep -Fq -- '-claim-device-class=gpu-reconcile' <<<"$active_loop_multi" || fail "multiCard default deviceClass flag missing"
grep -Fq -- '-claim-driver=dra.gpu-reconcile.io' <<<"$active_loop_multi" || fail "multiCard default driverName flag missing"
grep -Fq -- '-claim-attribute-domain=gpu-reconcile.io' <<<"$active_loop_multi" || fail "multiCard default attributeDomain flag missing"
grep -Fq -- '-claim-prefix=gpu-reconcile' <<<"$active_loop_multi" || fail "multiCard default claimPrefix flag missing"
grep -Fq -- '-device-map=/etc/gpu-reconcile/device-map/device-map.json' <<<"$active_loop_multi" || fail "multiCard admission device-map flag missing"
grep -Fq 'name: ci-device-map' <<<"$active_loop_multi" || fail "multiCard device-map ConfigMap reference missing"
if grep -Eq '^[[:space:]]*- -card=' <<<"$active_loop_multi"; then
  fail "multiCard render must omit -card"
fi
grep -Fq -- '-max-live-leases-per-card=1' <<<"$active_loop_multi" || fail "multiCard render must keep max-live-leases-per-card=1"
grep -Fq 'apiGroups: ["resource.k8s.io"]' <<<"$active_loop_multi" || fail "multiCard gate controller RBAC must include resource.k8s.io"
grep -Fq 'resources: ["resourceclaims"]' <<<"$active_loop_multi" || fail "multiCard gate controller RBAC must include resourceclaims"
grep -Fq 'verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]' <<<"$active_loop_multi" || fail "multiCard gate controller claim permissions missing"
if grep -Fq -- '-device-release-baseline-file=' <<<"$active_loop_multi"; then
  fail "multiCard render without baselines must omit -device-release-baseline-file"
fi
if grep -Fq 'observer-baselines' <<<"$active_loop_multi"; then
  fail "multiCard render without baselines must not render the baselines ConfigMap"
fi
if grep -Fq '/dra-driver' <<<"$active_loop_multi"; then
  fail "multiCard render must not bundle a DRA driver workload"
fi
if grep -Fq 'app.kubernetes.io/component: panel' <<<"$active_loop_multi"; then
  fail "multiCard render must keep the panel disabled by default"
fi
for expected in \
  '-telemetry-dir=/var/lib/gpu-reconcile/telemetry' \
  '-device-release-snapshot-dir=/var/lib/gpu-reconcile/telemetry' \
  '-node-zones-file=/etc/gpu-reconcile/node-zones/zones.json' \
  'name: gpu-reconcile-scheduler-node-zones' \
  '"/var/lib/gpu-reconcile/telemetry/$NODE_NAME.json"' \
  'node-a' \
  'zone-a' \
  'zone-b'; do
  grep -Fq -- "$expected" <<<"$active_loop_multi_node" || fail "multiNode fixture missing $expected"
done
if grep -Fq -- '-telemetry-snapshot=' <<<"$active_loop_multi_node"; then
  fail "multiNode render must read the telemetry directory instead of a shared snapshot file"
fi
if grep -Fq -- '-device-release-snapshot=' <<<"$active_loop_multi_node"; then
  fail "multiNode observer must read the telemetry directory instead of a shared snapshot file"
fi
if grep -Eq '^[[:space:]]*- -node=' <<<"$active_loop_multi_node"; then
  fail "multiNode gate controller must omit the fixed -node scope"
fi
for expected in \
  '-claim-device-class=ci-gpu' \
  '-claim-driver=dra.ci.example' \
  '-claim-attribute-domain=ci.example.io' \
  '-claim-prefix=ci-claim' \
  '-device-release-baseline-file=/etc/gpu-reconcile/baselines.json' \
  'name: gpu-reconcile-scheduler-observer-baselines' \
  'mountPath: /etc/gpu-reconcile/baselines.json' \
  'subPath: baselines.json'; do
  grep -Fq -- "$expected" <<<"$active_loop_multi_baselines" || fail "multiCard baseline fixture missing $expected"
done
if grep -Fq 'kind: Secret' <<<"$active_loop_multi_baselines"; then
  fail "multiCard baseline fixture must reference existing Secrets only"
fi
for expected in \
  'name: gpu-reconcile-scheduler-panel' \
  'command: ["/usr/local/bin/gpu-reconcile-scheduler", "panel"]' \
  '-listen=:8080' \
  '-admission-url=http://gpu-reconcile-scheduler-admission:8080' \
  '-token-env=ADMISSION_TOKEN' \
  '-timeout=5s' \
  '-component=admission=http://gpu-reconcile-scheduler-admission:8080' \
  '-component=extender=http://gpu-reconcile-scheduler:8080' \
  '-component=lease-gate-controller=http://gpu-reconcile-scheduler-lease-gate-controller:9094' \
  '-component=observer=http://gpu-reconcile-scheduler-observer:9093' \
  'name: ADMISSION_TOKEN' \
  'key: reader-token' \
  'type: ClusterIP' \
  'containerPort: 8080' \
  'readOnlyRootFilesystem: true' \
  'runAsNonRoot: true' \
  'type: RuntimeDefault' \
  'path: /readyz' \
  'path: /healthz'; do
  grep -Fq -- "$expected" <<<"$active_loop_panel" || fail "panel fixture missing $expected"
done
if grep -Fq 'kind: Ingress' <<<"$active_loop_panel"; then
  fail "panel fixture must not render an Ingress"
fi
if grep -Fq 'kind: Secret' <<<"$active_loop_panel"; then
  fail "panel fixture must reference existing Secrets only"
fi
for expected in \
  '-listen=:8081' \
  '-timeout=7s' \
  '-component=admission=http://admission.example:8080' \
  'key: panel-reader' \
  'port: 8081' \
  'containerPort: 8081'; do
  grep -Fq -- "$expected" <<<"$active_loop_panel_custom" || fail "panel custom fixture missing $expected"
done
if grep -Fq -- '-component=extender=' <<<"$active_loop_panel_custom"; then
  fail "panel custom components must replace the default component probes"
fi

expect_active_loop_failure() {
  local description="$1" needle="$2"
  shift 2
  local output
  if output="$(render "${active_loop_req[@]}" "$@" 2>&1 >/dev/null)"; then
    fail "activeLoop must fail: $description"
  fi
  grep -Fq -- "$needle" <<<"$output" || fail "activeLoop failure for $description did not mention $needle"
}
if default_telemetry_output="$(render "${active_loop_base_req[@]}" 2>&1 >/dev/null)"; then
  fail "activeLoop must fail when telemetry hostPath defaults empty and existingClaim is unset"
fi
grep -Fq -- 'telemetry input requires exactly one of activeLoop.telemetry.hostPath or activeLoop.telemetry.existingClaim' <<<"$default_telemetry_output" || fail "activeLoop default telemetry failure must name hostPath and existingClaim"
expect_active_loop_failure "missing credentials secret" "activeLoop.credentials.existingSecret" --set activeLoop.credentials.existingSecret=
expect_active_loop_failure "legacy shared-token auth" "shared-token" --set auth.existingSecret=ci-token
expect_active_loop_failure "missing persistent storage" "persistent storage" --set activeLoop.admission.persistence.size= --set activeLoop.admission.persistence.existingClaim=
expect_active_loop_failure "missing webhook TLS secret" "webhook.tls.existingSecret" --set activeLoop.leaseGateController.webhook.tls.existingSecret=
expect_active_loop_failure "missing webhook CA bundle" "caBundle" --set activeLoop.leaseGateController.webhook.caBundle=
expect_active_loop_failure "missing node" "activeLoop.node" --set activeLoop.node=
expect_active_loop_failure "missing card" "activeLoop.card" --set activeLoop.card=
expect_active_loop_failure "missing telemetry input" "telemetry input" --set activeLoop.telemetry.hostPath= --set activeLoop.telemetry.existingClaim=
expect_active_loop_failure "tag-only image" "digest-pinned" --set collector.image.digest= --set collector.image.tag=v1
expect_active_loop_failure "zero unscheduled timeout" "unscheduledTimeout" --set activeLoop.leaseGateController.unscheduledTimeout=0s
expect_active_loop_failure "gate metrics port collision" "leaseGateController.metricsPort" --set leaseGateController.metricsPort=9443
expect_active_loop_failure "invalid gate metrics port" "leaseGateController.metricsPort" --set leaseGateController.metricsPort=70000
expect_active_loop_failure "zero max live leases" "maxLiveLeasesPerCard=1" --set activeLoop.admission.maxLiveLeasesPerCard=0
expect_active_loop_failure "shared observer and reader key" "distinct" --set activeLoop.credentials.observerTokenKey=reader-token
expect_active_loop_failure "dcgm without URL" "dcgmURL" --set activeLoop.collector.source=dcgm
expect_active_loop_failure "allocator without declared file" "declaredFile" --set activeLoop.telemetry.declaredSource=allocator
expect_active_loop_failure "invalid declared source" "declaredSource" --set activeLoop.telemetry.declaredSource=bogus
expect_active_loop_failure "missing device release source" "deviceReleaseSource" --set activeLoop.telemetry.declaredSource= --set activeLoop.observer.deviceReleaseSource=
expect_active_loop_failure "invalid device release source" "deviceReleaseSource" --set activeLoop.observer.deviceReleaseSource=bogus
expect_active_loop_failure "observer source mismatch on shared snapshot" "deviceReleaseSnapshot" --set activeLoop.observer.deviceReleaseSource=allocator
expect_active_loop_failure "observer source mismatch on explicit shared snapshot" "deviceReleaseSnapshot" --set activeLoop.observer.deviceReleaseSource=allocator --set activeLoop.observer.deviceReleaseSnapshot=/var/lib/gpu-reconcile/telemetry/snapshot.json
expect_active_loop_failure "sub-second collector interval" "activeLoop.collector.interval" --set activeLoop.collector.interval=500ms
expect_active_loop_failure "fractional-second collector interval" "activeLoop.collector.interval" --set activeLoop.collector.interval=1500ms
expect_active_loop_failure "multi-segment zero collector interval" "activeLoop.collector.interval" --set activeLoop.collector.interval=0m0s
expect_active_loop_failure "multi-segment zero telemetry maxAge" "activeLoop.telemetry.maxAge" --set activeLoop.telemetry.maxAge=0m0s
expect_active_loop_failure "journal path in rotated audit segment" "rotated audit segment" --set activeLoop.admission.persistence.journalPath=/var/lib/gpu-reconcile/journal/events.jsonl.1
expect_active_loop_failure "journal path in compressed rotated audit segment" "rotated audit segment" --set activeLoop.admission.persistence.journalPath=/var/lib/gpu-reconcile/journal/events.jsonl.2.gz
cat >"$tmp/active-loop-fractional-margin.yaml" <<'EOF'
activeLoop:
  admission:
    marginMiB: 512.5
EOF
expect_active_loop_failure "fractional admission margin" "activeLoop.admission.marginMiB must be an integer" -f "$tmp/active-loop-fractional-margin.yaml"
cat >"$tmp/active-loop-fractional-extender-margin.yaml" <<'EOF'
activeLoop:
  extender:
    marginMiB: 512.5
EOF
expect_active_loop_failure "fractional extender margin" "activeLoop.extender.marginMiB must be an integer" -f "$tmp/active-loop-fractional-extender-margin.yaml"
expect_active_loop_failure "string enforceSchedulerName" "enforceSchedulerName must be a boolean" --set-string activeLoop.leaseGateController.webhook.enforceSchedulerName=false
expect_active_loop_failure "string activeLoop enabled" "activeLoop.enabled must be a boolean" --set-string activeLoop.enabled=true
expect_active_loop_failure "string webhook timeout" "timeoutSeconds must be an integer" --set-string activeLoop.leaseGateController.webhook.timeoutSeconds=10
expect_active_loop_failure "string admission margin" "activeLoop.admission.marginMiB must be an integer" --set-string activeLoop.admission.marginMiB=512
expect_active_loop_failure "string extender margin" "activeLoop.extender.marginMiB must be an integer" --set-string activeLoop.extender.marginMiB=512
expect_active_loop_failure "string max live leases" "maxLiveLeasesPerCard must be an integer" --set-string activeLoop.admission.maxLiveLeasesPerCard=1
expect_active_loop_failure "string slice count" "sliceCount must be an integer" --set-string activeLoop.collector.sliceCount=4
expect_active_loop_failure "string telemetry declared max age" "declaredMaxAgeMillis must be an integer" --set-string activeLoop.telemetry.declaredMaxAgeMillis=30000
expect_active_loop_failure "string audit max bytes" "auditMaxBytes must be an integer" --set-string activeLoop.admission.persistence.auditMaxBytes=100
expect_active_loop_failure "string audit backups" "auditBackups must be an integer" --set-string activeLoop.admission.persistence.auditBackups=5
expect_active_loop_failure "string observer baseline" "deviceReleaseBaselineUsedMiB must be an integer" --set-string activeLoop.observer.deviceReleaseBaselineUsedMiB=0
expect_active_loop_failure "string webhook port" "webhook.port must be an integer" --set-string activeLoop.leaseGateController.webhook.port=9443
expect_active_loop_failure "string gate metrics port" "leaseGateController.metricsPort must be an integer" --set-string leaseGateController.metricsPort=9094
expect_active_loop_failure "string audit compress" "auditCompress must be a boolean" --set-string activeLoop.admission.persistence.auditCompress=false
expect_active_loop_failure "string keep on uninstall" "keepOnUninstall must be a boolean" --set-string activeLoop.admission.persistence.keepOnUninstall=false
expect_active_loop_failure "string admission slice accounting" "requireSliceAccounting must be a boolean" --set-string activeLoop.admission.requireSliceAccounting=false
expect_active_loop_failure "string extender slice accounting" "requireSliceAccounting must be a boolean" --set-string activeLoop.extender.requireSliceAccounting=false
expect_active_loop_failure "unitless unscheduled timeout" "unscheduledTimeout" --set activeLoop.leaseGateController.unscheduledTimeout=5
expect_active_loop_failure "numeric string unscheduled timeout" "unscheduledTimeout" --set-string activeLoop.leaseGateController.unscheduledTimeout=5
expect_active_loop_failure "non-list exempt namespaces" "exemptNamespaces" --set activeLoop.leaseGateController.webhook.exemptNamespaces=kube-system
expect_active_loop_failure "invalid exempt namespace name" "exemptNamespaces" --set 'activeLoop.leaseGateController.webhook.exemptNamespaces[0]=Bad_NS'
cat >"$tmp/invalid-exempt.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      exemptNamespaces:
        - "kube-system,monitoring"
EOF
expect_active_loop_failure "comma in exempt namespace" "exemptNamespaces" -f "$tmp/invalid-exempt.yaml"
cat >"$tmp/empty-exempt.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      exemptNamespaces:
        - ""
EOF
expect_active_loop_failure "empty exempt namespace" "exemptNamespaces" -f "$tmp/empty-exempt.yaml"
expect_active_loop_failure "invalid webhook exemption label" "exemptionLabel" --set activeLoop.leaseGateController.webhook.exemptionLabel=missing-value
expect_active_loop_failure "non-fail webhook failurePolicy" "failurePolicy" --set activeLoop.leaseGateController.webhook.failurePolicy=Ignore
expect_active_loop_failure "non-mutate webhook path" "webhook.path must be /mutate" --set activeLoop.leaseGateController.webhook.path=/validate
cat >"$tmp/active-loop-namespace-selector-label.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchLabels:
          gpu-reconcile/enroll: enabled
EOF
expect_active_loop_failure "unsupported namespace selector label" "namespaceSelector" -f "$tmp/active-loop-namespace-selector-label.yaml"
cat >"$tmp/active-loop-namespace-selector-other.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: other-namespace
EOF
expect_active_loop_failure "namespace selector for unwatched namespace" "namespaceSelector" -f "$tmp/active-loop-namespace-selector-other.yaml"
expect_active_loop_failure "namespace selector matchLabels with exemptNamespaces" "exemptNamespaces" \
  -f "$tmp/active-loop-webhook.yaml" \
  --set 'activeLoop.leaseGateController.webhook.exemptNamespaces={kube-system}'
cat >"$tmp/active-loop-namespace-selector-mixed.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: default
        matchExpressions:
          - key: kubernetes.io/metadata.name
            operator: In
            values: ["default"]
EOF
expect_active_loop_failure "mixed namespace selector" "namespaceSelector" -f "$tmp/active-loop-namespace-selector-mixed.yaml"
cat >"$tmp/active-loop-namespace-selector-key.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchExpressions:
          - key: gpu-reconcile/enroll
            operator: In
            values: ["default"]
EOF
expect_active_loop_failure "namespace selector matchExpressions invalid key" "key kubernetes.io/metadata.name" -f "$tmp/active-loop-namespace-selector-key.yaml"
cat >"$tmp/active-loop-namespace-selector-operator.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchExpressions:
          - key: kubernetes.io/metadata.name
            operator: NotIn
            values: ["default"]
EOF
expect_active_loop_failure "namespace selector matchExpressions invalid operator" "operator In" -f "$tmp/active-loop-namespace-selector-operator.yaml"
cat >"$tmp/active-loop-namespace-selector-missing-watched.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchExpressions:
          - key: kubernetes.io/metadata.name
            operator: In
            values: ["kube-system"]
EOF
expect_active_loop_failure "namespace selector matchExpressions missing watched namespace" "watched namespace" -f "$tmp/active-loop-namespace-selector-missing-watched.yaml"
cat >"$tmp/active-loop-namespace-selector-missing-exempt.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchExpressions:
          - key: kubernetes.io/metadata.name
            operator: In
            values: ["default"]
EOF
expect_active_loop_failure "namespace selector matchExpressions missing exempt namespace" "exempt namespace" \
  -f "$tmp/active-loop-namespace-selector-missing-exempt.yaml" \
  --set 'activeLoop.leaseGateController.webhook.exemptNamespaces={kube-system}'
cat >"$tmp/active-loop-namespace-selector-unlisted.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchExpressions:
          - key: kubernetes.io/metadata.name
            operator: In
            values: ["default", "kube-system", "other-namespace"]
EOF
expect_active_loop_failure "namespace selector matchExpressions unlisted namespace" "unlisted namespace" \
  -f "$tmp/active-loop-namespace-selector-unlisted.yaml" \
  --set 'activeLoop.leaseGateController.webhook.exemptNamespaces={kube-system}'
cat >"$tmp/active-loop-namespace-selector-empty.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchExpressions:
          - key: kubernetes.io/metadata.name
            operator: In
            values: []
EOF
expect_active_loop_failure "namespace selector matchExpressions empty values" "values must not be empty" -f "$tmp/active-loop-namespace-selector-empty.yaml"
cat >"$tmp/active-loop-namespace-selector-repeat.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchExpressions:
          - key: kubernetes.io/metadata.name
            operator: In
            values: ["default", "default"]
EOF
expect_active_loop_failure "namespace selector matchExpressions repeated value" "repeat namespace" -f "$tmp/active-loop-namespace-selector-repeat.yaml"
cat >"$tmp/active-loop-namespace-selector-invalid.yaml" <<'EOF'
activeLoop:
  leaseGateController:
    webhook:
      namespaceSelector:
        matchExpressions:
          - key: kubernetes.io/metadata.name
            operator: In
            values: ["Bad_NS"]
EOF
expect_active_loop_failure "namespace selector matchExpressions invalid namespace" "valid Kubernetes namespace name" -f "$tmp/active-loop-namespace-selector-invalid.yaml"
expect_active_loop_failure "enforceSchedulerName disabled" "enforceSchedulerName" --set activeLoop.leaseGateController.webhook.enforceSchedulerName=false
expect_active_loop_failure "legacy admission mode enabled" "replaces admission.enabled" --set admission.enabled=true
expect_active_loop_failure "unauthenticated admission" "allowUnauthenticated" --set admission.allowUnauthenticated=true
expect_active_loop_failure "multiCard with card" "activeLoop.card must be empty" --set activeLoop.card=gpu-0 --set activeLoop.multiCard.enabled=true --set activeLoop.multiCard.deviceMapExistingConfigMap=ci-device-map
expect_active_loop_failure "multiCard without node" "activeLoop.node" --set activeLoop.card= --set activeLoop.multiCard.enabled=true --set activeLoop.multiCard.deviceMapExistingConfigMap=ci-device-map --set activeLoop.node=
expect_active_loop_failure "multiCard without device map" "deviceMapExistingConfigMap" --set activeLoop.card= --set activeLoop.multiCard.enabled=true
expect_active_loop_failure "multiNode without multiCard" "activeLoop.multiCard.enabled=true" --set activeLoop.node= --set activeLoop.multiNode.enabled=true
expect_active_loop_failure "multiNode with node" "activeLoop.node must be empty" --set activeLoop.card= --set activeLoop.multiCard.enabled=true --set activeLoop.multiCard.deviceMapExistingConfigMap=ci-device-map --set activeLoop.multiNode.enabled=true
expect_active_loop_failure "multiNode with device release snapshot" "deviceReleaseSnapshot must be empty" --set activeLoop.card= --set activeLoop.multiCard.enabled=true --set activeLoop.multiCard.deviceMapExistingConfigMap=ci-device-map --set activeLoop.node= --set activeLoop.multiNode.enabled=true --set activeLoop.observer.deviceReleaseSnapshot=/tmp/snapshot.json
expect_active_loop_failure "string multiCard enabled" "multiCard.enabled must be a boolean" --set-string activeLoop.multiCard.enabled=true
expect_active_loop_failure "invalid multiCard deviceClass" "activeLoop.multiCard.deviceClass" --set activeLoop.card= --set activeLoop.multiCard.enabled=true --set activeLoop.multiCard.deviceClass=Bad_Class
expect_active_loop_failure "invalid multiCard driverName" "activeLoop.multiCard.driverName" --set activeLoop.card= --set activeLoop.multiCard.enabled=true --set activeLoop.multiCard.driverName=Bad_Driver
expect_active_loop_failure "invalid multiCard claimPrefix" "activeLoop.multiCard.claimPrefix" --set activeLoop.card= --set activeLoop.multiCard.enabled=true --set activeLoop.multiCard.claimPrefix=Bad_Prefix
expect_active_loop_failure "long multiCard claimPrefix" "activeLoop.multiCard.claimPrefix" --set activeLoop.card= --set activeLoop.multiCard.enabled=true --set activeLoop.multiCard.claimPrefix=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
expect_active_loop_failure "baselines non-map" "deviceReleaseBaselines" --set activeLoop.observer.deviceReleaseBaselines=bad
expect_active_loop_failure "baselines negative used_mib" "used_mib must be >= 0" --set 'activeLoop.observer.deviceReleaseBaselines.gpu-0.used_mib=-1'
expect_active_loop_failure "baselines non-integer used_slices" "used_slices must be an integer" --set-string activeLoop.observer.deviceReleaseBaselines.gpu-0.used_slices=one
expect_active_loop_failure "baselines non-string uuid" "uuid must be a string" --set activeLoop.observer.deviceReleaseBaselines.gpu-0.uuid=7
expect_active_loop_failure "baselines unsupported field" "unsupported field" --set activeLoop.observer.deviceReleaseBaselines.gpu-0.memory=1
expect_active_loop_failure "string panel enabled" "panel.enabled must be a boolean" --set-string activeLoop.panel.enabled=true
expect_active_loop_failure "invalid panel port" "activeLoop.panel.port" --set activeLoop.panel.enabled=true --set activeLoop.panel.port=0
expect_active_loop_failure "panel port too large" "activeLoop.panel.port" --set activeLoop.panel.enabled=true --set activeLoop.panel.port=70000
expect_active_loop_failure "string panel port" "activeLoop.panel.port must be an integer" --set activeLoop.panel.enabled=true --set-string activeLoop.panel.port=8080
expect_active_loop_failure "zero panel timeout" "activeLoop.panel.timeout" --set activeLoop.panel.enabled=true --set activeLoop.panel.timeout=0s
expect_active_loop_failure "invalid panel component" "activeLoop.panel.components.admission" --set activeLoop.panel.enabled=true --set activeLoop.panel.components.admission=not-a-url
expect_active_loop_failure "panel reader token key path" "activeLoop.panel.readerTokenKey" --set activeLoop.panel.enabled=true --set activeLoop.panel.readerTokenKey=../token
printf '%s\n' "$default" >"$tmp/default.yaml"
printf '%s\n' "$admission" >"$tmp/admission.yaml"
printf '%s\n' "$etcd" >"$tmp/etcd.yaml"
printf '%s\n' "$collector_clean" >"$tmp/collector.yaml"
printf '%s\n' "$rc" >"$tmp/reservation-controller.yaml"
printf '%s\n' "$lease_controller" >"$tmp/lease-controller.yaml"
printf '%s\n' "$placement_controller" >"$tmp/placement-controller.yaml"
printf '%s\n' "$active_loop" >"$tmp/active-loop.yaml"
printf '%s\n' "$active_loop_exempt" >"$tmp/active-loop-exempt.yaml"
printf '%s\n' "$active_loop_observer_override" >"$tmp/active-loop-observer-override.yaml"
printf '%s\n' "$active_loop_allocator" >"$tmp/active-loop-allocator.yaml"
printf '%s\n' "$active_loop_custom" >"$tmp/active-loop-custom.yaml"
printf '%s\n' "$active_loop_selectors" >"$tmp/active-loop-selectors.yaml"
printf '%s\n' "$active_loop_collector_changed" >"$tmp/active-loop-collector-changed.yaml"
printf '%s\n' "$active_loop_dcgm" >"$tmp/active-loop-dcgm.yaml"
printf '%s\n' "$active_loop_selector_expression" >"$tmp/active-loop-selector-expression.yaml"
printf '%s\n' "$active_loop_collector_interval_minutes" >"$tmp/active-loop-collector-interval-minutes.yaml"
printf '%s\n' "$active_loop_script_changed" >"$tmp/active-loop-script-changed.yaml"
printf '%s\n' "$active_loop_multi" >"$tmp/active-loop-multi.yaml"
printf '%s\n' "$active_loop_multi_node" >"$tmp/active-loop-multi-node.yaml"
printf '%s\n' "$active_loop_multi_baselines" >"$tmp/active-loop-multi-baselines.yaml"
printf '%s\n' "$active_loop_panel" >"$tmp/active-loop-panel.yaml"
printf '%s\n' "$active_loop_panel_custom" >"$tmp/active-loop-panel-custom.yaml"
check_security_context "$tmp/default.yaml" "$tmp/admission.yaml" "$tmp/etcd.yaml" "$tmp/collector.yaml" "$tmp/reservation-controller.yaml" "$tmp/lease-controller.yaml" "$tmp/placement-controller.yaml" "$tmp/active-loop.yaml" "$tmp/active-loop-dcgm.yaml" "$tmp/active-loop-multi.yaml" "$tmp/active-loop-multi-node.yaml" "$tmp/active-loop-multi-baselines.yaml" "$tmp/active-loop-panel.yaml" "$tmp/active-loop-panel-custom.yaml"

check_active_loop_render() {
  python - "$@" <<'PY' || fail "activeLoop rendered YAML assertions failed"
import hashlib
import re
import sys

import yaml


def load(path):
    with open(path, encoding="utf-8") as handle:
        return [doc for doc in yaml.safe_load_all(handle) if doc]


def by_component(docs, kind, component):
    matches = [
        doc
        for doc in docs
        if doc.get("kind") == kind
        and (doc.get("metadata", {}).get("labels", {}) or {}).get(
            "app.kubernetes.io/component"
        )
        == component
    ]
    assert len(matches) == 1, f"expected one {kind} for {component}, got {len(matches)}"
    return matches[0]


def pod_spec(workload):
    return workload["spec"]["template"]["spec"]


def container_of(workload):
    containers = pod_spec(workload)["containers"]
    assert len(containers) == 1, f"expected one container, got {len(containers)}"
    return containers[0]


def flag_values(workload):
    result = {}
    for arg in container_of(workload).get("args") or []:
        assert arg.startswith("-"), f"unexpected container arg {arg!r}"
        if "=" in arg:
            name, value = arg.split("=", 1)
        else:
            name, value = arg, "true"
        assert name not in result, f"duplicate flag {name}"
        result[name] = value
    return result


def assert_digest(image):
    assert re.search(r"@sha256:[0-9a-f]{64}$", image), f"image is not digest-pinned: {image}"


def assert_pod_security(workload, component):
    pod = pod_spec(workload)
    security = pod["securityContext"]
    assert security["runAsNonRoot"] is True, component
    assert security["runAsUser"] == 65532, component
    assert security["runAsGroup"] == 65532, component
    assert security["fsGroup"] == 65532, component
    assert security["seccompProfile"]["type"] == "RuntimeDefault", component
    container_security = container_of(workload)["securityContext"]
    assert container_security["readOnlyRootFilesystem"] is True, component
    assert container_security["allowPrivilegeEscalation"] is False, component
    assert "ALL" in container_security["capabilities"]["drop"], component


def assert_probes(workload, component, readiness_path, liveness_path, port_name):
    container = container_of(workload)
    readiness = container.get("readinessProbe", {}).get("httpGet", {})
    liveness = container.get("livenessProbe", {}).get("httpGet", {})
    assert readiness.get("path") == readiness_path, f"{component} readiness probe"
    assert readiness.get("port") == port_name, f"{component} readiness port"
    assert liveness.get("path") == liveness_path, f"{component} liveness probe"
    assert liveness.get("port") == port_name, f"{component} liveness port"


def assert_pdb(docs, workload, component):
    pdb = by_component(docs, "PodDisruptionBudget", component)
    assert pdb["spec"]["maxUnavailable"] == 0, f"{component} PDB maxUnavailable"
    pod_labels = workload["spec"]["template"]["metadata"]["labels"]
    selector = pdb["spec"]["selector"]["matchLabels"]
    assert selector, f"{component} PDB selector is empty"
    for key, value in selector.items():
        assert pod_labels.get(key) == value, f"{component} PDB selector mismatch for {key}"
    assert pod_labels.get("app.kubernetes.io/component") == component


def volumes_by_name(workload):
    return {volume["name"]: volume for volume in pod_spec(workload).get("volumes", [])}


def collector_script(docs):
    for doc in docs:
        if doc.get("kind") == "ConfigMap" and doc["metadata"]["name"].endswith("-collector"):
            return doc["data"]["collect.sh"]
    raise AssertionError("collector ConfigMap script missing")


def assert_collector_checksum(docs, label):
    script = collector_script(docs)
    workload = by_component(docs, "DaemonSet", "collector")
    checksum = workload["spec"]["template"]["metadata"]["annotations"]["checksum/collector-config"]
    expected = hashlib.sha256(script.encode("utf-8")).hexdigest()
    assert checksum == expected, f"{label} collector checksum does not match rendered collect.sh"
    return checksum, script


default_path, exempt_path, override_path, allocator_path, custom_path, selectors_path, collector_changed_path, selector_expression_path, collector_interval_minutes_path, script_changed_path = sys.argv[1:11]
default_docs = load(default_path)
components = ["admission", "extender", "lease-gate-controller", "observer"]
images = []
for component in components:
    workload = by_component(default_docs, "Deployment", component)
    assert workload["spec"]["replicas"] == 1, component
    assert workload["spec"]["strategy"]["type"] == "Recreate", component
    assert_pod_security(workload, component)
    assert_pdb(default_docs, workload, component)
    assert_digest(container_of(workload)["image"])
    images.append(container_of(workload)["image"])
    assert container_of(workload).get("readinessProbe"), f"{component} readiness probe missing"
    assert container_of(workload).get("livenessProbe"), f"{component} liveness probe missing"
collector = by_component(default_docs, "DaemonSet", "collector")
assert_digest(container_of(collector)["image"])
images.append(container_of(collector)["image"])
assert len(set(images)) == 4, f"active-loop renders must use four digest-pinned images: {images}"
assert_pod_security(collector, "collector")
collector_checksum, script = assert_collector_checksum(default_docs, "default")
assert re.fullmatch(r"[0-9a-f]{64}", collector_checksum), collector_checksum

admission = by_component(default_docs, "Deployment", "admission")
extender = by_component(default_docs, "Deployment", "extender")
gate = by_component(default_docs, "Deployment", "lease-gate-controller")
observer = by_component(default_docs, "Deployment", "observer")
assert flag_values(admission)["-margin-mib"] == "512", "admission margin default"
assert flag_values(extender)["-margin-mib"] == "512", "extender margin default"
assert_probes(admission, "admission", "/readyz", "/healthz", "http")
assert_probes(extender, "extender", "/readyz", "/healthz", "http")
assert_probes(observer, "observer", "/readyz", "/healthz", "metrics")
gate_container = container_of(gate)
gate_annotations = gate["spec"]["template"]["metadata"]["annotations"]
assert gate_annotations["prometheus.io/scrape"] == "true"
assert gate_annotations["prometheus.io/port"] == "9094"
assert gate_annotations["prometheus.io/path"] == "/metrics"
gate_ports = {port["name"]: port for port in gate_container["ports"]}
assert gate_ports["webhook"]["containerPort"] == 9443
assert gate_ports["metrics"]["containerPort"] == 9094
gate_service = by_component(default_docs, "Service", "lease-gate-controller")
gate_service_ports = {port["name"]: port for port in gate_service["spec"]["ports"]}
assert gate_service_ports["webhook"]["port"] == 9443
assert gate_service_ports["webhook"]["targetPort"] == "webhook"
assert gate_service_ports["metrics"]["port"] == 9094
assert gate_service_ports["metrics"]["targetPort"] == "metrics"
assert gate_container["readinessProbe"]["httpGet"] == {
    "path": "/readyz",
    "port": "metrics",
}
assert gate_container["livenessProbe"]["httpGet"] == {
    "path": "/healthz",
    "port": "metrics",
}

gate_flags = flag_values(gate)
assert "-webhook-exempt-namespaces" not in gate_flags
assert gate_flags["-webhook-scheduler-name"] == "gpu-reconcile-scheduler"
assert gate_flags["-webhook-enforce-scheduler"] == "true"
assert gate_flags["-webhook-listen"] == ":9443"
assert gate_flags["-webhook-cert"] == "/etc/webhook-tls/tls.crt"
assert gate_flags["-webhook-key"] == "/etc/webhook-tls/tls.key"
assert gate_flags["-metrics-addr"] == "0.0.0.0:9094"
observer_flags = flag_values(observer)
assert observer_flags["-role"] == "observer"
assert observer_flags["-device-release-snapshot"] == "/var/lib/gpu-reconcile/telemetry/snapshot.json"
assert observer_flags["-device-release-source"] == "static-capacity"
assert observer_flags["-admission-token-env"] != observer_flags["-lease-read-token-env"]

webhooks = [doc for doc in default_docs if doc.get("kind") == "MutatingWebhookConfiguration"]
assert len(webhooks) == 1, "expected one MutatingWebhookConfiguration"
entry = webhooks[0]["webhooks"][0]
assert entry["failurePolicy"] == "Fail"
assert entry["timeoutSeconds"] == 10
assert entry["sideEffects"] == "None"
assert entry["reinvocationPolicy"] == "Never"
assert entry["admissionReviewVersions"] == ["v1"]
assert entry["clientConfig"]["caBundle"] == "Y2ktY2EtYnVuZGxl"
assert entry["clientConfig"]["service"] == {
    "name": "gpu-reconcile-scheduler-lease-gate-controller",
    "namespace": "default",
    "path": "/mutate",
    "port": 9443,
}
assert entry["namespaceSelector"] == {
    "matchLabels": {"kubernetes.io/metadata.name": "default"}
}
assert "objectSelector" not in entry
assert entry["rules"] == [
    {
        "apiGroups": [""],
        "apiVersions": ["v1"],
        "operations": ["CREATE"],
        "resources": ["pods"],
        "scope": "Namespaced",
    }
]

pvcs = [doc for doc in default_docs if doc.get("kind") == "PersistentVolumeClaim"]
assert len(pvcs) == 1, "expected one admission PersistentVolumeClaim"
pvc = pvcs[0]
assert pvc["metadata"]["name"] == "gpu-reconcile-scheduler-admission"
assert pvc["metadata"]["annotations"]["helm.sh/resource-policy"] == "keep"
assert (
    volumes_by_name(admission)["admission-data"]["persistentVolumeClaim"]["claimName"]
    == "gpu-reconcile-scheduler-admission"
)
assert volumes_by_name(admission)["telemetry"]["hostPath"]["path"] == "/var/lib/gpu-reconcile/telemetry"
assert not any(doc.get("kind") == "Secret" for doc in default_docs)
assert "dra-driver" not in yaml.safe_dump_all(default_docs)
assert '-declared-source "static-capacity"' in script
assert "nvidia-smi --query-gpu=index,memory.total,memory.used,memory.free,uuid,pci.bus_id" in script
assert "-push-url" not in script
assert "\n  sleep 5\n" in script

exempt_docs = load(exempt_path)
exempt_gate = by_component(exempt_docs, "Deployment", "lease-gate-controller")
assert flag_values(exempt_gate)["-webhook-exempt-namespaces"] == "kube-system,monitoring-system"
assert "-webhook-exemption-label" not in flag_values(exempt_gate)
assert flag_values(by_component(exempt_docs, "Deployment", "observer"))["-device-release-source"] == "static-capacity"
exempt_webhook = next(doc for doc in exempt_docs if doc.get("kind") == "MutatingWebhookConfiguration")
assert exempt_webhook["webhooks"][0]["namespaceSelector"] == {
    "matchExpressions": [
        {
            "key": "kubernetes.io/metadata.name",
            "operator": "In",
            "values": ["default", "kube-system", "monitoring-system"],
        }
    ]
}

override_docs = load(override_path)
override_observer_flags = flag_values(by_component(override_docs, "Deployment", "observer"))
assert override_observer_flags["-device-release-source"] == "allocator"
assert override_observer_flags["-device-release-snapshot"] == "/var/lib/gpu-reconcile/telemetry/observer-snapshot.json"
assert '-declared-source "static-capacity"' in collector_script(override_docs)

allocator_docs = load(allocator_path)
assert flag_values(by_component(allocator_docs, "Deployment", "observer"))["-device-release-source"] == "allocator"
assert '-declared-source "allocator"' in collector_script(allocator_docs)

custom_docs = load(custom_path)
assert not any(doc.get("kind") == "PersistentVolumeClaim" for doc in custom_docs)
assert not any(
    volume.get("hostPath")
    for doc in custom_docs
    if doc.get("kind") in ("Deployment", "DaemonSet")
    for volume in pod_spec(doc).get("volumes", [])
)
custom_admission = by_component(custom_docs, "Deployment", "admission")
assert volumes_by_name(custom_admission)["admission-data"]["persistentVolumeClaim"]["claimName"] == "ci-journal"
assert volumes_by_name(custom_admission)["telemetry"]["persistentVolumeClaim"]["claimName"] == "ci-telemetry"
custom_gate = by_component(custom_docs, "Deployment", "lease-gate-controller")
assert flag_values(custom_gate)["-webhook-exemption-label"] == "gpu-reconcile.io/exempt=true"
custom_webhook = next(doc for doc in custom_docs if doc.get("kind") == "MutatingWebhookConfiguration")
assert custom_webhook["webhooks"][0]["clientConfig"]["service"]["namespace"] == "active-loop-ns"
assert custom_webhook["webhooks"][0]["namespaceSelector"] == {
    "matchLabels": {"kubernetes.io/metadata.name": "active-loop-ns"}
}

selector_docs = load(selectors_path)
selector_webhook = next(doc for doc in selector_docs if doc.get("kind") == "MutatingWebhookConfiguration")
selector_entry = selector_webhook["webhooks"][0]
assert selector_entry["namespaceSelector"] == {
    "matchLabels": {"kubernetes.io/metadata.name": "default"}
}
assert selector_entry["objectSelector"] == {
    "matchLabels": {"gpu-reconcile/webhook-inject": "true"}
}

selector_expression_docs = load(selector_expression_path)
selector_expression_webhook = next(
    doc for doc in selector_expression_docs if doc.get("kind") == "MutatingWebhookConfiguration"
)
assert selector_expression_webhook["webhooks"][0]["namespaceSelector"] == {
    "matchExpressions": [
        {
            "key": "kubernetes.io/metadata.name",
            "operator": "In",
            "values": ["active-loop-ns", "kube-system"],
        }
    ]
}

collector_changed_docs = load(collector_changed_path)
changed_checksum, changed_script = assert_collector_checksum(collector_changed_docs, "collector values changed")
assert changed_checksum != collector_checksum, "collector checksum must change with collector values"
assert "sleep 10\n" in changed_script
assert "sleep 10s" not in changed_script

collector_interval_minutes_docs = load(collector_interval_minutes_path)
minutes_script = collector_script(collector_interval_minutes_docs)
assert "sleep 90\n" in minutes_script
assert "sleep 1m30s" not in minutes_script

script_changed_docs = load(script_changed_path)
script_changed_checksum, script_changed = assert_collector_checksum(script_changed_docs, "script template changed")
assert script_changed != script, "script template change must alter the rendered collect.sh"
assert script_changed_checksum != collector_checksum, "collector checksum must change when the script template changes"

print("activeLoop: rendered field assertions passed")
PY
}
check_active_loop_render \
  "$tmp/active-loop.yaml" \
  "$tmp/active-loop-exempt.yaml" \
  "$tmp/active-loop-observer-override.yaml" \
  "$tmp/active-loop-allocator.yaml" \
  "$tmp/active-loop-custom.yaml" \
  "$tmp/active-loop-selectors.yaml" \
  "$tmp/active-loop-collector-changed.yaml" \
  "$tmp/active-loop-selector-expression.yaml" \
  "$tmp/active-loop-collector-interval-minutes.yaml" \
  "$tmp/active-loop-script-changed.yaml"

check_active_loop_multi_card_render() {
  python - "$@" <<'PY' || fail "activeLoop multi-card/panel rendered assertions failed"
import json
import re
import sys

import yaml


def load(path):
    with open(path, encoding="utf-8") as handle:
        return [doc for doc in yaml.safe_load_all(handle) if doc]


def by_component(docs, kind, component):
    matches = [
        doc
        for doc in docs
        if doc.get("kind") == kind
        and (doc.get("metadata", {}).get("labels", {}) or {}).get(
            "app.kubernetes.io/component"
        )
        == component
    ]
    assert len(matches) == 1, f"expected one {kind} for {component}, got {len(matches)}"
    return matches[0]


def pod_spec(workload):
    return workload["spec"]["template"]["spec"]


def container_of(workload):
    containers = pod_spec(workload)["containers"]
    assert len(containers) == 1, f"expected one container, got {len(containers)}"
    return containers[0]


def flags(workload):
    result = {}
    for arg in container_of(workload).get("args") or []:
        assert arg.startswith("-"), f"unexpected container arg {arg!r}"
        if "=" in arg:
            name, value = arg.split("=", 1)
        else:
            name, value = arg, "true"
        assert name not in result, f"duplicate flag {name}"
        result[name] = value
    return result


def assert_pod_security(workload, component):
    pod = pod_spec(workload)
    security = pod["securityContext"]
    assert security["runAsNonRoot"] is True, component
    assert security["runAsUser"] == 65532, component
    assert security["runAsGroup"] == 65532, component
    assert security["fsGroup"] == 65532, component
    assert security["seccompProfile"]["type"] == "RuntimeDefault", component
    container_security = container_of(workload)["securityContext"]
    assert container_security["readOnlyRootFilesystem"] is True, component
    assert container_security["allowPrivilegeEscalation"] is False, component
    assert "ALL" in container_security["capabilities"]["drop"], component


def volumes_by_name(workload):
    return {volume["name"]: volume for volume in pod_spec(workload).get("volumes", [])}


multi_path, multi_baselines_path, panel_path, panel_custom_path = sys.argv[1:5]
multi_docs = load(multi_path)
multi_gate = by_component(multi_docs, "Deployment", "lease-gate-controller")
multi_gate_flags = flags(multi_gate)
assert multi_gate_flags["-multi-card"] == "true", multi_gate_flags
assert multi_gate_flags["-claim-device-class"] == "gpu-reconcile", multi_gate_flags
assert multi_gate_flags["-claim-driver"] == "dra.gpu-reconcile.io", multi_gate_flags
assert multi_gate_flags["-claim-attribute-domain"] == "gpu-reconcile.io", multi_gate_flags
assert multi_gate_flags["-claim-prefix"] == "gpu-reconcile", multi_gate_flags
assert multi_gate_flags["-node"] == "node-a", multi_gate_flags
assert "-card" not in multi_gate_flags, multi_gate_flags
multi_role = by_component(multi_docs, "Role", "lease-gate-controller")
claim_rules = [
    rule
    for rule in multi_role["rules"]
    if rule.get("apiGroups") == ["resource.k8s.io"]
    and rule.get("resources") == ["resourceclaims"]
]
assert len(claim_rules) == 1, claim_rules
assert set(claim_rules[0]["verbs"]) == {
    "get",
    "list",
    "watch",
    "create",
    "update",
    "patch",
    "delete",
}, claim_rules
assert flags(by_component(multi_docs, "Deployment", "admission"))[
    "-max-live-leases-per-card"
] == "1"
assert "-device-release-baseline-file" not in flags(
    by_component(multi_docs, "Deployment", "observer")
)
assert not any(
    doc.get("kind") == "ConfigMap"
    and doc["metadata"]["name"].endswith("-observer-baselines")
    for doc in multi_docs
)
assert not any(
    (doc.get("metadata", {}).get("labels", {}) or {}).get("app.kubernetes.io/component")
    == "panel"
    for doc in multi_docs
)
assert not any(
    "dra-driver" in container_of(doc).get("image", "")
    for doc in multi_docs
    if doc.get("kind") == "Deployment"
)

baseline_docs = load(multi_baselines_path)
baseline_gate_flags = flags(by_component(baseline_docs, "Deployment", "lease-gate-controller"))
assert baseline_gate_flags["-claim-device-class"] == "ci-gpu", baseline_gate_flags
assert baseline_gate_flags["-claim-driver"] == "dra.ci.example", baseline_gate_flags
assert baseline_gate_flags["-claim-attribute-domain"] == "ci.example.io", baseline_gate_flags
assert baseline_gate_flags["-claim-prefix"] == "ci-claim", baseline_gate_flags
baseline_observer = by_component(baseline_docs, "Deployment", "observer")
baseline_observer_flags = flags(baseline_observer)
assert (
    baseline_observer_flags["-device-release-baseline-file"]
    == "/etc/gpu-reconcile/baselines.json"
), baseline_observer_flags
assert baseline_observer_flags["-device-release-baseline-used-mib"] == "0"
assert baseline_observer_flags["-device-release-baseline-used-slices"] == "0"
baseline_configmaps = [
    doc
    for doc in baseline_docs
    if doc.get("kind") == "ConfigMap"
    and doc["metadata"]["name"] == "gpu-reconcile-scheduler-observer-baselines"
]
assert len(baseline_configmaps) == 1
baseline_payload = json.loads(baseline_configmaps[0]["data"]["baselines.json"])
assert baseline_payload == {
    "cards": {
        "gpu-0": {
            "used_mib": 128,
            "used_slices": 1,
            "uuid": "GPU-ci-0",
            "pci_address": "0000:01:00.0",
        },
        "gpu-1": {"used_mib": 0, "used_slices": 0},
    }
}, baseline_payload
assert list(baseline_payload["cards"]) == ["gpu-0", "gpu-1"]
baseline_mounts = {
    mount["name"]: mount
    for mount in container_of(baseline_observer).get("volumeMounts", [])
}
assert baseline_mounts["observer-baselines"] == {
    "name": "observer-baselines",
    "mountPath": "/etc/gpu-reconcile/baselines.json",
    "subPath": "baselines.json",
    "readOnly": True,
}, baseline_mounts.get("observer-baselines")
assert volumes_by_name(baseline_observer)["observer-baselines"]["configMap"]["name"] == (
    "gpu-reconcile-scheduler-observer-baselines"
)

panel_docs = load(panel_path)
panel_deployment = by_component(panel_docs, "Deployment", "panel")
panel_service = by_component(panel_docs, "Service", "panel")
panel_account = by_component(panel_docs, "ServiceAccount", "panel")
assert panel_account["metadata"]["name"] == "gpu-reconcile-scheduler-panel"
assert panel_account["automountServiceAccountToken"] is False
assert panel_deployment["metadata"]["name"] == "gpu-reconcile-scheduler-panel"
assert panel_deployment["spec"]["replicas"] == 1
assert panel_deployment["spec"]["strategy"]["type"] == "Recreate"
assert_pod_security(panel_deployment, "panel")
panel_container = container_of(panel_deployment)
assert panel_container["command"] == [
    "/usr/local/bin/gpu-reconcile-scheduler",
    "panel",
], panel_container["command"]
assert re.search(r"@sha256:[0-9a-f]{64}$", panel_container["image"])
panel_args = panel_container["args"]
assert "-listen=:8080" in panel_args
assert "-admission-url=http://gpu-reconcile-scheduler-admission:8080" in panel_args
assert "-token-env=ADMISSION_TOKEN" in panel_args
assert "-timeout=5s" in panel_args
assert [arg for arg in panel_args if arg.startswith("-component=")] == [
    "-component=admission=http://gpu-reconcile-scheduler-admission:8080",
    "-component=extender=http://gpu-reconcile-scheduler:8080",
    "-component=lease-gate-controller=http://gpu-reconcile-scheduler-lease-gate-controller:9094",
    "-component=observer=http://gpu-reconcile-scheduler-observer:9093",
], panel_args
panel_env = {item["name"]: item for item in panel_container.get("env", [])}
assert panel_env["ADMISSION_TOKEN"]["valueFrom"]["secretKeyRef"] == {
    "name": "ci-active-credentials",
    "key": "reader-token",
}, panel_env
assert "value" not in panel_env["ADMISSION_TOKEN"]
assert panel_service["spec"]["type"] == "ClusterIP"
assert [(port["name"], port["port"], port["targetPort"]) for port in panel_service["spec"]["ports"]] == [
    ("http", 8080, "http")
]
assert not any(doc.get("kind") == "Ingress" for doc in panel_docs)
assert not any(doc.get("kind") == "Secret" for doc in panel_docs)

panel_custom_docs = load(panel_custom_path)
panel_custom_container = container_of(by_component(panel_custom_docs, "Deployment", "panel"))
assert "-listen=:8081" in panel_custom_container["args"]
assert "-timeout=7s" in panel_custom_container["args"]
assert [arg for arg in panel_custom_container["args"] if arg.startswith("-component=")] == [
    "-component=admission=http://admission.example:8080"
], panel_custom_container["args"]
custom_env = {item["name"]: item for item in panel_custom_container.get("env", [])}
assert custom_env["ADMISSION_TOKEN"]["valueFrom"]["secretKeyRef"]["key"] == "panel-reader"
custom_service = by_component(panel_custom_docs, "Service", "panel")
assert [(port["name"], port["port"]) for port in custom_service["spec"]["ports"]] == [("http", 8081)]

print("activeLoop: multi-card and panel rendered assertions passed")
PY
}
check_active_loop_multi_card_render \
  "$tmp/active-loop-multi.yaml" \
  "$tmp/active-loop-multi-baselines.yaml" \
  "$tmp/active-loop-panel.yaml" \
  "$tmp/active-loop-panel-custom.yaml"


# Retained admission PVC reuse: exercise Helm lookup against a fake Kubernetes API.
# Server-side dry-run renders lookup results; existingClaim is the supported path,
# and upgrade keeps managing the claim that the release already owns.
cat >"$tmp/fake-kube-api.py" <<'PY'
import http.server
import json
import pathlib
import sys

state_path = pathlib.Path(sys.argv[1])
port_path = pathlib.Path(sys.argv[2])


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass

    def handle_any(self, method):
        path = self.path.split("?")[0]

        def send(code, payload):
            body = json.dumps(payload).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        core = [
            {"name": "configmaps", "singularName": "configmap", "namespaced": True, "kind": "ConfigMap", "verbs": ["get", "list", "create", "patch"]},
            {"name": "persistentvolumeclaims", "singularName": "persistentvolumeclaim", "namespaced": True, "kind": "PersistentVolumeClaim", "verbs": ["get", "list", "create", "patch"]},
            {"name": "serviceaccounts", "singularName": "serviceaccount", "namespaced": True, "kind": "ServiceAccount", "verbs": ["get", "list", "create", "patch"]},
            {"name": "services", "singularName": "service", "namespaced": True, "kind": "Service", "verbs": ["get", "list", "create", "patch"]},
        ]
        apps = [
            {"name": "deployments", "singularName": "deployment", "namespaced": True, "kind": "Deployment", "verbs": ["get", "list", "create", "patch"]},
            {"name": "daemonsets", "singularName": "daemonset", "namespaced": True, "kind": "DaemonSet", "verbs": ["get", "list", "create", "patch"]},
        ]
        policy = [
            {"name": "poddisruptionbudgets", "singularName": "poddisruptionbudget", "namespaced": True, "kind": "PodDisruptionBudget", "verbs": ["get", "list", "create", "patch"]},
        ]
        rbac = [
            {"name": "roles", "singularName": "role", "namespaced": True, "kind": "Role", "verbs": ["get", "list", "create", "patch"]},
            {"name": "rolebindings", "singularName": "rolebinding", "namespaced": True, "kind": "RoleBinding", "verbs": ["get", "list", "create", "patch"]},
        ]
        admissionregistration = [
            {"name": "mutatingwebhookconfigurations", "singularName": "mutatingwebhookconfiguration", "namespaced": False, "kind": "MutatingWebhookConfiguration", "verbs": ["get", "list", "create", "patch"]},
        ]
        groups = [
            {"name": "apps", "versions": [{"groupVersion": "apps/v1", "version": "v1"}], "preferredVersion": {"groupVersion": "apps/v1", "version": "v1"}},
            {"name": "policy", "versions": [{"groupVersion": "policy/v1", "version": "v1"}], "preferredVersion": {"groupVersion": "policy/v1", "version": "v1"}},
            {"name": "rbac.authorization.k8s.io", "versions": [{"groupVersion": "rbac.authorization.k8s.io/v1", "version": "v1"}], "preferredVersion": {"groupVersion": "rbac.authorization.k8s.io/v1", "version": "v1"}},
            {"name": "admissionregistration.k8s.io", "versions": [{"groupVersion": "admissionregistration.k8s.io/v1", "version": "v1"}], "preferredVersion": {"groupVersion": "admissionregistration.k8s.io/v1", "version": "v1"}},
        ]
        if path == "/version":
            send(200, {"major": "1", "minor": "35", "gitVersion": "v1.35.0"})
        elif path == "/api":
            send(200, {"kind": "APIVersions", "versions": ["v1"], "serverAddressByClientCIDRs": []})
        elif path == "/apis":
            send(200, {"kind": "APIGroupList", "apiVersion": "v1", "groups": groups})
        elif path == "/api/v1":
            send(200, {"kind": "APIResourceList", "groupVersion": "v1", "resources": core})
        elif path == "/apis/apps/v1":
            send(200, {"kind": "APIResourceList", "groupVersion": "apps/v1", "resources": apps})
        elif path == "/apis/policy/v1":
            send(200, {"kind": "APIResourceList", "groupVersion": "policy/v1", "resources": policy})
        elif path == "/apis/rbac.authorization.k8s.io/v1":
            send(200, {"kind": "APIResourceList", "groupVersion": "rbac.authorization.k8s.io/v1", "resources": rbac})
        elif path == "/apis/admissionregistration.k8s.io/v1":
            send(200, {"kind": "APIResourceList", "groupVersion": "admissionregistration.k8s.io/v1", "resources": admissionregistration})
        elif method == "GET":
            if "/persistentvolumeclaims/" in path and state_path.read_text().strip() == "exists":
                name = path.rsplit("/", 1)[-1]
                namespace = path.split("/namespaces/")[1].split("/")[0]
                send(200, {"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": {"name": name, "namespace": namespace}})
            else:
                send(404, {"kind": "Status", "apiVersion": "v1", "status": "Failure", "reason": "NotFound", "message": "not found", "code": 404})
        else:
            length = int(self.headers.get("Content-Length", "0") or 0)
            body = self.rfile.read(length) if length else b"{}"
            try:
                obj = json.loads(body)
            except Exception:
                obj = {}
            obj.setdefault("metadata", {})["resourceVersion"] = "1"
            send(200 if method in ("PUT", "PATCH") else 201, obj)

    def do_GET(self):
        self.handle_any("GET")

    def do_POST(self):
        self.handle_any("POST")

    def do_PUT(self):
        self.handle_any("PUT")

    def do_PATCH(self):
        self.handle_any("PATCH")

    def do_DELETE(self):
        self.handle_any("DELETE")


server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
port_path.write_text(str(server.server_address[1]))
server.serve_forever()
PY
py=python
if ! "$py" -c 'import sys' >/dev/null 2>&1; then
  py=python3
fi
printf 'exists\n' >"$tmp/pvc-state"
"$py" "$tmp/fake-kube-api.py" "$tmp/pvc-state" "$tmp/fake-api-port" >"$tmp/fake-api.log" 2>&1 &
fake_api_pid=$!
for ((attempt = 0; attempt < 100; attempt += 1)); do
  [[ -s "$tmp/fake-api-port" ]] && break
  sleep 0.05
done
if [[ ! -s "$tmp/fake-api-port" ]]; then
  cat "$tmp/fake-api.log" >&2 || true
  fail "fake Kubernetes API did not start"
fi
fake_api_port="$(cat "$tmp/fake-api-port")"
cat >"$tmp/fake-kubeconfig" <<EOF
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: http://127.0.0.1:${fake_api_port}
  name: fake
contexts:
- context:
    cluster: fake
    user: fake
  name: fake
current-context: fake
users:
- name: fake
  user: {}
EOF
render_with_fake_api() {
  KUBECONFIG="$tmp/fake-kubeconfig" helm template gpu-reconcile-scheduler "$chart" --kube-version 1.35.0 "$@" --dry-run=server --disable-openapi-validation
}
if lookup_output="$(render_with_fake_api "${active_loop_req[@]}" 2>&1)"; then
  fail "activeLoop install must fail when the retained admission PVC exists without existingClaim"
fi
grep -Fq 'activeLoop.admission.persistence.existingClaim' <<<"$lookup_output" || fail "retained admission PVC failure must name activeLoop.admission.persistence.existingClaim"
grep -Fq 'gpu-reconcile-scheduler-admission' <<<"$lookup_output" || fail "retained admission PVC failure must name the retained claim"
lookup_upgrade="$(render_with_fake_api "${active_loop_req[@]}" --is-upgrade)"
grep -Fq 'kind: PersistentVolumeClaim' <<<"$lookup_upgrade" || fail "activeLoop upgrade must keep rendering its existing admission PVC"
grep -Fq 'claimName: gpu-reconcile-scheduler-admission' <<<"$lookup_upgrade" || fail "activeLoop upgrade must keep mounting its existing admission PVC"
lookup_existing="$(render_with_fake_api "${active_loop_req[@]}" --set activeLoop.admission.persistence.existingClaim=ci-journal)"
grep -Fq 'claimName: ci-journal' <<<"$lookup_existing" || fail "activeLoop existingClaim render must mount the retained claim"
if grep -Fq 'kind: PersistentVolumeClaim' <<<"$lookup_existing"; then
  fail "activeLoop existingClaim render must not recreate the retained PVC"
fi
printf 'missing\n' >"$tmp/pvc-state"
lookup_missing="$(render_with_fake_api "${active_loop_req[@]}")"
grep -Fq 'kind: PersistentVolumeClaim' <<<"$lookup_missing" || fail "activeLoop fresh install must create the admission PVC when none exists"
grep -Fq 'claimName: gpu-reconcile-scheduler-admission' <<<"$lookup_missing" || fail "activeLoop fresh install must mount the created admission PVC"
printf 'exists\n' >"$tmp/pvc-state"
if legacy_lookup_output="$(render_with_fake_api --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token 2>&1)"; then
  fail "admission install must fail when the retained admission PVC exists without existingClaim"
fi
grep -Fq 'admission.persistence.existingClaim' <<<"$legacy_lookup_output" || fail "legacy retained admission PVC failure must name admission.persistence.existingClaim"
lookup_legacy_existing="$(render_with_fake_api --set admission.enabled=true --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json --set auth.existingSecret=ci-admission-token --set admission.persistence.existingClaim=ci-claim)"
grep -Fq 'claimName: ci-claim' <<<"$lookup_legacy_existing" || fail "legacy admission existingClaim render must mount the retained claim"
if grep -Fq 'kind: PersistentVolumeClaim' <<<"$lookup_legacy_existing"; then
  fail "legacy admission existingClaim render must not recreate the retained PVC"
fi

bash hack/verify-active-loop-observability.sh

echo "chart: render fixtures passed"
