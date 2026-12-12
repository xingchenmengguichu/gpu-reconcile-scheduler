---
name: observability
description: Add or review a metric, alert, dashboard, or local telemetry source. Use when changing what operators can see or alert on.
---

# Observability

## When to use

- Adding a metric or a label.
- Adding an alert, a recording rule, or a runbook entry.
- Changing a dashboard query or a panel.
- Debugging the local Prometheus, Alertmanager, or Grafana stack.

## Procedure

1. Read `docs/operations/metrics.md` for the metric contract.
2. Name metrics `subsystem_name_unit`; keep labels bounded. Do not put pod IDs or
   free-form strings in labels.
3. Add the metric to `test/dashboards/dashboards_test.go`'s label contract if a
   dashboard uses it.
4. Add an alert only with a runbook section and a `runbook_url` annotation.
5. For a dashboard, keep the 24-column grid, the four-stat top row, units,
   thresholds, descriptions, and a drill-down where a card, node, or tenant is
   identified.
6. Run the checks:

```bash
go test ./test/dashboards
bash hack/verify-observability.sh
docker compose -f deploy/observability/docker-compose.yaml config
```

## Pitfalls

- A query that filters on a label the producer does not set.
- A gauge reset per request that makes a `for:` alert resolve when traffic stops.
- A synthesised metric presented as a production signal.
- An alert without a receiver or a runbook.
- A dashboard with no description or an implicit unit.

## Code pointers

- `pkg/metrics/metrics.go`
- `pkg/extender/server.go`
- `pkg/telemetry/telemetry.go`
- `deploy/prometheus/rules.yaml`
- `deploy/dashboards/operations.json`
- `docs/operations/alerting.md`
- `docs/operations/runbook.md`
