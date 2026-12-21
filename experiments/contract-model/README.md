# Bounded contract model

This page fixes the scope, state space, transition rules, arms, invariants,
and criteria for the executable bounded model of the formal contract in
[`docs/architecture/formal-contract.md`](../../docs/architecture/formal-contract.md).

The model is a finite abstract transition system. It is **not** a
machine-checked proof, not a model of the production packages, and not a
statement about real GPUs or clusters. It is a bounded sanity check that the
contract rules exclude the failure classes C1, C2, C3, and C5, and that
constructed negative controls trigger the corresponding counters. Production
predicates are exercised separately by small-input conformance tests in
`conformance_test.go`; those tests are also not model-checking.

## Question

Can a finite, deterministic model of the contract's admission, lease,
evidence, and reservation-window rules:

- keep C1, C2, C3, and C5 free of violations over the whole reachable bounded
  state space, and
- detect deliberately broken rules (mutants) as non-zero violations?

The answer is limited to the abstract rules listed below. The model carries no
claim about production code correctness.

## Bounded state space

| Component | Bound |
|---|---|
| Cards | 2, each with 2 slices and 2,048 MiB |
| Requests / pods | 2, each requesting 1 slice and 1,536 MiB |
| Scheduler clock | ticks `1` and `2` |
| Reservation / hold window | 1 tick from the reservation tick; half-open `[start, start+1)` |
| Snapshot classes per card | 6 (listed below) |
| Pod phase per request | 9 phases (absent; pending; four active evidence phases; released, expired, failed) |
| Live pod metadata | card in `{0, 1}` and reservation tick in `{1, 2}` |
| Terminal pod metadata | card `-1` and tick `0`; terminal states are absorbing |
| Gate margin | 128 MiB |
| Gate measured age limit | 1 tick (`MaxAgeMillis` enabled) |
| Gate declared age limit | 1 tick (`DeclaredMaxAgeMillis` enabled) |

The full cartesian upper bound is

```text
2 clock values * 6^2 card snapshot combos
  * (1 absent + 2 cards * 2 ticks * 5 live phases + 3 terminal phases)^2 pods
= 2 * 36 * 24^2
= 41,472 states
```

The reachable state counts are smaller and are recorded in the CSV. The
explorer uses breadth-first search and guards its own bounds:

- maximum reachable states: 200,000;
- maximum explored transitions: 4,000,000;
- maximum shortest-path depth: 32.

Exceeding a guard is an error and the runner exits non-zero. It never
truncates a search silently. The clock domain and pod/tick domains are the
pre-registered finite bounds of the model.

## Abstract snapshot classes

Telemetry is abstracted to a decision-time class per card. Absolute sample
timestamps are not stored as clock-dependent values; the classes encode the
gate and feasibility outcome at the decision clock. The production gate's
timestamp arithmetic, including `DeclaredMaxAgeMillis`, is tested directly in
`conformance_test.go`.

| Snapshot class | Measured free | Gate outcome | Feasibility outcome |
|---|---:|---|---|
| `fresh_full` | 2,048 MiB | admits (fresh measured and declared, margin satisfied) | admits |
| `fresh_short` | 512 MiB | rejects `measured_shortfall` | admits (declared view still fits) |
| `stale_flag` | 2,048 MiB | rejects `stale_telemetry` | rejects `stale_telemetry` |
| `stale_age` | 2,048 MiB | rejects `stale_telemetry` (sample age exceeded) | admits |
| `future_sample` | 2,048 MiB | rejects `stale_telemetry` (sample time is in the future) | admits |
| `declared_stale` | 2,048 MiB | rejects `declared_stale` (declared age exceeded or missing) | admits |

The abstract gate admits a request only for `fresh_full` with
`2,048 - 128 >= 1,536`. The abstract feasibility check admits every class
except `stale_flag` because declared free memory is 2,048 MiB and zero slices
are used in all classes.

## Abstract state and transitions

A state is `(NowTick, Cards[2], Pods[2])`. Each pod state is
`(Phase, Card, ReservationTick)`. Pod phases are:

- `none`: no lease;
- `pending`: reserved hold, occupying capacity from its reservation tick;
- `active`, `active_pod_gone`, `active_device_released`,
  `active_evidenced`: active lease with the corresponding subset of eviction
  evidence;
- `released`, `expired`, `failed`: terminal states.

Transitions are deterministic and enumerated in a fixed order:

| Transition | Rule |
|---|---|
| `SnapshotUpdate(card, class)` | Replace one card's snapshot class. Lease state is unchanged. |
| `AdvanceTick` | Move the clock from tick 1 to tick 2. |
| `Admit(pod, card)` | Only for a pod in `none`. The contract arm requires gate, feasibility, and live commitment capacity on the card. Creates a `pending` lease. |
| `Activate(pod)` | Move a `pending` lease to `active`. |
| `ObservePodGone(pod)` / `ObserveDeviceReleased(pod)` | Record one evidence fact on an active lease; both facts produce `active_evidenced`. |
| `CompleteReleased(pod)` / `CompleteExpired(pod)` / `CompleteFailed(pod)` | Move a live lease to a terminal state. The contract arm requires both evidence facts for an active lease; a pending lease may be cancelled or timed out. |
| `ReclaimDue(pod)` | Available when `NowTick >= ReservationTick + 1`. Pending leases become `expired`; the contract arm refuses to reclaim an active lease at its planned end. |

Terminal states have no outgoing transition for their pod. The model has no
restore/resurrection transition; the C2 resurrection check remains in the
invariant evaluator as a guard against a terminal-to-live edge.

## Arms

| Arm | Rule change | Expected detection |
|---|---|---|
| `contract` | Gate, feasibility, live capacity, evidence, and planned-end guards all active. | zero total violations |
| `mutant_ignore_gate` | Admission checks feasibility and capacity but ignores the measured gate and freshness classes. | C1 `unsafe_admit` > 0 |
| `mutant_ignore_commitments` | Admission checks gate and feasibility but ignores live lease commitments and window occupancy. | C2 `duplicate_or_resurrected_capacity` > 0 |
| `mutant_release_without_unprepare` | Active leases can complete or be reclaimed without both evidence facts; active planned-end reclaim is allowed. | C3 `premature_release` > 0 |

The mutants are constructed negative controls, not candidate designs. Each
differs from the contract arm by one explicit rule in `main.go`.

## Invariants and counters

Counters count explored transition edges that violate the invariant, not
distinct states.

| Invariant | Counter | Violation on a transition |
|---|---|---|
| C1 binding-time safety | `c1_unsafe_admit` | An `Admit` transition is allowed while the raw abstract gate or feasibility check rejects the snapshot. |
| C2 allocation non-reinterpretation | `c2_duplicate_or_resurrected_capacity` | An `Admit` transition pushes live lease commitments on a card over 2 slices or 2,048 MiB, or a terminal pod phase changes to another phase. |
| C3 terminal occupancy and conservation | `c3_premature_release` | An active lease becomes terminal without both `pod_gone` and `device_released` evidence, or a terminal pod changes phase. |
| C5 reservation and time-window semantics | `c5_window_violation` | An active lease is returned by `ReclaimDue` at its planned end without a hard end, or an `Admit`/`Activate` transition first pushes the time-indexed live occupancy on a card over capacity. |

Terminal absorption is checked defensively even though the enumerated actions
do not provide a transition out of a terminal state.

## Hypotheses and criteria

- **H1 (contract safety).** The `contract` arm has zero violations in every
  counter and `violations_total = 0`; verdict `pass`.
- **H2 (gate mutant).** `mutant_ignore_gate` has
  `c1_unsafe_admit > 0`; verdict `violation_detected`.
- **H3 (commitment mutant).** `mutant_ignore_commitments` has
  `c2_duplicate_or_resurrected_capacity > 0`; verdict `violation_detected`.
- **H4 (release mutant).** `mutant_release_without_unprepare` has
  `c3_premature_release > 0`; verdict `violation_detected`.
- **H5 (determinism).** Two runs produce byte-identical CSV files with the same
  SHA-256; exact reachable-state, transition, depth, and per-counter numbers
  are pinned in `main_test.go`.
- **V0 (bounds).** The state, transition, and depth guards are not exceeded.
  If any guard is exceeded, the runner fails closed instead of writing a
  truncated result.

A mutant with zero violations is a failed negative control and fails the
runner and tests. A non-zero contract violation is a failed hypothesis. The
CSV is written before the verdict check so all arm rows remain inspectable.

## Reporting rules

- Copy summary numbers from `data/contract-model.csv`; do not round or invent
  counts.
- Report the abstract-model result separately from the production conformance
  tests.
- State the boundary: finite abstract transition system, no production code
  model-checking, no real cluster or GPU, no proof.
- Do not add this page to shared indexes from this directory; registration is
  handled by the repository index owner.

## Reproduce

```bash
go run ./experiments/contract-model -out experiments/contract-model/data/contract-model.csv
go test ./experiments/contract-model -v
```

The second run writes to a temporary file; `TestRepeatability` and the
evidence page record byte equality. The provenance sidecar
`data/contract-model.csv.meta.json` is written by
`experiments/internal/artifactmeta` for the CSV path above and the runner
command shown in the first line.
