# Design, chain, data structures, and evidence

> Module: architecture and evidence synthesis ｜ Maintainer: repo owner ｜ Status: reference implementation with bounded local evidence ｜ Last updated: 2026-12-22.

## At a glance

- **Problem.** A GPU scheduler can bind on a stale or declared-only view, and can lose, duplicate, or resurrect occupancy when snapshots, restarts, or late cleanup reinterpret an allocation.
- **Core claim.** A binding-time declared/measured consistency gate and an immutable allocation plus terminal-occupancy lease contract are implemented together and closed locally under explicit assumptions.
- **Contribution 1.** A gate-before-score decision path and a five-state occupancy contract with immutable identity, terminal evidence, reservation windows, and UID-preconditioned cleanup.
- **Contribution 2.** A reference implementation spanning placement, admission, the lease journal, reservation controller, DRA core/driver, preemption, and a deterministic local `flow`.
- **Contribution 3.** A reproducible local evidence system: bounded models v1–v7, concrete refinements v1–v4, closure/restart/reset matrices, process-restart tests, and 45 byte-reproducible artifacts.
- **Current closed scope.** Synthetic devices, loopback HTTP, temporary file journals, fake Kubernetes clients, optional Helm rendering, and a library/local-flow adapter; strict behavior is opt-in and legacy defaults are unchanged.
- **Most important boundary.** No real cluster, kube-scheduler runtime conformance, real GPU/MIG/NVIDIA DRA/CDI, live DCGM/Prometheus telemetry, etcd HA, deployed controller failover, or machine-checked proof is claimed.

## 1. Design goals and non-goals

Goals, in priority order:

- **Keep declared and measured views separate.** Never synthesize a declared timestamp from a measured sample; reject stale, future, or missing samples when the corresponding check is active.
- **Reconcile before scheduling.** Gate and feasibility run before scoring, before capacity commit, and again at opt-in strict activation; a score cannot rescue a hard rejection.
- **Occupancy has identity and a terminal state.** A lease carries immutable allocation/claim/Pod/device identity, moves through five states, has at most one terminal exit, and returns capacity exactly once.
- **Recover and audit fail closed.** Single-writer journal reloads under lock, request-id idempotency, persisted strict policy/evidence, bounded operation timeouts, and optional audit/backup paths; ambiguity stops mutations rather than inventing progress.
- **Make strictness explicit.** Every stronger rule (`RequireFreshness`, `RequireFreshActivation`, `RequireActivationWindow`, `RequireTerminalEvidence`, `RequireSliceAccounting`, `RespectHoldIntervals`, `StrictHardEnd`, strict form policy, ownership manifest) is opt-in.
- **Keep claims reproducible and bounded.** Each result has a page with setup, result, boundary, and command; negative results stay beside positive ones.

Non-goals:

- **Not a new scoring or placement algorithm.** Scoring is a deterministic weighted heuristic; planning is greedy earliest-fit with no optimality, makespan, or fairness-improvement claim. The cumulative ledger is an opt-in library with a negative wiring result.
- **Not a production scheduler or deployed service.** The HTTP extender owns no leases or devices; the framework adapter is a library; Helm components render and test locally without a deployment claim.
- **Not a machine-checked proof.** Proof sketches, bounded Go state machines, and fixed exported-API traces are checks, not Coq/Lean/TLA+/Alloy proofs or model checking of production code.
- **Not an external-environment result.** No real cluster, GPU, MIG, NVIDIA DRA/CDI, live telemetry, external SMTP, etcd HA, registry digest-pinned deployment, or security certification is claimed.
- **Not first identification.** Nearest work already recognizes accounting-gap and allocation-reinterpretation problems; see [related work](../comparisons/related-work.md).

## 2. Architecture and components

Admission's single-writer store is the lease authority for its card set. Placement is a pure calculation; the DRA allocator owns exact-device identity in its own core under a static disjoint-ownership contract; the reservation controller drives queued work through admission. The extender and adapter are decision surfaces, not a second occupancy authority.

```text
request / reservation
  -> telemetry (declared + measured) and live leases
  -> gate -> feasibility -> score / topology -> placement or window plan
  -> admission /reserve (pending) or /admit (active) -> lease Store + journal
  -> hold: exact ResourceClaim or exact-device target
  -> kube-scheduler DRA allocation -> driver prepare (pin/adopt, CDI, state, lease activation)
  -> Pod observation + activation commit clock (pending -> active, owning path)
  -> heartbeat / complete / abort -> terminal evidence -> reclaim / retention
  -> unprepare + metrics + audit + reservation outbox + console
```

| Component | Code entry | Input -> output | Core invariant | Boundary |
|---|---|---|---|---|
| Placement and policy | `pkg/placement/planner.go`, `pkg/placement/window.go` | Cards, leases, commitments, devices, topology -> `Plan` or `WindowBooking` | Pure; gate/feasibility before score; deterministic tie-break; half-open windows | Heuristic; no mutation; no optimality |
| Scheduler lifecycle core | `pkg/plugin/plugin.go`, `pkg/execute/execute.go` | Pod/cards and callbacks -> filter/score/reserve/prebind/unreserve/bind | Executor ties capacity return to one lease transition; Bind callback injected | No Kubernetes API; no persistence; tests/local wiring only |
| Extender and standard protocol | `pkg/extender/server.go`, `standard.go` | Card requests or kube-scheduler `ExtenderArgs` -> node/card decisions, scores, preemption names | Stateless; never binds or owns leases | No device enforcement; telemetry snapshot required |
| Admission authority | `pkg/admission/handler.go`, `server.go` | HTTP create/transition requests -> lease views, status, live leases | Single writer, trusted card/device sources, idempotency, caller/tenant checks | Loopback/local, no HA; no device enforcement |
| Lease store and journal | `pkg/lease/journal.go`, `lease.go`, `evidence.go`, `cards.go` | Lease mutations and snapshots -> durable journal or in-memory manager | Reload under lock, revision/epoch guards, terminal absorption, evidence bounds | File mode single-host; etcd HA owner-gated |
| Reservation planner and queue | `pkg/reservation/planner.go`, `queue.go` | Requests, inventory, leases, commitments -> bookings and events | Shared `PlanWindows`; hold commitment from `HoldStartMillis`; explicit wait/idle fields | Single-host file queue; greedy planner |
| Reservation controller and runtime | `plugins/kube-scheduler/cmd/reservation-controller` | Queue, outbox, snapshot, admission client, workload runtime -> holds, Pods, cancels, reminders | Writer locks; UID preconditions; fail closed on mismatch; wait for terminal evidence | Single-host; fake/loopback and synthetic kind only |
| DRA core and mapping | `pkg/dra/dra.go`, `mapping.go`, `identity.go`, `ownership.go` | Pools, devices, claims, mappings -> exact allocation or stale blockers | One live claim per device; generation monotonic; static ownership validated | Synthetic/offline profile; no real kubelet/NVML |
| DRA driver | `plugins/dra-driver` | kubelet prepare/unprepare RPCs -> CDI spec, state file, lease actions | Lifecycle lock; quarantine; state before success; CDI removal before release | Synthetic devices and CDI; synthetic kind runs only |
| Preemption and two-phase | `pkg/preempt/preempt.go`, `transaction.go`, `lifecycle.go`, `two_phase.go` | Victim set, hooks, observations -> victim plan or released/rebound snapshot | Evidence before terminal release; rollback refused after submit; never resurrect a victim | Library plus local flow adapter; no deployed controller |
| Lease agent, observer, feedback | `pkg/leaseagent/agent.go`, `pkg/telemetry`, `pkg/notify`, `pkg/extender/admin.go` | Pod/lease observations -> heartbeat/complete/abort, snapshots, outbox, panel | Strict evidence opt-in; bounded reads/outbox; no secrets in errors | Loopback SMTP, read-only console; no multi-tenant portal |
| CLI and deterministic flow | `cmd/gpu-reconcile-scheduler`, `internal/cli`, `pkg/flow` | Commands (`sim`, `flow`, `serve`, `extender`, `recover`) -> server or transcript | `flow` is deterministic and fixture-driven; default transcript unchanged | In-process/loopback scenario; not a cluster run |

## 3. End-to-end chain

The chain below is the exact-device path used by the local closure scenario and the reservation controller. Steps after the lease are invoked by different owners (adapter, reservation controller, or driver); the table is the logical contract, not one fixed wire sequence. Simpler card-level paths skip stages but keep the same authority rules.

| Step | What is checked | What success leaves behind | On failure |
|---|---|---|---|
| Request validation | Required IDs, non-negative integer slices/memory, token bounds, optional scheduled/hard-end ordering, caller/tenant authorization | Normalized pod request and optional exact device/window fields | 400/403; audit rejection; no lease mutation |
| Observation and gate | Trusted card snapshot; stale flag; sample age/clock; `MeasuredFreeMiB - margin >= request`; optional declared freshness and measured-slice accounting; live-lease overlay | An effective card view eligible for feasibility | Rejection with stable reason (`stale_telemetry`, `measured_shortfall`, `declared_stale`, slice reasons); no bind |
| Feasibility, topology, score | Free slices and declared memory, strict form policy, topology constraint, exact device health/capacity/busy state; hard constraints before score | Deterministic candidate ordering or best `Plan` | Card skipped/rejected; `no feasible card` or zero score; no directory mutation |
| Reserve or hold | Admission reloads under writer lock, checks effective card, live identities, exact-device/partition conflicts, window bounds, ownership and request-id replay | Pending lease (or active on `/admit`) persisted in journal; request idempotency key recorded | Conflict or 409; no capacity commit; replay returns the committed lease |
| Exact claim or preallocation | `claim` builds a v1 `ResourceClaim` with a CEL exact selector and allocation/lease annotations; admission binds claim UID | Pending lease bound to a claim identity; claim exists for the scheduler | Cleanup uses observed claim UID precondition; allocated claims are never deleted |
| Activation | Under writer lock: replay check, kernel monotonic clock, gate/feasibility/device revalidation excluding self, scheduled-start check, optional end-window rejection | Pending -> active with one activation timestamp and persisted transition | 409 `activation_rejected` or `activation_window_elapsed`; pending lease unchanged |
| Pod and device binding | Pod request references the exact claim; kube-scheduler/DRA allocates; driver pins matching pool/device/generation, adopts or activates the placement lease, writes CDI and state | Prepared claim, CDI spec, active lease, exact device occupancy | Prepare rolls back allocations/CDI/state and aborts bound leases; mismatch or quarantine fails closed |
| Pod and device evidence | Pod phase/UID and deletion state via informer/observer; driver unprepare; heartbeats; optional `require-terminal-evidence` | Heartbeat/last-active updates; `PodGone` and `DeviceReleased` observations inside lease lifetime | No terminal transition; active capacity remains held; missing/mismatched UID fails closed |
| Terminal or reclaim | Five-state transition guard; strict mode requires complete evidence for active leases; pending leases can abort/unreserve; exact-device leases never idle-reclaimed | Terminal state (`released`, `failed`, or `expired`), end timestamp, capacity returned once | Rejected transition leaves lease and directory unchanged; retryable if evidence/identity is fixed |
| Recovery and retention | Journal reopen/reload, duplicate live identity checks, restore evidence bounds, reservation controller adoption/replay, two-phase snapshot restore | Live leases and queue markers reconstructed; invalid records fail closed | Corrupt/conflicting state is rejected for operator action; no silent reset or resurrection |

## 4. Data structures and invariants

Key types live in `pkg/model/types.go`, `pkg/lease` (`evidence.go`, `cards.go`), `pkg/reservation`, `pkg/preempt/two_phase.go`, and `pkg/dra`. The rows below list the fields that carry contract meaning, not every JSON field.

| Type | Key fields | Invariant or meaning |
|---|---|---|
| `model.Card` | `ID`, `Node`, `UUID`, `PCIAddress`, `Form`, `SliceCount`, `UsedSlices`, `MeasuredUsedSlices`/`MeasuredSliceKnown`, `MemoryMiB`, `DeclaredFreeMiB`, `DeclaredSampledAtMillis`, `MeasuredFreeMiB`, `MeasuredUsedMiB`, `MeasuredAtMillis`, `Stale` | Card IDs unique; UUID global and PCI node-local uniqueness validated; memory split valid; declared and measured clocks independent; identity fields immutable once published |
| `model.Pod` | `ID`, `PodUID`, `Slices`, `MemoryMiB`, `DurationMillis`, `SubmitMillis`, `DeadlineMillis`, `Priority`, `Tenant`, `Sensitive` | Non-negative request; `PodUID` distinguishes a recreated Pod from a same-name predecessor; fractional requests rejected by the adapter |
| `model.Placement` | `Node`, `CardID` | Must match the card's node when both are non-empty; placement is the link from decision to lease/claim |
| `model.Lease` | `ID`, `PodID`/`PodUID`, `Placement`, `DeviceID`/`PartitionID`, `ClaimID`/`ClaimUID`, `AllocationID`, `Source`, `State`, window/clock fields, resources, `RequestID`, `Caller` | Live states `pending`/`active`; terminal states `released`/`expired`/`failed`; identity and bind fields write-once; terminal states never transition; per-lease clocks never regress |
| `lease.TerminalEvidence` | `PodGone`, `DeviceReleased`, `ObservedAtMillis` | Both facts required for active terminal transition under strict mode; timestamp nonzero, not before activation/start, and not after transition/end time; replay must match persisted evidence |
| `reservation.Request` / `Booking` | Request ID/pod/contact/window and workload fields; booking placement, pool/device/partition, `StartMillis`, `EndMillis`, `WaitMillis`, `RequestedLeadMillis`, `ScheduledWaitMillis`, `IdleGapMillis`, `HoldStartMillis`, `State`, `LeaseID`, `ClaimUID`/`PodUID` bindings | Execution window is half-open `[StartMillis, EndMillis)`; hold begins at `max(now, start - holdBefore)`; commitment starts at `HoldStartMillis`; contact data is never logged |
| `preempt.TwoPhaseSnapshot` | `AttemptID`, `RequestPrefix`, `Status`, `Placement`, `IncomingPod`, victims with `Phase`, `EvictionLifecycleSnapshot`, `ReleasedAtMillis`, `CapacityReturned`, `IncomingLeaseID`, `Failure` | Submitted victims remain draining and active until both release facts; capacity returned once; terminal victim never resurrected; restore validates identities and rejects malformed state |
| `dra.Claim` / `dra.Pool` / `dra.Device` | Claim UID/Pod UID/node/resources/device/pool/generation/state; pool generation and device set; device identity, health, readiness, claim UID, optional partition | At most one allocated/stale claim owns a device; stale generation blocks reuse until release or same-claim re-pin; pinned allocation validates identity, health, readiness, exclusivity, protector, and capacity |
| `model.Snapshot` / `placement.WindowCommitment` / `lease.EffectiveCard` | Snapshot cards and time; commitment interval; effective card derived from live leases and independent declared/measured clocks | Snapshots are copies; overlays subtract only post-sample or pending commitments and bound free capacity by committed requests |

Cross-cutting invariants:

- **Immutable identity.** Lease allocation/claim/Pod/device/partition fields cannot change to a different value; `BindWithOptions` is write-once and rejects conflicts under the writer lock.
- **Terminal absorption and conservation.** Only one transition wins a live lease; terminal states cannot be resurrected; executor return of capacity is tied to that single transition and rollback covers partial directory/lease failures.
- **Capacity overlay.** `EffectiveCard` subtracts live leases independently from declared and measured views, uses each channel's own sample clock, and bounds free capacity by total and committed requests so a stale sample cannot double-spend capacity.
- **Window semantics.** Intervals are half-open; an active lease without an enforceable hard end contributes an unbounded end; strict hard end ignores planned-end projection; unknown-duration leases have no release event.
- **UID preconditions.** Pod/claim deletes use the observed non-empty UID as `DeleteOptions.Preconditions.UID`; empty or mismatched UIDs fail closed, a same-name replacement conflicts and survives, and allocated claims are refused.
- **Strict opt-in.** Evidence, slice accounting, activation revalidation/window, hold-safe planning, strict hard end, form policy, and ownership enforcement are flags without changing default legacy behavior.

## 5. Algorithms

### 5.1 Reconcile gate and feasibility

- **Input:** pod request, trusted card snapshot, live leases, gate margin/age/optional declared-age/slice flags, form policy.
- **Core:** overlay live leases onto the card, reject stale/future/missing samples and measured shortfall, optionally check declared freshness and measured-slice occupancy, then check free slices, declared memory, and form constraints; score only after these pass.
- **Failure:** stable reason codes (`stale_telemetry`, `declared_stale`, `measured_shortfall`, `measured_slice_unknown`/`invalid`/`shortfall`, `slices`, `declared_memory`, `form_policy`); no bind or lease.
- **Evidence:** `pkg/reconcile`, `pkg/feasibility`, `pkg/placement` tests; [binding-freshness](../../evidence/binding-freshness.md), [slice-accounting](../../evidence/slice-accounting.md), [comparison-matrix](../../evidence/comparison-matrix.md).

### 5.2 Placement and window planning

- **Input:** cards, live leases, commitments, optional exact devices/topology, gate/checker/policy, request windows and hold-before.
- **Core:** `PlanWindows` orders requests by priority, deadline, earliest start, ID; builds a capacity timeline with event times; searches earliest fit over half-open intervals; active leases are unbounded unless an explicit hard end applies (and always unbounded under strict hard end); accepted bookings become commitments from `HoldStartMillis`; optional hold-safe checks the full `[max(now, start-holdBefore), end)` interval.
- **Failure:** infeasible request returns `ErrNoWindow`/per-request errors; device/time checks fail closed; no directory mutation.
- **Evidence:** `pkg/placement/window_test.go`, [hold-safe](../../evidence/hold-safe.md), [strict-hard-end](../../evidence/strict-hard-end.md), [reservation-ablation](../../evidence/reservation-ablation.md).

### 5.3 Activation commit clock

- **Input:** pending lease, request timestamp, optional commit clock function and activation check.
- **Core:** under the store writer lock reload, handle idempotent replay before clock sampling, sample one commit clock, verify monotonic clocks, enforce scheduled start and optional end window, run the activation check/freshness/feasibility/device revalidation excluding the lease itself, then persist `pending -> active` and timestamps.
- **Failure:** rejection returns 409 (`activation_rejected`, `activation_window_elapsed`) and leaves the pending lease unchanged; replay returns the committed lease without resampling.
- **Evidence:** `pkg/lease/activation_commit_clock_test.go`, `pkg/admission/activation_commit_clock_test.go`, [contract-model-v6](../../evidence/contract-model-v6.md), [contract-refinement-v4](../../evidence/contract-refinement-v4.md).

### 5.4 Lease transition, evidence, and reclaim

- **Input:** lease ID, allowed source states, terminal target, transition/evidence timestamp, optional `TerminalEvidence`, strict policy.
- **Core:** validate caller and state under lock; require both `PodGone` and `DeviceReleased` for an active lease in strict mode; validate evidence lifetime bounds; make one terminal transition; persist policy/evidence; reclaim idles pending leases only, skips active leases in strict mode, and never idle-reclaims exact-device leases.
- **Failure:** unknown, wrong-state, terminal, clock-regressing, or incomplete-evidence calls make no change; a failed journal save restores memory and returns no capacity.
- **Evidence:** `pkg/lease` evidence/restore/compaction tests, `pkg/admission/process_restart_test.go`, [lifecycle-evidence](../../evidence/lifecycle-evidence.md), [lease-identity](../../evidence/lease-identity.md).

### 5.5 Two-phase eviction

- **Input:** preemption request/plan, placement, attempt/request IDs, submit-eviction and optional bind hooks, executor transaction lock.
- **Core:** revalidate the plan under the transaction lock before each submission; submitted victims become `draining` while their lease stays active and capacity held; accept `PodGone` and `DeviceReleased` in either order; terminalize a victim only through evidence-gated release and return capacity once; rebind only after all victims release; persist/restore a snapshot that rejects malformed or stale state.
- **Failure:** rejected submission marks the attempt failed without rolling back already accepted victims; rollback after any submission is refused; early/partial rebind returns `ErrTwoPhaseRebindNotAllowed`; restore fails closed without changing leases.
- **Evidence:** `pkg/preempt/two_phase_test.go`, [contract-model-v5](../../evidence/contract-model-v5.md), [contract-refinement-v2](../../evidence/contract-refinement-v2.md), [two-phase-local-flow](../../evidence/two-phase-local-flow.md).

### 5.6 Reservation controller reconcile

- **Input:** queue file, outbox file, telemetry snapshot, admission client leases, optional Kubernetes workload runtime and namespace/images.
- **Core (queue):** under writer locks reload queue/outbox; adopt live leases by allocation identity; synchronize terminal/missing leases; replan safely; enqueue reminders before holds.
- **Core (runtime):** for due holds verify node readiness and create pending lease + exact claim/Pod bindings; activate after Pod readiness/scheduling. Time out missing/unscheduled Pods and reset to planned after cleanup; cancel through Pod deletion and wait for unprepare/terminal evidence. Deletes use observed non-empty UID preconditions; `resetting` markers persist across failures.
- **Failure:** node not ready defers hold; admission/claim conflict replans; Pod UID or claim UID mismatch, allocated claim deletion, live-Pod terminal lease, or missing UID fails closed; request/booking stays intact until safe.
- **Evidence:** [reservation-controller-local](../../evidence/reservation-controller-local.md), [reservation-runtime-local](../../evidence/reservation-runtime-local.md), [controller-loop](../../evidence/controller-loop.md), [controller-reset-faults](../../evidence/controller-reset-faults.md).

### 5.7 Preemption planning

- **Input:** request pod/card/victims, gate/policy, optional priority, protection (`never`/`best_effort`), minimum runtime, and form policy.
- **Core:** sort candidates by protection class, lowest priority, restart cost, largest memory/slice release, lease ID; select only contributors to remaining deficits; verify post-eviction capacity; legacy `ExecuteWithHooks` transactionally preflights victims, evicts, binds, and rolls back on failure; strict `TwoPhaseEviction` covers the evidence-gated path.
- **Failure:** duplicate/invalid victims, negative clocks, insufficient release, or post-release gate failure returns the corresponding explicit reason; rollback restores directory/lease state.
- **Evidence:** `pkg/preempt/preempt_test.go`, `pkg/preempt/transaction_test.go`, [recovery-comparison](../../evidence/recovery-comparison.md), [lifecycle-evidence](../../evidence/lifecycle-evidence.md).

### 5.8 Fairness ledger (library boundary)

- **Input:** tenant target shares summing to 100, demand per tenant, slot count, cumulative or stale-sample mode.
- **Core:** allocate slots to the largest deficit relative to target; update totals and report maximum deviation in percentage points.
- **Failure:** invalid demand shape or non-positive slots returns zero allocation; invalid targets are rejected by `ValidateTargets`.
- **Evidence:** `pkg/ledger`; [governance-ledger](../../evidence/governance-ledger.md), [ledger-wiring](../../evidence/ledger-wiring.md). The wiring hypothesis was not supported, so no default-path fairness claim is made.

## 6. Framework and interfaces

| Interface surface | Actual entry point | What it provides | What is not claimed |
|---|---|---|---|
| Stage interfaces | `pkg/model/interfaces.go`; composition in `pkg/plugin/plugin.go` | Seven narrow interfaces: Directory, Reconciler, Feasibility, Scorer, Executor, LeaseManager, Evaluator; dependency-free lifecycle Filter/Score/Reserve/PreBind/Unreserve/Bind | No Kubernetes import in the core; no production bind |
| Extender HTTP | `pkg/extender/server.go` | Card routes `/filter`, `/prioritize`, `/preempt`; standard routes `/extender/filter`, `/extender/prioritize`, `/extender/preempt`; `/metrics`, `/healthz`, `/readyz` | Stateless, no leases, no device attachment; standard path reads telemetry snapshots |
| Admin and console | `pkg/extender/admin.go`, `admin_auth.go` | Admin listener (default off): `/admin/config`, `/admin/audit`, `/admin/overview`, `/admin/telemetry`, `/ui`; optional tokens/roles/TLS/client CA/runtime file | Read-only console outside per-tenant portal claim; optional local file persistence is not multi-replica config |
| Admission HTTP lifecycle | `pkg/admission/handler.go` (`serve` CLI) | `/admit` (active create), `/reserve` (pending), `/activate`, `/unreserve`, `/heartbeat`, `/bind`, `/complete`, `/abort`; `/status`, `/live-leases`, `/metrics`, health/readiness | Single-writer, loopback/local or shared-host journal; no HA, no device enforcement |
| DRA driver and protocol | `plugins/dra-driver/cmd/dra-driver`, `internal/driver` | `dra.v1.DRAPlugin` (`NodePrepareResources`, `NodeUnprepareResources`) and `pluginregistration.Registration` on one socket; ResourceSlice publishing; optional admission/device-map/ownership flags | Synthetic devices/CDI; kind single-node synthetic runs; no real GPU/MIG or NVIDIA DRA claim |
| Reservation controller and claim preallocation | `plugins/kube-scheduler/cmd/reservation-controller`, `cmd/placement-controller`, `plugins/kube-scheduler/claim` | Optional local controller deployment (Helm component disabled by default); exact selector claim/Pod build and preallocation; submit/cancel control endpoints; metrics/readyz | Single-host; no deployed failover or real-cluster lifecycle claim |
| CLI `flow` and two-phase opt-in | `cmd/gpu-reconcile-scheduler flow`, `internal/cli/flow.go`, `pkg/flow/flow.go` | Deterministic transcript across placement, admission HTTP, DRA core, reservation, notifications, lifecycle, panel; `-two-phase-eviction` appends the library/snapshot scenario | Default flow has no eviction lines; synthetic/loopback only; no deployed two-phase controller |
| Tagged kube-scheduler adapter | `plugins/kube-scheduler/plugin.go` (build tag `k8s`) | PreFilter validation/cache, Filter/Score/Reserve/PreBind/Unreserve/Bind over `CardSource`; local manager, remote admission HTTP, or direct etcd-backed store; DRA-claim pods pass through unmanaged | Framework library, no standalone scheduler binary, no real kube-scheduler cluster conformance or device enforcement |

The HTTP extender and the standard `/extender` protocol are separate processes from the admission service. The tagged adapter compiles and tests behind `-tags k8s`, but it has no real kube-scheduler runtime run. The reservation-controller and DRA driver exist as local components and optional chart entries, not as verified production deployments.

## 7. Evidence and experiment map

The artifact ladder separates unit/race tests, bounded models, fixed concrete traces, cross-layer matrices, and process-level tests. A passing layer does not substitute for another.

| Artifact | What it verifies | Recorded result | Limit |
|---|---|---|---|
| Contract model v1 | Abstract C1–C5 transition guards and constructed mutants | Contract arm 0 violations across 18,792 states / 254,352 transitions; mutants detect 2,208 unsafe admits, 360 duplicate/resurrected capacity, 54,000 premature releases | Bounded abstraction; mutants are constructed controls |
| Contract model v2 | Six refined safety/recovery/device/progress models + mutants | 6 contract arms, 1,322 states / 24,168 transitions, 0 violations; 13 mutants detected | Bounded; progress assumes honest progress |
| Contract model v3 | Durable policy, evidence bounds, strict slice accounting, activation window | 8 rows: 4 contract arms 0 violations; 4 mutants detected | Finite abstract models; historical v3 semantics superseded by later models |
| Contract model v4 | Audit-gap models: clocks, restore, activation, DRA, replay, reclaim, config, snapshot, etcd fencing, fair progress | 16 models / 62 rows: 16 contract arms 0 violations; 45 mutants + 1 legacy control detected | Bounded; fair progress assumes two requests/bounded turns |
| Contract model v5 | Activation interleaving, two-phase crash durability, uncertain commit retry, hold-interval planning | 4 models / 14 rows: 4 contract arms 0 violations; 10 negative controls detected (9 mutants + 1 legacy control) | Bounded synthetic state machines; no consensus/etcd |
| Contract model v6 | Commit-clock activation, strict measured-slice accounting, reset identity | 3 models / 14 rows: 3 contract arms 0 violations; 11 negative controls detected (10 mutants + 1 legacy slice control) | Discrete abstract clocks; no real GPU/DRA/etcd |
| Contract model v7 | Pod/ResourceClaim delete UID-precondition TOCTOU and preallocated claim cleanup | 3 models / 21 rows: 3 contract arms 0 violations; 18 constructed mutants detected (6 per model) | Assumes API server/fake client enforces UID precondition atomically; no real API server |
| Concrete refinement v1 | Exported-API traces against abstract labels | 10 rows; all concrete observations match | Fixed local traces, not exhaustive refinement |
| Concrete refinement v2 | Strict hard end, hold-safe, two-phase, DRA stale release, slice accounting, strict evidence + negative controls | 10 rows: 6 contract rows match; 4 legacy negative controls detected | Fixed local traces, no exhaustive state space |
| Concrete refinement v3 | Recovery capacity, evidence bounds, eviction snapshot, restore identity, terminal projection | 7 rows: 5 contract rows match; 2 legacy controls detected | Fixed traces; temporary files/in-memory state |
| Concrete refinement v4 | Commit-clock freshness/window, strict slice unknown/negative, activation replay | 9 rows: 5 contract rows match; 4 legacy/entry-clock controls detected | Fixed traces; in-process HTTP recording |
| Closure matrix | Placement -> admission HTTP -> strict evidence -> journal reopen; stale activation replan; strict hard end restart; DRA stale generation + eviction order | 4 scenarios x 3 seeds = 66 stage rows; all `pass=1` | Loopback HTTP, temporary journals, synthetic DRA/preemption; excludes controller runtime/C4 long-run |
| Controller loop and progress | Real reservation-controller loop with fake clients; bounded progress model | `controller-loop` 27 rows (15 contract terminal, 12 negative/legacy nonterminal); `controller-progress` 36 rows (12/12 contract terminal) | Local fake clients/loopback; no real kubelet/GPU |
| Controller + admission restart v2 | Real controller loop + loopback admission HTTP/file journal + independent snapshot observer | 15 rows (5 scenarios x 3 seeds), 84 snapshot observations, all completed, 0 safety/oracle violations; 6 restart rows preserve the live lease; supersedes v1 observation conclusion | Same-process/same-host restart, not OS kill/power-loss/HA; v1 frozen history unchanged |
| Controller reset fault matrix | Six reset/cleanup fault points over queue, journal, loopback admission, fake claim/Pod runtime | 18 rows (6 scenarios x 3 seeds): all expected==observed, request preserved, capacity conserved, fail-closed observed, recovered | Fake clients/local files; not real kubelet/API server |
| OS process kill/restart tests | `TestAdmissionProcessRestart`: pending and active lease survival across forced process kill, journal reopen, revision/status and idempotent create replay | Both subprocess kill scenarios pass; journal preserves live lease state; strict policy persistence is covered | One-host process kill only; not power-loss filesystem proof or HA |
| Deterministic artifact closure | `hack/verify-evidence-repro.sh` across the experiment inventory | 45 deterministic artifacts reproduce byte-for-byte; clean `artifactmeta/v1` sidecars where applicable | Timing, live-cluster, host-measurement, input-cli, reference-demo, and owner-gated classes are excluded |

Selected measured trade-offs and negative results (keep them beside the positives):

| Experiment | Key result | Cost or negative signal | Boundary |
|---|---|---|---|
| [comparison-matrix](../../evidence/comparison-matrix.md) | Declared-only startup failures 2,570 (medium) / 15,454 (tight) -> 0 in gate arms; completion equal | Tight mean deadline misses 21.35 declared vs 64.55–65.85 gate arms | Synthetic simulator matrix; no upstream comparison |
| [lifecycle-evidence](../../evidence/lifecycle-evidence.md) | Legacy 1,320 premature-release + 457 duplicate-rebind violations -> 0 in strict arms; strict rejects 1,740/1,680 missing/invalid evidence attempts | Completed pods 720 -> 516; 4,426 capacity-held ticks; wait ticks 257 -> 2,829 | Synthetic observations; truthful caller evidence assumption |
| [hold-safe](../../evidence/hold-safe.md) | Legacy 6,522 hold conflicts + 3,918 acquisition conflicts -> 0 in hold-safe arms | Only 1/108 hold-safe cells meet cost tolerance; fewer placed (239 vs 361 summed means), more rejections/deadline misses/wait | Greedy planner only; no optimality |
| [ledger-wiring](../../evidence/ledger-wiring.md) | Retired endpoint metric equal (0.839 pp tight) | New active-occupancy deviation worse for ledger: 10.714 vs 5.681 pp FIFO; hypothesis not supported | Opt-in library, not default path; no fairness claim |
| [binding-freshness](../../evidence/binding-freshness.md) / [slice-accounting](../../evidence/slice-accounting.md) | Strict activation rejects 1,440/1,440 stale/shortfall/infeasible attempts; measured-slice accounting rejects unsafe fit cells | Activation freshness costs 696/1,440 deadline misses; hidden slice remains 12/12 fail-open without the opt-in channel/fields | Synthetic single-card profiles; no real telemetry |

The full negative ledger is [negative-results.md](negative-results.md). Experiment classes and reproduction rules are in [experiments/README.md](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/experiments/README.md) and [evidence/README.md](../../evidence/README.md).

## 8. Contract and formal boundary

**C1–C5 (proof sketches, not machine proofs):**

- **C1 — Binding-time safety.** A passing default decision satisfies `G(p,c) ∧ F(p,c)` plus exact checks when used; score cannot override hard rejection. Opt-in strict activation revalidates freshness/window/device before `pending -> active`. Default hidden slice occupancy is fail-open without the measured-slice channel/flag.
- **C2 — Allocation non-reinterpretation.** Committed lease/allocation/claim/Pod/device identity cannot be reinterpreted by snapshots or replay; terminal leases cannot be resurrected; at most one live claim holds a device/partition under the authority lock; DRA and lease coexistence relies on static disjoint ownership, not one shared atomic database.
- **C3 — Terminal occupancy and conservation.** Five states; at most one terminal exit per live lease; capacity returned once; opt-in strict mode requires truthful, in-lifetime `PodGone` and `DeviceReleased`; reset keeps request/claim/pending lease until Pod disappearance; destructive deletes carry non-empty observed UID preconditions; two-phase eviction releases only after both facts.
- **C4 — Conditional liveness.** Under fair reconcile turns, truthful progress, eventual timeout/observations, finite pending work is held, activated, or explicitly rejected; missing Pod/timeouts return bookings to planning. No starvation-freedom, real-time SLA, HA failover, or deployed-controller liveness theorem is claimed.
- **C5 — Reservation and time windows.** Intervals are half-open; a planned booking commits from `hold_start` through end; active occupancy is not projected free at a planned end; opt-in strict hard end keeps it blocking until terminal evidence; hold-safe validates the full hold/execution interval. Planning is a deterministic greedy heuristic with no optimality guarantee and retains the documented legacy hold-interval boundary.

**Assumptions A1–A7 (proof-obligation ledger crosswalk):**

| ID | Assumption | Boundary |
|---|---|---|
| A1 | Per-lease transition clocks are non-negative/non-regressing; writer checks clock fields | No persisted journal-wide clock watermark; global clock regression after restart is operational |
| A2 | Card/telemetry samples are truthful per channel; declared and measured clocks are independent | Forged/colluding telemetry out of scope; `pkg/trust` is opt-in |
| A3 | Terminal evidence (`PodGone`, `DeviceReleased`) is truthful and in-lifetime; observed Pod/claim identities are truthful | Caller can lie; strict mode rejects missing/invalid evidence and reset identity mismatches fail closed |
| A4 | Exact-device/claim/Pod/allocation identities are unique under deployment ownership rules | Static ownership is not a shared atomic authority across systems |
| A5 | File mode is single-writer on one host with advisory lock and revision CAS; etcd mode assumes linearizable etcd, monotonic terms, honest session expiry | Multi-host file mode and owner-cluster two-replica HA are not claimed |
| A6 | Controller progress assumes bounded fair reconcile turns, eventual timeout/observation, no unbounded external block | No general starvation-freedom, real-time latency, or deployed-controller timing guarantee |
| A7 | Evidence/model inputs are bounded and fail closed at limits; Go models enumerate finite abstractions | Not production model checking; no TLA+/Alloy/Coq/Lean toolchain |

**Proof-obligation summary (O1.x–O5.x):**

- **O1.1–O1.7:** gate freshness/margin/negative/future checks, declared feasibility and score non-override, independent channel clocks, activation revalidation under the store lock, strict-option validation, commit-clock activation, strict measured-slice accounting.
- **O2.1–O2.5:** unique live allocation/claim/device identities, DRA stale-generation blocking, replay evidence matching, pending exact-device reclaim protection, etcd term/session/revision fencing.
- **O3.1–O3.6:** terminal evidence and once-only capacity, durable strict policy, two-phase snapshot durability/rollback refusal, pre-activation reset and allocated-claim refusal, reset Pod-UID identity, delete UID-precondition cleanup.
- **O4.1–O4.3:** bounded controller progress, activation-rejection reset/replan, two-phase execution ordering.
- **O5.1–O5.3:** activation window at commit clock, active hard-end occupancy, hold-safe/strict-hard-end planning.

The contract is a set of informal proof sketches plus bounded Go models and fixed exported-API traces. The bounded models are finite abstractions, not model checking of production code; the concrete refinements are fixed local traces, not an exhaustive refinement relation. Strict checks are opt-in and legacy defaults remain unchanged. Two-phase eviction is a library plus local flow adapter, with no deployed controller or real Eviction API conformance.

## 9. Completion and open gaps

**Closed locally:** gate/feasibility/scoring/placement composition; five-state lease with immutable identity, evidence, journal reload/idempotency, and reclaim; commit-clock activation and optional windows; strict slice accounting; shared reservation windows and hold-safe opt-in.

Also closed locally: DRA core/mapping/driver prepare-unprepare and claim preallocation; reservation controller local runtime with UID-preconditioned cleanup; two-phase library and local flow adapter; audit/metrics/backup read paths; deterministic evidence including the 45-artifact byte reproduction.

**Still open (status from the [gap register](../operations/gap-register.md)):**

- **Owner-gated:** real-cluster read-only validation (G-04), real GPU/MIG and DRA pool-collision validation (G-05), same-workload upstream comparison (G-06), digest-pinned deployment verification (G-07), live production telemetry (G-16), real kube-scheduler runtime conformance and device enforcement (G-30) — all `blocked (owner)`.
- **In progress:** multi-replica etcd HA/TLS/ACL validation (G-26) and the full deployed end-to-end path (G-106) — both `in-progress`; G-106 remains in progress pending framework conformance, deployed controller validation, and owner-gated real-environment evidence.
- **Open:** local deployability/admission residual, including no standalone kube-scheduler binary and limited real Eviction conformance (G-100); evidence upkeep/raw-log storage (G-101); durable multi-replica runtime configuration (G-105) — all `open`.
- **Not claimed:** real etcd two-replica/TLS/ACL/shared audit/backup, external SMTP delivery, deployed controller failover, real kubelet/DRA/CDI hardware, security certification, or machine-checked proof.

How to read the code and evidence:

1. [Architecture overview](overview.md) — stage packages, control flow, state owners, and integration surfaces.
2. [Formal contract](formal-contract.md) — definitions, C1–C5, A1–A6, predicates, and explicit limits.
3. [Proof-obligation ledger](proof-obligations.md) — A1–A7 and O1.x–O5.x mapped to code, tests, and models.
4. [Contribution and closure](contribution-and-closure.md) — artifact ladder, completeness matrix, and honest closure conclusion.
5. [End-to-end flow audit](end-to-end-flow.md) — executable paths, missing links, and current chain status.
6. [Evidence index](../../evidence/README.md) — one page per public claim with boundary and reproduce command.
7. [Gap register](../operations/gap-register.md) — authoritative open/closed/owner-gated status.
8. [Design review](design-review.md) — what is new, what is borrowed, scale limits, and falsification paths.

Core code entry points: `pkg/model/interfaces.go`, `pkg/placement/window.go`, and `pkg/flow/flow.go`.
