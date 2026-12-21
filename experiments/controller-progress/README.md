# Reservation controller progress and stuck-state experiment

> Status: pre-registered ｜ recorded 2026-12-21.
>
> This file fixes the question, inputs, grid, arms, metrics, hypotheses,
> criteria, and reporting rules before the first recorded run. The runner and
> tests exist in this directory; the recorded CSV and sidecar are added in a
> later clean-commit freeze step. A later criterion change is a new
> pre-registration.

## Question

Using the production `pkg/reservation.Queue` and planner APIs under a fixed
step budget, do the normal and failure-recovery reservation paths make
progress from request to terminal state, and does omitting replan or cancel
leave a deterministic stuck/deadlock state that a bounded progress check can
detect? This is the C4 production-primitive progress experiment; it is local
state-machine/progress evidence, not a cluster controller or HA claim.

## Fixed inputs

| Input | Value |
|---|---|
| Card | `node-a/card-a`, 4 slices, 4,096 MiB, timeslice |
| Pod | 1 slice, 1,024 MiB, duration 500 ms |
| Seeds | 1, 2, 3 (fixed clock offsets `1000 + seed*100` ms) |
| Hold before | 100 ms |
| Search horizon | 5,000 ms |
| Step budget | 6 bounded steps per run |
| Arms | `contract`, `mutant_no_replan`, `mutant_no_cancel` |
| Scenarios | four fixed scenarios below |
| Grid | 3 arms × 4 scenarios × 3 seeds = 36 runs |

Scenarios:

1. `normal`: request is planned, acquired through `HoldDueWith`, then cancelled
   and released through `CancelAndRelease`.
2. `hold_failure_replan`: first `HoldDueWith` acquire returns an error; the
   contract arm replans and retries, while `mutant_no_replan` skips the replan
   and leaves the failed booking unresolved.
3. `deadline_reject`: a request whose deadline precedes its earliest completion
   is rejected by `ReplanSafe`, reaching a terminal `rejected` state with no
   lease to release.
4. `restart_adopt`: a held booking is persisted, reopened with
   `reservation.NewQueue`, then cancelled/released; the contract arm must
   finish from persisted state.

## Arms and independent oracle

- `contract`: executes the fixed loop: replan -> hold due -> on hold failure
  replan once -> cancel/release when a held booking exists; stops after 6
  steps or when the booking is terminal.
- `mutant_no_replan`: same loop but skips the one replan after `EventHoldFail`.
- `mutant_no_cancel`: same loop but skips `CancelAndRelease` after a held
  booking.

Independent expected outcomes (oracle outside the Queue): contract must reach
`cancelled` or `rejected` with `stuck=0`, `deadlock=0`; `mutant_no_replan` must
be stuck/deadlocked only in `hold_failure_replan`; `mutant_no_cancel` must be
stuck/deadlocked in scenarios that create a held booking (`normal`,
`hold_failure_replan`, `restart_adopt`). A mutant that happens to progress is
reported as `mutant_missed`/oracle violation, not hidden.

## Metrics

```text
scenario,arm,seed,rejected,held,terminal_state,steps,stuck,deadlock,
release_calls,event_count,oracle_violation,verdict
```

- `rejected`: 1 if `ReplanSafe` emitted `reservation_rejected` for the request.
- `held`: 1 if a pending lease was acquired for the booking.
- `terminal_state`: final production booking state (`cancelled`, `rejected`,
  `held`, `planned`, or empty).
- `steps`: number of bounded loop steps executed (0..6).
- `stuck`/`deadlock`: 1 when the step budget ends with a nonterminal live
  booking; the mutant detection is intentional, not a test failure.
- `release_calls`: number of `UnreserveWithRequestID` calls made by the fake
  releaser.
- `event_count`: production events emitted during the run.
- `oracle_violation`/`verdict`: independent expected-outcome comparison.

## Hypotheses and criteria

- **H1 (contract progress).** In all 12 contract cells, the booking reaches a
  terminal state within the step budget, with zero stuck/deadlock and zero
  oracle violations.
- **H2 (failure recovery).** `hold_failure_replan` under `contract` emits a
  hold-failure event, performs the bounded replan, then releases a held lease;
  under `mutant_no_replan` it is stuck/deadlocked in all 3 seeds.
- **H3 (cancel progress).** Under `mutant_no_cancel`, every held-booking
  scenario remains held/stuck in all 3 seeds, while `deadline_reject` still
  reaches rejected with zero release calls.
- **H4 (restart adoption).** The `restart_adopt` contract arm preserves the
  held lease across `NewQueue` reopen and reaches `cancelled` with one release
  call in all 3 seeds.

## Boundary

- Local single-process `reservation.Queue` plus in-memory fake lease client;
  no Kubernetes controller runtime, pod, DRA claim, admission HTTP, cluster,
  HA, or wall-clock timer.
- `HoldDueWith` and `CancelAndRelease` are called directly with synthetic
  clock/handlers. `PodStartTimeout` and unprepare-edge timings live in the
  nested reservation-controller tests, not in this queue-level grid.
- Mutants are experiment-local wrappers around the real Queue loop; no
  production default is changed.
- Results are deterministic bounded-progress checks, not a termination proof
  or fairness guarantee for arbitrary workloads.

## Frozen result

Recorded CSV SHA-256: `bba77b138b298219cd084382efadfb71c1a7f509224b24981206c26b979c859c` (repeat identical). 36 rows; 12/12 contract cells reach a terminal state, mutant no-replan deadlocks on 3 hold-failure cells, mutant no-cancel sticks on 9 held cells.
Sidecars record source commit `693325b0552ba63558f0f9ac7308166837ba9905` with clean tree state.

## Reproduce

```bash
go run ./experiments/controller-progress -out experiments/controller-progress/data/controller-progress.csv
go run ./experiments/controller-progress -out experiments/controller-progress/data/controller-progress-repeat.csv
sha256sum experiments/controller-progress/data/controller-progress.csv experiments/controller-progress/data/controller-progress-repeat.csv
go test -race -count=1 ./experiments/controller-progress
go vet ./experiments/controller-progress
```
