# Dashboards

Four Grafana dashboards cover the scheduler. They share the tag set `gpu`, `scheduler`, `reconcile`, so the dashboard dropdown in the header lists all four and keeps the time range and variables when you switch.

| File | UID | Focus |
|---|---|---|
| `overview.json` | `gpu-reconcile-overview` | Traffic, decisions, capacity, extender latency |
| `reconcile.json` | `gpu-reconcile-reconcile` | Gap per card, decision reasons, feasibility failures |
| `governance.json` | `gpu-reconcile-governance` | Fairness, leases, completion; requires the core exporter |
| `operations.json` | `gpu-reconcile-operations` | Health, error ratio, configuration revision, switches, telemetry age, admission service health/leases/latency, active-loop gate-controller and observer readiness/actions, active alerts |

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

The local stack in `deploy/observability/` provisions the datasources and loads
all four JSON files automatically:

```bash
docker compose -f deploy/observability/docker-compose.yaml up -d
```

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

The dashboards assume a Prometheus datasource. Set the `datasource` variable
after import. The Operations dashboard also needs an Alertmanager datasource
for the alert list panel.

## Requirements

- The extender must be scraped at `/metrics`; see [docs/operations/metrics.md](../../docs/operations/metrics.md).
- The Governance dashboard needs the core metrics. Run the reference exporter with `gpu-reconcile-scheduler exporter -addr=:9090` and scrape it; a production deployment replaces it with the scheduler adapter. The dashboard states this at the top.
- The Operations dashboard needs the file exporter or a real adapter for telemetry metrics, plus Alertmanager for the alert list.
- The operator console is a separate admin listener; see [docs/operations/control-panel.md](../../docs/operations/control-panel.md). It is disabled by default.

## Adding a panel

1. Pick the row and the 24-column grid position. Keep the four-stat top row.
2. Name the panel as the question it answers, not the metric it queries.
3. Set the unit and thresholds. Add a one-sentence description with the failure mode.
4. Add a data link if the panel identifies a card, node, or tenant.
5. Check that the query uses the Node/Card/Tenant variables when the metric has those labels.
6. Import the JSON into a local Grafana and confirm the panel renders before opening a pull request.
