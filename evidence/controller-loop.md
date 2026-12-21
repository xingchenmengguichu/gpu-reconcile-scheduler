# Reservation controller loop matrix

> Module: C4/C5 real reservation-controller loop evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-21.
>
> Pre-registration: `experiments/controller-loop/README.md` ｜ Frozen CSV: `experiments/controller-loop/data/controller-loop.csv` ｜ Sidecar: `experiments/controller-loop/data/controller-loop.csv.meta.json`.

## Claim

Driving the real reservation-controller `Controller.Reconcile` loop with a
fake clock, fake admission client, and fake workload runtime reaches the
pre-registered terminal state in all 15 contract rows (12 `completed`, 3
`cancelled`) with zero stuck state, zero premature releases, and zero safety
violations. Twelve negative-control/legacy rows remain in their expected
non-terminal states (3 active, 3 planned, 3 cancelling, 3 legacy active at
strict hard end), showing that the oracle distinguishes follow-through from
missing replan/cancel/evidence behavior. This is a deterministic single-process
fake-client study, not a cluster or real admission/DRA run.

## Setup

- One card `card-a` on `node-a`, 4,096 MiB whole-card slice; one 4,096 MiB Pod
  per run, duration 1,000 ms; seeds 1–3 shift the deterministic clock by
  1,000 ms; request `req-S` earliest start `base + 1,000`.
- Controller fields exercised: `QueueFile`, `NotificationFile`, `SnapshotPath`,
  `Gate`, `Scorer`, `HoldBeforeMillis=500`, `ReminderLead=1,000`,
  `SearchHorizon=100,000`, `Runtime`, `PodStartTimeoutMillis=500`, and
  `StrictHardEnd` for the hard-end contrast.
- Fake surfaces: an in-memory admission client implementing the controller's
  `AdmissionClient` methods and recording activation/unreserve calls; an
  in-memory workload runtime implementing acquire/ensure/observe/stop/delete
  claim operations.
- Scenarios/arms (3 seeds each): `normal_lifecycle` contract vs
  `mutant_no_terminal_sync`; `pod_start_timeout` contract vs
  `mutant_no_replan`; `crash_adoption` contract; `active_cancel_unprepare`
  contract vs `mutant_no_cancel_followthrough`; `strict_hard_end` strict
  contract vs `legacy_default`.
- Mutation is harness-level: negative arms stop the reconcile loop after a
  chosen transition instead of changing production controller behavior.

## Baseline

[controller-progress](../experiments/controller-progress/README.md) exercised
`pkg/reservation.Queue` methods directly with synthetic acquirer/releaser
callbacks. This study runs `Controller.Reconcile` itself, including queue/outbox
persistence, status-lease sync, runtime starting/active/cancelling branches,
PodStartTimeout reset, strict hard end, and orphan lease adoption.

## Result

- Frozen CSV SHA-256:
  `ddc73aa63bd7f0ba295178fce7f207d82c8be55303fb54790347b66080b7a87d`
  (27 data rows + header); repeat bytes are identical.
- Contract rows: 15/15 `verdict=pass` with `stuck=0`, `safety_violation=0`,
  `premature_release=0`: normal 3 completed, timeout 3 completed (one
  unreserve/reset then re-hold/activate), crash adoption 3 completed, active
  cancel 3 cancelled after pod-stop and unprepare terminal lease, strict hard
  end 3 completed.
- Negative/legacy rows: 12/12 `pass` with `stuck=1`: no-terminal-sync 3
  active, no-replan 3 planned, no-cancel-followthrough 3 cancelling, legacy
  hard-end 3 active; zero premature-release/safety violations.
- `go test -race -count=1 -run '^TestControllerLoopMatrix$' ./cmd/reservation-controller`
  passed; the normal controller package test suite (`go test ./cmd/reservation-controller`
  and `-tags k8s`) passed.

## Boundary

- Synthetic single-card, single-process fake clients; no Kubernetes API
  server, kubelet, real admission HTTP, DRA driver/CDI, GPU, or cluster.
- Fake runtime synchronously completes the active lease when simulating
  kubelet unprepare; it does not measure real prepare/unprepare latency or
  controller-runtime timers/retries.
- `crash_adoption` models an orphan pending reservation lease in memory, not
  an OS crash/restart.
- No throughput, latency, HA, or production-readiness claim.

## Reproduce

```bash
cd plugins/kube-scheduler
CONTROLLER_LOOP_OUT=experiments/controller-loop/data/controller-loop.csv \
  go test -count=1 -run '^TestControllerLoopMatrix$' ./cmd/reservation-controller
cd ../..
bash hack/verify-evidence-repro.sh
```
