# Reservation controller reset fault-injection matrix

> Module: C3/C4/C5 local wiring evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/controller-reset-faults/README.md` ｜ Frozen CSV: `experiments/controller-reset-faults/data/controller-reset-faults.csv` ｜ Repeat: `experiments/controller-reset-faults/data/controller-reset-faults-repeat.csv` ｜ Sidecars: `experiments/controller-reset-faults/data/controller-reset-faults.csv.meta.json`, `experiments/controller-reset-faults/data/controller-reset-faults-repeat.csv.meta.json`.

## Claim

The real reservation-controller `Controller.Reconcile`/`Cancel` loop drives the
real queue file, exact claim/Pod runtime, and loopback admission HTTP
handler/client over a file-backed lease journal through six reset/cleanup fault
points across three deterministic seeds. Across 18 deterministic rows (6
scenarios × 3 seeds), every row preserves the request, conserves capacity
without duplicate live identities or terminal-lease resurrection, records an
observable fail-closed state during the fault window, recovers to a clean
`planned` or explicitly cancelled state, has `expected == observed`,
`oracle_violation=0`, and `verdict=pass`. The frozen CSV SHA-256 is
`2c572d1c3b4405e345c21d72561dbe76a420b36d1c472ca81f72c5d220eb0a50`
(18 data rows + header = 19 lines); the repeat is byte-identical with the same
SHA-256, and clean `artifactmeta/v1` sidecars record source commit
`1a3b05a622d56018349cc3dc92f993d7aa9a7ed9` and `working_tree_state=clean`.

## Setup

- Request `r1` on `node-a/card-a`: one 4,096 MiB Pod, duration 3,000 ms,
  earliest start 2,000 ms, window 2,000–5,000 ms; seeds 1–3.
- Wiring: `newRuntimeTestEnv` with real `Controller` loop, real
  `reservation.Queue` file, `ClaimRuntime` over fake claims/Pods, loopback
  `admission.NewHandler`/`httptest.Server`/`admissionclient.Client` and a
  file-backed `lease.Store` journal; dry-run notification outbox.
- Fault injection reuses `faultRuntime`/`faultAdmissionClient` from
  `plugins/kube-scheduler/cmd/reservation-controller/reset_fault_test.go`; new
  test code is isolated in `controller_reset_fault_matrix_test.go`.
- Scenarios × seeds = 18 rows:

| Scenario | Rows | Real fault point | Fail-closed window | Recovery |
|---|---:|---|---|---|
| `stop_pod_error` | 3 | `Runtime.StopPod` error during unscheduled-start timeout reset | `starting`, 1 claim, 1 Pod, pending lease | next tick after fault removal resets to `planned` |
| `pod_delete_wait` | 3 | Kubelet deletion delay leaves Pod deleting | `starting`, Pod deleting, 1 claim, pending lease | Pod disappears, next tick resets to `planned` |
| `delete_claim_error` | 3 | `Runtime.DeleteClaim` error during strict hard-end reset | `held`, 1 claim, no Pod, pending lease | next tick after fault removal resets to `planned` |
| `unreserve_response_lost` | 3 | Admission commits Unreserve, HTTP response replaced with error | `resetting`, claim deleted, lease `failed`, no Pod | controller restart resets marker to `planned`; Unreserve called once |
| `reset_to_planned_persist_error` | 3 | `ResetToPlanned` save fails after Unreserve commits | `resetting`, claim deleted, lease `failed`, no Pod | lock restored, controller restart resets to `planned`; Unreserve called once |
| `cancel_hold_error` | 3 | `Runtime.CancelHold` error during `Controller.Cancel` of a held booking | `held`, 1 claim, pending lease, no terminal event | retried `Cancel` after fault removal reaches `cancelled` |

- Observer: after each fault-window step and after recovery, reads the queue
  file, `lease.Store` snapshot, and fake claim/Pod state; flags duplicate live
  allocation/claim/claim-UID/device/Pod identities, multiple live leases,
  multiple claims/Pods, and terminal-lease resurrection/state change.
- Per-row CSV columns: `scenario`, `seed`, `expected`, `observed`,
  `request_preserved`, `capacity_conserved`, `fail_closed_observed`,
  `recovered`, `fault_window_ticks`, `reconcile_ticks`, `oracle_violation`,
  `verdict`.

## Baseline

The existing `reset_fault_test.go` cases exercise single fault injections for
StopPod, delayed Pod deletion, DeleteClaim, lost Unreserve response, and
ResetToPlanned persistence failure without a frozen multi-seed CSV matrix or
CancelHold fault coverage. This page records the deterministic 6 × 3 matrix
added in `controller_reset_fault_matrix_test.go` and its frozen artifacts; the
existing test file and helpers are unchanged.

## Result

- Frozen CSV SHA-256:
  `2c572d1c3b4405e345c21d72561dbe76a420b36d1c472ca81f72c5d220eb0a50`
  (18 data rows + header = 19 lines); repeat bytes are identical with the same
  SHA-256. Clean `artifactmeta/v1` sidecars record source commit
  `1a3b05a622d56018349cc3dc92f993d7aa9a7ed9` and `working_tree_state=clean`.
- 18/18 rows have `expected == observed`, `request_preserved=1`,
  `capacity_conserved=1`, `fail_closed_observed=1`, `recovered=1`,
  `oracle_violation=0`, and `verdict=pass`.
- Five reset scenarios (15 rows) end at
  `planned|requests=1|bookings=1|claims=0|pods=0|leases=1|lease=failed|duplicates=0`;
  `cancel_hold_error` (3 rows) ends at
  `cancelled|requests=0|bookings=1|claims=0|pods=0|leases=1|lease=failed|duplicates=0`.
  In the cancellation scenario the request stays present through every faulted
  `Cancel` attempt and is removed only by the successful explicit `Cancel`
  after recovery.
- For `unreserve_response_lost` and `reset_to_planned_persist_error`, the test
  records that claim cleanup happened before Unreserve, Unreserve was called
  exactly once across fault, restart, and recovery, and the restarted
  controller reconciled the persisted `resetting` marker without dropping the
  request.
- `TestResetFaultDuplicateDetector` shows the duplicate detector reports
  non-zero for two live leases sharing allocation/claim/claim-UID/device/Pod
  identity and zero for a single live lease or a terminal plus one live lease.
- Green tests: `TestControllerResetFaultMatrix`,
  `TestResetFaultDuplicateDetector`,
  `TestFrozenControllerResetFaultArtifacts`; existing reset/lifecycle tests
  remain green.

## Boundary

- Single-process loopback HTTP, temporary file journal/queue, deterministic
  fake claim/Pod runtime; no Kubernetes API server, kubelet, DRA driver, real
  cluster, real Pod/claim creation, GPU, or network access.
- The fake runtime models Pod deletion timestamps and Pod disappearance
  explicitly; it is not kubelet unprepare, real device cleanup, or an OS
  process kill. Controller restart constructs a new `Controller` on the same
  files in the same process.
- The observer covers the queue file, lease-store snapshots, and fake runtime
  state only; it does not prove external device state or production readiness.
- No throughput, latency, production-readiness, or security-certification
  claim.

## Reproduce

```bash
cd plugins/kube-scheduler
go test -tags k8s -race -count=1 \
  -run '^TestControllerResetFaultMatrix$|^TestResetFaultDuplicateDetector$|^TestFrozenControllerResetFaultArtifacts$' \
  ./cmd/reservation-controller
CONTROLLER_RESET_FAULT_OUT=experiments/controller-reset-faults/data/tmp-reset-faults.csv \
  go test -tags k8s -count=1 -run '^TestControllerResetFaultMatrix$' ./cmd/reservation-controller
cmp experiments/controller-reset-faults/data/tmp-reset-faults.csv \
  experiments/controller-reset-faults/data/controller-reset-faults.csv
rm experiments/controller-reset-faults/data/tmp-reset-faults.csv
```

The frozen artifacts and sidecars are not rewritten by this page; the
temporary path above only verifies byte reproduction without modifying the
frozen files.
