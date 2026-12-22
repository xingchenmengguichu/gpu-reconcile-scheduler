# Contract model v5: interleaving, durability, and hold-window models

> Status: pre-registered runner; last updated: 2026-12-22.
>
> Deterministic local bounded checks over synthetic abstractions. Not a
> machine-checked proof, not model checking of production code, and not
> evidence about real clusters, GPUs, etcd deployments, or hardware.

## Question

Under explicit finite bounds and fail-closed search caps, do the four
interleaving/durability models below keep their contract invariants at zero
violations while each constructed negative-control arm reaches at least one
violation of its designated primary counter?

## Grid

Four models, four contract arms, ten negative-control arms: **14 rows** total.
Every row starts from one fixed initial state and performs deterministic
breadth-first exploration with fail-closed limits (200,000 states, 4,000,000
transitions, depth 48). No clocks, seeds, or external services are used.

| Model | Bounded state | Contract invariant | Arms and expected primary counter |
|---|---|---|---|
| `activation_interleaving` | Pending activation with snapshot/device generations 1..2, check records, active/rejected flags | An activation accepted after a check must see the same snapshot and device generations; a concurrent change rejects instead of activating stale state | `contract`; `mutant_commit_after_change`; `mutant_ignore_device_change`; `mutant_ignore_snapshot_change` → `activation_interleaving_violation` |
| `preempt_two_phase_crash` | Active/draining/terminal victim, PodGone/DeviceReleased, durable terminal, capacity return, crashed/restored flags | Capacity returns only after both release facts and a durable terminal state; a restored durable terminal is never resurrected; non-durable crash loses terminal state | `contract`; `mutant_free_on_pod_gone_only`; `mutant_free_before_terminal_durable`; `mutant_resurrect_terminal_on_restore` → `preempt_two_phase_crash_violation` |
| `commit_uncertain_retry` | Idle/in-flight/uncertain/done request, durable record, live-lease count, lost/duplicate flags | A durable commit survives an unknown acknowledgement and a retry returns the same single lease without loss or duplication | `contract`; `mutant_duplicate_on_retry`; `mutant_drop_durable_on_uncertain` → `commit_uncertain_retry_violation` |
| `hold_interval_planning` | Earlier execution end 4, hold-before 2, duration 2, candidate start 0..8 | Hold-safe planning accepts a candidate only when the full hold interval and execution window are disjoint from the earlier booking | `contract`; `mutant_ignore_hold_interval`; `legacy_ignore_hold_interval` → `hold_interval_planning_violation` |

## Criteria and boundaries

- Contract arms must have zero primary/total violations and `verdict=pass`.
- Negative controls must have a positive primary counter and
  `verdict=violation_detected`; a missed negative control fails the run without
  writing a CSV.
- These are constructed single-rule negative controls, not a production
  mutation campaign. `hold_interval_planning` is a planning-rule profile model,
  not a multi-request scheduler. No real time, GPU, DRA, or etcd behavior is
  modeled.
- Frozen v2/v3/v4 artifacts are unchanged historical evidence.

## Reproduce

```bash
go run ./experiments/contract-model-v5 -out experiments/contract-model-v5/data/contract-model-v5.csv
go test -race -count=1 ./experiments/contract-model-v5
```
