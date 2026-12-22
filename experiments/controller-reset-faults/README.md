# Reservation controller reset fault-injection matrix

> Status: pre-registered runner; last updated: 2026-12-22.
>
> This experiment freezes deterministic evidence for the reset/cleanup fault
> paths of the reservation controller. It complements the existing reset fault
> tests in `plugins/kube-scheduler/cmd/reservation-controller/reset_fault_test.go`
> without modifying them.

## Question

When the real reservation-controller `Controller.Reconcile` loop (and
`Controller.Cancel`) drives the real queue file, exact claim/Pod runtime, and
loopback admission HTTP handler/client over a file-backed lease journal, do six
reset/cleanup fault points across three deterministic seeds preserve the
request, conserve capacity without duplicate live leases or premature resource
release, remain observably fail-closed while the fault is active, and recover
to a clean planned or explicitly cancelled state?

## Fixed inputs

- One request `r1` on `node-a/card-a` with one 4,096 MiB Pod, duration 3,000 ms,
  earliest start 2,000 ms; request window 2,000–5,000 ms; seeds 1, 2, 3.
- Real `newRuntimeTestEnv` wiring: loopback `admission.NewHandler` over
  `httptest.Server`, `admissionclient.Client`, file-backed `lease.Store`
  journal, `reservation.Queue` file, `ClaimRuntime`, dry-run notification
  outbox, and the real `Controller.Reconcile`/`Controller.Cancel` entry points.
- Fault injection reuses `faultRuntime` and `faultAdmissionClient` from
  `reset_fault_test.go`; the only new test code lives in
  `controller_reset_fault_matrix_test.go`.
- Six scenarios × 3 seeds = 18 rows:

| Scenario | Real fault point | Fail-closed observation | Recovery path |
|---|---|---|---|
| `stop_pod_error` | `Runtime.StopPod` returns an injected error during the unscheduled-start timeout reset | `starting`, 1 claim, 1 Pod, pending lease, request preserved | fault removed, next tick resets to `planned`, lease `failed` |
| `pod_delete_wait` | Kubelet deletion delay (`delayDelete`) leaves the Pod with a deletion timestamp | `starting`, Pod deleting, 1 claim, pending lease, request preserved | Pod disappears, next tick resets to `planned`, lease `failed` |
| `delete_claim_error` | `Runtime.DeleteClaim` returns an injected error during strict hard-end reset | `held`, 1 claim, no Pod, pending lease, request preserved | fault removed, next tick resets to `planned`, lease `failed` |
| `unreserve_response_lost` | Admission commits `Unreserve` but the HTTP response is replaced with an error | `resetting`, claim already deleted, no Pod, lease `failed`, request preserved | controller restart reconciles the reset marker to `planned`; no duplicate Unreserve call |
| `reset_to_planned_persist_error` | `ResetToPlanned` queue persistence fails because the queue save lock path is sabotaged after Unreserve commits | `resetting`, claim deleted, no Pod, lease `failed`, request preserved | lock path restored, controller restart resets to `planned`; no duplicate Unreserve call |
| `cancel_hold_error` | `Runtime.CancelHold` returns an injected error during `Controller.Cancel` of a held booking | `held`, 1 claim, no Pod, pending lease, request preserved, no terminal event | fault removed, retried `Cancel` deletes claim, unreserves lease, reaches `cancelled` |

Each seed varies the deterministic fault window: retry count for
`stop_pod_error`, `pod_delete_wait`, `delete_claim_error`, and
`reset_to_planned_persist_error`, or the fault/recovery timestamp offset for
`unreserve_response_lost`.

## Observer and criteria

The observer reads the real queue file, lease store snapshot, claim/Pod fake
state after every fault-window step and after recovery. It records violations
for duplicate live lease allocation/claim/claim-UID/device/Pod identities,
multiple live leases, multiple claims or Pods, and terminal lease
resurrection/state change. A pure duplicate-detector negative control
(`TestResetFaultDuplicateDetector`) checks that overlapping live leases are
detected while a terminal plus one live lease is allowed.

Each row records `expected`, `observed`, `request_preserved`,
`capacity_conserved`, `fail_closed_observed`, `recovered`,
`fault_window_ticks`, `reconcile_ticks`, `oracle_violation`, and `verdict`:

- `expected == observed`, where the outcome string is
  `planned|requests=1|bookings=1|claims=0|pods=0|leases=1|lease=failed|duplicates=0`
  for the five reset scenarios and
  `cancelled|requests=0|bookings=1|claims=0|pods=0|leases=1|lease=failed|duplicates=0`
  for `cancel_hold_error`.
- `request_preserved=1`: the request remained present and its booking stayed
  intact throughout every faulted attempt. In `cancel_hold_error`, the request
  is preserved while faulted and only removed by the successful explicit
  `Cancel` after recovery.
- `capacity_conserved=1`: zero observer violations across all snapshots; no
  duplicate live identities, no premature live-lease duplication, and no
  terminal-lease resurrection. For the two Unreserve scenarios the test also
  records that the claim was deleted before Unreserve and that Unreserve was
  called exactly once across fault, restart, and recovery.
- `fail_closed_observed=1`: every fault-window snapshot matches the scenario's
  fail-closed state above and no `reservation_rejected` event is emitted before
  recovery.
- `recovered=1`: final state is clean (no claims/Pods, exactly one failed lease,
  expected planned/cancelled booking, expected rejection/cancellation event).
- Criteria: 18 rows, all flags `1`, all `expected == observed`, all
  `oracle_violation=0`, all `verdict=pass`; two runs in one test process produce
  byte-identical CSV; frozen artifacts are checked in with clean
  `artifactmeta/v1` sidecars and a SHA-256 frozen test.

## Frozen result

Frozen CSV SHA-256:
`2c572d1c3b4405e345c21d72561dbe76a420b36d1c472ca81f72c5d220eb0a50`
(18 data rows + header = 19 lines; repeat identical with the same SHA-256).
Clean `artifactmeta/v1` sidecars record source commit
`1a3b05a622d56018349cc3dc92f993d7aa9a7ed9` and `working_tree_state=clean`.
All 18 rows pass with `request_preserved=1`, `capacity_conserved=1`,
`fail_closed_observed=1`, `recovered=1`, `oracle_violation=0`, and
`verdict=pass`.

## Run and reproduce

Normal test run without repository writes:

```bash
cd plugins/kube-scheduler
go test -tags k8s -race -count=1 \
  -run '^TestControllerResetFaultMatrix$|^TestResetFaultDuplicateDetector$|^TestFrozenControllerResetFaultArtifacts$' \
  ./cmd/reservation-controller
```

Reproduce the frozen CSV to a temporary path and compare bytes:

```bash
cd plugins/kube-scheduler
CONTROLLER_RESET_FAULT_OUT=experiments/controller-reset-faults/data/tmp-reset-faults.csv \
  go test -tags k8s -count=1 -run '^TestControllerResetFaultMatrix$' ./cmd/reservation-controller
cmp experiments/controller-reset-faults/data/tmp-reset-faults.csv \
  experiments/controller-reset-faults/data/controller-reset-faults.csv
rm experiments/controller-reset-faults/data/tmp-reset-faults.csv
```

Writing the frozen base and repeat files (only when regenerating the frozen
artifacts):

```bash
cd plugins/kube-scheduler
CONTROLLER_RESET_FAULT_OUT=experiments/controller-reset-faults/data/controller-reset-faults.csv \
  go test -tags k8s -count=1 -run '^TestControllerResetFaultMatrix$' ./cmd/reservation-controller
CONTROLLER_RESET_FAULT_OUT=experiments/controller-reset-faults/data/controller-reset-faults-repeat.csv \
  go test -tags k8s -count=1 -run '^TestControllerResetFaultMatrix$' ./cmd/reservation-controller
```

The runner lives in the `reservation-controller` package because the controller
is `package main`; this directory holds the pre-registration, frozen data,
repeat, and clean sidecars.

## Boundary

- Single-process loopback HTTP, temporary file journal/queue, deterministic
  fake claim/Pod runtime; no Kubernetes API server, kubelet, DRA driver, real
  cluster, real Pod/claim creation, GPU, or network access.
- The runtime fake models Pod deletion timestamps and Pod disappearance
  explicitly; it does not exercise kubelet unprepare, real device cleanup, or
  OS process kill.
- Controller restart constructs a new `Controller` on the same files in the
  same process; it is not a process crash or multi-host failover.
- The observer checks queue/lease-store and fake runtime snapshots only; it
  does not prove external device state or production readiness.
- `TestResetFaultDuplicateDetector` is a pure identity-duplicate control, not a
  full liveness or capacity-perf model.
- No throughput, latency, production-readiness, or security-certification
  claim.
