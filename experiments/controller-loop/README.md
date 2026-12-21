# Reservation controller loop matrix

**Question.** When the real `reservation-controller` `Controller.Reconcile`
loop is driven only through its exported fields (`QueueFile`,
`NotificationFile`, `SnapshotPath`, `Runtime`, `PodStartTimeoutMillis`,
`StrictHardEnd`) with deterministic fake admission and Kubernetes runtime
surfaces, do the contract paths reach a terminal state while the controlled
mutant harness paths remain stuck, and does legacy hold an active lease past
the strict hard end?

This experiment complements [controller-progress](../controller-progress/README.md):
that study calls queue methods directly, while this one runs the actual
controller reconcile pass, its queue/outbox persistence, status lease sync,
runtime starting/active/cancelling branches, activation, strict hard end, and
crash adoption.

## Fixed inputs

- Card `card-a` on `node-a`: one whole-card slice, 4,096 MiB, measured sample
  at the seed clock; one 4,096 MiB Pod per run, duration 1,000 ms.
- Request `req-S` with earliest start `base + 1,000` where
  `base = 10,000 + 1,000*seed`; seeds 1, 2, 3.
- Controller settings: hold-before 500 ms, reminder lead 1,000 ms, search
  horizon 100,000 ms, gate max age 100,000 ms, no SMTP sender (outbox remains
  dry-run and deterministic), `PodStartTimeoutMillis=500`.
- The fake admission client records leases and activation/unreserve calls in
  memory; the fake runtime records Pod observation, hold, stop, and claim
  deletion. No clock or network variability enters the CSV.

## Arms and scenarios

| Scenario | Contract arm | Negative arm |
|---|---|---|
| `normal_lifecycle` | plan → hold → Pod → activate → external terminal lease sync → completed | `mutant_no_terminal_sync`: stops after activation; remains active |
| `pod_start_timeout` | unscheduled Pod times out → pending lease unreserved + claim deleted → replan/rehold → scheduled Pod → activate → completed | `mutant_no_replan`: stops after timeout reset; remains planned with no live lease |
| `crash_adoption` | queued request plus orphan pending reservation lease with matching allocation ID → adopted → activate → completed | — |
| `active_cancel_unprepare` | active cancel → Pod stop/deletion → wait for unprepare terminal lease → cancelled | `mutant_no_cancel_followthrough`: stops after `cancelling`; remains held |
| `strict_hard_end` | `StrictHardEnd=true`: stop Pod at hard end, wait for terminal evidence, completed | `legacy_default`: `StrictHardEnd=false`; active lease and Pod remain live at hard end |

Three seeds per row give 27 rows. The negative arms are harness-level
controls that omit the follow-through loop; production controller behavior is
not modified. The oracle records terminal state, stuck state, live-lease count,
activation/unreserve/stop/delete counts, and premature-release/safety
violations.

## Criteria

- All 27 rows have `oracle_violation=0`, `safety_violation=0`,
  `premature_release=0`, and `verdict=pass`.
- Every `contract` row reaches a terminal/oracle state with zero stuck state.
- Every negative/legacy arm records its pre-registered expected non-terminal
  state and `stuck=1` (legacy active retention at strict hard end; mutant
  skipped follow-through).
- Two runs in one test process produce byte-identical CSV.

## Run and reproduce

Normal test run (no repository writes):

```bash
cd plugins/kube-scheduler
go test -race -count=1 -run '^TestControllerLoopMatrix$' ./cmd/reservation-controller
```

Write the CSV to the experiment data path (path must stay under
`experiments/controller-loop/data`):

```bash
cd plugins/kube-scheduler
CONTROLLER_LOOP_OUT=experiments/controller-loop/data/controller-loop.csv \
  go test -count=1 -run '^TestControllerLoopMatrix$' ./cmd/reservation-controller
```

The runner is a Go test in the controller package because the controller and
its fake surfaces are `package main`; moving production files to make the
package importable would be a larger, riskier refactor. The experiment data,
pre-registration, and provenance stay in this directory.

## Boundary

- Deterministic synthetic one-card, single-process runs; no Kubernetes API
  server, kubelet, real admission HTTP service, real DRA/CDI, GPU, or cluster.
- Fake runtime stops/completes the lease synchronously to model kubelet
  unprepare; it does not test the real kubelet/prepare/unprepare timing or
  Kubernetes controller-runtime.
- `crash_adoption` models an orphan pending lease in memory; it is not an OS
  crash or process restart.
- No throughput/latency/HA claim.
