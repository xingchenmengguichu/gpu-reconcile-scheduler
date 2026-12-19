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
| Compute node/GPU topology | `pkg/topology` loaded by `internal/cli/topology.go`, `pkg/placement`, or adapter `Config.TopologyFile`; aggregate scoring through `pkg/scheduling.Policy` | Caller-declared Node/Switch/Rack/Domain hierarchy and explicit PCIe/NVLink links validate deterministically; `placement.Planner` can apply constraints and link ranking when configured | Topology is not discovered from nodes, GPUs, MIG instances, or fabric; it never reaches a pod, claim, or device. `pkg/reservation` does not use the placement kernel/link ranking, and the flow fixture's NVLink link has no effect because link weight is zero. |
| Declared versus measured decision | `pkg/telemetry` snapshots/HTTP source; `pkg/reconcile.Gate`; `pkg/feasibility.Checker`; `pkg/scoring.Scorer`; `pkg/placement`; `pkg/extender` | The gate rejects stale/future or measured-shortfall cards; feasibility checks slices/declared memory; scoring uses measured interference, gap, and packing; bounded HTTP fetch and declared projection exist | Reconciliation is still a filter plus a fixed heuristic, with no runtime feedback loop. Placement and reservation duplicate margin/score/device rules and can disagree. Flow uses static cards and never exercises stale/gap replanning; live DCGM/Prometheus remains owner-gated. |
| Bind a lease to the chosen placement | `/reserve`, `/activate`, `/heartbeat`, `/complete`, `/abort` in `pkg/admission`; `pkg/leaseagent`; framework adapter hooks; DRA driver optional admission client | Admission persists the five-state lease with request IDs/reclaim/capacity checks; exact device/partition conflicts are now checked under the writer lock, with a caller owner capability for `dra`; optional exact-device metadata and source exist | The standard HTTP extender owns no leases; the adapter is a library with no `main`/registration/production `BindFunc`. DRA leases are still created by the driver at prepare (too late to steer scheduling), and there is no placement/claim preallocation controller. Lifecycle handling for DRA leases is scoped to heartbeat only, but no deployed controller exists yet. |
| Scheduler/plugin binding | Standard kube-scheduler + `/extender/{filter,prioritize,preempt}` in kind; adapter hooks in tagged tests; DRA default scheduler in DRA kind tests | Node-level filter/prioritize passes kind e2e; tagged adapter tests cover hook lifecycle; DRA single/two-node kind tests use the real DRA path | Standard extender returns only node names/scores. Adapter DRA-claim pods pass through unmanaged and there is no real kube-scheduler runtime/registration. DRA claims have no exact device selectors, so the scheduler can choose any device; no combined admission+DRA+controller kind run exists. |
| Device and slice/partition binding | `plugins/dra-driver` with `pkg/dra`; DRA kind tests; driver admission tests; multi-partition mapping tests | A real kubelet DRA driver publishes ResourceSlices, prepares claims, writes CDI, journals prepared state, and can verify/activate exact-device leases; mapping now allows multiple partitions per canonical card | Driver still publishes synthetic whole devices by default; there is no synthetic multi-partition workload/kind test, no MIG discovery, and no exact-device `ResourceClaim` selector path. `LeaseProtector` is refreshed locally but not yet used by the preallocation path. |
| Completion and reclaim | Admission reclaim loop; `pkg/leaseagent`; `cmd/lease-controller`; DRA unprepare; local adapter helpers | Idle leases expire after a fixed window; pod observations produce heartbeat/complete/abort with grace/retries; DRA driver completes/aborts leases on unprepare | `lease-controller` is not built/deployed/wired to DRA or reservation controllers; generic complete/abort on pod terminal state must not terminate DRA leases before unprepare (now guarded by source), and there is no combined lifecycle kind test. |
| Reservation time, wait, and idle reduction | `pkg/reservation` planner/queue; `pkg/notify`; `flow` simulation | Planner computes earliest starts, hold windows, and idle-gap backfill; queue persists requests/bookings; outbox/templates and SMTP sender have tests | No runtime owner calls `Replan`/`HoldDue`/activation/reminders; hold timing shifts pending-lease intervals, held booking+lease can double-count, wait conflates requested lead time, failed hold/replan events and cancellation are incomplete, and no baseline wait/idle measurement exists. |
| Operator panel and alerts | `/ui` and `/admin/overview` Scheduling flow card in `pkg/extender`; Prometheus rules/Alertmanager webhook sink | Console config UI and read-only flow card exist; flow data sources/tests exist in the synthetic flow; role/degraded-state/privacy checks exist for the core console | Queue/outbox files have no shipped producer; no reservation/hold/notification metrics or alert rules; card is manual-refresh, reads static/truncated data, has stale wait/stale-card/cap bugs and no flow UI tests; email is not wired to operational alerts. |
| Unified local simulation | `sim`, `flow`, replay, local smoke, kind DRA/extender tests | `flow` runs a deterministic timeline over placement, loopback admission, DRA allocator, reservations, notifications, lifecycle actions, and panel overview | `flow` is a two-card happy path: no multi-node/link effect, no stale/gap replan, no hold failure/backfill baseline, no real driver/CDI, no SMTP, no real Pod/node binding; it checks counts rather than cross-source invariants. |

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
