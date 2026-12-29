# Contract model v2: bounded refinement models and negative controls

## Claim

On the pre-registered finite transition systems in
`experiments/contract-model-v2/README.md`, all six `contract` rows have zero
violations, and all 13 constructed mutant rows trigger their expected
violation counter. The check is a bounded abstract-model result, not a
machine-checked proof and not model checking of production code.

Exact summary: the contract rows cover 1,322 reachable states and 24,168
explored transitions total across the six models; every contract counter is
zero. The `safety_gate` stale-low mutant admits 14 true-shortfall edges and 50
stale-measured edges; the window mutants detect 10 hold overlaps, 14
planned-end projections, and 6 unevidenced hard-end projections; the evidence
mutant detects 72 premature releases; recovery detects 48 terminal
resurrections and 80 identity reinterpretations; device/ownership detects 320
conflicts, 400 ownership overlaps, and 56 stale-generation adopts; the bounded
progress contract has zero deadlocks and zero fail-closed violations while
`mutant_no_timeout` exposes 6 deadlock states and
`mutant_ignore_terminal_live_pod` exposes 60 fail-closed violations.

## Setup

The pre-registered bounds and rules are in
`experiments/contract-model-v2/README.md`. Six small models avoid a single
state explosion:

- `safety_gate`: one card, one request, clock ticks `1..3`, five finite value
  profiles, fresh/stale-flag/old/future/missing timestamps, bounded fresh
  measurement error `128 MiB`, margin `128 MiB`, declared and measured
  freshness, and C1 gate/feasibility admission.
- `safety_window`: one unit-capacity card, two lease slots, ticks `1..3`,
  horizon ticks `1..5`, pending hold `[c, c+2)`, execution `[c+1, c+2)`,
  hard-end projection only with both evidence bits, and C5 occupancy checks.
- `safety_evidence`: one unit-capacity card, two slots, pending/active plus
  released/expired/failed, and independent Pod-gone/device-released evidence
  requiring both before active terminal release.
- `safety_recovery`: one lease with live/durable state, crash/restore,
  capacity-return-once, adopt/replay identity, and terminal resurrection
  detection.
- `safety_device`: two statically owned cards (lease card 0, DRA card 1), two
  binding slots, card-level/partition/device identity, claim/allocation
  identity tags, pool generation `1..2`, single binding-table conflict checks,
  and static ownership checks.
- `progress_queue`: one bounded queue entry, clock `0..4`, timeout two ticks,
  one replan, Pod-gone/device-release observations, cancel, terminal-live-Pod
  fail-closed, and finite deadlock detection.

There are no seeds or sampled grids. Every arm is deterministic breadth-first
search from one fixed initial state. Global fail-closed guards are 200,000
reachable states, 4,000,000 applied transitions, and depth 48 per arm; a
guard error exits non-zero without writing a truncated CSV. No network, GPU,
cluster, registry, or credential material is used.

## Baseline

The baseline is the pre-registered `contract` arm in each model with every
rule active. Constructed mutants are negative controls that change one rule
switch and expect the pre-registered counter to be positive. The production
conformance tests are a separate baseline: they call existing production
functions from source commit
`6dc9f130fb88c247dcc36a44c82ad9b8c1aa8df5` on small enumerated inputs and are
not included in CSV counts.

The artifact was generated with Go `1.27.5 windows/amd64`. The checked-in
`artifactmeta/v1` sidecars beside the primary and repeat CSVs record source
commit `6dc9f130fb88c247dcc36a44c82ad9b8c1aa8df5` with a clean working tree,
generated 2026-12-21T06:23:55Z and 2026-12-21T06:23:56Z.

## Result

Copied from `experiments/contract-model-v2/data/contract-model-v2.csv`:

| Model | Arm | Reachable states | Transitions | Max depth | C1 | C2 | C3 | C5 | Progress deadlock | Progress fail-closed | Total | Verdict |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|
| `safety_gate` | `contract` | 313 | 21,630 | 4 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | pass |
| `safety_gate` | `mutant_ignore_age` | 363 | 21,680 | 4 | 50 | 0 | 0 | 0 | 0 | 0 | 50 | violation_detected |
| `safety_gate` | `mutant_ignore_declared_age` | 333 | 21,650 | 4 | 20 | 0 | 0 | 0 | 0 | 0 | 20 | violation_detected |
| `safety_window` | `contract` | 92 | 134 | 12 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | pass |
| `safety_window` | `mutant_ignore_hold` | 310 | 626 | 12 | 0 | 0 | 0 | 10 | 0 | 0 | 10 | violation_detected |
| `safety_window` | `mutant_free_at_planned_end` | 106 | 166 | 12 | 0 | 0 | 0 | 14 | 0 | 0 | 14 | violation_detected |
| `safety_window` | `mutant_ignore_hard_end_evidence` | 98 | 148 | 12 | 0 | 0 | 0 | 6 | 0 | 0 | 6 | violation_detected |
| `safety_evidence` | `contract` | 56 | 96 | 6 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | pass |
| `safety_evidence` | `mutant_release_without_unprepare` | 56 | 168 | 6 | 0 | 0 | 72 | 0 | 0 | 0 | 72 | violation_detected |
| `safety_recovery` | `contract` | 138 | 342 | 8 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | pass |
| `safety_recovery` | `mutant_resurrect_terminal_on_restore` | 210 | 546 | 8 | 0 | 48 | 0 | 0 | 0 | 0 | 48 | violation_detected |
| `safety_recovery` | `mutant_ignore_replay_identity` | 138 | 422 | 8 | 0 | 80 | 0 | 0 | 0 | 0 | 80 | violation_detected |
| `safety_device` | `contract` | 204 | 1,012 | 5 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | pass |
| `safety_device` | `mutant_ignore_device_conflict` | 400 | 2,304 | 5 | 0 | 320 | 0 | 0 | 0 | 0 | 320 | violation_detected |
| `safety_device` | `mutant_ignore_ownership` | 600 | 3,336 | 5 | 0 | 400 | 0 | 0 | 0 | 0 | 400 | violation_detected |
| `safety_device` | `mutant_adopt_stale_generation` | 204 | 1,068 | 5 | 0 | 56 | 0 | 0 | 0 | 0 | 56 | violation_detected |
| `progress_queue` | `contract` | 519 | 954 | 12 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | pass |
| `progress_queue` | `mutant_no_timeout` | 519 | 942 | 13 | 0 | 0 | 0 | 0 | 6 | 0 | 6 | violation_detected |
| `progress_queue` | `mutant_ignore_terminal_live_pod` | 529 | 1,014 | 12 | 0 | 0 | 0 | 0 | 0 | 60 | 60 | violation_detected |

Non-zero detail counters copied from the same CSV:

| Model / Arm | Detail counter | Count |
|---|---|---:|
| `safety_gate` / `mutant_ignore_age` | `c1_true_shortfall` | 14 |
| `safety_gate` / `mutant_ignore_age` | `c1_stale_measured` | 50 |
| `safety_gate` / `mutant_ignore_declared_age` | `c1_stale_declared` | 20 |
| `safety_recovery` / `mutant_resurrect_terminal_on_restore` | `c2_terminal_resurrection` | 48 |
| `safety_recovery` / `mutant_ignore_replay_identity` | `c2_identity_reinterpretation` | 80 |
| `safety_device` / `mutant_ignore_ownership` | `c2_authority_overlap` | 400 |
| `safety_device` / `mutant_adopt_stale_generation` | `c2_stale_generation` | 56 |

`c1_measured_shortfall` is 0 in every row. Detail counters are subsets or
diagnostics of main counters and are not added again to `total_violations`.

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 C1/C2/C3/C5 safety | every contract row has zero violations | six contract rows, 0 each | **supported** |
| H2 C1 mutants | stale-measured and stale-declared mutants trigger C1 | 50 stale-measured / 14 true-shortfall; 20 stale-declared | **supported** |
| H3 C2/C3/C5 mutants | each mutant triggers its expected counter | 10, 14, 6, 72, 48, 80, 320, 400, 56 | **supported** |
| H4 bounded progress | contract has 0 deadlock / 0 fail-closed; no-timeout and live-Pod mutants trigger | 0; 6 deadlocks; 60 fail-closed | **supported** |
| H5 determinism | two runs byte-identical with pinned SHA-256 | identical bytes, SHA-256 below | **supported** |

Both runs produced the same SHA-256:
`8954a71c66a6a584ec0af7190770e3ee59d2ebb4a83fdb4826bebff5638afd21`.
`cmp` found no byte difference between the committed CSV and the repeat run.
`main_test.go` pins this hash, the 19 arm rows, every counter, depth,
reachable-state and transition count, and every verdict; `TestRepeatability`
also compares two in-process renders byte for byte.

Production conformance tests in `conformance_test.go` passed separately:
existing `reconcile.Gate.Check` freshness/aging/declared/error-bound
enumeration; `feasibility.Checker` hard constraints and strict form policy;
default `placement.PlanWindows` pending-hold retention, active planned-end
retention, half-open windows and legacy hard-end projection; `preempt`
eviction lifecycle requiring both Pod-gone and device-release evidence over
enumerated observation sequences; `lease.Manager` terminal absorption and
restore, `lease.EffectiveCard`/`OverlaysCardSnapshot`, and existing
`BindWithOptions` claim/Pod identity conflicts; `dra` exact-device,
generation bump/re-prepare, exact-device protection and static ownership
manifest checks. These are small-input property tests, not model checking, and
their results are not part of the CSV numbers.

## Boundary

- Bounded abstract models only. No production code was model-checked, no
  machine-checked proof is claimed, and the numbers are counts of abstract
  reachable states, applied transitions, or deadlock states, not production
  incident rates or real-cluster measurements.
- No real GPU, node, cluster, network, or registry is accessed. Telemetry is a
  finite abstraction; `safety_gate` shows bounded-error/freshness behavior
  under its finite profiles and does not cover forged sensors, hidden
  workloads, or real quantization/noise.
- `safety_window` and `safety_evidence` model strict rules that are stricter
  than some production defaults. Existing default `PlanWindows` retains live
  pending-hold projection and legacy hard-end projection without a terminal
  evidence parameter, and default lease release does not require terminal
  evidence; the opt-in strict integration landed later through ADR 0020/0021
  and conformance tests exercised the APIs available at this model's creation
  commit. Audit found that this frozen v2 abstraction still allowed an active
  hard-ended lease to free before terminalization and allowed capacity return
  to survive restore; those gaps are modeled and corrected in
  [contract-model-v4](contract-model-v4.md). The frozen v2 CSV/hash is
  unchanged historical evidence.
- `safety_device` models static disjoint card ownership through one finite
  binding table; it does not model a shared atomic occupancy database between
  the lease authority and DRA, multi-host fencing, or real DRA/kubelet
  isolation. Those remain outside the contract under the A1/A5 boundary.
- `safety_recovery` treats durable state as the restore source and checks
  terminal resurrection, identity guards, crash/restore, and capacity-return
  once. It does not prove arbitrary filesystem/journal crash consistency,
  partial-write behavior, or multi-replica HA.
- `progress_queue` checks only that no reachable nonterminal state has zero
  applied outgoing transitions in the bounded graph under the included
  honest-progress environment and two-tick timeout. It does not claim general
  liveness, starvation freedom, fairness, permanent Pod/Node failure handling,
  unbounded queue progress, or HA. The no-timeout mutant demonstrates a stuck
  bounded state, not an empirical failure mode.
- Mutants are constructed negative controls, not candidate designs. A missed
  mutant is a failed negative control; a non-zero contract row is a failed
  hypothesis.

## Reproduce

```bash
gofmt -w experiments/contract-model-v2/*.go
go vet ./experiments/contract-model-v2
go run ./experiments/contract-model-v2 -out experiments/contract-model-v2/data/contract-model-v2.csv
sha256sum experiments/contract-model-v2/data/contract-model-v2.csv
go run ./experiments/contract-model-v2 -out experiments/contract-model-v2/data/contract-model-v2-repeat.csv
cmp experiments/contract-model-v2/data/contract-model-v2.csv experiments/contract-model-v2/data/contract-model-v2-repeat.csv
go test -race -count=1 ./experiments/contract-model-v2
```

Expected data path:
`experiments/contract-model-v2/data/contract-model-v2.csv`; 20 CSV lines
(header plus 19 arm rows); SHA-256
`8954a71c66a6a584ec0af7190770e3ee59d2ebb4a83fdb4826bebff5638afd21`.
