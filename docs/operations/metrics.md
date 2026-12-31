# Metrics

The extender exposes Prometheus text metrics at `GET /metrics` on the same port as the API (`:8080` by default). The Helm chart and the kustomize base add the standard scrape annotations:

```yaml
prometheus.io/scrape: "true"
prometheus.io/port: "8080"
prometheus.io/path: "/metrics"
```

The registry is in `pkg/metrics`. It has no third-party dependency and writes the Prometheus text format directly.

If the extender serves TLS (`-tls-cert` and `-tls-key`), set the scrape scheme to `https` and configure the CA. The Helm chart adds the `prometheus.io/scheme` annotation, switches the probes when `tls.enabled` is set, and renders `observability.serviceMonitor.tlsConfig` under the ServiceMonitor endpoint for CA/insecure-skip settings. Kubelet HTTP probes cannot carry a custom CA, so the node must trust the certificate or its issuer. `/metrics` is intentionally outside the optional bearer token check so the scrape does not need API credentials.

## Extender metrics

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `extender_requests_total` | counter | `method` | Requests to filter, prioritize, and preempt |
| `extender_errors_total` | counter | `method` | Responses with status 400 or above, plus a standard filter result that carries `Error` |
| `extender_request_duration_seconds` | histogram | `method` | Request latency |
| `reconcile_decisions_total` | counter | `decision`, `reason`, `node`, `card` | Gate decisions per card |
| `reconcile_gap_mib` | gauge | `node`, `card` | Declared free minus measured free memory |
| `directory_stale_cards` | gauge | `node`, `card` | 1 when the gate considers the sample stale (flag, future timestamp, or older than max age), 0 otherwise |
| `feasibility_rejections_total` | counter | `reason`, `node`, `card` | Hard-constraint failures after the gate passes |
| `telemetry_ingest_total` | counter | `result` | Admin telemetry push attempts (`ok` or `rejected`) |
| `inventory_load_errors_total` | counter | none | Pod inventory read, parse, or age failures during standard preempt (meta victims still pass through) |
| `extender_preemption_rejections_total` | counter | `method`, `reason` | Strict GPU preemption requests rejected fail-closed (`method` is `preempt` or `standard_preempt`, `reason` is `lease_preempt_unsupported`) |

Reason codes are stable strings: `ok`, `stale_telemetry`, `measured_shortfall`, `slices`, `declared_memory`, and `form_policy` (strict card form enforcement).

The per-card gauges (`reconcile_gap_mib`, `directory_stale_cards`) are reset at the start of each filter request, so they describe the cards in the most recent request. A card that leaves the request disappears. With concurrent requests, the last request wins; there is no cross-process TTL.

## Admission service metrics

`gpu-reconcile-scheduler serve` exposes `GET /metrics` on its API port. Like the extender, `/metrics` is outside the optional bearer token check. The registry is private to the process; the lease gauges and epoch/revision are refreshed from a consistent journal snapshot on each scrape.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `admission_requests_total` | counter | `method` | Requests to `admit`, `reserve`, `complete`, `abort`, `activate`, `unreserve`, `heartbeat`, `status`, and the read-only `live-leases` view, including rejected requests |
| `admission_errors_total` | counter | `method`, `code` | Requests with status 400 or above; `code` is `bad_request`, `unauthorized`, `forbidden`, `not_found`, `method_not_allowed`, `conflict`, `rate_limited`, `unavailable`, `internal`, or `other` |
| `admission_rate_limited_total` | counter | `method` | Authenticated requests rejected with HTTP 429 by the opt-in per-credential in-memory token-bucket rate limit |
| `admission_request_duration_seconds` | histogram | `method` | Admission handler request latency |
| `admission_audit_write_errors_total` | counter | none | Failed audit appends from request handling or reclaim/compaction maintenance; the lease journal remains authoritative and the error is also logged |
| `admission_leases` | gauge | `state` | Leases in each state (`pending`, `active`, `released`, `expired`, `failed`) at scrape time |
| `admission_journal_epoch` | gauge | none | Writer epoch last loaded or written by the store |
| `admission_journal_revision` | gauge | none | Journal revision last loaded or written by the store |
| `admission_journal_holder_info` | gauge | `holder` | Always 1; carries the operator-supplied `Config.Holder` label (observability only, not leader election or fencing) |
| `admission_fenced_total` | counter | `method` | Mutations or snapshots rejected because the store epoch was superseded (`ErrFenced`) |
| `admission_stale_writer_total` | counter | `method` | Mutations or snapshots rejected because the journal revision advanced (`ErrStaleRevision`) |
| `admission_commit_uncertain_total` | counter | `method` | Journal commits whose rename succeeded but directory fsync failed (`ErrCommitUncertain`); state is committed, durability uncertain |
| `admission_outcome_unknown_total` | counter | `method` | Backend commits whose outcome could not be determined (`ErrOutcomeUnknown`); callers must reconcile before retrying, and state is not assumed committed |
| `admission_ready` | gauge | none | 1 when the handler readiness callback is satisfied, 0 otherwise |

These metrics describe one process. The file backend remains single-writer; the
optional etcd backend adds election-based ownership and fencing, but the metrics
do not imply high availability or an SLA. `GET /live-leases` is read-only,
returns a minimal pending/active lease view to full-visibility credentials, and
does not add a separate gauge. Adapter hydration is advisory; commit-time store
checks remain authoritative.

The Helm chart's PrometheusRule is mode-aware. Admission mode renders
`AdmissionDown`, `AdmissionNotReady`, and `AdmissionErrorRateHigh` against the
`admission` job. Extender mode keeps the reconcile and extender rules. With
`activeLoop.enabled`, the chart renders both the admission and reconcile/extender
groups plus the `LeaseGateControllerDown`, `LeaseGateControllerNotReady`,
`ObserverDown`, and `ObserverNotReady` availability alerts. Every mode renders
the five `scheduler:*` recording rules used by the shipped dashboards.

The Operations dashboard includes an admission service row (up, readiness,
request rate, error ratio, latency, leases by state, errors by code) and an
active-loop row (gate-controller and observer up/ready, webhook outcomes,
actions, and evidence blocks). Panels show no data when the matching components
are not deployed.

### Active-loop lease status and history

`admission_leases` gives counts by state for dashboards and alerts. For an
individual lease and its lifecycle, query the admission service directly:

```bash
curl -fsS -H "Authorization: Bearer $ADMISSION_TOKEN" \
  http://127.0.0.1:8080/status
```

`/status` returns epoch, revision, live and terminal counts, and each lease
view. Each lease in `/status` includes `transition_history` with ordered entries
carrying `sequence`, `from_state`, `to_state`, `operation`, `at_millis`, and
`request_id`. `GET /live-leases` is the minimal pending/active view used for
hydration: it omits tenant, caller, request id, and terminal lifecycle history.
The active loop has no operator console; use `/status`, `/live-leases`, metrics,
and the `status` CLI command for read-only diagnosis.

## Reservation controller and notification metrics

`reservation-controller` (nested module command
`plugins/kube-scheduler/cmd/reservation-controller`) is a single-host
single-writer controller. It exposes `/metrics`, `/healthz`, and `/readyz` on
`-metrics-addr` (503 until a reconcile succeeds within the ready max age), plus
optional authenticated `/v1/submit` and `/v1/cancel` control endpoints.
`-metrics-tls-cert` and `-metrics-tls-key` enable TLS on that listener.

The controller takes same-host writer locks for the reservation queue and
notification outbox (including `-requeue-failed`) and reloads telemetry each
pass. It replans, holds and activates leases, adopts live leases by allocation
ID, replays committed windows after a crash, observes Pods, and times out
missing or unscheduled Pods. It cancels active work through Pod deletion and an
unprepare wait, fails closed on a live-Pod terminal lease, blocks reuse of
quarantined devices, sends reminders, and flushes the outbox.

The Helm chart can deploy one Recreate replica with a ReadWriteOnce state volume
and an input ConfigMap or explicit state-volume inputs. It sets a non-root and
fsGroup security context, optional TLS, node-read RBAC when managing workloads,
an allowed image list, optional Service and ServiceMonitor, NetworkPolicy
metrics ingress when enabled, and PrometheusRule alerts only when
`reservationController.enabled` is true. It remains a single-writer deployment,
not an HA queue.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `reservation_queue_requests` | gauge | none | Queued reservation requests in the latest pass |
| `reservation_bookings` | gauge | `state` | Bookings by state (`planned`, `held`, `starting`, `active`, `cancelling`, `completed`, `cancelled`) |
| `reservation_queue_max_wait_millis` | gauge | none | Largest scheduled wait among current bookings |
| `reservation_queue_max_idle_gap_millis` | gauge | none | Largest idle-gap backfill among current bookings |
| `reservation_hold_total` | counter | `outcome` | Hold attempts (`ok`, `failed`) |
| `reservation_events_total` | counter | `kind` | Reservation lifecycle events produced by controller passes |
| `reservation_activation_total` | counter | `outcome` | Pending-to-active activation outcomes (`ok`, `error`, `unexpected_state`, `node_not_ready`, `pod_error`) |
| `reservation_reminders_total` | counter | `outcome` | Pre-start reminders queued (`queued`) |
| `reservation_lease_terminal_total` | counter | `state` | Held/active bookings synchronized from terminal/missing leases |
| `notification_outbox_messages` | gauge | `state` | Outbox messages by state (`queued`, `sent`, `dry_run`, `failed`, `cancelled`) |
| `notification_delivery_total` | counter | `outcome` | Delivery attempts (`sent`, `dry_run`, `failed`) |
| `reservation_controller_errors_total` | counter | `operation` | Controller pass errors by operation |
| `reservation_controller_reconcile_total` | counter | `outcome` | Completed controller passes |

## Lease lifecycle controller and active-loop observer metrics

The lease lifecycle controller (`cmd/lease-controller`) exposes `/metrics`,
`/healthz`, and `/readyz` on its optional `-metrics-addr`. In the Helm
`activeLoop` profile it is the observer Deployment and always passes
`-metrics-addr=0.0.0.0:<leaseController.metricsPort>` (default `9093`). The Pod
carries the standard scrape annotations, and the Service publishes the `metrics`
port.

The observer probes readiness at `/readyz` and liveness at `/healthz` on that
port. `/readyz` returns 503 until the Pod informer cache syncs and 200
afterward. `/healthz` stays 200 during startup so the liveness probe does not
restart a process waiting on the cache.

The `lease_controller_ready` gauge mirrors that state: 0 before cache sync (or
while the one-shot process starts), 1 after sync. Legacy owner renders expose
the same listener and endpoints and keep `/healthz` for readiness.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `lease_controller_ready` | gauge | none | 1 after the Pod informer cache syncs or the one-shot process starts, 0 otherwise |
| `lease_controller_reconcile_total` | counter | `outcome` | Completed owner or observer reconcile passes (`ok`) |
| `lease_controller_actions_total` | counter | `action`, `outcome` | Planned lease actions (`action` is `heartbeat`, `complete`, or `abort`; `outcome` is `ok`, `error`, `blocked`, or observer-only `already_terminal`) |
| `lease_controller_errors_total` | counter | `operation` | Reconcile operation errors (`list_pods`, `status_leases`, `live_leases`, `pod_lookup`, or `device_release_snapshot`) |
| `lease_controller_evidence_blocked_total` | counter | `action`, `reason` | Actions blocked awaiting evidence or identity checks; `action` is `observe` or a planned action and `reason` is the stable block reason |

These local controllers are single-host processes without leader election; metrics describe one process and do not imply HA.

The lease gate controller (`cmd/lease-gate-controller`) exposes `/metrics`, `/healthz`, and `/readyz` on its optional `-metrics-addr` in controller-only, webhook-only, and combined modes. The Helm `activeLoop` chart always passes `-metrics-addr=0.0.0.0:<leaseGateController.metricsPort>` (default `9094`), adds the standard pod scrape annotations, publishes the metrics port on the controller Service alongside the webhook port, and probes readiness at `/readyz` and liveness at `/healthz` on that metrics port. The `lease_gate_controller_ready` gauge is 1 after the controller cache syncs (or immediately in webhook-only mode), so the readiness probe fails while the controller is still starting.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `lease_gate_controller_ready` | gauge | none | 1 after the controller cache syncs or the webhook-only process is serving, 0 otherwise |
| `lease_gate_controller_reconcile_total` | counter | `outcome` | Controller reconcile passes completed (`ok` or `error`) |
| `lease_gate_controller_webhook_requests_total` | counter | `outcome` | Admission webhook requests (`allowed`, `denied`, or `invalid`) |
| `lease_gate_controller_unscheduled_timeout_total` | counter | `lease_state` | Unscheduled Pods deleted after the lease timeout (`active` or `pending`) |
| `lease_gate_controller_terminal_create_replays_total` | counter | `outcome` | Terminal create replay handling from the deterministic create request ID (`retry`, `recovered`, or `exhausted`) |

The gate controller is single-replica and single-writer without leader election. Strict GPU preemption is not implemented by the closed loop: the lease-aware extender rejects strict GPU preemption fail-closed and increments `extender_preemption_rejections_total{method,reason}`.

### Active-loop scrape endpoints

The active-loop profile keeps one metrics listener per component. Admission and the extender serve `/metrics` on their API port (`8080`, Service port `http`). The lease-gate controller serves `/metrics`, `/healthz`, and `/readyz` on `leaseGateController.metricsPort` (default `9094`, Service port `metrics`). The observer serves the same three routes on `leaseController.metricsPort` (default `9093`, Service port `metrics`). The admission, extender, lease-gate controller, and observer Deployment Pods carry `prometheus.io/scrape: "true"`, `prometheus.io/port`, and `prometheus.io/path: "/metrics"` for annotation-based discovery. The collector is a DaemonSet that writes the shared telemetry snapshot; it has no metrics listener, Service, or scrape annotations. The active loop does not bundle Prometheus, Grafana, or Alertmanager, and it has no operator console.

Prometheus Operator resources stay optional and default to disabled; the chart does not require the operator. When `observability.serviceMonitor.enabled` is true, the ServiceMonitor selects release Services by the shared selector labels, keeps `jobLabel: app.kubernetes.io/component` (jobs `admission`, `extender`, `lease-gate-controller`, and `observer`), and defines both `port: http` and `port: metrics` endpoints with the same path, interval, and TLS settings. The operator uses the endpoint whose named port exists on each Service and skips the other, so admission and extender keep their `http` scrape and Services without a `metrics` port render without error. When `observability.prometheusRule.enabled` is true, the same profile adds the gate-controller and observer availability alerts; see [runbook.md](runbook.md) for their first checks.

## Core metrics

The reference extender does not own leases or the fairness ledger. The reference core exporter (`gpu-reconcile-scheduler exporter`) publishes these metrics from a deterministic scenario; a production adapter replaces it. The governance dashboard uses them.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `execute_bind_total` | counter | `node`, `card` | Successful binds |
| `execute_bind_failures_total` | counter | `reason` | Failed binds |
| `evaluate_completed_total` | counter | `tenant` | Completed pods |
| `evaluate_startup_failures_total` | counter | none | Startup failures observed by the runtime |
| `lease_active_total` | gauge | `tenant` | Active leases |
| `lease_reclaimed_total` | counter | `reason` | Leases expired by reclaim |
| `lease_terminal_total` | counter | `state` | Leases that reached a terminal state |
| `governance_share_deviation_pp` | gauge | none | Maximum share deviation |
| `governance_tenant_share_deviation_pp` | gauge | `tenant` | Per-tenant share deviation |
| `governance_ledger_entries_total` | counter | `tenant` | Allocations written to the ledger |
| `telemetry_free_mib` | gauge | `node`, `card` | Measured free memory from the file exporter |
| `telemetry_used_mib` | gauge | `node`, `card` | Measured used memory from the file exporter |
| `telemetry_stale_cards` | gauge | `node`, `card` | 1 when the sample is older than the max age |
| `telemetry_sample_age_seconds` | gauge | `node`, `card` | Age of the sample at the last scrape |
| `telemetry_cards` | gauge | `node` | Cards in the last snapshot |
| `telemetry_snapshot_timestamp_seconds` | gauge | none | Snapshot time in Unix seconds |
| `telemetry_load_errors_total` | counter | none | Snapshot read or parse failures |
| `config_revision` | gauge | none | Runtime configuration revision |
| `feature_enabled` | gauge | `feature` | 1 when the runtime switch is on |

## Reference core exporter

```bash
go run ./cmd/gpu-reconcile-scheduler exporter -addr=:9090 -interval 5s
curl -s http://127.0.0.1:9090/metrics | grep governance
```

The exporter runs the same deterministic bind, complete, reclaim, and ledger scenario every interval. Counters accumulate; gauges are replaced. It is a way to exercise the Governance dashboard without a production scheduler. It is not a production controller: it does not read a cluster, persist leases, or survive a restart.

The synthetic scenario cannot exercise the two core alerts as written:
`lease_active_total` is 0 at scrape time and `lease_reclaimed_total` increases
every interval, while `governance_share_deviation_pp` is the fixed ledger
result. `deploy/prometheus/rules-core.yaml` is therefore a template for a real
scheduler adapter, not a self-test. The extender alerts in
`deploy/prometheus/rules.yaml` do run against the real HTTP service.

## Alerts

`deploy/prometheus/rules.yaml` contains alerts backed by the extender metrics and the active-loop controller availability alerts. `deploy/prometheus/rules-core.yaml` contains alerts that require the core exporter; apply that file only when the exporter is running.

## Dashboards

The four dashboards in `deploy/dashboards/` use these metrics. The shared tag
set `gpu`, `scheduler`, `reconcile` drives the dashboard dropdown; the Node and
Card variables narrow the panels that carry those labels, and the gap table
links to the Reconcile dashboard with the card selected. The Operations
dashboard adds health, error ratio, configuration revision, the gate switch,
telemetry age, the admission service row (up, readiness, request rate, error
ratio, latency, leases by state, errors by method/code), the active-loop row
(gate-controller and observer up/ready, webhook outcomes, lease actions, and
evidence blocks), and an Alertmanager alert list.

See [deploy/dashboards/README.md](../../deploy/dashboards/README.md) for the
layout and provisioning steps. The local Prometheus, Alertmanager, and Grafana
stack is in [observability.md](observability.md).

## Adding a metric

1. Name it `component_name_unit`, with a unit suffix (`_total`, `_seconds`, `_mib`, or a ratio with no suffix). The existing names in the tables above are the contract; a rename needs a dashboard and alert update.
2. Keep the label set small and bounded. Do not put a pod ID or a free-form string in a label.
3. Record it in the table above and add it to a dashboard or an alert, or explain why it is not visualized.
4. Add a test in `pkg/metrics` or the process that exports it.
