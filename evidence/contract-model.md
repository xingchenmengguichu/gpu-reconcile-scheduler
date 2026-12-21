# Contract model: bounded transition system and negative controls

## Claim

On the bounded abstract transition system pre-registered in
[`experiments/contract-model/README.md`](../experiments/contract-model/README.md),
the contract arm has 0 invariant violations across 18,792 reachable states and
254,352 explored transitions. Each constructed mutant is detected:
`mutant_ignore_gate` has 2,208 unsafe admits, `mutant_ignore_commitments` has
360 duplicate-or-resurrected-capacity violations, and
`mutant_release_without_unprepare` has 54,000 premature releases. The model is
an abstract bounded check, not a machine-checked proof of production code.

## Setup

The model is pre-registered in `experiments/contract-model/README.md`. It has
2 cards (2 slices and 2,048 MiB each), 2 requests (1 slice and 1,536 MiB
each), clock ticks 1 and 2, and a 1-tick reservation window. Each card has 6
decision-time snapshot classes; each pod has 9 phases. The cartesian upper
bound is 41,472 states. Breadth-first exploration guards 200,000 states,
4,000,000 transitions, and depth 32 and fails closed if a guard is exceeded.

- `contract`: gate, feasibility, live capacity, evidence, and planned-end
  guards are active.
- `mutant_ignore_gate`: admission ignores the measured gate and freshness
  classes.
- `mutant_ignore_commitments`: admission ignores live lease commitments and
  window occupancy.
- `mutant_release_without_unprepare`: active leases complete or are reclaimed
  without both `pod_gone` and `device_released` evidence, and active leases can
  be reclaimed at their planned end.

The mutants are constructed negative controls. Production conformance tests in
`conformance_test.go` separately call actual `pkg/reconcile`, `pkg/lease`,
`pkg/placement`, and `pkg/preempt` functions on enumerated small inputs. Those
property tests are not model-checking and their results are not part of the
CSV counts.

## Result

Copied from `experiments/contract-model/data/contract-model.csv`:

| Arm | Reachable states | Transitions | Max depth | C1 unsafe admit | C2 duplicate or resurrected capacity | C3 premature release | C5 window violation | Total violations | Verdict |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---|
| `contract` | 18,792 | 254,352 | 11 | 0 | 0 | 0 | 0 | 0 | pass |
| `mutant_ignore_gate` | 18,792 | 256,560 | 11 | 2,208 | 0 | 0 | 0 | 2,208 | violation_detected |
| `mutant_ignore_commitments` | 27,792 | 387,552 | 11 | 0 | 360 | 0 | 360 | 720 | violation_detected |
| `mutant_release_without_unprepare` | 18,792 | 310,368 | 11 | 0 | 0 | 54,000 | 8,064 | 62,064 | violation_detected |

Hypotheses:

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 contract safety | every counter is zero | 0 violations | **supported** |
| H2 gate mutant | C1 `unsafe_admit` > 0 | 2,208 | **supported** |
| H3 commitment mutant | C2 `duplicate_or_resurrected_capacity` > 0 | 360 | **supported** |
| H4 release mutant | C3 `premature_release` > 0 | 54,000 | **supported** |
| H5 determinism | two runs byte-identical, same SHA-256 | identical bytes | **supported** |

Both runs produced the same SHA-256:
`c7c68ada56cd44449ba255789ccb91855972fd6d97206fc787e749e5e4c2400b`.
The parsed criterion values and exploration counts are pinned in
`experiments/contract-model/main_test.go`. The sidecar
`experiments/contract-model/data/contract-model.csv.meta.json` records the
same artifact hash, source commit `7f1ef877ef0c1fb41346c68879782a56ac5fd9d5`,
and working-tree state `dirty` at generation time.

The production conformance tests in `conformance_test.go` also pass on their
enumerated small inputs: gate freshness and margin monotonicity including
`DeclaredMaxAgeMillis`, lease terminal absorption and effective-card
accounting, `PlanWindows` active-lease retention and execution-window
capacity, and `EvictionLifecycle` requiring both release observations before
rebind. These are separate from the abstract model results above.

## Boundary

- Bounded abstract model only; no production code was model-checked, and no
  machine-checked proof (Coq, Lean, TLA+, or similar) is claimed.
- No real GPU, node, cluster, network, or registry is used. The model has 2
  cards, 2 requests, 2 clock ticks, and finite snapshot classes.
- Telemetry is abstracted to decision-time snapshot classes; absolute sample
  timestamps and tick-driven sample aging are not modelled. The production gate
  timestamp arithmetic is exercised separately by small-input conformance
  tests.
- Active leases in the abstract model have no explicit hard end; the
  hard-ended projection case is covered by a production `PlanWindows` test,
  not by the abstract model.
- The mutants are constructed negative controls, not candidate designs or
  empirical failure rates. The counters measure violating explored transitions
  in this bounded model, not production incident counts.
- Production conformance tests enumerate small inputs; they are not exhaustive
  and do not prove production behavior. For `PlanWindows`, the enumerated
  check verifies each accepted booking's execution window against live leases,
  existing commitments, and earlier accepted commitments, plus active-lease
  retention; it does not assert that a booking's own pre-start hold interval
  is conflict-free against an earlier booking's execution window.
- The sidecar was generated from an uncommitted worktree (`working_tree_state:
  dirty`), so its source commit is the worktree HEAD before commit.

## Reproduce

```bash
go run ./experiments/contract-model -out experiments/contract-model/data/contract-model.csv
sha256sum experiments/contract-model/data/contract-model.csv
go test ./experiments/contract-model -v
```

Data path: `experiments/contract-model/data/contract-model.csv`. Expected:
4 arm rows plus header, contract row all zero, each mutant row with its
corresponding violation count, and SHA-256
`c7c68ada56cd44449ba255789ccb91855972fd6d97206fc787e749e5e4c2400b`.
