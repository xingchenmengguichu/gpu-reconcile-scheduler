# Formal contract for reconciliation-first admission and terminal occupancy

> Status: formal model and proof sketches; last updated: 2026-12-22.
> Refinement: opt-in enforcement boundaries and model v2 are recorded in
> [ADR 0020](../adr/0020-contract-enforcement-refinements-and-model-v2.md);
> contract closure fixes and model v5/refinement-v2/closure-matrix evidence
> are recorded in
> [ADR 0024](../adr/0024-contract-closure-v5-and-full-chain-evidence.md).
> Commit-clock activation, strict measured-slice activation, reset identity,
> and Kubernetes deletion UID-precondition refinements are recorded in §4 and
> backed by [contract-model-v6](../../evidence/contract-model-v6.md),
> [contract-model-v7](../../evidence/contract-model-v7.md), and
> [contract-refinement-v4](../../evidence/contract-refinement-v4.md); frozen
> v1–v6 model and refinement v1–v3 artifacts remain unchanged.
>
> This document is the authoritative formal specification for the contract this
> repository exercises. It is a **proof sketch and executable-model** artifact,
> not a machine-checked proof and not a claim about real clusters, real
> GPUs/MIG, or production readiness. Code mappings identify where each
> assumption is enforced or tested. Claims distinguish legacy compatibility
> paths from opt-in strict enforcement; see ADR 0020 for the split.

## Reading guide

- **§1–§2** define the problem, the narrow contribution claim, and the system
  model (state, assumptions A1–A6, transition classes).
- **§3** gives the freshness, feasibility, score, identity, and lease/window
  predicates used below.
- **§4** states contract properties C1–C5 with informal proof sketches, limits,
  and the additive refinement waves (ADR 0020–0026).
- **§5** lists failure modes and explicit non-claims; **§6** maps properties to
  executable checks; **§7** states the related-work delta.
- **Bottom line:** C1 binding-time safety, C2 allocation non-reinterpretation,
  C3 terminal occupancy and conservation, C4 conditional liveness, and C5
  reservation/time-window semantics. None is a machine-checked proof.

## 1. Scope, problem statement, and claim

A GPU card \(c\) has fixed capacity \(C_c = (S_c, M_c)\): slice count \(S_c\)
and memory \(M_c\). Two views exist:

- **Declared view** \(D_c\): allocator-reported free memory (and used slices
  \(u_c\)); optional `DeclaredSampledAtMillis` records when it was observed.
- **Measured view** \((R_c, t_c, z_c)\): measured free memory \(R_c\), sample
  timestamp \(t_c\), and stale indicator \(z_c\).

The **declared-measured gap** is \(D_c - R_c\). It is non-zero because of
undeclared holders, stale telemetry, quantization, or runtime drift. If no
declared view is supplied, the collector sets \(D_c = R_c\) and \(u_c = 0\);
the gap is then structurally zero and is not independent evidence
(`pkg/telemetry/telemetry.go`, `docs/architecture/math-model.md`). Likewise,
when the measured sample is older than the scheduling clock \(t\), or the card
is marked stale, the declared view does not become fresh by fallback.

**Problem.** A binding decision is sound only when the scheduler's authoritative
occupancy matches the device at bind time and the resulting occupancy has an
identity that later events cannot silently reinterpret. Two failure classes
motivate the contract:

1. **Pre-bind gap / stale view:** the scheduler binds a request to a card whose
   measured free capacity cannot satisfy it (or whose sample is stale/future).
2. **Occupancy without a terminal contract:** a placed workload is accounted for
   without an immutable allocation identity or terminal transition, so snapshot
   updates, restarts, or late cleanup can double-count, resurrect, or leak
   capacity.

**Contribution claim (narrow).** Related work already identifies accounting-gap
and allocation-reinterpretation problems (`docs/comparisons/related-work.md`).
This repository's formal increment is the **conjunction** of:

- a **binding-time declared/measured consistency gate** (with freshness,
  margin, and fail-closed checks) that no score can override, and
- an **immutable allocation and terminal-occupancy lease contract** for the
  same occupancy, including reservation windows, hard ends, cancellation, and
  recovery,
- closed in a reference implementation whose assumptions and limits are
  explicit.

The default gate checks the measured channel; the declared channel is checked
by feasibility. An opt-in declared freshness check exists; the opt-in
`pkg/trust` cross-channel consistency library is not part of the default gate.

## 2. System model

A system state is
\[
  \Sigma = (t,\; \mathcal{C},\; \text{snap},\; \mathcal{P},\; \mathcal{L},\; \mathcal{Q},\; \mathcal{A})
\]
where:

- \(t \in \mathbb{Z}_{\ge 0}\) is the scheduler clock.
- \(\mathcal{C}\) maps card ID \(c\) to static identity/capacity
  \((S_c,M_c,\text{node},\text{uuid},\text{pci},\text{form})\); card identity
  fields are immutable once published.
- `snap` holds, per card, the last measured sample \((R_c, t_c, z_c)\), the
  declared view \((D_c, u_c, t^D_c)\), and derived metadata.
- \(\mathcal{P}\) is the set of requests/pods \(p=(id, s_p, m_p, d_p, \text{priority}, \text{deadline}, \text{tenant})\).
- \(\mathcal{L}\) is the set of leases (pending or active live; released,
  expired, or failed terminal). A lease record carries:
  - immutable identity: `id`, `pod_id`, `pod_uid`, `placement.node`,
    `placement.card_id`, optional `device_id`, `partition_id`,
    `allocation_id`, `claim_id`, `claim_uid`, `source`;
  - capacity commitment: `slices`, `memory_mib`;
  - time fields: `start_millis`, `scheduled_start_millis`,
    `scheduled_end_millis`, `hard_end_millis`, `duration_millis`,
    `activation_millis`, `end_millis`;
  - state in \(\{pending, active, released, expired, failed\}\).
- \(\mathcal{Q}\) is reservation/queue state: requests, planned bookings,
  commitments, outbox messages. A reservation booking has scheduled
  `[start, end)` and a hold interval beginning at `hold_start`.
- \(\mathcal{A}\) is DRA binding state: exact devices/partitions, claims,
  Pods, allocation annotations, and driver prepared/quarantined records.

### 2.1 Assumptions

The contract is conditional on these assumptions; violations are outside the
guarantee and called out in §5.

- **A1 Authority.** Admission's single-writer store is the lease authority for
  a card set. Same-host file writers use advisory locks and revision checks;
  opt-in etcd mode adds term/fencing. Multi-host HA/fencing is outside this
  model and not claimed.
- **A2 Clock.** Per-lease transition clocks are non-negative and non-regressing
  (`StartMillis`, `LastActiveMillis`, `ActivationMillis`); future samples are
  rejected, and declared/measured sample clocks may differ and are overlaid
  independently. There is no persisted journal-wide clock watermark, so a
  globally regressed clock after restart is an operational assumption rather
  than a rejected condition.
- **A3 Measurement semantics.** \(R_c\) is the measured free memory at sample
  time \(t_c\). The gate bounds safety relative to that measurement; adversarial
  sensor forgery, collusion, or uncompromised-host assumptions are outside
  scope. Quantization/noise is analyzed in §4 and the noise experiment.
- **A4 Progress.** Conditional liveness additionally assumes the controller
  reconciles, the Pod becomes schedulable when capacity allows, kubelet reports
  terminal/unprepare events, and no permanent crash/partition. No progress is
  assumed for safety properties: missing evidence leaves capacity held.
- **A5 Exact device identity.** Device mapping/selector attributes are honest,
  validated, and disjoint between DRA-owned and lease-owned cards through the
  static ownership contract. The DRA allocator and admission lease authority
  are not claimed to share one atomic occupancy database.
- **A6 External honesty.** Workloads/containers outside the tracked lease and
  telemetry path are visible only through measured telemetry; if they are
  hidden from both channels, the model cannot detect them.

### 2.2 Transition classes

The following events define the transition rules relevant to the contract:

- `SnapshotUpdate(c, sample, declared)`: replaces telemetry/declared values; it
  never mutates lease identity, terminal states, or committed allocations.
- `Admit(p, c, now)`: pure gate/feasibility/score decision; may produce no state
  change, or reserve/create a pending lease in the authority store.
- `Reserve(p, c, window)`: creates a pending lease with immutable identity and
  capacity; exact-device/partition conflicts and capacity are checked under the
  store writer lock.
- `Bind/Activate(p, c, claim, pod)`: validates identities and committed window,
  writes immutable claim/Pod UIDs, and moves the lease `pending → active`.
  Activation samples one commit clock \(t_{\text{act}}\) under the store writer
  lock (`TransitionOptions.Now`/`ActivateWithCheckAt`); freshness, window
  checks against that lease's scheduled/hard end, clock regression checks, and
  the recorded `activation_millis`/`last_active_millis` all use the same
  \(t_{\text{act}}\). A matching idempotent replay returns before sampling the
  commit clock or rerunning the activation check.
- `Complete/Abort/Unprepare/Reclaim`: guarded transitions into terminal states;
  capacity is returned only by the executor/authority once per terminal lease.
- `Hold/Reservation`: creates a pending lease at `hold_start` and a commitment
  `[hold_start, end)`, or rejects/replans; the reservation controller's active
  `Cancel` waits for Pod-gone and unprepare evidence, while raw legacy `Abort`
  without the strict flag remains the compatibility escape hatch.
- `Restart/Restore`: reconstructs stores from durable records after validation;
  terminal states are absorbing and invalid records fail closed.
- `Preempt/Evict`: revalidates victims and recomputes capacity before eviction;
  the legacy `ExecuteWithHooks` path remains the compatibility behavior, while
  the opt-in strict path (`RequireTerminalEvidence`, `TwoPhaseEviction`)
  requires both Pod-gone and device-release/unprepare evidence before a victim
  lease terminalizes and capacity is rebound (`pkg/preempt/lifecycle.go`,
  `pkg/preempt/two_phase.go`).

## 3. Predicates and code mapping

Let \(\mu\ge 0\) be `Gate.MarginMiB`, \(A\) `Gate.MaxAgeMillis` (0 disables age
check), \(A_D\) `Gate.DeclaredMaxAgeMillis` (0 disables the opt-in declared
freshness check), and \(t\) the decision clock.

### 3.1 Freshness and gate

Measured freshness:
\[
  \mathrm{Fresh}_t(c) \iff
  \neg z_c \;\land\; \neg(t>0 \land t_c>t) \;\land\;
  \bigl(A=0 \lor (t>0 \land t_c>0 \land t-t_c\le A)\bigr).
\]

Declared freshness (opt-in; true by default when \(A_D=0\)):
\[
  \mathrm{DeclFresh}_t(c) \iff
  A_D=0 \;\lor\;
  \bigl(t>0 \land t^D_c>0 \land t^D_c\le t \land t-t^D_c\le A_D\bigr).
\]

Gate:
\[
  G_t(p,c) \iff
  \mathrm{Fresh}_t(c) \;\land\; \mathrm{DeclFresh}_t(c)
  \;\land\; R_c - \mu \ge m_p.
\]
`Gate.Check` rejects negative requests/margin as `invalid_request`, rejects
stale/future measured samples as `stale_telemetry`, rejects stale/future/missing
declared samples as `declared_stale` when `DeclaredMaxAgeMillis > 0`, and
rejects measured shortfall as `measured_shortfall`
(`pkg/reconcile/reconcile.go`). `Disabled` bypasses the gate as an explicit
operator override and is not part of the default contract.

### 3.2 Feasibility, score, and admission

\[
  F(p,c) \iff
  \neg z_c \;\land\; s_p \le S_c-u_c \;\land\; m_p \le D_c.
\]
With opt-in strict form policy, `whole`/`vgpu` additionally require an empty
positive-capacity card and the pod reserving all slices
(`pkg/feasibility/feasibility.go`).

`Score(p,c)` is a bounded weighted heuristic over interference, declared-
measured gap, and packing (`pkg/scoring/scoring.go`). It is a policy ranking,
not a calibrated utility; infeasible cards score 0 and cannot override
`G ∧ F` in placement (`pkg/placement/planner.go`, `pkg/admission/handler.go`).

Exact-device binding predicate \(E(p,c,d)\) requires matching driver/type/node/
device/card and optional partition selector attributes, allocation/claim UID
identity, and Pod UID binding where managed; driver adoption checks the same
identity and fails closed on mismatch/quarantine
(`plugins/kube-scheduler/claim`, `plugins/dra-driver/internal/driver`). This is
an implementation-validated identity check over a static ownership contract,
not a proof of hardware isolation.

### 3.3 Lease and window predicates

- A lease is **live** iff state ∈ \(\{pending, active\}\);
  **terminal** iff state ∈ \(\{released, expired, failed\}\).
- `IdentityCompatible(l, bind)` requires matching allocation/claim/Pod UIDs and
  exact placement/device/partition fields when present; rebinding a different
  live lease to the same claim UID is rejected.
- For a lease \(l\), its effective occupancy interval is:
  - active (legacy default): from activation/start through `hard_end_millis` only
    if explicitly set; otherwise unbounded until observed terminal (never
    auto-freed from a planned end). The opt-in `StrictHardEnd` mode does not
    project an active lease free at `hard_end_millis` without terminal
    evidence; it remains unbounded for planning until terminalized;
  - pending reservation: from lease start/hold through `scheduled_end_millis`;
  - other pending: start + duration when known; unknown duration has no
    automatic release event (`pkg/placement/window.go:leaseWindow`).
- `PlanWindows` evaluates windows over a capacity timeline built from effective
  card capacity minus margin, live leases, and commitments; a planned booking
  is committed from `hold_start = max(now, start - holdBefore)` through `end`.
  `DisableBackfill` shifts the search after existing end times; default
  earliest-fit can fill earlier gaps. The planner is greedy/earliest-start with
  deterministic priority/deadline/arrival/ID ordering, not an optimal solver.

## 4. Contract properties and proof sketches

The following properties are the contract. Proof sketches are informal and
assume A1–A6; they are complemented by the bounded executable model in
`experiments/contract-model` and property tests on production predicates.

### C1 — Binding-time safety

**Statement.**

- A default admission/placement decision that passes satisfies
  \(G_t(p,c) \land F(p,c)\), plus exact-device/lease checks when those paths are
  used.
- Therefore, under A3 and \(\mu\ge 0\), if admission is decided at \(t\)
  then \(R_c \ge m_p\) (the fresh measured free memory can satisfy the request);
  when declared freshness is enabled and satisfied, the declared timestamp also
  meets `DeclDeclFresh`; a score never admits a card rejected by \(G\) or \(F\).
- This is a **measured-memory gate plus declared-slice feasibility** statement
  by default.
- Cards may optionally carry measured-slice fields
  (`MeasuredUsedSlices`/`MeasuredSliceKnown`); with opt-in
  `RequireSliceAccounting`, unknown, malformed, over-capacity, or hidden
  measured slice occupancy fails closed with dedicated reasons.
- Without that channel or flag, hidden slice occupancy remains outside the gate
  (an explicit A3 fail-open boundary tested in `pkg/admission` and
  `evidence/binding-freshness.md`).
- `C1` does not by default revalidate at a later activation time: such
  revalidation is the opt-in `RequireFreshActivation` extension, which rejects
  stale/future/declared-stale/shortfall/infeasible cards with 409
  `activation_rejected` and leaves the pending lease unchanged.

**Proof sketch.** By cases over the transition initiating admission:

- Admission `CheckAt` evaluates `Gate.Check` and feasibility against the
  authoritative snapshot before reserving capacity under the store lock; a
  rejection returns a decision with no bind. When `RequireFreshActivation` is
  enabled, `/activate` performs the same gate/feasibility check against the
  trusted card source and other live leases before the pending-to-active
  transition, under the store writer lock in `Store.ActivateWithCheckAt`. The
  handler passes its clock through `TransitionOptions.Now`; the store samples
  it once inside the lock after replay handling and passes the same `commitNow`
  to `ActivationCheckAt`, so freshness and scheduled/hard-end window checks
  cannot use a stale request-entry clock after a lock wait. A matching
  idempotent replay returns the committed lease before sampling `Now` or
  running the check.
- Placement `Decide`/`PlanWindows` filters by gate and feasibility before
  scoring/ranking; infeasible/failed cards are excluded or score 0.
- From \(G_t(p,c)\), \(R_c-\mu\ge m_p\); with \(\mu\ge0\), \(R_c\ge m_p\).
  `Fresh` excludes stale/future samples when the age/clock configuration is
  active; the opt-in declared condition excludes missing/stale/future declared
  timestamps when `DeclaredMaxAgeMillis>0`. With `MaxAgeMillis=0`,
  `NowMillis=0`, or `Disabled`, the legacy gate can accept old/unclocked
  samples; strict configuration (`RequireFreshness`) requires a positive age
  and clock unless `AllowNoMaxAge` explicitly opts out. Under opt-in
  `RequireSliceAccounting`, unknown measured slice occupancy is rejected with
  `measured_slice_unknown` and negative or out-of-range values with
  `measured_slice_invalid`; the legacy gate ignores those fields and retains
  the A3/measurement boundary.
- Exact-device bind adds the identity/conflict predicate checked under the
  writer lock; conflicts return conflict without committing capacity.
- The `Disabled` override, legacy mode
  `RequireSliceAccounting=false` with missing measured-slice channel,
  `pkg/trust` opt-in, and adversarial sensor errors are excluded; if A3 fails,
  admission safety is relative to the reported \(R_c\), not true hardware free
  memory.

**Limit.**

- The gate protects the decision using the sample at decision time \(t\), or at
  activation only when `RequireFreshActivation` is enabled. At activation the
  freshness/window/timestamp checks share one commit clock sampled inside the
  store writer lock, and replays do not resample it.
- A future reservation is planned against the current snapshot and timeline;
  future telemetry evolution/noise is not predicted (see C5).
- The default does not observe hidden slice occupancy; the optional
  measured-slice channel and `RequireSliceAccounting` opt-in close that boundary
  only when a deployment supplies the measured fields, and unknown or negative
  measured fields fail closed only under that opt-in.
- `DeclaredMaxAgeMillis` is opt-in with its timestamp wired through
  protocol/config paths.

### C2 — Allocation non-reinterpretation (no capacity resurrection)

**Statement.** Once a lease/allocation is committed, (i) its identity
(allocation/claim/Pod UIDs, device/partition, source) cannot be changed to a
different allocation by a snapshot/inventory update or replay; (ii) a snapshot
or inventory change cannot free capacity committed to a live lease in effective
accounting; (iii) a terminal lease cannot be resurrected by restore or replay;
(iv) for mapped exact devices, at most one live claim/lease holds a
(card, partition/device) under the authority lock.

**Proof sketch.** By induction over transitions:

- `SnapshotUpdate` modifies only telemetry/declared values. Effective-card
  accounting subtracts commitments and bounds free capacity by committed live
  lease resources, so a newer sample cannot make committed capacity appear
  free (`pkg/lease/cards.go`). New capacity from a sample may appear only
  outside commitments.
- `Reserve`/`Bind` validate immutable fields; binding different UIDs/leases to
  the same claim/Pod fails conflict; replay by the same request/allocation is
  idempotent (`pkg/admission`, `pkg/lease/journal.go`). The store reloads under
  its lock/revision guard before mutation, preventing a stale writer from
  re-admitting saved capacity.
- `Restore` rejects invalid/terminal-shape records; terminal states are
  absorbing; `Executor`/journal guards return capacity at most once
  (`pkg/lease/lease.go`, `pkg/lease/journal.go`, `pkg/execute/execute.go`).
- DRA pool generation changes invalidate prepared claims against the old
  generation; stale/mismatched claims are not revived by refresh and require
  unprepare (`pkg/dra/dra.go`, driver publisher/recovery).
- Exact-device conflict checks under the writer lock reject duplicate live
  exact leases; cross-authority DRA/lease coexistence relies on A5's static
  ownership contract rather than one shared atomic store.

**Limit.**

- External kubelet/DRA object state and malicious actors are outside the model;
  opt-in etcd multi-replica behavior is covered only by its own local fault
  tests, not a HA proof.
- C2 is an invariant of one lease authority under a named static
  disjoint-ownership configuration (A5), not a global identity invariant across
  unrelated DRA and lease authorities.
- `experiments/contract-model-v2` separately model-checks bounded
  restore/replay, exact-device/generation, and ownership-overlap mutants; that
  remains a bounded executable model.

### C3 — Terminal occupancy and conservation

**Statement.**

- Each lease is in exactly one of five states. A live lease transitions to at
  most one terminal state; terminal leases never transition again. Capacity is
  returned exactly once per terminal release. Active exact-device leases and
  pending preallocated leases are not removed by idle timer reclaim.
- **Legacy compatibility path:** default `Complete`/`Abort`/`Evict` and
  `/complete` `/abort` without the opt-in flag let raw API callers release
  active occupancy without evidence. That path is an escape hatch and is not
  covered by the evidence-gated wording below.
- **Opt-in strict path:** with `RequireTerminalEvidence` on
  admission/Executor/Store, `*WithEvidence` methods, and
  `preempt.TwoPhaseEviction`, an active lease cannot become terminal unless
  `TerminalEvidence{PodGone:true, DeviceReleased:true}` with a valid
  non-future timestamp is supplied; missing/invalid evidence is rejected and
  capacity remains committed.
- **Two-phase eviction:** submits the eviction, keeps the victim draining,
  waits for both independent observations in any order, and only then
  terminalizes/releases/rebinds; rollback never resurrects a remotely evicted
  victim.
- **Pre-activation reset:** keeps the request, pending lease, and claim intact
  while a bound Pod is still present, refuses to delete an allocated claim, and
  treats a missing or mismatched persisted Pod UID as fail-closed rather than
  deleting a same-name Pod by name on crash/reuse.
- **Deletion UID preconditions:** destructive Kubernetes deletes on the Pod and
  ResourceClaim paths (including preallocation cleanup) must carry the non-empty
  observed UID as `DeleteOptions.Preconditions.UID`; an absent or mismatched UID
  fails closed without issuing a delete, a same-name replacement with a new UID
  must conflict and survive, and no path falls back to delete-by-name.

**Proof sketch.**

- State transitions in `pkg/lease` and `pkg/lease/journal.go` check current
  state and terminal absorption under the store lock; `Claim`/`Executor.Reclaim`
  act on each lease once and roll back directory capacity if lease creation
  fails.
- Strict evidence enforcement rejects active `Complete`/`Abort`/`Evict` without
  both facts, persists evidence optionally in the journal, and restores it
  fail-closed. `pkg/preempt/two_phase.go` drives `EvictionLifecycle` through
  submission/draining/Pod-gone/device-released and refuses rollback/restore of
  a submitted/terminal victim; `Reclaim` skips active leases in strict mode.
- Reservation controller lifecycle observes Pod phase/UID and cancels active
  work by deleting the Pod and waiting until the lease terminal / unprepare
  evidence before deleting the claim or marking cancelled.
- Pre-activation reset stops a bound Pod and keeps the claim, pending lease,
  and booking intact until the Pod has disappeared, and `DeleteClaim` refuses
  an allocated claim so kubelet unprepare owns device release; a missing or
  mismatched persisted Pod UID fails closed and must not delete a same-name Pod
  reused with a new UID, and a failed or waiting reset must not drop the
  request/booking. A terminal lease plus live Pod fails closed
  (`plugins/kube-scheduler/cmd/reservation-controller/lifecycle.go`,
  `runtime.go`).
- The bounded model `experiments/contract-model-v6`
  (`reservation_reset_identity`) checks the crash-before-UID-persist, same-name
  new-UID reuse, allocated-claim, and dropped-request cases with constructed
  mutants.
- The bounded model `experiments/contract-model-v7`
  (`pod_delete_precondition`, `claim_delete_precondition`,
  `claim_cleanup_precondition`) checks the deletion UID-precondition TOCTOU
  cases (observed old UID, empty UID, same-name replacement before/after
  observation, conflict fail-closed, and UID-precondition versus by-name
  delete) with constructed mutants.
- This is a library/local fake-client contract: it assumes the API server (in
  production) or local fake client (in tests) enforces
  `DeleteOptions.Preconditions.UID` atomically at delete time and does not
  validate a real API server or cluster.
- Quarantined driver claims keep their device blocked until unprepare clears
  quarantine (`plugins/dra-driver/internal/driver`).

**Limit.**

- "Exactly once" assumes single-writer/journal semantics (A1) and correct
  external completion. Crash timing between external actions is handled by
  idempotent allocation IDs but not proven for arbitrary storage failures.
- Strict evidence is opt-in and depends on callers (admission clients,
  driver/controller) supplying truthful Pod-gone and device-release
  observations. The ledger's A3 evidence-honesty assumption is unchanged by the
  reset-identity model, which likewise treats observed Pod UIDs and
  allocated-claim state as truthful external facts.
- Deletion UID-precondition safety (O3.6) is a library/local fake-client
  contract and relies on Kubernetes API server or fake-client enforcement of
  `DeleteOptions.Preconditions.UID`; the bounded v7 model is not real API
  server, kubelet, or cluster validation.
- The DRA driver/legacy preemption path is not automatically migrated to the
  strict API and remains a documented integration boundary.

### C4 — Conditional liveness / progress

**Statement.**

- Under A2/A3/A4, finite pending work, and sustained fresh telemetry/capacity,
  a planned reservation is eventually held, activated, or explicitly rejected.
- A held pending lease activates after the scheduled start once its managed Pod
  is scheduled/ready.
- A missing or unscheduled Pod times out within `PodStartTimeout` and returns
  the booking to planning with its pending lease/claim released.
- Active cancellation completes after unprepare; a plan that cannot fit within
  the horizon is rejected.
- No starvation-freedom, fairness-under-contention, HA failover, or bounded-wait
  guarantee is claimed.
- C4 remains a **conditional-liveness** property: the two-phase execution-path
  ordering obligation below is a safety/order requirement and adds no
  unconditional progress or deployed-controller liveness guarantee.

**Proof sketch.** The controller runs an explicit reconcile pass: due holds
acquire pending leases; the lifecycle activates only after NodeReady and Pod
observation; timeout paths stop the Pod, delete claims, unreserve pending
leases, and reset to planned; terminal sync removes claims only after terminal
evidence. Each condition either advances one bounded transition or emits an
explicit rejection; repeated ticks with A4 progress terminate the booking under
the stated fairness assumptions. Liveness is conditional because a stuck
kubelet, stale telemetry, permanent capacity shortfall, or scheduling
starvation can legitimately keep a request pending indefinitely.

**Limit.**

- No scheduler starvation/priority aging guarantee; no multi-replica queue HA
  liveness; no real-cluster progress measurement.
- The frozen v2 `progress_queue` model and v4 `fair_progress` model check
  finite queue/timeout/Pod-unprepare/fail-closed abstractions under explicit
  honest-progress and bounded-fairness assumptions and expose
  omitted-follow-through mutants.
- The v5 models cover activation interleaving, two-phase crash durability,
  commit-uncertain retry, and hold-interval planning rather than general
  liveness, and the closure matrix explicitly excludes C4 long-run progress.
- The two-phase execution path is a library plus **local flow adapter** boundary
  only; there is no deployed two-phase controller, real eviction hook, or
  cluster progress proof.
- None is a general liveness proof
  (`experiments/contract-model-v2/progress_queue.go`,
  `experiments/contract-model-v4/fair_progress.go`).

### C5 — Reservation and time-window semantics

**Statement.**

- Reservation intervals are half-open \([start,end)\).
- A held booking creates a pending lease at hold time and occupies capacity
  from its lease start/hold through its scheduled end; a planned booking
  commits from `hold_start` through end.
- An active lease is not freed at a planned end. Legacy planning projects an
  explicit `hard_end_millis` bound, while opt-in `StrictHardEnd` keeps it
  blocking past `hard_end_millis` until terminal evidence; unknown-duration
  leases contribute no release event.
- Legacy default planning does not re-check a booking's own pre-start hold
  interval against earlier execution windows; the opt-in `RespectHoldIntervals`
  extension does (below).
- Backfill may schedule into earlier gaps before commitments; it is a
  deterministic greedy heuristic with no optimality or makespan guarantee.
- In `PlanWindows`, gate/feasibility are evaluated on the current snapshot at
  `now` (with hypothetical empty-card capacity for the precheck) and the margin
  is applied to the current measured reading; fresh telemetry at future start
  is not predicted.

**Proof sketch.** The timeline base derives from effective card capacity minus
margin, adds live lease/commitment end events, and subtracts active
commitments; `leaseWindow` conservatively returns an unbounded end for active
leases without a hard end or unknown-duration live leases, and in opt-in
`StrictHardEnd` mode always treats active leases as unbounded for projection
until terminal evidence. `earliest` searches only intervals where slices/memory
fit and returns the earliest feasible start; commitments are added from
`HoldStartMillis` after each accepted booking. By construction, planned/committed
windows do not overlap live commitments or capacity on the same card/device.
The greedy order can miss a globally better packing; this is documented and not
claimed as optimal.

**Known planning limit (legacy default; recorded in
`experiments/reservation-ablation`).** A later booking's own pre-start hold
interval `[hold_start, start)` is computed after its execution window is
selected and is not re-checked for disjointness against earlier bookings'
execution windows. This legacy hold-interval boundary is retained: only the
opt-in `RespectHoldIntervals` path validates the full hold/execution interval,
and the commit-clock/activation refinements do not change legacy C5 planning
semantics. A planned window is therefore an estimate until hold
acquisition; the controller/runtime rejects or replans a hold that conflicts
with live occupancy. The deterministic ablation asserts execution-window
capacity/overlap invariants and records this hold-interval case as an explicit
boundary rather than a proved property.

**Opt-in hold-safe and strict-hard-end extension (ADR 0020).** With
`WindowOptions.RespectHoldIntervals=true` (also `reservation.Options` and
controller `-hold-safe-planning`), candidate selection validates the full
`[max(now,start-holdBefore), start+duration)` interval for slices, memory, and
exact device/partition against live leases, commitments, and earlier bookings;
`experiments/hold-safe` measures whether this removes the pre-start conflicts
and at what wait/completion cost. With `StrictHardEnd=true` (also
`-strict-hard-end`), active leases are not projected free at `HardEndMillis`
without terminal evidence; controller activation rejects windows already at/
past scheduledEnd/hardEnd and active hard-end stops the Pod while waiting for
unprepare/terminal evidence. Legacy defaults keep the old projection. Both
extensions are opt-in and do not change frozen default results; `hard_end` is
a requested bound, not an observed release event until terminal evidence.
Bounded v5 `hold_interval_planning` and refinement-v2 strict-hard-end/hold-safe
contract/control traces record the opt-in and legacy behavior; they are finite
planning-rule profiles, not a multi-request scheduler or optimality claim.

### Strict-enforcement integration (ADR 0021)

The [ADR 0021](../adr/0021-strict-enforcement-production-integration.md)
refinements are implemented as opt-in production behavior and covered by
package tests plus local deterministic evidence: durable sticky
terminal-evidence policy and evidence lifetime lower bounds; reconciled
`ErrOutcomeUnknown` backend outcomes; activation-window rejection and
two-phase terminal-evidence validation with file-backed snapshot persistence;
declared-freshness checks in preemption fast paths; the measured-slice channel
above; strict flags in `serve-etcd`; evidence-aware DRA driver/lease-controller
paths; and reservation-controller rejection/replan handling. Evidence pages:
[lease-identity](../../evidence/lease-identity.md),
[slice-accounting](../../evidence/slice-accounting.md),
[strict-hard-end](../../evidence/strict-hard-end.md),
[controller-progress](../../evidence/controller-progress.md), and
[contract-model-v3](../../evidence/contract-model-v3.md). These remain bounded
local checks and opt-in flags; legacy defaults and all owner-gated boundaries
are unchanged, and machine-checked proof limits in §5 still apply.

### Local closure refinements (ADR 0022)

The [ADR 0022](../adr/0022-local-ha-provider-profile-and-experiment-closure.md)
local closure extends the evidence surface without changing C1–C5 or legacy
defaults: [slice-accounting-e2e](../../evidence/slice-accounting-e2e.md)
carries the measured-slice channel through telemetry/protocol/extender and
admission commit; [controller-loop](../../evidence/controller-loop.md) drives
the real reservation-controller reconcile loop with fake clients and covers
PodStartTimeout, crash adoption, active cancel/unprepare, and strict hard end;
[provider-profile-cdi](../../evidence/provider-profile-cdi.md) ties offline
provider/MIG profiles to ResourceSlice-style attributes and synthetic CDI
identities. All remain synthetic/local evidence and not machine-checked proofs.

### Contract refinement and atomic enforcement (ADR 0023)

[ADR 0023](../adr/0023-contract-refinement-and-atomic-enforcement.md) fixes
audit counterexamples without changing legacy defaults: declared and measured
overlay clocks are separate in `EffectiveCard`; restore rejects duplicate live
allocation/claim/device/partition identities; activation revalidation runs in
`Store.ActivateWithCheck` under the writer lock and rechecks device binding;
DRA stale claims keep blocking their device until release; strict policy
persists on enable; replay evidence must match the persisted record; pending
exact-device reclaim protection is structural; and `Gate.Disabled` cannot be
combined with strict freshness/activation/window/slice options. The
[proof-obligation ledger](proof-obligations.md) maps assumptions and C1–C5
obligations to code, tests, bounded
[contract-model-v4](../../evidence/contract-model-v4.md), and concrete
[contract-refinement](../../evidence/contract-refinement.md) traces. Frozen
v2/v3 models remain historical evidence and are not rewritten.

### Contract closure v5 and full-chain evidence (ADR 0024)

[ADR 0024](../adr/0024-contract-closure-v5-and-full-chain-evidence.md) records
the closure audit fixes without changing legacy defaults: reservation-controller
pre-activation reset waits for Pod disappearance and `DeleteClaim` refuses an
allocated claim; `lease-controller -require-terminal-evidence` requires an
explicit `-device-release-observer=pod-only`; Helm rejects inconsistent
admission/leaseController strict-evidence combinations and non-`pod-only`
observers; admission handler comments match the opt-in measured-slice channel.
New local evidence: [contract-model-v5](../../evidence/contract-model-v5.md)
(4 models/14 rows: 4 contract arms zero violations; 10 negative controls
detected), [contract-refinement-v2](../../evidence/contract-refinement-v2.md)
(10 rows: 6 contract, 4 legacy controls), and
[contract-closure-matrix](../../evidence/contract-closure-matrix.md) (4
scenarios × 3 seeds = 66 stage rows all pass across `PlanWindows`, admission
HTTP, file journal, synthetic DRA, and two-phase eviction). The stable synthesis
is [contribution-and-closure.md](contribution-and-closure.md). These remain
bounded/local checks; frozen v2/v3/v4/refinement-v1 artifacts are unchanged,
and no machine-proof, real-cluster/GPU/HA, or security-certification claim is
added.

### Contract v6 refinements: commit clock, strict slices, reset identity, and two-phase local flow

These refinements are additive; frozen v1–v5 model artifacts and refinement
v1–v3 artifacts remain unchanged historical evidence.

- **Commit-time activation clock (O1.6).** `pkg/lease.TransitionOptions.Now`
  and `Store.ActivateWithCheckAt` sample one commit clock inside the writer lock
  after replay handling; that same value drives `ActivationCheckAt`,
  freshness/window checks, clock validation, and activation timestamps.
  Admission `/activate` wires its clock to that API, so waiting on the lock
  cannot reuse an expired request-entry sample or cross scheduled/hard end;
  idempotent replay returns before sampling the clock or running the check.
  Evidence: `pkg/lease/activation_commit_clock_test.go`,
  `pkg/admission/activation_commit_clock_test.go`, model v6
  `activation_commit_clock`, and refinement-v4 freshness/window/replay rows.
- **Strict measured-slice activation (O1.7).** With opt-in
  `RequireSliceAccounting`, unknown measured slice occupancy and negative or
  out-of-range values fail closed at gate/activation checks while the legacy
  gate ignores the optional measured-slice fields. Evidence: model v6
  `activation_slice_accounting` and refinement-v4 strict-slice rows.
- **Reset identity safety (O3.4/O3.5).** After a crash between Pod creation and
  Pod UID persistence, or same-name Pod reuse with a new UID, reset waits for
  Pod disappearance and fails closed when the persisted UID is absent or
  mismatched; it never deletes a Pod by name, never deletes an allocated claim,
  and keeps the request/booking/pending lease intact. Evidence: model v6
  `reservation_reset_identity`, controller runtime/reset fault tests, and the
  local controller flow boundary.
- **Two-phase execution path (O4.3).** The eviction/release execution path must
  submit intent, keep occupancy held, observe PodGone and DeviceReleased (in
  either order), persist the terminal transition, and only then return capacity
  or allow rebinding. Evidence is at the **library plus local flow adapter**
  boundary; there is no deployed two-phase controller, real eviction hook, or
  cluster claim. C4 remains conditional liveness, C5 retains its legacy
  hold-interval boundary, the proof-obligation ledger's A3 evidence-honesty
  assumption is unchanged, and none of these are machine-checked proofs.

### Kubernetes deletion UID preconditions (O3.6)

These refinements are additive; frozen v1–v6 model artifacts remain unchanged.

- **Pod and ResourceClaim deletion (O3.6).** Destructive deletes on the
  reservation-controller runtime (`ClaimRuntime.StopPod`,
  `ClaimRuntime.DeleteClaim`, `ClaimRuntime.CancelHold`) must use the
  non-empty observed/persisted UID as `DeleteOptions.Preconditions.UID`; an
  empty or mismatched UID fails closed without a delete call, a same-name
  replacement with a new UID produces a conflict that fails closed and leaves
  the replacement alive, and no delete path falls back to delete-by-name.
- **Preallocation cleanup (O3.6).** `claim.Preallocator` cleanup after a failed
  bind must delete only the claim it created, using the UID returned by Create
  as `DeleteOptions.Preconditions.UID`; an empty create UID fails closed and a
  same-name replacement conflicts and survives.
- Evidence: bounded model
  [contract-model-v7](../../evidence/contract-model-v7.md)
  (`pod_delete_precondition`, `claim_delete_precondition`,
  `claim_cleanup_precondition`; 3 contract arms zero violations, 18 mutants
  detected) and local fake-client tests in the reservation-controller and
  claim packages. This is a **library/local fake-client contract**: it assumes
  the API server or local fake client enforces `DeleteOptions.Preconditions.UID`
  atomically at delete time. It does not claim real API server, kubelet, or
  cluster validation; C3, A3, C4, C5 boundaries and the non-machine-proof
  statement remain unchanged.

### Fairness boundary (not part of C1–C5)

`pkg/ledger` computes cumulative allocation deficit and deviation over
count-based or active-memory occupancy metrics; it is an opt-in mechanism, not
wired into the default scheduling path. The `ledger-wiring` experiment did not
support its fairness hypothesis (tight-load active-occupancy deviation was
worse than FIFO: 10.714 pp vs 5.681 pp). This contract therefore makes **no**
duration-aware GPU-time accounting or fairness improvement claim; duration
accounting remains a separate mechanism (`docs/comparisons/related-work.md`).

## 5. Failure modes and explicit non-claims

- **Bounded noise:** If \(|R_c - R_c^\star| \le \varepsilon\), the gate is safe
  for cards with \(R_c^\star \ge m_p + \mu + \varepsilon\) only under the
  assumed bound; margin \(\mu\) trades false rejects for false admits. The
  measured-noise experiment quantifies this on one synthetic distribution; it
  is not real-telemetry validation.
- **Forged/colluding channels:** a privileged node or colluding sources can
  pass `Gate`; `pkg/trust` is opt-in and not called by default.
- **Declared fallback:** without an allocator-supplied declared view,
  \(D_c=R_c\), \(u_c=0\); gap/feasibility and the opt-in declared-freshness
  check are vacuous/disabled unless declared data is actually present.
- **Future windows:** current freshness does not predict telemetry at future
  start; reservation planning is an estimate until hold creation and later
  activation checks.
- **External systems:** no claim about real kubelet/DRA device isolation, MIG,
  NVIDIA CDI, real GPU failure/OOM, multi-node networking, HA leader election,
  or upstream scheduling performance.
- **Formal verification:** properties above are proof sketches plus deterministic
  executable checks/tests; no Coq/Lean/TLA+ machine-checked proof is claimed.

## 6. Executable checks and mapping

| Property | Implementation surface | Existing/new checks |
|---|---|---|
| C1 gate/feasibility safety, freshness, monotonicity | `pkg/reconcile`, `pkg/feasibility`, `pkg/placement`, `pkg/admission` | `pkg/reconcile/*_test.go`, `pkg/feasibility/feasibility_test.go`, `pkg/placement/planner_test.go`, admission commit tests |
| C2 non-reinterpretation / exact binding | `pkg/lease`, `pkg/admission`, `pkg/dra`, `plugins/kube-scheduler/claim`, `plugins/dra-driver/internal/driver` | lease restore/idempotency tests, device conflict tests, driver lease contract tests |
| C3 terminal/conservation/unprepare | `pkg/lease`, `pkg/execute`, `pkg/preempt/lifecycle.go`, `plugins/kube-scheduler/cmd/reservation-controller/lifecycle.go`, driver recovery/state | `pkg/preempt/lifecycle_test.go`, reservation-controller runtime tests, driver quarantine tests |
| C4 conditional liveness/timeout | reservation controller, admission reclaim loop, leaseagent | reservation-controller timeout/cancel/recovery tests; local flow |
| C5 windows/backfill | `pkg/placement/window.go`, `pkg/reservation` | `window_invariants_test.go`, `window_test.go`, `reservation/*_test.go` |
| Abstract bounded model | `experiments/contract-model` | exhaustive bounded state exploration + invariant counters: contract arm 0 violations across 18,792 states / 254,352 transitions; constructed mutants detect 2,208 unsafe admits, 360 duplicate-or-resurrected-capacity, 54,000 premature releases (`evidence/contract-model.md`) |
| Refined bounded model v2 | `experiments/contract-model-v2` | safety_gate/window/evidence/recovery/device + progress_queue: 6 contract arms 0 violations (1,322 states/24,168 transitions), 13 mutants detected; bounded abstraction, not production model-checking (`evidence/contract-model-v2.md`) |
| Opt-in strict lifecycle/planning | `pkg/lease/evidence.go`, `pkg/execute/evidence_test.go`, `pkg/preempt/two_phase.go`, `pkg/placement/window_optin_test.go`, `pkg/admission/fresh_activation_test.go`, `pkg/lease/activation_commit_clock_test.go`, `pkg/admission/activation_commit_clock_test.go` | terminal evidence rejection + two-phase eviction, activation revalidation/commit-clock freshness/window, replay skipping clock/check, hold-safe/hard-end opt-ins, strict freshness config tests; legacy parity tests keep defaults unchanged |
| End-to-end measured-slice chain | telemetry/protocol/extender/admission, `experiments/slice-accounting-e2e` | 36-row deterministic matrix; accounted 18/18 pass, legacy 2 unsafe negative-control rows; synthetic single card (`evidence/slice-accounting-e2e.md`) |
| Real controller loop / strict hard end | `plugins/kube-scheduler/cmd/reservation-controller` with fake clients, `experiments/controller-loop` | 27-row deterministic matrix; 15/15 contract terminal, 12/12 negative/legacy nonterminal, zero safety violations (`evidence/controller-loop.md`) |
| Audit-gap bounded model v4 | `experiments/contract-model-v4` | 16 models/62 rows: 16 contract arms zero violations; 45 mutants + 1 legacy control detected; covers dual-clock, restore, activation, DRA stale blocker, replay, reclaim, config, snapshot, etcd fencing, fair progress (`evidence/contract-model-v4.md`) |
| Concrete refinement traces | `experiments/contract-refinement` | 10 exported-API traces all match abstract labels; temp journal/loopback HTTP/in-memory DRA (`evidence/contract-refinement.md`) |
| Interleaving/durability bounded model v5 | `experiments/contract-model-v5` | 4 models/14 rows: 4 contract arms zero violations; 10 negative controls detected (activation interleaving, two-phase crash durability, commit-uncertain retry, hold-interval planning); bounded, not a machine proof (`evidence/contract-model-v5.md`) |
| Commit-clock/slice/reset bounded model v6 | `experiments/contract-model-v6` | 3 models/14 rows: 3 contract arms zero violations; 11 negative controls detected (10 constructed mutants + 1 legacy slice control) covering activation commit clock/freshness/window, strict measured-slice unknown/negative/shortfall, and reset Pod-UID/allocated-claim/request-drop identity (`evidence/contract-model-v6.md`) |
| Deletion UID-precondition bounded model v7 | `experiments/contract-model-v7` | 3 models/21 rows: 3 contract arms zero violations; 18 constructed mutants detected (6 per model) covering Pod/ResourceClaim delete and preallocated-claim cleanup UID-precondition TOCTOU (`evidence/contract-model-v7.md`) |
| Concrete refinement v2 | `experiments/contract-refinement-v2` | 10 rows: 6 contract traces match labels, 4 legacy negative controls detected (strict hard end, hold-safe planning, two-phase eviction, DRA stale release, slice accounting, strict evidence) (`evidence/contract-refinement-v2.md`) |
| Concrete refinement v4 | `experiments/contract-refinement-v4` | 9 rows: 5 contract rows match labels (`refinement_match=1`, `oracle_violation=0`, `pass`), 4 legacy/entry-clock negative controls detected, covering commit-time freshness/window, strict slice unknown/negative, and activation replay idempotency (`evidence/contract-refinement-v4.md`) |
| Local full-chain closure matrix | `experiments/contract-closure-matrix` | 4 scenarios × 3 seeds = 66 stage rows all pass: plan → admission HTTP → strict evidence → reopen, stale activation replan, strict hard-end restart, DRA stale generation + eviction ordering (`evidence/contract-closure-matrix.md`) |
| Controller + real admission HTTP/journal restart | reservation-controller, `experiments/controller-admission-restart` | 15 rows all completed; restart lease preservation, strict activation rejection/replan, strict evidence completion (`evidence/controller-admission-restart.md`) |

## 7. Related-work delta

See [related-work.md](../comparisons/related-work.md). In one line: the problem
of declared/measured or committed/mutable accounting gaps is already recognized
(No Capacity Resurrection defines allocation non-reinterpretation and
information-loss monotonicity; adjacent work addresses duration-aware GPU-time
accounting and Kueue admission ordering). This work's defensible claim is the
explicit **binding-time gate + immutable allocation/lease terminal contract +
reservation-window reference implementation**, with local deterministic
evidence and explicit proof-sketch limits. It does not claim to be first to
identify the gap or to outperform upstream schedulers.
