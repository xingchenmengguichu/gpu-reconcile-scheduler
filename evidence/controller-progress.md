# Reservation controller-progress experiment

> Module: C4 bounded progress evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-21.
>
> Pre-registration: `experiments/controller-progress/README.md` ｜ Frozen CSV: `experiments/controller-progress/data/controller-progress.csv` ｜ Sidecar: `experiments/controller-progress/data/controller-progress.csv.meta.json`.

## Claim

Using the production `pkg/reservation.Queue` and planner in a bounded
deterministic controller loop, the contract arm reaches a terminal state in
all 12 cells (normal, hold-failure replan, deadline rejection, and restart
adoption) with zero stuck/deadlock states. Controlled mutants that omit
replanning after a hold failure or omit cancel/release after a held booking
reach the expected stuck/deadlock states (12 mutant cells), showing that the
bounded loop can distinguish progress from stuck states. No oracle violations
occur.

## Setup

- Card `node-a/card-a`, 4 slices, 4,096 MiB; one 1-slice/1,024 MiB Pod per
  run, duration 500 ms; seeds 1–3 shift the deterministic clock by 100 ms.
- Arms: `contract`, `mutant_no_replan`, `mutant_no_cancel`; four scenarios:
  `normal`, `hold_failure_replan`, `deadline_reject`, `restart_adopt`.
- Grid: 3 arms × 4 scenarios × 3 seeds = 36 runs; six-step bound per run.
- `HoldDueWith` and `CancelAndRelease` are called directly with synthetic
  acquirer/releaser objects; `restart_adopt` reopens the persisted queue file
  before cancellation. The oracle table is external to Queue logic.

## Baseline

- The contract arm implements the bounded control loop: initial `ReplanSafe`,
  `HoldDueWith`, one replan after hold failure, optional queue reopen, and
  `CancelAndRelease` for held bookings. Mutant arms differ only by removing
  one recovery/cancel action.

## Result

- Frozen raw CSV SHA-256:
  `bba77b138b298219cd084382efadfb71c1a7f509224b24981206c26b979c859c`
  (36 data rows + header); repeat bytes are identical.
- Contract arm: 12/12 `pass`; normal/restart cancel in one step, hold-failure
  recovers in two steps, deadline rejects in one step; zero stuck/deadlock and
  one release call for held scenarios.
- `mutant_no_replan`: 3/3 `hold_failure_replan` cells remain `planned` with
  stuck/deadlock after the step budget; other 9 cells match contract behavior.
- `mutant_no_cancel`: 9/9 non-deadline cells remain `held` with
  stuck/deadlock and zero release calls; 3/3 deadline cells still reject.
- All 36 rows pass the independent oracle; deterministic output verified.

## Boundary

- Local single-process queue and synthetic fake releaser; no Kubernetes
  controller runtime, actual Pod/claim creation, timeout timer, DRA, admission
  HTTP, cluster, GPU, or HA. `HoldDueWith` and `CancelAndRelease` are tested
  directly; controller runtime lifecycle and PodStartTimeout/unprepare paths
  are covered separately by nested controller tests, not by this CSV.

## Reproduce

```bash
go run ./experiments/controller-progress -out experiments/controller-progress/data/controller-progress.csv
go run ./experiments/controller-progress -out experiments/controller-progress/data/controller-progress-repeat.csv
sha256sum experiments/controller-progress/data/controller-progress.csv experiments/controller-progress/data/controller-progress-repeat.csv
go test -race -count=1 ./experiments/controller-progress
```
