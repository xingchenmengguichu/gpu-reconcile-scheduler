# Observability stack

> **Historical record (2026-12-28):** the observability stack and live smoke
> are outside the active scope; see [Project scope](../scope.md). This page
> retains the local stack instructions and the closed G-67 record.

The local stack runs the extender, the reference exporter, an admission
service with synthetic traffic, Prometheus, Alertmanager, Grafana, and an
alert sink. It is a legacy extender/admission demo and a development aid, not
the `activeLoop` stack and not a production deployment. The active loop does
not bundle Prometheus, Grafana, or Alertmanager; point an external monitoring
stack at the active-loop scrape endpoints below.

## Run

```bash
docker compose -f deploy/observability/docker-compose.yaml up -d
```

| URL | Service |
|---|---|
| <http://127.0.0.1:8080/metrics> | Extender metrics |
| <http://127.0.0.1:9090/metrics> | Reference core metrics |
| <http://127.0.0.1:8081/metrics> | Admission metrics (`/healthz`, `/readyz`, `/status`) |
| <http://127.0.0.1:9091> | Prometheus |
| <http://127.0.0.1:9093> | Alertmanager |
| <http://127.0.0.1:3000> | Grafana (anonymous admin in the demo) |

The admission service uses the synthetic snapshot in
`deploy/observability/admission/snapshot.json` with `-margin-mib=0` and
`-max-age=1h`: the margin and sample-age checks stay enabled, with a wide age
window for the local fixture. It runs
`-auth-config=/etc/gpu-reconcile-auth/callers.json` with named owner and
observer callers, so admission API requests
must send a bearer token (`observability-owner-token` for `admission-traffic`,
`observability-observer-token` for the observer role). `/metrics`, `/healthz`,
and `/readyz` stay open. The extender, Prometheus, Alertmanager, and Grafana in
this demo are unauthenticated for local use; do not expose the stack.

Grafana provisions the Prometheus and Alertmanager datasources and loads the
dashboards from `deploy/dashboards`. The Operations dashboard alert list uses
the Grafana Alertmanager datasource; without one, that panel has no data.
The anonymous admin setting is for the local stack only; do not copy it into a
shared environment.

## Runtime smoke

`hack/observability-smoke.sh` builds and starts the stack, waits for admission,
Prometheus, Alertmanager, and Grafana, then checks at runtime that:

- all three Prometheus scrape jobs (`extender`, `exporter`, `admission`) are up;
- all five `scheduler:*` recording rules are loaded and admission metrics
  records live request traffic;
- Grafana has the Prometheus/Alertmanager datasources and the provisioned
  `gpu-reconcile-operations` dashboard;
- Alertmanager delivers a test alert to `alert-sink`;
- stopping the extender makes the `ExtenderDown` rule fire in Prometheus, and
  Alertmanager delivers that fired alert to `alert-sink`.

```bash
bash hack/observability-smoke.sh
REQUIRE_DOCKER=1 bash hack/observability-smoke.sh  # fail instead of skipping
```

`bash hack/verify-observability.sh` validates the compose/JSON assets and runs
`promtool check rules` plus the rule unit tests in
`deploy/prometheus/tests/rules_test.yaml`; the required CI `build and test` job
runs this script. The script uses a dedicated compose project name and removes
its containers and volumes on exit. It skips with a notice when Docker is
unavailable; a local skip is not evidence. The recorded synthetic CI run is in
[observability-live.md](../../evidence/observability-live.md).

## CI live smoke

[`.github/workflows/observability-live.yml`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/.github/workflows/observability-live.yml)
runs `REQUIRE_DOCKER=1 bash hack/observability-smoke.sh` on `ubuntu-latest` for
push/pull-request changes to the observability stack, on a weekly schedule, and
on manual dispatch, then uploads `observability-smoke.log` as the
`observability-live-logs` artifact. Start it manually from **Actions →
observability-live → Run workflow** (or `gh workflow run
observability-live.yml --ref dev`). The workflow is not part of `ci gate`; the
required `build and test` job runs the static asset checks and promtool rule
unit tests through `hack/verify-observability.sh`. The historical G-67 closure
records the green `dev` run 50001436649 and the synthetic evidence page
[observability-live.md](../../evidence/observability-live.md); no production/SLA
claim is made.

## Real telemetry

On a GPU node, write a snapshot every few seconds:

```bash
sudo install -d /var/lib/gpu-reconcile
sudo hack/collect-gpu-telemetry.sh /var/lib/gpu-reconcile/telemetry.json "$(hostname)" timeslice 4
```

Run the exporter against the file:

```bash
gpu-reconcile-scheduler exporter \
  -addr=:9090 \
  -source=file \
  -snapshot=/var/lib/gpu-reconcile/telemetry.json \
  -max-age=15s
```

The exporter publishes `telemetry_free_mib`, `telemetry_used_mib`,
`telemetry_stale_cards`, `telemetry_sample_age_seconds`, and
`telemetry_snapshot_timestamp_seconds`. A load error increments
`telemetry_load_errors_total` and leaves the last good gauges in place.

The collector script is a file writer, not a daemon. Run it from cron, a
systemd timer, or a DaemonSet that mounts `nvidia-smi` and the snapshot
directory. The script does not accept an executable path.

## Active loop discovery and alerting

The Helm `activeLoop` profile deploys the admission service, extender,
lease-gate controller, observer, and collector as one single-node closed loop.
The four Deployment Pods (admission, extender, lease-gate controller, observer)
carry the standard scrape annotations, and their Services expose named ports:

| Component | Metrics listener | Service port | Job label |
|---|---|---|---|
| Admission | `:8080/metrics` | `http` | `admission` |
| Extender | `:8080/metrics` | `http` | `extender` |
| Lease-gate controller | `leaseGateController.metricsPort` (default `9094`) | `metrics` | `lease-gate-controller` |
| Observer | `leaseController.metricsPort` (default `9093`) | `metrics` | `observer` |
| Collector | none | none | none |

The collector is a DaemonSet that writes the shared telemetry snapshot; it has
no metrics listener, scrape annotations, or Service. Prometheus observes its
output through the snapshot-serving components and their metrics. The active
loop does not install Prometheus, Grafana, or Alertmanager; an external stack
scrapes these Services and evaluates the chart's PrometheusRule.

Both controller listeners serve `/metrics`, `/healthz`, and `/readyz`. The
lease-gate controller readiness gauge is `lease_gate_controller_ready`; the
observer readiness gauge is `lease_controller_ready`. Readiness stays 503
until the component completes its Pod informer cache sync, while `/healthz`
stays 200 during startup. The active-loop Deployment probes readiness at
`/readyz` and liveness at `/healthz` on the metrics port.

`observability.serviceMonitor.enabled=true` renders a ServiceMonitor with
`jobLabel: app.kubernetes.io/component` and both `port: http` and `port: metrics`
endpoints. Prometheus Operator skips an endpoint whose named port is absent on
a Service, so admission and extender keep their `http` scrape and active-loop
gate-controller and observer Services are scraped through the `metrics`
endpoint. The chart does not require Prometheus Operator CRDs; the resources
are optional and disabled by default.

When the ServiceMonitor is disabled, annotation-based Kubernetes discovery
does not set `job` to the component name. The shipped rules and dashboards
query `job="admission"`, `job="extender"`, `job="lease-gate-controller"`, and
`job="observer"`, so add a relabel rule that copies the component label into
`job`:

```yaml
relabel_configs:
  - source_labels: [__meta_kubernetes_pod_label_app_kubernetes_io_component]
    target_label: job
```

The Operations dashboard's alert list also needs an Alertmanager datasource in
Grafana.

`observability.prometheusRule.enabled=true` renders the admission and
extender/reconcile alert groups in every active-loop render plus the
active-loop availability alerts: `LeaseGateControllerDown`,
`LeaseGateControllerNotReady`, `ObserverDown`, and `ObserverNotReady`. The
first checks for each alert are in
[runbook.md](runbook.md#leasegatecontrollerdown). The static
`deploy/prometheus/rules.yaml` carries the same active-loop alert group and is
covered by the `deploy/prometheus/tests/rules_test.yaml` unit tests.
Render-time assertions for the active-loop metrics, probes, ServiceMonitor
endpoints, PrometheusRule groups, and rule branches run in
`hack/verify-active-loop-observability.sh`.

## Test an alert

```bash
curl -s -X POST http://127.0.0.1:9093/api/v2/alerts \
  -H 'Content-Type: application/json' \
  -d '[{"labels":{"alertname":"DemoAlert","severity":"warning","component":"demo"},"annotations":{"summary":"demo"}}]'
docker compose -f deploy/observability/docker-compose.yaml logs alert-sink
```

## Boundaries

- The core exporter is a deterministic scenario, not a controller.
- The file collector reads `nvidia-smi`; it does not use NVML or DCGM.
- The compose admission API requires the named-caller bearer tokens; the rest
  of the local stack is unauthenticated, and the active loop does not bundle
  this stack.
- The stack does not ship long-term storage, HA Alertmanager, or a production
  Grafana configuration.
