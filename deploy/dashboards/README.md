# Dashboards

Four Grafana dashboards cover the scheduler. They share the tag set `gpu`, `scheduler`, `reconcile`, so the dashboard dropdown in the header lists all four and keeps the time range and variables when you switch.

| File | UID | Focus |
|---|---|---|
| `overview.json` | `gpu-reconcile-overview` | Traffic, decisions, capacity, extender latency |
| `reconcile.json` | `gpu-reconcile-reconcile` | Gap per card, decision reasons, feasibility failures |
| `governance.json` | `gpu-reconcile-governance` | Fairness, leases, completion; requires the reference core exporter |
| `operations.json` | `gpu-reconcile-operations` | Health, error ratio, configuration revision, switches, telemetry age, admission service health/active leases/latency, active-loop gate-controller and observer readiness/actions, active alerts |

The Governance dashboard and any reference-exporter panels are simulator /
reference data, not active-loop measurements. The Operations admission row and
Active loop row use the real admission, extender, and controller metrics.

## Layout

Every dashboard uses the same structure:

- A row header, then four stat panels across the top. The value carries the threshold color; there is no full-panel background.
- Two timeseries or a timeseries and a table per row. Lines are 2 px with a 6% fill and a table legend, not a crowded chart.
- A text panel at the bottom with the metric source or the drill-down hint.
- Units are explicit: `mebibytes` for MiB, `suffix:pp` for percentage points, `percentunit` for ratios, `seconds` for latency, `ops` for rates.
- Thresholds are green, orange, and red; every panel and every dashboard has a description.

The JSON is hand-built, not imported from a community dashboard. It follows the common Grafana pattern: 24-column grid, four top-line stats, one question per row, and a table legend instead of a color-only chart.

## Navigation

- **Dashboard dropdown**: header link, filtered by the shared tags. It preserves variables and time.
- **Variables**: `datasource`, `node`, `card` on Overview and Reconcile; `datasource`, `tenant` on Governance.
- **Drill-down**: the "Cards with the largest gap" and "Top gaps" tables link a card to the Reconcile dashboard with `var-node` and `var-card` set.

## Import

The local stack in `deploy/observability/` is a legacy extender/admission demo
and provisions the datasources and loads all four JSON files automatically:

```bash
docker compose -f deploy/observability/docker-compose.yaml up -d
```

It is not the `activeLoop` stack. The active loop does not bundle Prometheus,
Grafana, or Alertmanager; connect your own stack.

Grafana UI manual import: **Dashboards → New → Import → Upload JSON**.

Provisioning example:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: gpu-reconcile-dashboards
  labels:
    grafana_dashboard: "1"
data:
  overview.json: |-
    # contents of overview.json
```

A Grafana dashboard sidecar can pick up a ConfigMap from the files:

```bash
kubectl create configmap gpu-reconcile-dashboards \
  --from-file=deploy/dashboards/overview.json \
  --from-file=deploy/dashboards/reconcile.json \
  --from-file=deploy/dashboards/governance.json \
  --from-file=deploy/dashboards/operations.json \
  -n monitoring
kubectl label configmap gpu-reconcile-dashboards grafana_dashboard=1 -n monitoring
```

The dashboards assume a Prometheus datasource. Set the `datasource` variable
after import. The Operations dashboard also needs a Grafana Alertmanager
datasource for the alert list panel; without one that panel shows no data.

## Active-loop monitoring

The `activeLoop` chart renders the admission, extender, lease-gate controller,
and observer Pods with scrape annotations and Services with named ports. The
collector is a DaemonSet that writes the shared telemetry snapshot; it has no
metrics listener or scrape annotations.

- With `observability.serviceMonitor.enabled=true` (Prometheus Operator), the
  ServiceMonitor uses `jobLabel: app.kubernetes.io/component`, yielding the
  `admission`, `extender`, `lease-gate-controller`, and `observer` job labels
  used by the dashboards and alerts. It exposes both `http` and `metrics`
  endpoints; the operator skips a port absent on a Service.
- Without the ServiceMonitor, annotation-based discovery does not set `job` to
  the component name. Add a relabel rule that copies
  `__meta_kubernetes_pod_label_app_kubernetes_io_component` into `job`.
- Deploy an Alertmanager datasource in Grafana and select it in the
  Operations dashboard variable for the alert list.
- `observability.prometheusRule.enabled=true` provides the matching alert
  rules; the chart does not install Prometheus Operator CRDs or the monitoring
  stack itself.

## Requirements

- The extender must be scraped at `/metrics`; see [docs/operations/metrics.md](../../docs/operations/metrics.md).
- The Governance dashboard needs the reference core metrics. Run `gpu-reconcile-scheduler exporter -addr=:9090` and scrape it; the panel states this. These metrics are synthetic and not active-loop measurements.
- The Operations dashboard's admission and Active loop rows use real admission, extender, and controller metrics. The telemetry age panel needs the file exporter or a real adapter, and the alert list needs Alertmanager.
- The active loop has no operator console. Read-only diagnosis uses `/status`, `/metrics`, and the `status` CLI. The frozen legacy console on the admin listener is documented in [docs/operations/control-panel.md](../../docs/operations/control-panel.md) and is disabled by default.

## Adding a panel

1. Pick the row and the 24-column grid position. Keep the four-stat top row.
2. Name the panel as the question it answers, not the metric it queries.
3. Set the unit and thresholds. Add a one-sentence description with the failure mode.
4. Add a data link if the panel identifies a card, node, or tenant.
5. Check that the query uses the Node/Card/Tenant variables when the metric has those labels.
6. Import the JSON into a local Grafana and confirm the panel renders before opening a pull request.
