#!/usr/bin/env bash
# Render the Helm chart with the fixtures that lock the configuration contract:
# no hardcoded margin/max-age flags, a writable admin telemetry directory, a
# collector security-context override, and a single job label shared by the
# ServiceMonitor and PrometheusRule.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
# Keep POSIX paths in --set values intact when run from Git Bash on Windows.
export MSYS_NO_PATHCONV=1
export MSYS2_ARG_CONV_EXCL='*'

if ! command -v helm >/dev/null 2>&1; then
  echo "chart: helm is unavailable; render checks skipped"
  exit 0
fi

chart="deploy/helm/gpu-reconcile-scheduler"
fail() {
  echo "chart: $1" >&2
  exit 1
}
render() {
  helm template gpu-reconcile-scheduler "$chart" "$@"
}

default="$(render)"
if grep -qE -- '(-margin-mib=|(^|[[:space:]])-max-age=)' <<<"$default"; then
  fail "default render must not hardcode margin or max-age flags"
fi

cfg="$(render --set config.existingConfigMap=extender-config)"
grep -q -- '-config=/etc/gpu-reconcile/config.json' <<<"$cfg" || fail "config flag missing"
if grep -q -- '-margin-mib=' <<<"$cfg"; then
  fail "config render overrides the config file margin with a flag"
fi

tmp="$(mktemp -d ./.chart-fixture.XXXXXX)"
trap 'rm -rf "$tmp"' EXIT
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
grep -q 'readOnlyRootFilesystem: false' <<<"$collector" || fail "collector security override not rendered"

mon="$(render --set observability.serviceMonitor.enabled=true --set observability.prometheusRule.enabled=true)"
grep -q 'jobLabel: app.kubernetes.io/component' <<<"$mon" || fail "service monitor jobLabel missing"
grep -q 'app.kubernetes.io/component: extender' <<<"$mon" || fail "service component label missing"
grep -q 'up{job="extender"} == 0' <<<"$mon" || fail "prometheus rule job label does not match"

echo "chart: render fixtures passed"
