# Contract model v6: commit clock, strict slice accounting, and reset identity

> Status: pre-registered runner; last updated: 2026-12-22.
>
> Deterministic local bounded checks over synthetic abstractions. Not a
> machine-checked proof, not model checking of production code, and not
> evidence about real clusters, GPUs, etcd deployments, or hardware.

## Question

Under explicit finite bounds and fail-closed search caps, do the three models
below keep their contract invariants at zero violations while each constructed
negative-control arm reaches at least one violation of its designated primary
counter?

## Grid

Three models, three contract arms, eleven negative-control/mutant arms: **14
rows** total. Every row starts from one fixed initial state and performs
deterministic breadth-first exploration with fail-closed limits (200,000 states,
4,000,000 transitions, depth 48). No clocks, seeds, or external services are
used.

| Model | Bounded state | Contract invariant | Arms and expected primary counter |
|---|---|---|---|
| `activation_commit_clock` | Pending activation with entry/commit clocks 1..5 over two schedule scenarios; freshness and activation-window rules | An accepted activation must be fresh and within the scheduled/hard window at the commit clock, not the request entry clock | `contract`; `mutant_entry_clock_freshness`; `mutant_entry_clock_window`; `mutant_skip_freshness`; `mutant_skip_window` → `activation_commit_clock_violation` |
| `activation_slice_accounting` | Strict measured-slice card variants: known 0/1/2 used slices, unknown slices, negative used slices | Strict activation accepts only known, non-negative measured slice occupancy that fits the pod against slice capacity; unknown/negative/shortfall fail closed | `contract`; `mutant_accept_unknown`; `mutant_accept_negative`; `mutant_ignore_shortfall`; `legacy_ignore_slice_accounting` → `activation_slice_accounting_violation` |
| `reservation_reset_identity` | Request/booking present, Pod creation before UID persistence, same-name Pod reuse with a new UID, allocated claim | Reset never deletes a Pod whose UID is absent/mismatched, never deletes an allocated claim, and never drops the request/booking | `contract`; `mutant_delete_pod_by_name`; `mutant_delete_allocated_claim`; `mutant_drop_request_on_reset` → `reservation_reset_identity_violation` |

## Criteria and boundaries

- Contract arms must have zero primary/total violations and `verdict=pass`.
- Negative controls must have a positive primary counter and
  `verdict=violation_detected`; a missed negative control fails the run without
  writing a CSV.
- These are constructed single-rule negative controls, not a production
  mutation campaign. The commit-clock model uses discrete abstract clocks rather
  than wall time; the slice model models strict activation admission rather than
  telemetry parsing; the reset model abstracts Kubernetes Pod/claim lifecycle
  rather than running a real controller.
- Frozen v2/v3/v4/v5 artifacts are unchanged historical evidence.

## Reproduce

```bash
go run ./experiments/contract-model-v6 -out experiments/contract-model-v6/data/contract-model-v6.csv
go test -race -count=1 ./experiments/contract-model-v6
```
