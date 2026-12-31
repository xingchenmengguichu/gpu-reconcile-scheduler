#!/usr/bin/env bash
# Render the Helm chart's active-loop observability contract: observer
# readiness, ServiceMonitor metrics scraping, and mode-aware PrometheusRule
# branches with active-loop availability alerts.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
# Keep POSIX paths in --set values intact when run from Git Bash on Windows.
export MSYS_NO_PATHCONV=1
export MSYS2_ARG_CONV_EXCL='*'

if ! command -v helm >/dev/null 2>&1; then
  echo "active-loop-observability: helm is required but unavailable" >&2
  exit 1
fi

py=python
if ! "$py" -c 'import sys' >/dev/null 2>&1; then
  py=python3
fi
if ! "$py" -c 'import yaml' >/dev/null 2>&1; then
  echo "active-loop-observability: python with PyYAML is required" >&2
  exit 1
fi

chart="deploy/helm/gpu-reconcile-scheduler"
render() {
  helm template gpu-reconcile-scheduler "$chart" --kube-version 1.35.0 "$@"
}

tmp="$(mktemp -d ./.active-loop-observability.XXXXXX)"
trap 'rm -rf "$tmp"' EXIT

active_digest="sha256:$(printf 'a%.0s' {1..64})"
render \
  --set activeLoop.enabled=true \
  --set activeLoop.node=node-a \
  --set activeLoop.card=gpu-0 \
  --set activeLoop.credentials.existingSecret=ci-active-credentials \
  --set activeLoop.leaseGateController.webhook.tls.existingSecret=ci-webhook-tls \
  --set activeLoop.leaseGateController.webhook.caBundle=Y2ktY2EtYnVuZGxl \
  --set activeLoop.telemetry.hostPath=/var/lib/gpu-reconcile/telemetry \
  --set image.digest="$active_digest" \
  --set leaseController.image.repository=registry.example/lease-controller \
  --set leaseController.image.digest="$active_digest" \
  --set leaseGateController.image.repository=registry.example/lease-gate-controller \
  --set leaseGateController.image.digest="$active_digest" \
  --set collector.image.repository=registry.example/collector \
  --set collector.image.digest="$active_digest" \
  --set observability.serviceMonitor.enabled=true \
  --set observability.prometheusRule.enabled=true >"$tmp/active-loop.yaml"

render \
  --set admission.enabled=true \
  --set admission.telemetry.snapshotPath=/etc/gpu/snapshot.json \
  --set auth.existingSecret=ci-admission-token \
  --set observability.serviceMonitor.enabled=true \
  --set observability.prometheusRule.enabled=true >"$tmp/admission-only.yaml"

render \
  --set observability.serviceMonitor.enabled=true \
  --set observability.prometheusRule.enabled=true >"$tmp/extender-only.yaml"

render \
  --set tls.enabled=true \
  --set tls.secretName=ci-tls \
  --set observability.serviceMonitor.enabled=true \
  --set observability.serviceMonitor.interval=15s \
  --set observability.serviceMonitor.tlsConfig.ca.secret.name=ci-ca >"$tmp/monitor-tls.yaml"

"$py" - "$tmp/active-loop.yaml" "$tmp/admission-only.yaml" "$tmp/extender-only.yaml" "$tmp/monitor-tls.yaml" <<'PY'
import sys

import yaml


def load(path):
    with open(path, encoding="utf-8") as handle:
        return [doc for doc in yaml.safe_load_all(handle) if doc]


def by_kind(docs, kind):
    matches = [doc for doc in docs if doc.get("kind") == kind]
    assert matches, f"no {kind} rendered"
    return matches


def by_component(docs, kind, name):
    for doc in docs:
        if doc.get("kind") != kind:
            continue
        labels = doc.get("metadata", {}).get("labels", {}) or {}
        if labels.get("app.kubernetes.io/component") == name:
            return doc
    raise AssertionError(f"no {kind} with component {name}")


def group_alerts(rule, group_name):
    for group in rule["spec"]["groups"]:
        if group["name"] == group_name:
            return {item["alert"]: item for item in group.get("rules", []) if "alert" in item}
    return {}


def monitor_endpoints(monitor, interval):
    endpoints = {endpoint["port"]: endpoint for endpoint in monitor["spec"]["endpoints"]}
    assert set(endpoints) == {"http", "metrics"}, endpoints
    for port, endpoint in endpoints.items():
        assert endpoint.get("path") == "/metrics", (port, endpoint)
        assert endpoint.get("interval") == interval, (port, endpoint)
    return endpoints


# The ServiceMonitor must expose both port: http and port: metrics endpoints;
# the observer readiness probe must read /readyz while liveness keeps /healthz.
active_docs = load(sys.argv[1])
monitor = by_kind(active_docs, "ServiceMonitor")[0]
assert monitor["spec"]["jobLabel"] == "app.kubernetes.io/component"
selector = monitor["spec"]["selector"]["matchLabels"]
assert "app.kubernetes.io/name" in selector and "app.kubernetes.io/instance" in selector
endpoints = monitor_endpoints(monitor, "30s")
for port in ("http", "metrics"):
    assert "scheme" not in endpoints[port], (port, endpoints[port])

# Admission and extender Services without a metrics port still render; the
# Prometheus Operator skips endpoints whose named port is absent.
admission_service = by_component(active_docs, "Service", "admission")
assert [port["name"] for port in admission_service["spec"]["ports"]] == ["http"]
extender_service = by_component(active_docs, "Service", "extender")
assert [port["name"] for port in extender_service["spec"]["ports"]] == ["http"]

observer = by_component(active_docs, "Deployment", "observer")
observer_container = observer["spec"]["template"]["spec"]["containers"][0]
readiness = observer_container["readinessProbe"]["httpGet"]
liveness = observer_container["livenessProbe"]["httpGet"]
assert readiness == {"path": "/readyz", "port": "metrics"}, readiness
assert liveness == {"path": "/healthz", "port": "metrics"}, liveness
observer_annotations = observer["spec"]["template"]["metadata"]["annotations"]
assert observer_annotations["prometheus.io/scrape"] == "true"
assert observer_annotations["prometheus.io/port"] == "9093"
assert observer_annotations["prometheus.io/path"] == "/metrics"
observer_service = by_component(active_docs, "Service", "observer")
assert {port["name"]: port["port"] for port in observer_service["spec"]["ports"]} == {"metrics": 9093}
observer_flags = dict(arg.split("=", 1) for arg in observer_container["args"] if arg.startswith("-"))
assert observer_flags["-metrics-addr"] == "0.0.0.0:9093", observer_flags

gate = by_component(active_docs, "Deployment", "lease-gate-controller")
gate_container = gate["spec"]["template"]["spec"]["containers"][0]
gate_annotations = gate["spec"]["template"]["metadata"]["annotations"]
assert gate_annotations["prometheus.io/port"] == "9094"
gate_service = by_component(active_docs, "Service", "lease-gate-controller")
assert {port["name"]: port["port"] for port in gate_service["spec"]["ports"]} == {
    "webhook": 9443,
    "metrics": 9094,
}
gate_flags = dict(arg.split("=", 1) for arg in gate_container["args"] if arg.startswith("-"))
assert gate_flags["-metrics-addr"] == "0.0.0.0:9094", gate_flags

rule = by_kind(active_docs, "PrometheusRule")[0]
admission_alerts = group_alerts(rule, "gpu-reconcile-scheduler-admission")
assert {"AdmissionDown", "AdmissionNotReady", "AdmissionErrorRateHigh"} <= set(admission_alerts)
extender_alerts = group_alerts(rule, "gpu-reconcile-scheduler")
assert {"ReconcileGapHigh", "StaleCardTelemetry", "ExtenderDown"} <= set(extender_alerts)
active_loop_alerts = group_alerts(rule, "gpu-reconcile-scheduler-active-loop")
expected_active_alerts = {
    "LeaseGateControllerDown": 'up{job="lease-gate-controller"} == 0',
    "LeaseGateControllerNotReady": "lease_gate_controller_ready == 0",
    "ObserverDown": 'up{job="observer"} == 0',
    "ObserverNotReady": "lease_controller_ready == 0",
}
assert set(active_loop_alerts) == set(expected_active_alerts), active_loop_alerts.keys()
for name, expression in expected_active_alerts.items():
    assert active_loop_alerts[name]["expr"] == expression, (name, active_loop_alerts[name]["expr"])
    annotations = active_loop_alerts[name]["annotations"]
    assert annotations.get("summary"), name
    assert annotations.get("description"), name
    assert annotations["runbook_url"].endswith("#" + name.lower()), annotations["runbook_url"]
for name, item in admission_alerts.items():
    assert item["annotations"]["runbook_url"].endswith("#" + name.lower()), (name, item)
for name, item in extender_alerts.items():
    assert item["annotations"]["runbook_url"].endswith("#" + name.lower()), (name, item)

admission_docs = load(sys.argv[2])
admission_rule = by_kind(admission_docs, "PrometheusRule")[0]
assert {"AdmissionDown", "AdmissionNotReady", "AdmissionErrorRateHigh"} <= set(
    group_alerts(admission_rule, "gpu-reconcile-scheduler-admission")
)
assert not group_alerts(admission_rule, "gpu-reconcile-scheduler"), "admission-only mode must not render extender rules"
assert not group_alerts(admission_rule, "gpu-reconcile-scheduler-active-loop")
monitor_endpoints(by_kind(admission_docs, "ServiceMonitor")[0], "30s")

extender_docs = load(sys.argv[3])
extender_rule = by_kind(extender_docs, "PrometheusRule")[0]
assert {"ReconcileGapHigh", "StaleCardTelemetry", "ExtenderDown"} <= set(
    group_alerts(extender_rule, "gpu-reconcile-scheduler")
)
assert not group_alerts(extender_rule, "gpu-reconcile-scheduler-admission"), "extender-only mode must not render admission rules"
assert not group_alerts(extender_rule, "gpu-reconcile-scheduler-active-loop")
monitor_endpoints(by_kind(extender_docs, "ServiceMonitor")[0], "30s")

tls_docs = load(sys.argv[4])
tls_endpoints = monitor_endpoints(by_kind(tls_docs, "ServiceMonitor")[0], "15s")
for port, endpoint in tls_endpoints.items():
    assert endpoint.get("scheme") == "https", (port, endpoint)
    assert endpoint.get("tlsConfig", {}).get("ca", {}).get("secret", {}).get("name") == "ci-ca", (port, endpoint)

print("active-loop-observability: rendered assertions passed")
PY
