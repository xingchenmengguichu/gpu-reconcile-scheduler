# End-to-end flow audit

> Module: active repository scheduling closure ｜ Maintainer: repo owner ｜ Status: audit baseline, closure in progress ｜ Last updated: 2026-12-19.

This page records what the active repository actually runs from a GPU request
to device attachment, completion, and operator feedback. It is a code and test
audit, not a claim that the full flow is complete. The decisions that bound the
closure work are in [ADR 0012](../adr/0012-end-to-end-closure.md).

## Method

- Follow the executable call paths in `cmd/`, `internal/cli/`, `pkg/`,
  `plugins/`, and `test/e2e/`.
- Separate code that runs in a shipped binary from libraries, simulators, and
  kind fixtures.
- Name the missing link next to each requirement instead of treating two
  independently tested components as an integrated path.

## Requirement matrix

| Requirement | Current executable path | What works now | Missing link or failure mode |
|---|---|---|---|
| Compute node/GPU topology | `pkg/topology` loaded by `internal/cli/topology.go` or adapter `Config.TopologyFile`; scoring through `pkg/scheduling.Policy` | Caller-declared Node/Switch/Rack/Domain hierarchy and explicit PCIe/NVLink links validate deterministically; `Filter`/`Rank` and aggregate fragmentation/headroom helpers have tests | Topology is not discovered from nodes, GPUs, MIG instances, or fabric. Explicit link ranking has no non-test caller in the placement path; default scoring does not enable the policy; topology never reaches a pod, claim, or device. |
| Declared versus measured decision | `pkg/telemetry` snapshots; `pkg/reconcile.Gate`; `pkg/feasibility.Checker`; `pkg/scoring.Scorer`; `pkg/extender` | The gate rejects stale/future or measured-shortfall cards; feasibility checks slices/declared memory; scoring uses measured interference, gap, and packing | Reconciliation is a hard filter plus a fixed heuristic score, not a closed-loop optimizer. There is no global candidate search, reschedule, or planner that consumes future reservations. Live DCGM/Prometheus collection is file/CSV based and remains owner-gated. |
| Bind a lease to the chosen placement | `/reserve`, `/activate`, `/heartbeat`, `/complete`, `/abort` in `pkg/admission`; framework adapter hooks in `plugins/kube-scheduler` | The admission service persists the five-state lease lifecycle with request IDs, reclaim, and capacity checks; the tagged adapter can reserve/activate/abort through local, HTTP, or direct store modes | The standard HTTP extender owns no leases. The adapter is a framework library with no `main`, plugin registration, or production `BindFunc`. Leases identify only pod name, node, card, and integer slice count; there is no pod UID or exact device/partition identity. No controller heartbeats a running pod or completes its lease on termination. |
| Scheduler/plugin binding | Standard kube-scheduler + `/extender/{filter,prioritize,preempt}` in kind; adapter hooks in tagged tests | Node-level filter/prioritize passes kind e2e; adapter Filter/Score/Reserve/PreBind/Unreserve/Bind pass tagged tests with injected CardSource and bind callback | Standard extender returns only node names/scores and cannot choose a card or hold capacity. Adapter DRA-claim pods pass through unmanaged; there is no real kube-scheduler run for the adapter and no real-cluster device enforcement. |
| Device and slice/partition binding | `plugins/dra-driver` with `pkg/dra`; kind single/two-node DRA conformance | A real kubelet DRA driver publishes ResourceSlices, prepares claims, writes CDI, and journals prepared state for synthetic whole devices | DRA driver ignores reconciliation and leases and publishes one synthetic whole device per card. `pkg/dra.Protector` has only `NopProtector`. `plugins/partition` and `pkg/partitionlayout` are offline planners; there is no MIG model, partition device publication, or exact slice binding. |
| Completion and reclaim | Admission reclaim loop; `leaseagent` does not exist yet; local adapter helpers | Idle leases expire after a fixed window; pending leases hold capacity; terminal states return capacity | No pod/claim informer completes leases when a workload ends, so leases leak until idle reclaim and long-running pods expire unless an external caller heartbeats. There is no end-to-end completion test across scheduler, driver, and admission. |
| Reservation time, wait, and idle reduction | `lease.StartMillis` is creation time; `Pod.DurationMillis`/`DeadlineMillis` are unused by the reference core; pending `/reserve` is a same-cycle hold | Pending lease reservation and idle reclaim return capacity in unit tests | No queue, earliest-start calculation, queue position, estimated wait, pre-start hold, backfill, or user-facing wait/idle feedback exists. |
| Operator panel and alerts | `/ui` and `/admin/overview` in `pkg/extender`; Prometheus rules and Alertmanager webhook sink in `deploy/` | The console edits runtime config with audit, roles, and tests; rules and a local sink are shipped | The console shows configuration, telemetry freshness counts, inventory count, and topology-policy summary only. It has no topology graph, lease list, card gap, slice occupancy, reservation/ETA, notification, or alert state. Alert delivery is webhook-to-log; no email/SMTP, reminder, or per-reservation alert exists. |
| Unified local simulation | `sim` scenarios in `pkg/scenarios`; `replay`; `test/e2e/local/run.sh`; separate kind DRA/extender tests | Deterministic micro-scenarios, replay, loopback admission, and kind fixtures test individual mechanisms | No single command runs topology → gate → placement → lease → bind/device → completion/reclaim → panel/notification. The existing demo and smoke scripts are separate state and separate assertions. |

## Target flow and single sources of truth

```text
request or reservation
  -> declared topology + telemetry (declared and measured) + live leases
  -> gate, feasibility, score, topology constraint/rank, earliest feasible time
  -> reservation record with queue position, start/end estimate, and reminder events
  -> hold window creates a pending lease
  -> placement selects exact node/card/partition/device/slices
  -> ResourceClaim selects that device; kube-scheduler/DRA allocates it
  -> DRA driver verifies/activates the lease and writes CDI
  -> lease controller heartbeats active pods and completes/aborts terminal ones
  -> telemetry changes trigger replan/reclaim; console and alerts read the same state
```

The authority rules are:

- **Admission** is the lease authority. No scheduler, driver, or console keeps a
  parallel authoritative occupancy count.
- **Placement** is a pure calculation over telemetry, topology, leases, and
  reservations. It does not mutate state; callers commit through admission.
- **DRA-first binding** owns device identity and CDI. The standard extender
  remains node-level; the framework adapter remains a non-DRA library boundary.
- **Reservations** are estimates until the hold window creates a pending lease.
  Backfill uses idle gaps before that point and never crosses a held window.
- **Notifications** are an explicit outbox with a disabled/dry-run default. The
  console is a read-only operator feedback surface, not a multi-tenant portal.

## Closure stages and acceptance

| Stage | Scope | Exit evidence |
|---|---|---|
| Contract and audit | This page, ADR 0012, roadmap/gap-register links | Documentation guards pass; no capability claim |
| Runtime truth | Pod UID and duration/device fields, `pkg/leaseagent`, lease controller, bounded live telemetry and declared-view projection | Fake Pod/httptest admission lifecycle tests; telemetry timeout/size/TLS/redaction tests |
| DRA-first placement and binding | `pkg/placement`, partition/device fixtures, DRA driver lease integration, exact device/CDI identity, adapter framework-runtime tests | Local conflict/lease/CADence tests; kind DRA + lease fixture evidence when the environment is available |
| Reservations and feedback | `pkg/reservation`, hold/backfill/ETA, `pkg/notify` local SMTP sink, console flow view, metrics/rules | Planner/hold/backfill tests; SMTP fake-sink outbox tests; console/API tests |
| Integrated simulation | `pkg/flow` + CLI flow scenario using the real packages above | One deterministic transcript with invariant assertions and a local evidence page |

## Local closure wave (2026-12-19)

The first closure wave landed these local pieces:

- `pkg/leaseagent` plus `plugins/kube-scheduler/cmd/lease-controller`: pure
  heartbeat/complete/abort planning with missing-pod grace, idempotent request
  IDs, exponential retries, a client-go Pod informer, metrics, and explicit
  config/in-cluster kubeconfig handling.
- Backward-compatible lease metadata (`pod_uid`, `duration_millis`,
  `device_id`, `partition_id`) across model, admission, journal, client, and
  live leases; `pkg/placement` composes gate, feasibility, scoring, topology
  constraints/link hints, and exact device availability.
- Optional DRA driver admission coupling (`-admission-url`): prepare creates and
  activates one exact-device lease under the allocator lifecycle lock before
  CDI; conflicts fail closed; unprepare completes/aborts before dropping state;
  `partition_id` maps to ResourceSlice attributes and lease metadata;
  `pkg/dra.LeaseProtector` is a pure live-lease device protector. Driver tests
  cover the coupling with both a fake lease client and a real loopback admission
  HTTP service; no kind DRA+admission run is claimed yet.
- `pkg/telemetry.HTTPSource` with timeout/redirect/size/TLS bounds and
  `ProjectDeclared` derived from authoritative cards plus live leases.
- `pkg/reservation` estimate/hold/backfill planner and single-host persisted
  queue; `pkg/notify` bounded outbox, reservation templates, and STARTTLS SMTP
  sender; console Scheduling flow card reading optional lease/topology/
  reservation/notification sources; `flow` command and deterministic local
  transcript in [full-flow-local.md](../../evidence/full-flow-local.md).

Remaining gaps are explicit: the framework adapter still lacks a real
kube-scheduler binary/runtime conformance run and has no real-cluster device
enforcement; the kind DRA script does not yet run with an admission service
sidecar; reservation/hold metrics and alert rules are still templates; and
real GPU/MIG, HA etcd, external SMTP delivery, and owner-cluster validation are
owner-gated. The local flow uses synthetic devices, loopback HTTP, a fake clock,
and a local capture sender rather than a real cluster or external mail server.

## Boundaries

- No real cluster, real GPU/MIG, real SMTP delivery, registry, HA, or security
  certification is implied by this closure.
- Kind runs use synthetic devices and must retain the raw workflow transcript;
  if Docker/kind is unavailable the run is a recorded skip.
- A synthetic device, fake API, fake clock, or local SMTP sink proves the
  protocol and lifecycle invariants, not external validity.

## Reproduce

```bash
go test ./test/provenance ./pkg/...
bash hack/verify-links.sh
bash hack/verify-docs.sh
```

Closure stages add their own tests and evidence pages as they land; update this
matrix in the same change as the code.
