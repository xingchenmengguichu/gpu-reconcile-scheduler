# End-to-end flow audit

> Module: active repository scheduling closure ｜ Maintainer: repo owner ｜ Status: audit baseline, local closure advanced, G-106 in-progress ｜ Last updated: 2026-12-22.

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
| Compute node/GPU topology | `pkg/topology` loaded by `internal/cli/topology.go`, `pkg/placement`, or adapter `Config.TopologyFile`; aggregate scoring through `pkg/scheduling.Policy`; reservation via `pkg/placement.PlanWindows` | Caller-declared Node/Switch/Rack/Domain hierarchy and explicit PCIe/NVLink links validate deterministically; immediate placement and reservation share constraint filtering and link ranking; Flow v2 proves NVLink ranking moves placement across two logical nodes versus the no-link baseline | Topology is not discovered from nodes, GPUs, MIG instances, or fabric; the flow topology is declared in-process. |
| Declared versus measured decision | `pkg/telemetry` snapshots/HTTP source; `pkg/reconcile.Gate`; `pkg/feasibility.Checker`; `pkg/scoring.Scorer`; `pkg/placement`; `pkg/extender` | The gate rejects stale/future or measured-shortfall cards; feasibility checks slices/declared memory; scoring uses measured interference, gap, and packing; bounded HTTP fetch and declared projection exist; immediate placement and time-window planning use one rule set; Flow v2 marks a card stale, asserts gate rejection (`gate:stale_telemetry`), and replans | Reconciliation is still a filter plus a fixed heuristic, with no runtime feedback loop; live DCGM/Prometheus remains owner-gated. |
| Bind a lease to the chosen placement | `/reserve`, `/activate`, `/heartbeat`, `/complete`, `/abort` in `pkg/admission`; `pkg/leaseagent`; framework adapter hooks; DRA driver optional admission client; `claim.Preallocator` | Admission persists the five-state lease with request IDs/reclaim/capacity checks; strict activation revalidates freshness/window/device binding at one commit clock sampled under the writer lock (`TransitionOptions.Now`/`ActivateWithCheckAt`); exact device/partition conflicts are checked under the writer lock, ownership capability exists for `dra`, and `claim_id` binds a pending `source=placement` lease; the placement-controller reserves the lease before creating an exact-selector ResourceClaim (and optional Pod) | The standard HTTP extender owns no leases; the adapter is a library with no `main`/registration/production `BindFunc`. The optional render-only Helm `placementController` Job and `leaseController` Deployment templates (ADR 0021) are disabled by default and have local render/security-context fixtures, not a real-cluster deployment claim; the reservation-controller retains its optional single-writer Helm component; the driver retains its fallback lease creation for un-preallocated fixtures and gains opt-in strict evidence on unprepare. |
| Scheduler/plugin binding | Standard kube-scheduler + `/extender/{filter,prioritize,preempt}` in kind; adapter hooks in tagged tests; DRA default scheduler in DRA kind tests; exact-selector ResourceClaim preallocation | Node-level filter/prioritize passes kind e2e; tagged adapter tests cover hook lifecycle; DRA single/two-node kind tests use the real DRA path; the claim builder emits a v1 `Exactly` request with a CEL selector verified by the DRA CEL compiler (attribute domain/device type configurable) and the placement-controller creates claim/Pod before scheduling; GitHub kind run 50467158988 passed the combined admission+driver+placement-controller scenario on synthetic devices | Standard extender returns only node names/scores. Adapter DRA-claim pods pass through unmanaged and there is no real kube-scheduler runtime/registration. Combined kind evidence is synthetic single-node only. |
| Device and slice/partition binding | `plugins/dra-driver` with `pkg/dra`; DRA kind tests; driver admission/preallocation tests; multi-partition mapping tests; `claim` builder | A real kubelet DRA driver publishes ResourceSlices with type/node/device_id/card_id (plus mapped identity/partition attributes), prepares claims, writes CDI, journals prepared state, adopts/activates preallocated `claim_id` leases during prepare, releases them on unprepare, and fails closed on terminal/mismatched preallocation; mapping allows multiple partitions per canonical card; combined kind run 50467158988 verified selector/CDI/lease identity and unprepare release | Driver still publishes synthetic whole devices by default; no real MIG discovery or real-GPU CDI test. |
| Completion and reclaim | Admission reclaim loop; `pkg/leaseagent`; `cmd/lease-controller`; DRA unprepare; reservation-controller runtime; local adapter helpers | Idle leases expire after a fixed window; pod observations produce heartbeat/complete/abort with grace/retries; DRA driver completes/aborts leases on unprepare; generic agent skips terminal actions for preallocated sources; the reservation-controller adopts live leases by allocation ID and replays committed windows after a crash, observes Pod scheduling/phase, times out missing/unscheduled Pods, cancels active work through Pod deletion and an unprepare wait, keeps pre-activation claim/pending lease/booking intact until the Pod has disappeared, fails closed on a Pod/claim UID or allocation/lease annotation mismatch, refuses to delete an allocated claim, binds delete operations to the observed non-empty UID via `DeleteOptions.Preconditions.UID` (empty UID fails closed; no delete-by-name fallback), fails closed on a live-Pod terminal lease, blocks reuse of quarantined devices, binds user-created Pods referencing preallocated claims, and runs managed Pods with non-root/read-only security and `activeDeadlineSeconds`; `lease-controller -require-terminal-evidence` requires explicit `-device-release-observer=pod-only`; the controller-admission-restart-v2 observer verifies lease/queue safety across 15 rows and 84 snapshots (superseding v1 observation inputs); the reset-fault matrix verifies 6 reset/cleanup fault points × 3 seeds = 18 rows with request preservation, capacity conservation, fail-closed observation, and recovery; combined kind run 50708508718 verified the reservation path with Pod security context/node RBAC | The optional render-only Helm `leaseController` component has Pod-watch RBAC, read-only security context and probes (disabled by default; no real-cluster deployment/lifecycle/failover test), and strict terminal-evidence completion is opt-in; Helm rejects inconsistent admission/leaseController strict-evidence combinations and non-`pod-only` observers; the synthetic kind scenario does not exercise active cancel or crash recovery; delete UID-precondition enforcement assumes a real API server/fake client atomically checks `Preconditions.UID`, and the reset fault matrix uses local files/fake clients (not real kubelet/API server/HA). |
| Reservation time, wait, and idle reduction | `pkg/reservation` planner/queue; `pkg/placement.PlanWindows`; `pkg/notify`; `reservation-controller`; `flow` simulation | Planner shares the placement kernel; holds carry scheduled start/end; held booking+live lease dedupe, hold-failure auto-replan, rejection events, cancel+unreserve, persistence errors, separated lead/wait/gap fields; `reservation-controller` drives replan/hold/activate/reminders/terminal sync with writer locks, hardened outbox/SMTP secret loading, crash adoption, loopback admission HTTP + loopback SMTP tests, and the optional Helm component (inputs ConfigMap or state-volume opt-in, fsGroup/non-root, optional TLS, `/readyz`, node-get RBAC, `allowedPodImages`, NetworkPolicy metrics port, conditional reservation alerts); Flow v2 outputs no-backfill baseline vs backfill wait/idle-gap numbers (`20000ms` wait saved, `900ms` idle gap used) and hold-failure replan | The controller is a single-host single-writer deployment with an optional Helm component, not an HA queue; external SMTP/Alertmanager email delivery remains owner-gated; the flow's backfill/stale scenarios use local in-process admission HTTP and loopback SMTP. |
| Operator panel and alerts | `/ui` and `/admin/overview` Scheduling flow card in `pkg/extender`; Prometheus rules/Alertmanager webhook sink; `reservation-controller` metrics | Console config UI and read-only flow card compute gate-policy staleness, prioritize live leases, return total counts/truncation flags, compute live wait, show hold/device/partition/sent/error, cap/redact source reads, and auto-refresh overview only while connected/enabled/visible with cancellation on hide/disconnect/unload/401; reservation/outbox metrics, Prometheus/chart alerts, dashboard panels, runbook, and viewer/degraded/privacy tests exist | The flow card remains an operator read-only view without per-tenant filtering; the optional chart `reservationController` component can deploy the controller, PVC, RBAC, metrics Service/ServiceMonitor and conditional reservation rules; operational alerts are still not wired to Alertmanager-to-email configuration in this repo. |
| Unified local simulation | `sim`, `flow`, replay, local smoke, kind DRA/extender tests, claim/driver module tests, combined kind workflow | Flow v2 runs four cards/two nodes with NVLink rank effect, loopback admission HTTP, exact DRA core allocations, reservation/backfill baseline/stale/hold-failure scenarios, loopback SMTP notifications, lifecycle actions, and cross-source panel invariants; opt-in `flow -two-phase-eviction` adds a library/local-adapter two-phase snapshot/replay scenario while default output stays unchanged; bounded `contract-model-v7` checks deletion UID-precondition TOCTOU (3 models/21 rows) and `controller-reset-faults` freezes 18 reset/cleanup fault rows; claim preallocation/selector and driver adoption/CDI tests are in nested module tests; the combined kind workflow passed synthetic runs 50467158988, 50479995937, final rerun 50481319134, and 50708508718 | Flow v2 is still synthetic/in-process and does not run the real kubelet driver/CDI; the combined kind runs are synthetic single-node, so G-106 remains in-progress pending framework conformance and owner-gated real-environment evidence. |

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
enforcement; reservation/hold metrics and alert rules exist in the chart and the
optional `reservationController` component deploys the single-writer controller
with explicit inputs, TLS, `/readyz`, and RBAC; and real GPU/MIG, HA etcd,
external SMTP delivery, and owner-cluster validation are owner-gated. Flow v2
uses synthetic devices, loopback HTTP/loopback SMTP, and a fake clock; the
combined kind scenario adds synthetic CDI on a single-node kind cluster, not a
real cluster or external mail server.

Post-audit waves (2026-12-19):

- [ADR 0013](../adr/0013-device-authority-ownership-and-dra-lease-contract.md)
  closes the admission exact-device/partition authority, caller owner
  capability, multi-partition card identity, DRA retry/recovery/protector
  contracts, and lease source/node scoping.
- [ADR 0014](../adr/0014-shared-placement-window-and-reservation-semantics.md)
  unifies immediate placement and reservation on `pkg/placement.PlanWindows`,
  carries scheduled start/end on reservation leases, separates requested lead
  from scheduling wait and idle-gap backfill, removes held+lease double counting,
  adds hold-failure auto-replan/rejection/cancel-release, and records
  deterministic wait/idle baseline tests. The flow transcript now shows
  `lead=10000 wait=0` for the future booking and asserts the lease scheduled
  window through activation.
- [ADR 0015](../adr/0015-reservation-controller-notification-hardening-and-panel.md)
  adds the single-host `reservation-controller` (replan/hold/activation/
  reminders/terminal sync), writer locks, outbox cancel/prune/context-safe
  retries and secret-file SMTP loading, reservation/outbox metrics, alert rules,
  Operations dashboard panels, runbook, and the corrected auto-refreshing
  read-only flow panel with size caps/path redaction/truncation flags. Local
  evidence is recorded in
  [reservation-controller-local.md](../../evidence/reservation-controller-local.md).
- [ADR 0016](../adr/0016-dra-exact-selector-preallocation-and-flow-v2.md)
  adds `claim_id` lease binding, expanded ResourceSlice node/device/card/
  partition attributes, exact-selector ResourceClaim/Pod building and
  preallocation (`plugins/kube-scheduler/claim` plus one-shot
  `placement-controller`), driver adoption/activation of preallocated leases
  with fail-closed mismatch handling, Flow v2 (multi-node NVLink rank effect,
  loopback SMTP, backfill baseline wait/idle numbers, stale rejection and
  hold-failure replan, cross-source panel assertions), and the combined kind
  workflow (`test/e2e/dra/combined.sh`), which passed GitHub-hosted synthetic
  kind run 50467158988. Local/kind evidence is recorded in
  [dra-preallocation-local.md](../../evidence/dra-preallocation-local.md) and
  [full-flow-local.md](../../evidence/full-flow-local.md).
- [ADR 0017](../adr/0017-allocation-identity-runtime-controller-and-occupancy.md)
  adds allocation/claim/Pod UID binding, claim-at-hold/Pod-at-start runtime,
  the Helm reservation-controller component, and the combined kind reservation
  run (50479995937, final 50481319134). [ADR 0018](../adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md)
  adds crash adoption/committed-window replay, Pod-aware lifecycle and active
  cancel, quarantine device blocking, chart inputs/TLS/readyz/RBAC hardening,
  allowed images, configurable selector attributes, and offline device-provider
  preparation; synthetic kind run 50708508718 (head `88c590b`) passed the
  reservation path with the new Pod security context/node RBAC.
- [ADR 0021](../adr/0021-strict-enforcement-production-integration.md) adds
  strict production integration under opt-in flags: durable sticky terminal
  evidence/lifetime bounds, activation-window enforcement, two-phase terminal
  evidence and file-backed snapshots, opt-in measured-slice accounting, strict
  flags in etcd/Helm, evidence-aware DRA/lease-controller paths, and optional
  render-only Helm `leaseController`/`placementController` components (disabled
  by default).
- [ADR 0022](../adr/0022-local-ha-provider-profile-and-experiment-closure.md)
  adds the offline provider profile and synthetic whole-GPU/MIG CDI fixture
  validation, the `provider-profile-cdi`/`slice-accounting-e2e`/`controller-loop`
  deterministic evidence, the top-level experiment inventory/byte-reproduction
  closure, and local multi-replica etcd Helm rendering plus real-etcd
  failover/backup drills; these remain local/fixture evidence.
- [ADR 0023](../adr/0023-contract-refinement-and-atomic-enforcement.md)
  closes audit-found concrete contract gaps in the same local flow: independent
  declared/measured overlay clocks, restore live-conflict validation, atomic
  activation/device revalidation under the store writer lock, DRA stale-device
  blocking until release, immediate strict-policy persistence, replay evidence
  matching, structural pending reclaim, and strict config validation. Evidence:
  [proof-obligations.md](../architecture/proof-obligations.md),
  [contract-model-v4](../../evidence/contract-model-v4.md),
  [contract-refinement](../../evidence/contract-refinement.md), and
  [controller-admission-restart](../../evidence/controller-admission-restart.md)
  (v1; observation conclusion superseded by v2 in ADR 0025).
- [ADR 0024](../adr/0024-contract-closure-v5-and-full-chain-evidence.md)
  closes the closure-audit P0/P1 fixes locally: reservation-controller
  pre-activation reset waits for Pod deletion and refuses to delete an allocated
  claim (kubelet unprepare owns device release); `lease-controller`
  `-require-terminal-evidence` requires explicit
  `-device-release-observer=pod-only`; Helm rejects inconsistent
  admission/leaseController strict-evidence combinations and unsupported
  observers; admission handler comments match the opt-in measured-slice channel.
  New local evidence: [contract-model-v5](../../evidence/contract-model-v5.md)
  (4 models/14 rows: 4 contract arms zero violations, 10 negative controls
  detected), [contract-refinement-v2](../../evidence/contract-refinement-v2.md)
  (10 rows: 6 contract, 4 legacy controls), and
  [contract-closure-matrix](../../evidence/contract-closure-matrix.md) (4
  scenarios × 3 seeds = 66 stage rows all pass across `PlanWindows`/admission
  HTTP/file journal/DRA/preemption). The stable synthesis is
  [contribution-and-closure.md](contribution-and-closure.md); all remain
  bounded/local checks, not a machine proof or real-environment evidence.
- Closure alignment (2026-12-22, [ADR 0025](../adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md)):
  admission `/activate` uses one commit-time clock sampled under the store
  writer lock for strict freshness/window/device revalidation
  (`TransitionOptions.Now`/`ActivateWithCheckAt`); reset `StopPod`,
  `DeleteClaim`, and `CancelHold` validate Pod/claim UIDs or recorded
  allocation/lease annotations and fail closed on missing/mismatched identity.
  New local evidence: [contract-model-v6](../../evidence/contract-model-v6.md)
  (3 models/14 rows; 3 contract arms zero violations, 11 negative controls
  detected), [contract-refinement-v4](../../evidence/contract-refinement-v4.md)
  (9 rows: 5 contract, 4 negative controls), and
  [controller-admission-restart-v2](../../evidence/controller-admission-restart-v2.md)
  (15 snapshot-observed rows, 84 observations; supersedes v1 observation
  conclusion). [two-phase-local-flow](../../evidence/two-phase-local-flow.md)
  adds opt-in `flow -two-phase-eviction` over the library/snapshot path with
  default flow output unchanged. All remain local subprocess/temp-file/
  fake-client/synthetic evidence; no OS power-loss, multi-host HA, deployed
  two-phase controller, or real kubelet/GPU result is claimed.
- Delete UID preconditions and reset fault matrix (2026-12-22, [ADR 0026](../adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md)):
  reservation-controller `StopPod`/`DeleteClaim`/`CancelHold` and
  `claim.Preallocator` cleanup validate identity and pass the observed
  non-empty UID as `DeleteOptions.Preconditions.UID`; empty UID fails closed and
  a same-name replacement conflicts without being deleted (O3.6). New local
  evidence: [contract-model-v7](../../evidence/contract-model-v7.md) (3
  models/21 rows: 3 contract arms zero violations, 18 mutants detected) and
  [controller-reset-faults](../../evidence/controller-reset-faults.md) (6
  scenarios × 3 seeds = 18 rows all pass). Both remain fake-client/loopback/
  local-file evidence; no real API server, kubelet, cluster, or HA claim is
  added, and two-phase eviction remains library/local-adapter only.
- Still open: framework-runtime/custom-scheduler conformance, real deployment
  and conformance of the placement/lease controllers, and owner-gated real
  SMTP/GPU/MIG/cluster/etcd evidence. G-106 remains in progress pending those
  real-environment items and framework conformance.

## Boundaries

- No real cluster, real GPU/MIG, real SMTP delivery, registry, HA, or security
  certification is implied by this closure.
- Kind runs use synthetic devices and must retain the raw workflow transcript;
  if Docker/kind is unavailable the run is a recorded skip.
- A synthetic device, fake API, fake clock, or local SMTP sink proves the
  protocol and lifecycle invariants, not external validity. Local OS process
  kill/restart, delete UID-precondition model/reset fault-injection, and
  loopback restart tests remain single-host evidence: they are not power-loss
  filesystem-consistency, HA failover, real API-server/kubelet behavior, or
  real GPU/device validation, and two-phase eviction is a library/local-adapter
  path rather than a deployed controller.

## Reproduce

```bash
go test ./test/provenance ./pkg/...
bash hack/verify-links.sh
bash hack/verify-docs.sh
```

Closure stages add their own tests and evidence pages as they land; update this
matrix in the same change as the code.
