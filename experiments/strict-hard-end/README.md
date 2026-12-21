# Strict hard-end isolation experiment

> Status: pre-registered ｜ recorded 2026-12-21.
>
> This file fixes the question, inputs, grid, arms, metrics, hypotheses,
> criteria, and reporting rules before the first recorded run. The runner and
> tests exist in this directory; the recorded CSV and sidecar are added in a
> later clean-commit freeze step. A later criterion change is a new
> pre-registration.

## Question

When the same active lease is past its announced `HardEndMillis`, does the
production placement planner's legacy hard-end projection schedule a new pod at
that timestamp without terminal evidence, while opt-in `StrictHardEnd` keeps
the capacity occupied until an explicit terminal state is observed? Once the
lease is actually terminal (`released`), do both arms admit the pod normally?
This isolates the C5 hard-end projection from the combined-arm evidence gating
and hold-safe planning found in `integrated-stress`.

This is a deterministic local planner trace over synthetic lease states. It is
not a controller, scheduler, cluster, GPU, or real workload measurement.

## Fixed inputs

| Input | Value |
|---|---|
| Card | `node-a/card-0`, 4 slices, 8,192 MiB, timeslice form |
| Incoming pod | 1 slice, 1,024 MiB, duration 500 ms |
| Clock | `NowMillis` = 1,000, 1,200, 1,400 for seeds 1, 2, 3 |
| Search horizon | 10,000 ms from now |
| Hold before | 100 ms |
| Lease slices/memory | 4 slices, 8,192 MiB (full card) |
| Lease start | 500 ms |
| Lease hard/end timestamp | 2,000 ms |
| Request earliest start | now |
| Gate | margin 0 MiB, max sample age 1,000 ms, measured sample at 900 ms |
| Arms | `legacy_projection` (`StrictHardEnd=false`), `strict_hard_end` (`StrictHardEnd=true`) |
| Lease states | `active_no_terminal_evidence` (active lease, `HardEndMillis=2000`); `terminal_released` (released lease ending at 2,000) |
| Seeds | 1, 2, 3 (fixed clock offsets; same lease/request identity) |
| Grid | 2 arms × 2 lease states × 3 seeds = 12 runs |

## Arms and oracle

- `legacy_projection` uses production `placement.PlanWindows` with
  `StrictHardEnd=false`. For an active lease with a future hard end, the legacy
  timeline projects release at `HardEndMillis` and can place the incoming pod
  at 2,000 ms even though no terminal evidence exists.
- `strict_hard_end` uses the same planner with `StrictHardEnd=true`. An active
  lease has no projected release and blocks the full card through the search
  horizon, so the incoming pod is rejected while the lease stays active.
- Both arms ignore terminal leases; when the lease is `released`, both schedule
  the incoming pod at `now`.
- Independent oracle (outside `PlanWindows`):
  - `booked` must be true for all legacy and terminal rows.
  - `booked` must be false for strict active rows.
  - `premature_reuse` is 1 when an active lease still exists and a booking is
    produced at/after the hard end without terminal evidence; it must be 0 in
    the strict arm and positive in the legacy-active negative control.
  - `wait_millis = max(0, start - now)` for booked rows; `0` when rejected.

## Metrics

```text
arm,lease_state,seed,now_millis,hard_end_millis,horizon_millis,booked,
start_millis,end_millis,wait_millis,premature_reuse,rejected,reason,
oracle_violation,verdict
```

A row passes when the independent oracle's expected booked/reuse values match
the production planner result and no oracle violation is counted. The legacy
active arm is a negative control: its booking at hard-end without evidence must
be reported as `premature_reuse=1` and still passes its arm contract (the
negative control demonstrates the legacy projection is unsafe under the strict
contract). A `contract_failed` row means the strict arm admitted premature
capacity, the legacy/terminal arm failed to schedule, or a row violated the
oracle.

## Hypotheses and criteria

- **H1 (isolation).** Legacy active rows produce a booking at exactly 2,000 ms
  with `premature_reuse=1`; strict active rows produce no booking with
  `premature_reuse=0`. Both must hold in all 3 seeds.
- **H2 (terminal parity).** Released-lease rows produce a booking at `now` in
  both arms with `waited_millis=0` and `premature_reuse=0`.
- **H3 (cost).** Strict hard end rejects every active row in this grid; the
  cost is recorded as 3 rejected requests versus 0 in legacy, not hidden as a
  tie. This is a bounded single-card cost observation, not a general
  throughput claim.

## Boundary

- Synthetic single-card planner trace; no controller runtime, Pod, kubelet,
  DRA driver, admission service, cluster, GPU, or real lease evidence is
  involved.
- `HardEndMillis=2000` is a planner input and does not prove a lease was
  actually stopped; the experiment measures projection semantics only.
- The grid has one card, one full-card lease, and one incoming pod; it says
  nothing about multi-card packing, gang scheduling, or real workloads.
- No production default changes: `StrictHardEnd` remains opt-in and default
  false; old frozen artifacts are untouched.

## Frozen result

Recorded CSV SHA-256: `d05b0cedb7b2a87fbce481366914d929b456c76b7096e20825dadb531781f56a` (repeat identical). 12 rows; legacy active rows book at hard end with 3 premature-reuse cells while strict rejects all 3 active rows and both arms book terminal rows at now with zero wait.
Sidecars record source commit `693325b0552ba63558f0f9ac7308166837ba9905` with clean tree state.

## Reproduce

```bash
go run ./experiments/strict-hard-end -out experiments/strict-hard-end/data/strict-hard-end.csv
go run ./experiments/strict-hard-end -out experiments/strict-hard-end/data/strict-hard-end-repeat.csv
sha256sum experiments/strict-hard-end/data/strict-hard-end.csv experiments/strict-hard-end/data/strict-hard-end-repeat.csv
go test -race -count=1 ./experiments/strict-hard-end
go vet ./experiments/strict-hard-end
```
