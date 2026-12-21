# Bounded refinement contract model v2

> Status: pre-registered model specification; last updated: 2026-12-21.

This directory contains a bounded executable abstraction of selected rules in
[`docs/architecture/formal-contract.md`](../../docs/architecture/formal-contract.md).
It is a finite transition-system check over pre-registered bounds. It is **not**
a machine-checked proof, **not** model checking of production code, and **not**
a claim about real GPUs, clusters, networking, HA, or production readiness.

The model is split into six small transition systems so each state space stays
bounded and inspectable. A CSV row is one `(model, arm)` run. Every run starts
from one fixed initial state and performs deterministic breadth-first search.
There are no random seeds, sampled inputs, or wall-clock inputs.

## Models and bounds

### `safety_gate` (C1)

One card and one request. Clock ticks `Now ∈ {1,2,3}` represent 1,000 ms
ticks. Capacity is 2 slices and 2,048 MiB; the request is 1 slice and
1,536 MiB. Gate margin is 128 MiB, measured max age is one tick, declared max
age is one tick, and the bounded measurement error class is
`|measuredFree - trueFree| <= 128 MiB` for fresh samples.

State is `(Now, snapshotClass, admitted)` with one admitted request. A snapshot
records `trueFreeMiB`, `measuredFreeMiB`, `measuredAtTick`, `staleFlag`,
`declaredFreeMiB`, and `declaredAtTick`. Snapshot values come from five finite
value profiles: safe (`T=1536, M=1664, D=2048`), abundant
(`2048,2048,2048`), measured-short (`1536,1536,2048`), declared-short
(`1536,1664,1024`), and stale-low (`1024,1664,2048`). The stale-low profile is
available only with stale-flag, old, or missing measured modes because a stale
sample may no longer satisfy the fresh measurement-error bound and a future
timestamp must not become fresh as the clock advances. Measured timestamp/stale
modes are fresh at `Now`, stale flag at `Now`, old at `Now-2` (zero before tick
3), future at `Now+1`, and missing (`0`). Declared timestamp modes are fresh at
`Now`, old at `Now-2` (zero before tick 3), future at `Now+1`, and missing
(`0`). Clock advance ages stored timestamps.

Transitions are `SnapshotUpdate`, `AdvanceClock` while `Now < 3`, and `Admit`.
Terminal admitted states have no outgoing transition.

### `safety_window` (C2/C5)

One card with one occupancy unit and two lease slots. Ticks are
`Now ∈ {1,2,3}` and occupancy is evaluated over ticks `1..5`. A pending lease
created at tick `c` has half-open hold interval `[c, c+2)` and planned
execution window `[c+1, c+2)`. It may activate only at `c+1`, producing an
active lease with planned end `c+2`, optional hard end equal to `c+2`, and
Pod-gone/device-released evidence bits. Active leases with a hard end and both
evidence bits occupy `[start, hardEnd)`. Active leases without both required
projection facts occupy from start through the horizon: neither a planned end
nor an unevidenced hard end frees capacity in strict mode. Live pending leases
past their planned end also keep occupying. A lease becomes terminal only after
the active lease has both evidence bits.

Transitions are `Hold` into an empty slot, `Activate` with or without a hard
end, `ObservePodGone`, `ObserveDeviceReleased`, `CompleteLease`, and
`AdvanceClock` while `Now < 3`.

### `safety_evidence` (C3)

One card with one occupancy unit and two lease slots. Lease phases are empty,
pending, active with independent Pod-gone/device-released evidence bits, and
three terminal outcomes (released, expired, failed). At most one lease may be
live. Transitions are `Admit` (pending), `Activate`, `ObservePodGone`,
`ObserveDeviceReleased`, and `Release` to a terminal outcome. Pending release
is allowed without device evidence because no active workload was prepared;
active release in the contract arm requires both evidence bits.

### `safety_recovery` (C2)

One lease with volatile state `Live`, durable state `Durable`, crash flag,
capacity-returned flag, claim identity in `{none, claim-a, claim-b}`, and
adopted/replayed actions. Lease states are `empty`, `pending`, `active`,
`released`, `expired`, and `failed`. Transitions are `CreatePending`,
`Persist`, `Activate`, `Release` to any terminal outcome, `ReturnCapacity`
once, `Crash`, `Restore`, `Adopt(claim)`, and `Replay(claim)`. Crash freezes
normal transitions and Restore replaces Live from Durable. Matched adoption
and replay are idempotent state-preserving transitions; mismatched identity is
rejected in the contract arm. Capacity return is allowed once for a terminal
lease.

### `safety_device` (C2)

Two cards with static disjoint ownership: card `0` belongs to the lease
authority and card `1` belongs to the DRA authority. Each card has capacity for
two unit device bindings and devices `card-level`, `dev0/part0`, and
`dev1/part1` (DRA uses exact `dev0` and `dev1`). A binding carries authority,
card, device/partition, claim/allocation identity tag in `{1,2}`, and DRA pool
generation; a shared pool generation is `1` or `2`. Two live binding slots are
tracked with phases empty, live, and terminal. Transitions are `Allocate`,
`Adopt`, `Replay` (matched identity), `BumpGeneration` from 1 to 2, and
`Release`. Contract allocation rejects ownership mismatch, duplicate
claim/allocation identity, card-level/exact-device overlap, and duplicate exact
device/partition occupancy. DRA bindings created before a generation bump
remain live but stale and cannot be adopted; Adopt in the contract arm requires
the current pool generation.

### `progress_queue` (bounded progress)

One bounded queue entry with `Now ∈ {0,1,2,3,4}`, timeout two ticks, and at
most one replan (`Attempts ∈ {0,1}`). Booking phases are nonterminal `planned`,
`held`, `active`, `cancelling`, and terminal `completed`, `cancelled`,
`rejected`. Lease states are none, pending, active, terminal. Pod observations
are absent, live-unscheduled, running, deleting, gone. Device-released/
unprepare evidence is one bit.

Transitions are `HoldScheduled`, `HoldUnscheduled` (only when timeout remains
inside the clock bound), `AdvanceClock`, `Activate`, `TimeoutReset`,
`RequestCancel`, `ObservePodGone`, `ObserveDeviceReleased`,
`CompleteActive`, `FinishCancelPending`, `FinishCancelActive`,
`ResetAfterPodGone`, `LeaseTerminalWhilePodLive`, and the attempted
`ResetWithLivePod`. `HoldScheduled` creates a pending lease with a running Pod;
`HoldUnscheduled` creates a pending lease with an unscheduled Pod. Timeout on
an unscheduled held booking resets to `planned` for one replan and then
rejects. Cancel moves a running held/active booking to `cancelling` and
`PodDeleting`; cancellation completes only after Pod gone (and unprepare
evidence for an active lease). Active completion and reset after Pod gone
require Pod-gone plus device-release evidence when the lease is active or
already terminal; a still-pending lease requires only Pod-gone.
`LeaseTerminalWhilePodLive` models an anomalous early terminal lease while the
Pod is still running. In the contract arm, resetting with a terminal lease
while the Pod is live is rejected fail-closed; only observing Pod gone can
advance that state.

## Arms

Each model has a `contract` arm. Mutants differ by one explicit rule switch in
`main.go`; they are constructed negative controls, not alternate designs.

| Model | Arm | Disabled or altered rule | Expected detected counter |
|---|---|---|---|
| `safety_gate` | `contract` | none | all zero |
| `safety_gate` | `mutant_ignore_age` | measured freshness (stale flag, age, future, missing) | `c1_unsafe_admit` and `c1_stale_measured` > 0 |
| `safety_gate` | `mutant_ignore_declared_age` | declared freshness (age, future, missing) | `c1_unsafe_admit` and `c1_stale_declared` > 0 |
| `safety_window` | `contract` | none | all zero |
| `safety_window` | `mutant_ignore_hold` | pre-execution hold-interval occupancy | `c5_window_violation` > 0 |
| `safety_window` | `mutant_free_at_planned_end` | retention of active lease without hard end at planned end | `c5_window_violation` > 0 |
| `safety_window` | `mutant_ignore_hard_end_evidence` | terminal-evidence gate before hard-end projection | `c5_window_violation` > 0 |
| `safety_evidence` | `contract` | none | all zero |
| `safety_evidence` | `mutant_release_without_unprepare` | both Pod-gone/device-release evidence before active release | `c3_premature_release` > 0 |
| `safety_recovery` | `contract` | none | all zero |
| `safety_recovery` | `mutant_resurrect_terminal_on_restore` | terminal absorption on Restore | `c2_non_reinterpretation` and `c2_terminal_resurrection` > 0 |
| `safety_recovery` | `mutant_ignore_replay_identity` | claim identity guard on Adopt/Replay | `c2_non_reinterpretation` and `c2_identity_reinterpretation` > 0 |
| `safety_device` | `contract` | none | all zero |
| `safety_device` | `mutant_ignore_device_conflict` | duplicate/overlapping exact binding conflict check | `c2_non_reinterpretation` > 0 |
| `safety_device` | `mutant_ignore_ownership` | static disjoint card ownership check | `c2_non_reinterpretation` and `c2_authority_overlap` > 0 |
| `safety_device` | `mutant_adopt_stale_generation` | generation equality on DRA adopt | `c2_non_reinterpretation` and `c2_stale_generation` > 0 |
| `progress_queue` | `contract` | none | all zero |
| `progress_queue` | `mutant_no_timeout` | timeout reset/replan transition | `progress_deadlock` > 0 |
| `progress_queue` | `mutant_ignore_terminal_live_pod` | fail-closed rejection of reset while terminal lease has live Pod | `progress_fail_closed` > 0 |

## Invariants and counters

Counters count explored applied transition edges, except
`progress_deadlock`, which counts reachable nonterminal states with zero
applied outgoing transitions. Detail counters describe subsets of a main
counter and are not added again to `total_violations`.

| Main counter | Definition |
|---|---|
| `c1_unsafe_admit` | an `Admit` edge in `safety_gate` occurs while the strict gate or feasibility predicate rejects the snapshot |
| `c2_non_reinterpretation` | an edge creates duplicate/conflicting exact occupancy, violates static ownership, resurrects a terminal lease, changes identity on adopt/replay, or adopts a stale generation |
| `c3_premature_release` | an active lease becomes terminal without both Pod-gone and device-release evidence |
| `c5_window_violation` | an applied window edge creates new overlapping strict occupancy on the one-unit card by ignoring hold occupancy, planned-end retention, or hard-end evidence |
| `progress_deadlock` | a reachable nonterminal progress state has no applied outgoing transition |
| `progress_fail_closed` | an edge resets/finalizes a terminal lease while the Pod is still live |

| Detail counter | Definition |
|---|---|
| `c1_true_shortfall` | admitted edge has `trueFree < 1536 MiB` |
| `c1_stale_measured` | admitted edge has a stale-flagged, missing, old, or future measured sample |
| `c1_stale_declared` | admitted edge has a missing, old, or future declared sample |
| `c1_measured_shortfall` | admitted edge has `measuredFree - margin < requestMemory` or declared memory below request |
| `c2_terminal_resurrection` | a terminal durable lease is restored to a live state |
| `c2_authority_overlap` | a live binding has authority different from its card's static owner |
| `c2_stale_generation` | a DRA binding below the current pool generation is adopted |
| `c2_identity_reinterpretation` | adopted/replayed identity differs from the bound claim identity |

`total_violations` is the sum of the six main counters. Terminal states have no
outgoing transition in the enumerators; recovery `Restore` separately checks a
terminal durable lease before replacing Live.

## Hypotheses

- **H1 (C1 safety).** `safety_gate/contract` has zero violations; all other
  safety contracts also have zero violations.
- **H2 (C1 mutants).** `mutant_ignore_age` triggers `c1_stale_measured` and
  `c1_true_shortfall`; `mutant_ignore_declared_age` triggers
  `c1_stale_declared`. No admitted fresh-sample edge has a true shortfall while
  the error bound and margin hold.
- **H3 (C2/C5 safety mutants).** `mutant_ignore_hold`,
  `mutant_free_at_planned_end`, and `mutant_ignore_hard_end_evidence` each
  trigger `c5_window_violation`; `mutant_release_without_unprepare` triggers
  `c3_premature_release`; `mutant_resurrect_terminal_on_restore`,
  `mutant_ignore_replay_identity`, `mutant_ignore_device_conflict`,
  `mutant_ignore_ownership`, and `mutant_adopt_stale_generation` each trigger
  their expected C2 counters.
- **H4 (bounded progress).** Under the model's honest-progress environment
  (clock advances, Pod-gone and device-release/unprepare observations become
  available, and timeout fires within the bound), no reachable nonterminal
  state in `progress_queue/contract` is a bounded deadlock and no fail-closed
  edge is taken. `mutant_no_timeout` has at least one reachable nonterminal
  deadlock; `mutant_ignore_terminal_live_pod` takes at least one fail-closed
  violation.
- **H5 (determinism).** Two runs produce byte-identical CSV output with the
  same SHA-256 and pinned reachable-state, transition, depth, counter, and
  verdict rows.

A contract arm with a non-zero violation fails the run. A mutant with a zero
expected counter is a failed negative control (`mutant_missed`) and fails the
run and tests. A contract row with zero violations is `pass`; a mutant row with
its expected counter positive is `violation_detected`.

## Fail-closed exploration caps

The runner uses breadth-first search with these global caps:

- reachable states per arm: 200,000;
- explored applied transitions per arm: 4,000,000;
- shortest-path search depth per arm: 48.

Exceeding a state, transition, or depth cap returns an error and exits non-zero
without writing a truncated CSV. `total_violations` is recomputed from the main
counters and criteria are checked after writing complete rows so failed negative
controls remain inspectable. No guard truncates a search silently.

## CSV schema

Path: `experiments/contract-model-v2/data/contract-model-v2.csv`.

Columns, in order:

```text
model,arm,reachable_states,transitions,max_depth,
c1_unsafe_admit,c1_true_shortfall,c1_stale_measured,c1_stale_declared,
c1_measured_shortfall,c2_non_reinterpretation,c2_terminal_resurrection,
c2_authority_overlap,c2_stale_generation,c2_identity_reinterpretation,
c3_premature_release,c5_window_violation,progress_deadlock,
progress_fail_closed,total_violations,verdict
```

One header row plus 19 arm rows, in the order of the arms table. Counts are
exact integers copied from CSV; do not round or invent numbers.

## Reporting and negative-result rules

- Report abstract-model counts separately from production conformance tests in
  `conformance_test.go`. Conformance tests call existing production functions
  on small enumerated inputs and are not model checking or proof.
- State the boundary explicitly: finite abstractions, bounded clocks, finite
  state/value classes, constructed mutants as negative controls, no production
  code model checking, no real cluster/GPU, no machine-checked proof, and no
  general liveness, fairness, or HA claim.
- `progress_queue` only checks graph deadlock freedom under the stated
  bounded environment and timeout/evidence assumptions. It does not claim
  starvation freedom, scheduler fairness, arbitrary Pod/Node failure recovery,
  or multi-replica HA.
- If a contract row has a violation, report it as a failed hypothesis and do
  not edit counters or bounds after seeing data to hide it. If a mutant is
  missed, report it as a failed negative control and do not claim detection for
  that rule.
- Pending production integration must be named where the abstract rule is
  stricter than existing production APIs (for example strict hard-end terminal
  evidence in window projection and failure-aware exact lease binding).

## Reproduce

```bash
go run ./experiments/contract-model-v2 -out experiments/contract-model-v2/data/contract-model-v2.csv
sha256sum experiments/contract-model-v2/data/contract-model-v2.csv
go run ./experiments/contract-model-v2 -out experiments/contract-model-v2/data/contract-model-v2-repeat.csv
cmp experiments/contract-model-v2/data/contract-model-v2.csv experiments/contract-model-v2/data/contract-model-v2-repeat.csv
go test ./experiments/contract-model-v2 -v
```
