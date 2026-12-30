# Active contract bounded model

> Status: pre-registered model specification; last updated: 2026-12-30.
>
> This is a bounded abstract check over four synthetic transition systems. It
> is **not** model checking of production code, **not** a machine-checked proof,
> and **not** evidence about real GPUs, kubelet, drivers, journals, or clusters.
> Only cite it as evidence after the active production rules it abstracts land
> and the active evidence boundary links it. Even then it remains a finite local
> check, not a proof.

## Question

Under explicit finite bounds and fail-closed search caps, do the four active
contract models keep every `contract` arm at zero violations while every
constructed negative-control arm reaches its exact designated counters?

The models abstract the active C1-C3 rules in
[`docs/scope.md`](../../docs/scope.md) and
[`docs/architecture/formal-contract.md`](../../docs/architecture/formal-contract.md),
plus the closed-loop rules in
[`docs/adr/0028-closed-loop-evidence-and-recovery.md`](../../docs/adr/0028-closed-loop-evidence-and-recovery.md).
Frozen v2/v3 experiments and historical bounded-model artifacts are unchanged.

## Hypotheses

- **H1 (contract safety).** Each `contract` arm has zero violations, every
  counter at zero, and `verdict=pass`.
- **H2 (negative controls).** Every constructed mutant arm reaches its exact
  expected set of nonzero detail counters plus its model main counter, with no
  extra nonzero counters and `verdict=violation_detected`.
- **H3 (reproducibility).** Two independent runs produce byte-identical CSV;
  the checked-in CSV, repeat CSV, and summary match deterministic SHA-256 pins.

## Bounds and search

All arms start from one fixed initial state and run deterministic breadth-first
exploration. There are no random seeds, sampled inputs, wall-clock inputs, or
external services. A bound failure aborts the run instead of truncating the
state space.

| Guard | Pre-registered value |
|---|---|
| Reachable states | 200,000 |
| Applied transitions | 4,000,000 |
| Search depth | 48 |

Unit tests also run the full grid under smaller test bounds (20,000 states,
100,000 transitions, depth 24) and compare the result to the checked-in CSV. A
separate test drives each guard to prove that it fails closed.

## Models

### `gate_admission` (C1)

One card, one request, clock ticks `Now ∈ {1,2,3}` representing 1,000 ms ticks.
Card capacity is 2 slices and 2,048 MiB. The request is 1 slice and 1,536 MiB.
The gate margin is 128 MiB, the measured maximum age is one tick, and fresh
samples are within a 128 MiB measurement error class of true free memory.

State is `(Now, snapshot, admitted)`. A snapshot records true free memory,
measured free memory, measured timestamp, stale flag, declared free memory,
declared free slices, and explicit declared provenance. Snapshots come from
these profiles:

| Profile | True free MiB | Measured free MiB | Declared free MiB | Declared free slices | Declared known | Fresh sample allowed |
|---|---:|---:|---:|---:|---|---|
| safe | 1792 | 1664 | 2048 | 2 | yes | yes |
| measurement-error-bounded | 1536 | 1664 | 2048 | 2 | yes | yes |
| abundant | 2048 | 2048 | 2048 | 2 | yes | yes |
| measured-short | 1536 | 1536 | 2048 | 2 | yes | yes |
| declared-memory-short | 1536 | 1664 | 1024 | 2 | yes | yes |
| declared-slice-short | 1536 | 1664 | 2048 | 0 | yes | yes |
| true-short | 1024 | 1152 | 2048 | 2 | yes | yes |
| declared-unknown | 1536 | 1664 | 0 | 0 | no | yes |
| stale-low | 1024 | 1664 | 2048 | 2 | yes | no |

The `measurement-error-bounded` profile sits at the exact 128 MiB error bound:
the fresh measured sample over-reports true free by 128 MiB, and the 128 MiB
margin leaves true free exactly at the request. Within the bounded error class,
an accepted fresh sample therefore implies true free memory is at least the
request. Production cannot observe true free memory, so `gate_true_shortfall`
is an **assumption check**, not a production runtime metric: an ignorant writer
can report only measured, declared, and feasibility facts, while the model uses
true free only to expose a hypothetical shortfall when a rule is disabled.

The `declared-unknown` profile has no explicit declared-free observation or
declared timestamp. The contract feasibility predicate rejects it as declared
unavailable. ADR 0028 rule 5 forbids the legacy measured-to-declared fallback
on the strict closed loop; `mutant_declared_fallback` re-enables that fallback
and is diagnosed by `gate_declared_unavailable`.

Measured timestamp modes are fresh at `Now`, stale-flag at `Now`, old at
`Now-2` (zero below the clock floor), future at `Now+1`, and missing (`0`).
`stale-low` omits fresh and future modes because a stale sample is outside the
fresh measurement-error bound.

Actions are `SnapshotUpdate`, `AdvanceClock` while `Now < 3`, and `Admit`. The
`Admit` action has a normal path and a score-override path. The strict gate
requires a non-stale measured sample with `0 < measuredAt <= Now`,
`Now - measuredAt <= 1`, and `measuredFree - 128 >= 1536`. Feasibility checks
explicit declared provenance and declared free slices and memory against the
request. Contract admission requires gate and feasibility; a score never
changes eligibility. Terminal admitted states have no outgoing transition.

### `identity_recovery` (C2)

Two lease slots with phases `empty`, `pending`, `active`, and `terminal`. Each
non-empty lease carries a Pod, claim, and device identity tuple. Two tuples are
available, `(pod 1, claim 1, device 1)` and `(pod 2, claim 2, device 2)`, and
the tuple is assigned once at reservation. The terminal phase abstracts the
terminal outcomes; `evidence_binding` owns outcome and evidence distinctions.
Card capacity is two occupancy units and each live slot commits one unit.

State is `(slots, durable journal copy, snapshot free, crashed)`. `snapshot
free` is the reported effective free capacity in `0..2`. The journal copy holds
slot phase and identity. Actions are `Reserve`, `Activate`, `Finish`, `Persist`,
`SnapshotUpdate`, `Crash`, `Restore`, and `Replay`.

Contract rules:

- `Reserve` rejects an identity tuple already held by another live slot.
- `Activate` moves `pending` to `active`; `Finish` moves a live slot to
  `terminal`. A terminal slot has no phase transition.
- `SnapshotUpdate` bounds reported free capacity by `2 - live slots`, so a
  snapshot cannot make committed live capacity appear free.
- `Replay` with the matching identity is idempotent; a different identity is
  rejected and cannot rewrite a live lease.
- `Crash` freezes normal transitions. `Restore` replaces live slots from the
  durable copy and clamps reported free capacity. A durable terminal slot stays
  terminal.

### `evidence_binding` (C3)

One lease and clock ticks `Now ∈ {1,2,3}`. Lease phases are `empty`, `pending`,
`active`, `released`, `expired`, and `failed`. A lease records Pod UID (`0`
unbound or `1` bound), Pod-bound time, device identity (`1` or `2` selected at
creation), and activation time. State also records the durable lease copy,
crash flag, capacity-returned flag, and one evidence record with completeness
flags, target Pod and device identity, observed and recorded timestamps, and
observer authorization.

Actions are `CreatePending`, `BindPod`, `Activate`, `AdvanceClock`,
`ObserveEvidence`, `Terminalize`, `TimerReclaim`, `ReturnCapacity`, `Persist`,
`Crash`, and `Restore`.

- `BindPod` is write-once on pending leases and records `PodBoundAt`.
- `Activate` records `ActivationAt`. Contract activation requires a bound Pod
  UID.
- `AdvanceClock` is available while the lease is empty or live.
- `TimerReclaim` expires an unbound pending lease in the contract arm. It
  rejects a bound pending lease and an active lease.
- `ObserveEvidence` is allowed on a live lease while no evidence is recorded,
  when the lease is active or a bound pending lease. Candidate records cover valid evidence, incomplete
  evidence, wrong Pod identity, wrong device identity, unauthorized observer,
  timestamp before bind or activation, future timestamp, and zero timestamp.
- `Terminalize` targets `released`, `expired`, or `failed`. An unbound pending
  lease terminalizes without evidence. An active or bound pending lease
  requires complete evidence with matching target Pod and device identity, an
  authorized observer, nonzero observed time no earlier than the bind or
  activation time, no later than the transition clock, and no later than the
  recording clock.
- A terminal lease rejects Bind, Activate, ObserveEvidence, Terminalize, and
  TimerReclaim. Terminalization clears evidence and timing fields while
  retaining Pod and device identity.
- `ReturnCapacity` applies to a terminal lease and sets the returned flag once.
- `Persist` copies the lease record to durable state. `Crash` freezes normal
  transitions. `Restore` replaces the live lease from durable state, clears
  evidence, and leaves a terminal lease terminal.

### `closed_loop` (C1-C3 closed-loop refinement)

One card (2 slices, 2,048 MiB), one request (1 slice, 1,536 MiB), a 128 MiB
margin, one tick (1,000 ms) of sample and evidence freshness, and clock ticks
`Now ∈ {1,2,3}`. The state is the tuple `(Now, phase, pod_bound_at,
activation_at, pod_gone_at, device_released_at, annotation, observer_tracked,
card_sampled_at, scheduled, capacity_returned)`. Phase is `empty`, `pending`,
`active`, or `released`; annotation is `none`, `matching`, `conflicting`, or
`lost`; timestamps are unset (`0`) or one of ticks `1..3`. The finite state
space is bounded by those discrete values and the shared search guards; there
is one lease slot, one Pod, and one card.

Actions are `AdvanceClock`, `RefreshSnapshot`, `Reserve`, `Bind`, `Activate`,
`Annotate`, `LoseAnnotation`, `ConflictAnnotation`, `ObservePodGone`,
`ObserveDeviceRelease`, `ObserverRestart`, `ObserverDiscover`,
`SubmitEvidence` (ordered, missing ordered fields, or future), `ReturnCapacity`,
`SchedulerFilter` (strict path or legacy path), and `SchedulerPreempt`.

Contract rules:

- Controller transitions: `Reserve` requires a fresh card snapshot; `Bind`
  records the Pod UID; `Activate` revalidates snapshot freshness at the commit
  clock. Reserving at tick 1, advancing the clock to tick 3, and activating
  without a snapshot refresh is rejected; `RefreshSnapshot` makes the same
  pending lease activatable. The fixed card satisfies the gate margin and
  declared feasibility whenever the snapshot is fresh; `gate_admission` owns
  the detailed gate predicates. The lease-gate controller annotation is a
  consistency hint: admission state remains the identity authority.
- Observer discovery and restart: `ObserverDiscover` hydrates live bound work
  from admission state keyed by lease identity, so a lost or missing Pod
  annotation does not hide a lease. A conflicting annotation blocks terminal
  evidence. `ObserverRestart` clears local tracking and forces rediscovery.
- Terminal evidence: `SubmitEvidence` requires both release facts and ordered,
  fresh evidence. `pod_gone_at` is nonzero and at least the later of
  `pod_bound_at` and `activation_at`; `device_released_at` is nonzero and at
  least `pod_gone_at`; neither timestamp is later than the transition clock;
  and `transition_now - device_released_at <= 1` tick. Missing ordered fields,
  evidence observed before bind or activation, release before Pod-gone, future
  timestamps, and stale evidence are rejected. Terminalization clears timing
  fields and identity-bound tracking.
- Scheduler paths: both the strict and legacy filter paths require a matching
  live lease bound to the Pod UID before the Pod is scheduled; GPU preemption
  under strict mode fails closed. A Pod with no matching live lease is
  rejected on every path.
- Capacity: `ReturnCapacity` applies only after terminalization and sets the
  returned flag once; a live lease never returns capacity and a terminal lease
  never returns capacity twice.

## Arms

Every model has a `contract` arm. Each mutant toggles one explicit rule and is
a constructed negative control, not an alternate design. Expected detail
counters are exact: the CSV must have zero in every other detail counter.

| Model | Arm | Disabled or altered rule | Expected nonzero detail counters |
|---|---|---|---|
| `gate_admission` | `contract` | none | all zero |
| `gate_admission` | `mutant_ignore_freshness` | measured freshness check | `gate_stale_measured`, `gate_future_measured`, `gate_missing_measured`, `gate_true_shortfall` |
| `gate_admission` | `mutant_ignore_margin` | measured margin check | `gate_margin_shortfall`, `gate_true_shortfall` |
| `gate_admission` | `mutant_ignore_feasibility` | declared feasibility check | `gate_feasibility_shortfall`, `gate_declared_unavailable` |
| `gate_admission` | `mutant_score_override` | score path may override gate and feasibility | `gate_score_override`, `gate_stale_measured`, `gate_future_measured`, `gate_missing_measured`, `gate_margin_shortfall`, `gate_feasibility_shortfall`, `gate_declared_unavailable`, `gate_true_shortfall` |
| `gate_admission` | `mutant_disable_gate` | entire gate disabled, feasibility kept | `gate_disabled_override`, `gate_stale_measured`, `gate_future_measured`, `gate_missing_measured`, `gate_margin_shortfall`, `gate_true_shortfall` |
| `gate_admission` | `mutant_declared_fallback` | explicit declared provenance required; measured-to-declared fallback forbidden | `gate_declared_unavailable` |
| `identity_recovery` | `contract` | none | all zero |
| `identity_recovery` | `mutant_identity_reinterpretation` | immutable identity on replay | `identity_reinterpretation` |
| `identity_recovery` | `mutant_terminal_resurrection` | terminal absorption on restore | `identity_terminal_resurrection` |
| `identity_recovery` | `mutant_snapshot_free_live_capacity` | snapshot bound against live commitments | `identity_snapshot_free_live_capacity` |
| `identity_recovery` | `mutant_duplicate_live_occupancy` | live duplicate identity rejection on reserve | `identity_duplicate_live_occupancy` |
| `evidence_binding` | `contract` | none | all zero |
| `evidence_binding` | `mutant_timer_reclaim_active` | active lease timer-reclaim prohibition | `evidence_timer_reclaimed_active` |
| `evidence_binding` | `mutant_timer_reclaim_bound_pending` | bound pending timer-reclaim prohibition | `evidence_timer_reclaimed_bound_pending` |
| `evidence_binding` | `mutant_unbound_active` | bound Pod UID requirement on activation | `evidence_unbound_active` |
| `evidence_binding` | `mutant_incomplete_evidence` | complete evidence requirement | `evidence_missing`, `evidence_incomplete` |
| `evidence_binding` | `mutant_wrong_identity_evidence` | evidence target identity match | `evidence_wrong_identity` |
| `evidence_binding` | `mutant_unauthorized_observer` | observer authorization check | `evidence_unauthorized_observer` |
| `evidence_binding` | `mutant_invalid_evidence_timestamp` | evidence timestamp lower and upper bounds | `evidence_invalid_timestamp` |
| `evidence_binding` | `mutant_double_capacity_return` | capacity returned once | `evidence_double_capacity_return` |
| `evidence_binding` | `mutant_evidence_terminal_resurrection` | terminal absorption on restore | `evidence_terminal_resurrection` |
| `closed_loop` | `contract` | none | all zero |
| `closed_loop` | `mutant_observer_annotations_only` | observer hydration from admission state on restart and annotation loss | `closed_loop_observer_annotation_loss` |
| `closed_loop` | `mutant_annotation_conflict_ignored` | conflicting annotation blocks evidence | `closed_loop_annotation_conflict_accepted` |
| `closed_loop` | `mutant_evidence_ordering` | ordered nonzero evidence timestamps against bind and activation | `closed_loop_evidence_ordering` |
| `closed_loop` | `mutant_evidence_freshness` | evidence freshness age and transition-clock upper bound | `closed_loop_evidence_freshness` |
| `closed_loop` | `mutant_strict_path_bypass` | every GPU filter and prioritize path requires a matching live lease | `closed_loop_strict_path_bypass` |
| `closed_loop` | `mutant_preempt_bypass` | strict GPU preemption fails closed | `closed_loop_preempt_bypass` |
| `closed_loop` | `mutant_double_capacity_return` | capacity returned once | `closed_loop_capacity_double_return` |
| `closed_loop` | `mutant_capacity_early_return` | capacity returned only after terminalization | `closed_loop_capacity_early_return` |

The grid has 31 rows: four contract arms and twenty-seven mutants. Required
coverage includes freshness, margin, score override, declared-unknown fallback,
identity reinterpretation, terminal resurrection, timer reclaim of active and
bound pending leases, incomplete and wrong-identity evidence, unauthorized
observer, unbound active, double capacity return, observer restart and
annotation loss, conflicting annotations, evidence ordering and freshness,
strict-path and preemption bypass, and early capacity return.

## Counters and invariants

Counters count explored applied transition edges. `total_violations` is the sum
of the four main counters. Detail counters describe subsets of a main counter
and are not added again.

| Model | Main counter | Definition |
|---|---|---|
| `gate_admission` | `gate_unsafe_admit` | an `Admit` edge applies while the strict gate or feasibility predicate rejects the snapshot, or any admit applies with the gate disabled |
| `identity_recovery` | `identity_violation` | an edge reinterprets identity, creates duplicate live occupancy, frees live capacity through a snapshot, or resurrects a terminal slot |
| `evidence_binding` | `evidence_violation` | an edge activates an unbound lease, timer-reclaims a forbidden lease, terminalizes without valid evidence, returns capacity twice, or resurrects a terminal lease |
| `closed_loop` | `closed_loop_violation` | an edge depends on annotations for observer discovery, accepts evidence despite a conflicting annotation, accepts unordered or stale evidence, bypasses strict scheduling paths or preemption, or returns capacity early or twice |

| Detail counter | Definition |
|---|---|
| `gate_stale_measured` | unsafe admit has a stale flag or measured age above the maximum |
| `gate_future_measured` | unsafe admit has `measuredAt > Now` |
| `gate_missing_measured` | unsafe admit has `measuredAt <= 0` |
| `gate_margin_shortfall` | unsafe admit has `measuredFree - margin < request` |
| `gate_feasibility_shortfall` | unsafe admit fails declared slice or memory feasibility on a declared-known snapshot |
| `gate_true_shortfall` | unsafe admit has true free memory below the request; an assumption check, because production cannot observe true free memory |
| `gate_disabled_override` | admit applies in the disabled gate arm |
| `gate_score_override` | score-override path admits a snapshot rejected by the strict predicate |
| `gate_declared_unavailable` | unsafe admit accepts a snapshot whose declared-free provenance is unknown |
| `identity_reinterpretation` | replay changes a live identity tuple |
| `identity_duplicate_live_occupancy` | reserve creates a duplicate identity among live slots |
| `identity_snapshot_free_live_capacity` | snapshot update requests more free capacity than capacity minus live commitments |
| `identity_terminal_resurrection` | restore moves a terminal slot to active |
| `evidence_unbound_active` | activation occurs with Pod UID `0` |
| `evidence_timer_reclaimed_active` | timer reclaim expires an active lease |
| `evidence_timer_reclaimed_bound_pending` | timer reclaim expires a bound pending lease |
| `evidence_missing` | active or bound terminalization is accepted with no evidence |
| `evidence_incomplete` | terminalization is accepted with `PodGone` or `DeviceReleased` false |
| `evidence_wrong_identity` | accepted evidence targets a different Pod or device identity |
| `evidence_unauthorized_observer` | accepted evidence comes from an unauthorized observer |
| `evidence_invalid_timestamp` | accepted evidence timestamp is zero, precedes bind or activation, is future, or postdates its recording clock |
| `evidence_double_capacity_return` | terminal lease returns capacity after it was already returned |
| `evidence_terminal_resurrection` | restore moves a terminal lease to active |
| `closed_loop_observer_annotation_loss` | observer discovery or restart depends on the Pod annotation and loses a live bound lease |
| `closed_loop_annotation_conflict_accepted` | terminal evidence is accepted while the Pod annotation conflicts with admission lease identity |
| `closed_loop_evidence_ordering` | terminal evidence is accepted with missing ordered fields, Pod-gone before bind or activation, release before Pod-gone, or timestamps after the transition clock |
| `closed_loop_evidence_freshness` | terminal evidence is accepted with a future timestamp or release age above the maximum |
| `closed_loop_strict_path_bypass` | a GPU scheduling path admits a Pod without a matching live lease |
| `closed_loop_preempt_bypass` | strict GPU preemption plans instead of failing closed |
| `closed_loop_capacity_double_return` | a terminal lease returns capacity after it was already returned |
| `closed_loop_capacity_early_return` | a live lease returns capacity before terminalization |

## Criteria

- Each `contract` arm has `total_violations = 0`, every main and detail counter
  at zero, and `verdict=pass`.
- Each mutant arm has exactly one nonzero main counter (its model's), every
  expected detail counter positive, every other detail counter zero, and
  `verdict=violation_detected`. The CLI validates this exact set before writing
  artifacts, and the contract refinement test re-checks it from the CSV.
- The CLI validates criteria before writing artifacts. A cap failure, contract
  failure, extra nonzero counter, or missed mutant exits nonzero.
- Two independent runs must produce byte-identical CSV. The test pins SHA-256
  for the base CSV, repeat CSV, and summary; `summary.txt` records the CSV
  digest and `repeat_matches=true`.

## Reproduce

```bash
go run ./experiments/active-contract-model --output experiments/active-contract-model/data
go run ./experiments/active-contract-model --output /tmp/active-model-test
go test -count=1 ./experiments/active-contract-model
```

The default `--output` directory is `experiments/active-contract-model/data`.
Each run writes:

- `active-contract-model.csv`
- `active-contract-model-repeat.csv`
- `summary.txt`
- `active-contract-model.csv.meta.json`
- `active-contract-model-repeat.csv.meta.json`

CSV columns are `model`, `arm`, `reachable_states`, `transitions`, `max_depth`,
the 35 counters in the order shown by the header, `total_violations`, and
`verdict`. `summary.txt` records row counts, contract and mutant counts,
failures and misses, total violations across arms, the CSV digest, the repeat
flag, and the criteria result. The sidecars use
`experiments/internal/artifactmeta` with schema `artifactmeta/v1` and record
the artifact SHA-256, repository commit, working tree state, command, runner,
Go version, platform, and CPU description.

## Boundary

- This is a bounded abstract check. It does not prove the production contract,
  and no Coq, Lean, TLA+, or Alloy proof is claimed.
- C1 uses one card and one request with a finite snapshots catalog. C2 uses two
  slots, one terminal phase, two correlated identity tuples, and one occupancy
  unit per lease. C3 uses one lease, a finite evidence catalog, fixed bound Pod
  UID value `1`, device identities `1` and `2`, and ticks `1..3`. The
  `closed_loop` model uses one card, one Pod, one lease slot, ticks `1..3`, one
  annotation value, one observer-tracking bit, one scheduling bit, and one
  capacity-return bit.
- C2 abstracts terminal transition without evidence. C3 owns evidence,
  observer authorization, timestamps, timer rules, and capacity return.
  `closed_loop` owns the observer restart and annotation-loss path, ordered and
  fresh release evidence, strict scheduler path and preemption checks, and
  early or duplicate capacity return. It does not model Kubernetes object
  resource versions, pod list watches, multi-replica races, or admission
  journal crash recovery; those remain package and controller tests.
- Crash and restore copy the lease journal record only. Evidence, snapshot
  values, and capacity-return bookkeeping stay volatile; partial journal writes,
  storage faults, multi-writer races, and real driver state are out of scope.
- No real GPU, kubelet, admission server, journal, or cluster is exercised. The
  active evidence boundary remains package tests, the deterministic reference
  simulation, the loopback smoke, and the single-node protocol.
- Cite this experiment only after the active production rules it abstracts
  land and the active results page adopts the artifact. It cannot replace the
  active package tests or the single-node protocol.

## Production refinement mapping

The model is an abstract rule checker, not an execution engine for production
code. The table below records where each modeled rule or arm lands in production
and which tests anchor it. Rows with status implemented are enforced on the
active path; the legacy `NewHandler`/`OpenStore` compatibility paths retain
reduced enforcement and are not active-contract evidence.

The rows below map each modeled rule or arm to the production surface and the
active tests that enforce it. The ADR 0028 rules are implemented on the active
path: ordered and fresh terminal evidence, observer recovery from admission
state, uniform strict filter/prioritize/preemption paths, gate-controller
UID/resourceVersion preconditions with unscheduled timeout, and explicit
declared provenance in strict mode. Refinement witnesses in
`test/contract/active_model_refinement_test.go` exercise the production API
for each arm. Legacy compatibility entry points keep their historical reduced
enforcement and are not active-contract evidence.

| Model | Arm or rule | Model counters | Production surface | Active tests | Status |
|---|---|---|---|---|---|
| `gate_admission` | `contract`: safe admit, freshness, margin, feasibility, true shortfall | `gate_unsafe_admit`, `gate_true_shortfall` | `pkg/reconcile/reconcile.go` `Gate.Check`, `pkg/reconcile/active.go` `Gate.ValidateActive`, `pkg/feasibility/feasibility.go` `Checker.Check` | `pkg/reconcile/active_conformance_test.go` `TestActiveConformanceGateModelArms`; `pkg/reconcile/active_test.go` `TestValidateActiveContractGate`; `pkg/feasibility/feasibility_test.go` `TestFits`, `TestFitsRejectsStale` | implemented |
| `gate_admission` | `measurement-error-bounded` profile and `gate_true_shortfall` assumption check | `gate_true_shortfall` | Production observes measured and declared fields, never true free memory; `pkg/reconcile/reconcile.go` `Gate.Check` margin, `pkg/telemetry` measurement model, `test/contract/active_model_refinement_test.go` `witnessGateContract` boundary check | `TestActiveConformanceGateModelArms`; `experiments/gap-sweep`; `experiments/active-contract-model` model profile | assumption check; production cannot observe true free |
| `gate_admission` | `mutant_ignore_freshness`: stale, future, missing sample | `gate_stale_measured`, `gate_future_measured`, `gate_missing_measured`, `gate_true_shortfall` | `pkg/reconcile/reconcile.go` `Gate.Check` freshness branches | `TestActiveConformanceGateModelArms`; `pkg/reconcile/reconcile_test.go` `TestGateRejectsStale`, `TestGateRejectsOldSample`, `TestGateRejectsFutureSample`, `TestGateRejectsMissingClockWithAgeCheck`; `pkg/admission/fresh_activation_test.go` `TestFreshActivationRejectsStaleHoldAfterMaxAge` | implemented |
| `gate_admission` | `mutant_ignore_margin`: measured margin shortfall | `gate_margin_shortfall`, `gate_true_shortfall` | `Gate.Check` measured margin check | `TestActiveConformanceGateModelArms`; `pkg/reconcile/reconcile_test.go` `TestGate`, `TestGateExtremeMarginAndFreeValuesDoNotOverflow` | implemented |
| `gate_admission` | `mutant_ignore_feasibility`: declared slice or memory shortfall; declared-unknown snapshot | `gate_feasibility_shortfall`, `gate_declared_unavailable` | `pkg/feasibility/feasibility.go` `Checker.Check`; admission and admission-commit path conjunction | `TestActiveConformanceGateModelArms`; `pkg/feasibility/feasibility_test.go` `TestFits`; `pkg/admission/cards_test.go` `TestAdmissionTrustedSnapshotAndSequentialCapacity`; `TestActiveConformanceAdmissionCapacityReturnedOnce` | implemented |
| `gate_admission` | `mutant_score_override`: score may not override gate or feasibility | all gate detail counters | `pkg/scoring/scoring.go` `Scorer.Score` returns zero for hard-constraint failures; production admission paths evaluate gate and feasibility before scoring | `TestActiveConformanceScoreCannotOverrideGateOrFeasibility`; `pkg/scoring/scoring_test.go` `TestInfeasibleCardScoresZero`, `TestScoreRejectsInsufficientMemory`, `TestFormPolicyScoring` | implemented |
| `gate_admission` | `mutant_disable_gate`: disabled gate override | `gate_disabled_override`, freshness, margin, and true-shortfall details | `Gate.ValidateActive`, `pkg/admission/handler.go` `ValidateActiveConfig`/`NewActiveHandler`, `pkg/extender/active.go` `ValidateActiveOptions`; `Gate.Disabled` remains an explicit legacy-only override | `TestActiveConformanceGateDisabledOverrideIsRefusedOnActivePath`; `pkg/reconcile/active_test.go` `TestValidateActiveContractGate`; `pkg/admission/active_test.go` `TestActiveHandlerRejectsUnsafeLegacyOptions`, `TestActiveServerRejectsLegacyOptions`; `pkg/extender/active_test.go` `TestValidateActiveOptions` | implemented |
| `gate_admission` | `mutant_declared_fallback`: explicit declared provenance, no measured-to-declared fallback | `gate_declared_unavailable` | `pkg/model/types.go` `Card.DeclaredKnown`, `Card.DeclaredSampledAtMillis`; `pkg/feasibility/feasibility.go` `Checker.Check`; `pkg/telemetry` declared provenance loaders; strict closed-loop snapshot requirement | `test/contract/active_model_refinement_test.go` `witnessGateDeclaredFallback`; `pkg/telemetry/declared_provenance_test.go` `TestLegacyFourColumnSnapshotKeepsDeclaredTimestampUnspecified`, `TestDeclaredTimestampRoundTrip`, `TestDeclaredConservationValidation`; `pkg/reconcile/declared_freshness_test.go`; `pkg/extender/lease_test.go` `TestStandardStrictDeclaredProvenanceAndFreshness`, `TestLegacyFilterRejectsMissingDeclaredProvenanceInStrictMode` | implemented |
| `identity_recovery` | `contract`: reserve/create, identity bind, replay, restore, terminal absorption, snapshot bound | `identity_violation` | `pkg/lease/journal.go` `Store.ReserveWithOptions`, `Store.AdmitWithOptions`, `checkAdmission`, `checkLiveLeaseIdentity`; `pkg/lease/bind.go` `Store.BindWithOptions`; `pkg/lease/lease.go` `Manager.Restore`, `Manager.Activate`, `Manager.Claim`, `Manager.Release`; `pkg/lease/cards.go` `EffectiveCard` | `pkg/lease/active_conformance_test.go` `TestActiveConformanceIdentityRecovery`; `pkg/lease/restore_conflict_test.go` `TestRestoreRejectsDuplicateLiveIdentityAndDeviceConflicts`, `TestRestoreAllowsTerminalHistoryWithRepeatedIdentity`; `pkg/lease/identity_lifecycle_test.go` `TestExactDeviceLeaseIdentityBindWindowAndReclaim`; `pkg/admission/cards_overlay_test.go` `TestEffectiveCardPreservesCapacityInvariants` | implemented |
| `identity_recovery` | `mutant_identity_reinterpretation`: live identity immutable on replay | `identity_reinterpretation` | `Store.BindWithOptions` write-once fields, `transitionReplay`, `matchCreateReplay` payload checks | `TestActiveConformanceIdentityRecovery/replay_restore`; `pkg/lease/identity_lifecycle_test.go` `TestExactDeviceLeaseIdentityBindWindowAndReclaim`; `pkg/lease/idempotency_test.go` `TestStoreAdmitWithOptionsReplaysRequestID`; `pkg/lease/create_idempotency_test.go` `TestCreateReplayChecksOperationAndPodMetadata` | implemented |
| `identity_recovery` | `mutant_duplicate_live_occupancy`: duplicate identity in another live slot | `identity_duplicate_live_occupancy` | `checkAdmission`, `checkLiveLeaseIdentity`, `BindWithOptions` cross-lease claim checks, `rememberRestoredLiveLease` | `TestActiveConformanceIdentityRecovery/duplicate_live_occupancy`; `pkg/lease/restore_conflict_test.go` `TestRestoreRejectsDuplicateLiveIdentityAndDeviceConflicts`; `pkg/lease/idempotency_test.go` `TestStoreAdmitWithOptionsReplaysRequestID`; `pkg/admission/device_conflict_test.go` `TestAdmissionRejectsExactDeviceAndPartitionConflicts` | implemented |
| `identity_recovery` | `mutant_snapshot_free_live_capacity`: snapshot bounded by live commitments | `identity_snapshot_free_live_capacity` | `lease.EffectiveCard`, `pkg/admission/cards.go` `effectiveCard` | `TestActiveConformanceIdentityRecovery/snapshot_cannot_free_live_capacity`; `pkg/admission/cards_overlay_test.go` `TestEffectiveCardPreservesCapacityInvariants`, `TestEffectiveCardReservesFullRequestForUnderusedActiveLease`; `pkg/admission/cards_test.go` `TestAdmissionTrustedSnapshotAndSequentialCapacity` | implemented |
| `identity_recovery` | `mutant_terminal_resurrection`: restore keeps terminal slots terminal | `identity_terminal_resurrection` | `Manager.Restore` terminal validation, `Store` terminal transition rejection, `pkg/execute/restore.go` restore paths | `TestActiveConformanceIdentityRecovery/terminal_cannot_resurrect`; `TestActiveConformanceEvidenceBinding/terminal_resurrection_rejected`; `pkg/lease/journal_test.go` `TestJournalRoundTripAndSequence`; `pkg/lease/active_test.go` `TestActiveManagerRestoreKeepsStrictPolicy` | implemented |
| `evidence_binding` | `contract`: active and bound pending evidence, timer rules, observer, timestamps, capacity return once | `evidence_violation` | `pkg/lease/evidence.go` `RequiresTerminalEvidence`, `validateTransitionEvidence`, `validateEvidenceIdentity`, `validateStoredTerminalEvidence`; `pkg/lease/lease.go` `Manager.ClaimWithEvidence`, `Manager.ReclaimWithOptions`; `pkg/lease/journal.go` `Store.CompleteWithOptions`, `Store.AbortWithOptions`; `pkg/admission/handler.go` `Handler.transition` | `TestActiveConformanceEvidenceBinding`; `pkg/lease/active_conformance_test.go` `TestActiveConformanceIdentityRecovery/bound_pending_protection`; `pkg/lease/evidence_test.go` `TestTerminalEvidenceValidation`, `TestManagerEvidenceEnforcementAndDefaultParity`, `TestStoreEvidencePersistenceReplayAndReopen`; `pkg/admission/observer_test.go` `TestActiveHandlerRequiresEvidenceObserverForTerminalEvidence` | implemented |
| `evidence_binding` | `mutant_timer_reclaim_active`: active lease never timer-reclaimed | `evidence_timer_reclaimed_active` | `Manager.ReclaimWithOptions` `SkipActive` and strict policy; `Store.Reclaim` passes `SkipActive`; `pkg/execute/execute.go` `reclaimLocked`; `pkg/execute/idle.go` `expireLocked` | `TestActiveConformanceEvidenceBinding/active_never_timer_reclaimed`; `pkg/lease/active_test.go` `TestActiveManagerRequiresEvidenceNeverReclaimsActiveAndCannotDowngrade`; `pkg/lease/evidence_test.go` `TestStoreStrictModeReclaimPendingAndExactDeviceLease`; `pkg/execute/active_test.go` `TestRestoreFromJournalActiveNeverReclaimsActive` | implemented |
| `evidence_binding` | `mutant_timer_reclaim_bound_pending`: bound pending lease timer protection | `evidence_timer_reclaimed_bound_pending` | `pkg/lease/evidence.go` `leaseHasBoundIdentity`; `Manager.ReclaimWithOptions` bound-pending skip; `RequiresTerminalEvidence` | `TestActiveConformanceIdentityRecovery/bound_pending_protection`; `pkg/lease/active_test.go` `TestBoundPendingLeaseIsProtectedAndEvidenceMustMatchIdentity`; `pkg/lease/reclaim_device_test.go` `TestReclaimProtectsPendingExactDeviceLeasesStructurally` | implemented |
| `evidence_binding` | `mutant_unbound_active`: activation and terminalization require non-empty Pod UID | `evidence_unbound_active` | `pkg/lease/lease.go` `Manager.Activate`; `pkg/lease/journal.go` `Store.Admit`/activation and terminal paths; `pkg/lease/bind.go` `Store.BindWithOptions`; `pkg/admission/handler.go` active `/admit` and transition paths | `TestActiveConformanceEvidenceBinding/unbound_active_rejected`; `pkg/lease/active_test.go` `TestActivePolicyRequiresBoundPodUIDForCreateAndActivate`, `TestActiveRestoreKeepsUnboundActiveLeaseAndFailsClosed`; `pkg/admission/active_test.go` `TestActiveHandlerRejectsEvidenceWithMissingOrWrongPodUID` | implemented on active path; legacy compatibility paths retain reduced enforcement |
| `evidence_binding` | `mutant_incomplete_evidence`: missing or incomplete release facts | `evidence_missing`, `evidence_incomplete` | `validateTransitionEvidence`, `TerminalEvidence.Validate`, `RequiresTerminalEvidence`; admission handler terminal-evidence requirement | `TestActiveConformanceEvidenceBinding/incomplete_evidence_rejected`; `TestActiveConformanceAdmissionCompletionWithoutEvidence`; `TestActiveConformanceAdmissionCompletionPartialEvidence`; `pkg/lease/evidence_test.go` `TestTerminalEvidenceValidation`; `pkg/execute/evidence_test.go` `TestExecutorRejectedEvidenceLeavesStateUnchanged` | implemented |
| `evidence_binding` | `mutant_wrong_identity_evidence`: evidence target must match lease identity | `evidence_wrong_identity` | `validateEvidenceIdentity`; admission `/complete` evidence routing | `TestActiveConformanceEvidenceBinding/wrong_identity_rejected`; `TestActiveConformanceAdmissionCompletionWrongEvidence`; `pkg/lease/active_test.go` `TestBoundPendingLeaseIsProtectedAndEvidenceMustMatchIdentity` | implemented |
| `evidence_binding` | `mutant_unauthorized_observer`: terminal evidence requires an authorized observer | `evidence_unauthorized_observer` | `pkg/admission/handler.go` `authorize` and `transition` `Callers`/`EvidenceObserver` checks; server-owned `ObservedBy`; `pkg/admission/callers.go` `ValidateActiveCallers` | `TestActiveConformanceAdmissionObserverAuthorization`; `pkg/admission/observer_test.go` `TestActiveHandlerRequiresEvidenceObserverForTerminalEvidence`, `TestActiveHandlerEvidenceObserverRestrictedToTerminalRoutes`; `pkg/admission/active_test.go` `TestActiveHandlerRejectsUnsafeLegacyOptions` | implemented on active path; legacy compatibility paths retain reduced enforcement |
| `evidence_binding` | `mutant_invalid_evidence_timestamp`: zero, pre-bind/activation, future, or post-recording clock | `evidence_invalid_timestamp` | `validateTransitionEvidence`, `validateStoredTerminalEvidence`, `terminalEvidenceLowerBound` | `TestActiveConformanceEvidenceBinding/invalid_future_timestamp_rejected`; `TestActiveConformanceAdmissionCompletionInvalidTimestamp`; `pkg/lease/strict_refinement_test.go` `TestTerminalEvidenceBoundsAgainstLeaseLifetime`; `pkg/lease/active_test.go` `TestBindRecordsPodBoundClockAndRejectsEarlyEvidence`; `pkg/lease/evidence_test.go` `TestStoreEvidencePersistenceReplayAndReopen` | implemented |
| `evidence_binding` | `mutant_double_capacity_return`: capacity released exactly once | `evidence_double_capacity_return` | `Store.Claim` single terminal claim owner; `Store.CompleteWithOptions` terminal rejection; `pkg/execute/execute.go` `releaseCapacity` and terminal claims; admission duplicate transition rejection | `TestActiveConformanceEvidenceBinding/capacity_released_exactly_once`; `TestActiveConformanceIdentityRecovery/capacity_returned_once`; `TestActiveConformanceAdmissionCapacityReturnedOnce`; `TestActiveConformanceAdmissionDuplicateCompletionRejected`; `pkg/lease/lease_test.go` `TestClaimIsSingleOwner`; `pkg/execute/execute_test.go` `TestDoubleEvictReturnsCapacityOnce` | implemented |
| `evidence_binding` | `mutant_evidence_terminal_resurrection`: restore never resurrects a terminal lease | `evidence_terminal_resurrection` | `Manager.RestoreWithEvidence`/`Restore` terminal validation; `validateStoredTerminalEvidence`; `Store` terminal transition rejection | `TestActiveConformanceEvidenceBinding/terminal_resurrection_rejected`; `TestActiveConformanceIdentityRecovery/terminal_cannot_resurrect`; `pkg/lease/journal_test.go` `TestJournalRoundTripAndSequence`; `pkg/lease/active_test.go` `TestActiveManagerRestoreKeepsStrictPolicy` | implemented |
| `closed_loop` | `contract` and controller transitions: reserve, bind, activate, snapshot refresh, annotation, gate removal flow | `closed_loop_violation` | `plugins/kube-scheduler/cmd/lease-gate-controller/controller.go` `Controller.ReconcileOnce`, `reserveBindActivate`, `bindAndActivate`, `annotatePod`, `removeSchedulingGate`, `verifyLeaseView`; `pkg/admission/handler.go` `admitRequest`, `bind`, `activate`, `transition`; `pkg/extender/standard.go` scheduler filter paths | `plugins/kube-scheduler/cmd/lease-gate-controller/controller_test.go` `TestReconcileReservesBindsActivatesAnnotatesAndRemovesGate`, `TestBindFailureKeepsGateAndRetriesSameLease`, `TestActivateFailureKeepsGateAndRetries`; `TestActiveModelSequenceReserveClockAdvanceActivationRejection`; `TestActiveModelSequenceBindActivateIdentityCollisions`; `TestActiveModelSequenceRestoreSnapshotRefresh`; `witnessClosedLoopContract`; `plugins/kube-scheduler/cmd/lease-gate-controller/gate_safety_test.go` `TestUnscheduledTimeoutDeletesOnlyActiveLeasePodWithPreconditions` | implemented |
| `closed_loop` | `mutant_observer_annotations_only` and `mutant_annotation_conflict_ignored`: observer hydration, restart, annotation loss, conflict blocking | `closed_loop_observer_annotation_loss`, `closed_loop_annotation_conflict_accepted` | ADR 0028 rule 2 observer recovery from admission state: `pkg/admission/handler.go` `liveLeases`, `LiveLeaseView`; `pkg/admission/callers.go` `ValidateActiveCallers` read-only role; `pkg/admission/client/client.go` `Client.LiveLeases`; `plugins/kube-scheduler/cmd/lease-controller/observer.go` `observerReconciler`; `pkg/leaseagent/agent.go` `Agent.Plan` | `pkg/admission/live_leases_test.go` `TestLiveLeasesIncludesBoundPodUID`, `TestLiveLeasesAuthorizationScopesFullVisibility`; `pkg/admission/read_only_test.go` `TestReadOnlyCallerRouteBoundary`; `pkg/admission/observer_test.go`; `plugins/kube-scheduler/cmd/lease-controller/observer_test.go` `TestObserverRestartAfterPodDeletionRecoversFromAdmission`, `TestObserverAnnotationsAreConsistencyAssertions`; `witnessClosedLoopObserverAnnotationsOnly`, `witnessClosedLoopAnnotationConflict` | implemented |
| `closed_loop` | `mutant_evidence_ordering` and `mutant_evidence_freshness`: ordered v2 release evidence and maximum age | `closed_loop_evidence_ordering`, `closed_loop_evidence_freshness` | ADR 0028 rule 1 evidence v2: `pkg/lease/evidence.go` `TerminalEvidence.PodGoneAtMillis`, `DeviceReleasedAtMillis`, `validateTransitionEvidence`, `validateStoredTerminalEvidence`; `pkg/admission/handler.go` `transition`; ADR 0028 admission `-evidence-max-age` configuration surface | `pkg/lease/active_conformance_test.go` `TestActiveConformanceEvidenceBinding`; `pkg/lease/strict_refinement_test.go` `TestTerminalEvidenceBoundsAgainstLeaseLifetime`; `pkg/lease/active_test.go` `TestBindRecordsPodBoundClockAndRejectsEarlyEvidence`; `pkg/lease/evidence_test.go` `TestTerminalEvidenceValidation`; `pkg/admission/terminal_evidence_test.go`; `TestActiveModelSequenceEvidenceInterleavedBindActivate`; `witnessClosedLoopEvidenceOrdering`, `witnessClosedLoopEvidenceFreshness` | implemented |
| `closed_loop` | `mutant_strict_path_bypass` and `mutant_preempt_bypass`: strict paths uniform, preemption fails closed | `closed_loop_strict_path_bypass`, `closed_loop_preempt_bypass` | ADR 0028 rule 3 strict paths: `pkg/extender/lease.go` `ConfigureLease`, `liveLeaseSnapshot`, `hasMatchingLiveLease`, `effectiveLeaseCatalog`; `pkg/extender/standard.go` `standardFilter`, `standardPrioritize`, `standardPreempt`; `pkg/extender/active.go` `ValidateActiveOptions` | `pkg/extender/lease_test.go` `TestStandardFilterRequireLeaseRejectsMissingLease`, `TestStandardFilterLiveLeaseOverlayReducesCapacity`, `TestStandardFilterLeaseFeedFailureFailsClosed`, `TestConfigureLeaseRequiresReaderForStrictMode`, `TestLegacyFilterRequireLeaseUsesOverlayAndPresence`, `TestLegacyPrioritizeRequireLeaseUsesOverlayAndPresence`; `TestStandardPreemptFailsClosedForStrictGPUPods`; `witnessClosedLoopStrictPathBypass`, `witnessClosedLoopPreemptBypass` | implemented |
| `closed_loop` | `mutant_double_capacity_return` and `mutant_capacity_early_return`: capacity returns once after terminalization | `closed_loop_capacity_double_return`, `closed_loop_capacity_early_return` | `pkg/lease/lease.go` `Manager.Claim`, `Manager.ReclaimWithOptions`; `pkg/lease/journal.go` `Store.CompleteWithOptions`; `pkg/lease/cards.go` `EffectiveCard`; admission duplicate transition rejection | `TestActiveConformanceEvidenceBinding`; `pkg/lease/lease_test.go` `TestClaimIsSingleOwner`; `TestActiveConformanceAdmissionCapacityReturnedOnce`; `TestActiveConformanceAdmissionDuplicateCompletionRejected`; `witnessClosedLoopDoubleCapacityReturn`, `witnessClosedLoopCapacityEarlyReturn` | implemented |

The active path enforces the Pod UID and observer rules through the separate
persistent `active_policy` and named-caller checks; legacy `NewHandler` and
`OpenStore` compatibility paths keep their historical reduced enforcement and
are not cited as active evidence. The bounded model's CSV, repeat CSV, summary,
and sidecar remain the frozen artifact; this mapping is documentation of the
refinement boundary, not a proof.
