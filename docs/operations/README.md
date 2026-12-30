# Operations

> **Historical record (2026-12-28):** current scope and status are defined by
> [Project scope](../scope.md). This page and its status tables retain the
> earlier operations inventory and playbooks as history; they are not current
> requirements.

The reference core is a research prototype. This page covers the signals you can observe in the simulator and the extension surfaces, and the failure paths you can diagnose. It is not a production runbook. The historical scorecard and owned gaps are in [assessment-2026-12](../architecture/assessment-2026-12.md), the [gap register](gap-register.md), and the [completion roadmap and gates](completion-roadmap.md). For triage cadence, deprecation, and release maintenance, see [maintenance.md](maintenance.md). The metric contract is in [metrics.md](metrics.md); admission audit events and durability boundaries are in [audit-log.md](audit-log.md); the local stack is in [observability.md](observability.md); alerts and first checks are in [alerting.md](alerting.md) and [runbook.md](runbook.md); the operator console is in [control-panel.md](control-panel.md); the Grafana dashboards are in [deploy/dashboards/README.md](../../deploy/dashboards/README.md); the branch rules are in [branch-protection.md](branch-protection.md); the workflow and gate map is in [ci.md](ci.md); the owner-gated single-node Tier A preparation is in [single-node-live-validation.md](single-node-live-validation.md).

## What runs (historical inventory)

The state column is a historical inventory snapshot; components outside the
active gate and lease scope are frozen records, not current requirements.

| Process | State | What it does |
|---|---|---|
| Reference core and simulator | Stable | Runs the loop in one process; no cluster |
| HTTP decision service | Beta | Filter, prioritize, and plan preemption over HTTP; no bind |
| CLI and MCP | Beta | One binary; read-only tools, a config validator, a read-only capacity audit command, a single-writer journal recovery command, and the single-writer `serve` admission API ([CLI](../integrations/cli.md)) |
| File telemetry | Beta | `nvidia-smi` snapshot parser and exporter source |
| Telemetry collector | Beta | `telemetry collect -push-url`; optional Helm DaemonSet; a local/CI kind e2e checks the push and filter path; the collector image is not published. See [collector.md](collector.md) |
| Operator console | Beta | Separate admin listener; margin, age, weights, gate switch |
| DRA driver | Prototype | `plugins/dra-driver`: kubelet registration, ResourceSlice publication, CDI devices, prepared-claim journal; kind conformance with synthetic devices |
| kube-scheduler adapter | Alpha | The tagged framework adapter implements PreFilter validation/caching, Filter, Score, Reserve, PreBind, Unreserve, and a Bind callback with an injected `CardSource`; the shared lifecycle is in `pkg/plugin`. No real kube-scheduler cluster run or device enforcement |
| Reservation controller | Beta (optional Helm component) | `plugins/kube-scheduler/cmd/reservation-controller`: single-host single-writer replan/hold/activate runtime, exact claim/Pod creation, Pod-aware lifecycle and active cancel, crash adoption/replay, quarantine blocking, reminders/outbox SMTP, metrics/`/readyz`, optional authenticated submit/cancel endpoints; optional single-writer Helm deployment with inputs, fsGroup/non-root, optional TLS, node-get RBAC, `allowedPodImages`, NetworkPolicy metrics port, and conditional reservation alerts. Synthetic/loopback and kind evidence only (run 50708508718); not HA |
| Lease controller | Prototype | `plugins/kube-scheduler/cmd/lease-controller`: pod-observation-driven heartbeat/complete/abort planner with retries and metrics; local fake/httptest coverage only |

The core keeps cards, leases, events, and metrics in memory by default. `pkg/lease` offers a JSON journal for lease state, with atomic replacement, a reload-before-admit conflict check, and a same-host advisory writer lock plus revision guard; cards and per-request metrics still reset on restart. `pkg/admission` and `gpu-reconcile-scheduler serve` expose a single-writer journal-backed admission API with trusted snapshots, named callers, create/transition `request_id` idempotency, persisted lifecycle, reclaim/retention, a bounded rotatable audit log ([audit-log.md](audit-log.md)), offline backup/verify/restore ([CLI](../integrations/cli.md#backup-and-restore)), client/adapter lease delegation, and Prometheus metrics; the Helm chart and kustomize admission overlays run it with a ReadWriteOnce PVC, with named-caller and TLS options. Extender admin TLS and collector private-CA push are opt-in (`admin.tls`, `collector.pushCA`). The recovery sequence, the shared-journal writer boundary, and the missing multi-host leader election are in [persistence and HA](../architecture/persistence-ha.md). A deployment that needs multiple replicas or high availability must still add the missing pieces before it can be operated as a service. Gang placement, weighted `ServiceLedger`, `IdleCUSUM`, and `pkg/trust` remain library/opt-in surfaces; the default HTTP/adapter path does not consume them (G-98 done; [ADR 0005](../adr/0005-local-gap-scope.md) Accepted). The optional reservation-controller is a separate single-host single-writer deployment; its queue/outbox files use same-host writer locks and directory fsync, but it adds no HA or multi-replica coordination ([ADR 0018](../adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md); [runbook](runbook.md#chart-deployment-of-reservation-controller)).

## Signals

`pkg/evaluate` records these counters and totals:

| Field | Meaning | First check |
|---|---|---|
| `Admitted` | Pods bound through the executor | Compare with offered pods |
| `Rejected` | Pods rejected by the gate or a stage | Inspect the reason on the event |
| `StartupFailures` | Binds that failed after admission | Check the gate, telemetry, and the workload's start path |
| `Completed` | Leases released after a successful run | Compare with admitted |
| `DeadlineMet` | Pods that met a deadline | Check the deadline policy and queue delay |
| `Reclaimed` | Leases evicted or expired through the executor | Check the audit event and the lease list |
| `ReconcileGapMiB` | Sum of observed declared-minus-measured gaps | Inspect per-card values before acting |

When you export these values, use a component prefix and a unit suffix, for example `reconcile_gap_mib` or `extender_requests_total`. The names in [metrics.md](metrics.md) are the contract; keep the unit in the name.

The reference executor increments admitted, completed, and reclaimed; the simulator also increments rejected and gap. The startup-failure and deadline counters still need a caller. Treat a zero in those fields as "not recorded", not as "none happened".

Audit events carry the pod, the card, the time, and a detail string. An empty audit trail means the decision cannot be reconstructed; treat that as a defect.

## Diagnosis order

1. Check telemetry freshness. A stale sample makes every later number suspect.
2. Check the gap for the affected cards. A large positive gap means the declared view is optimistic.
3. Check rejection reasons. Separate gate rejections from feasibility rejections.
4. Check lease states. An active lease with no work is a leak.
5. Check the bind path. A partial bind leaves the directory and the lease store inconsistent.

## Playbooks

### Reconcile rejections spike

- Read the rejection reason. `stale telemetry` and `measured free below request plus margin` have different causes.
- Compare `MeasuredFreeMiB` with the request and the configured margin.
- Check for an undeclared holder on the card. Do not lower the margin to clear the alert.
- If the measurement source is wrong, fix the source. The gate is doing its job.

### Stale telemetry

- Check the sampler, `MeasuredAtMillis`, and the configured maximum age. A card with no timestamp is rejected when the age check is on.
- Check the clock on the node and the process. A skewed clock can make a fresh sample look old, and a sample later than the scheduling clock is rejected as stale.
- Check whether the card was removed and re-added. A missing card should reject, not inherit old values.
- Do not disable the freshness check to restore admissions.

### Lease leak

- List leases and find active leases whose pod is gone.
- Check `LastActiveMillis`. A lease with no recent activity is a reclaim candidate.
- Use `Executor.Reclaim` so the directory and the lease record move together. Do not delete the record.
- Fix the caller that failed to complete or evict. A manual release hides the defect.

### Partial bind

- A bind that updates the directory but fails to open a lease, or the reverse, is a defect.
- Stop admissions for the affected card.
- Restore the directory from the measured state and release the orphan lease.
- Add a regression test for the failure injection.

### Gang failure

- `pkg/gang` plans all members or none, reserves the group, and rolls back on failure.
- The HTTP decision service and the kube-scheduler adapter do not consume the gang planner yet; treat a partial gang as a defect, not a degraded mode.
- When wiring gang placement, reserve every member before the first bind and release every reservation on failure.

### Accounting drift

- Compare the instantaneous share with the cumulative ledger for the same arrivals.
- Check the fixed targets and demand trace in `pkg/scenarios/scenarios.go`; there is no half-life or tenant-quota config.
- A cumulative result that differs from the instantaneous result is expected; the question is which one matches the policy.
- Do not change the trace without an evidence update.

### Directory and device disagree

- Read both values for the same card at the same time.
- Check the sample age and the card identity.
- If the gap is stable, record it as an anchor. If it moves, look for an undeclared holder or a stale cache.
- Do not average the two views. The gate needs the measured view.

## Configuration changes

Change one key at a time. Record the old value, the new value, and the scenario output.
`pkg/config` is the schema used by `config validate` and by `extender -config`
at startup; explicit flags win. After startup, apply a change to a running
extender through the `/admin/config` store.

| Key group | Risk | Guard |
|---|---|---|
| `reconcile.margin_mib` | Lower margin admits unsafe binds | Keep an evidence page for the change |
| `telemetry.max_age` | Longer age accepts stale data | Test with a stale sample |
| `scoring.*_weight` | Changes placement order | Run the interference scenario |
| `reconcile.enabled` | Disables the gate and admits declared-only fits | Use only for a documented rollback; record the reason |

## Rollback

- Redeploy the previous image tag and chart version together.
- Drain admissions before a restart unless the process uses the lease journal. Without it the in-memory store does not survive; with it, run `gpu-reconcile-scheduler recover -journal <path> -snapshot <file>` before serving to rebuild occupancy and reclaim idle leases ([persistence and HA](../architecture/persistence-ha.md)).
- Configuration is backward compatible within a patch line. A removed key needs an RFC.
- Record the failing version, the restored version, and the symptom in the release issue.

## Security

Do not paste kubeconfigs, tokens, or private cluster details into an issue. Follow [SECURITY.md](../../SECURITY.md) for a vulnerability and [PRIVACY.md](../../PRIVACY.md) for data handling.
