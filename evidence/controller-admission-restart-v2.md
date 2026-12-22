# Reservation controller + real admission HTTP/journal restart matrix v2

> Module: C3/C4/C5 local wiring evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/controller-admission-restart-v2/README.md` ｜ Frozen CSV: `experiments/controller-admission-restart-v2/data/controller-admission-restart-v2.csv` ｜ Repeat: `experiments/controller-admission-restart-v2/data/controller-admission-restart-v2-repeat.csv` ｜ Sidecars: `experiments/controller-admission-restart-v2/data/controller-admission-restart-v2.csv.meta.json`, `experiments/controller-admission-restart-v2/data/controller-admission-restart-v2-repeat.csv.meta.json`.

## Claim

The real reservation-controller `Controller.Reconcile` loop drives a real
loopback admission HTTP handler/client over a file-backed lease journal while
an independent observer computes safety violations from real `lease.Store`
and reservation-queue snapshots after every tick and restart boundary. Across
15 deterministic rows (5 scenarios × 3 seeds), all rows reach `completed`
with `stuck=0`, `safety_violation=0`, `oracle_violation=0`, and
`verdict=pass`; 84 snapshot observations were evaluated in total. Only the
actual restart scenarios are marked `restart_kind=admission`/`controller`
with `restart_preserved=1` (6 rows); the 9 non-restart rows record
`restart_kind=none` and `restart_preserved=na`. Observer negative controls
show constructed duplicate live leases, terminal resurrection, and booking
inconsistencies produce non-zero violations, so the zero totals are not
vacuous. This supersedes the observation conclusion of the frozen v1
[controller-admission-restart.md](controller-admission-restart.md) page.

## Setup

- Card `card-a` on `node-a`, four slices, 4,096 MiB whole-card; one 4,096 MiB
  Pod per run, duration 1,000 ms; request start `base + 1,000`,
  `base = 20,000 + 1,000*seed`; seeds 1–3.
- Controller: real `Controller.Reconcile` with hold-before 500 ms, reminder
  lead 1,000 ms, search horizon 100,000 ms, `PodStartTimeoutMillis=500`,
  dry-run outbox.
- Admission: `admission.NewHandler` + `httptest.Server` +
  `admissionclient.Client` + `lease.OpenStore` file journal; gate max age
  1,000 ms for activation freshness; exact device source `node-a/gpu-0` on
  `card-a`.
- Fake runtime: reserves with explicit `ClaimID`, rotating `ClaimUID`,
  `DeviceID`, and `AllocationID`, and binds each created Pod UID to the live
  lease through the real `/bind` HTTP endpoint, so the observer can check
  populated identities rather than empty fields.
- Observer: after every controller tick and at restart boundaries, reads
  `lease.Store.Snapshot()` and reloads the queue file, then checks duplicate
  live allocation/claim ID/claim UID/device/Pod UID, terminal-lease
  resurrection or terminal-state change (across ticks), terminal bookings
  referencing live leases/allocations, live-state bookings without a lease,
  and booking/lease identity mismatches.
- Scenarios × 3 seeds = 15 rows:

| Scenario | Rows | `restart_kind` | `restart_preserved` | Observations per row |
|---|---:|---|---|---:|
| `normal_http_journal` | 3 | `none` | `na` | 5 |
| `admission_restart` | 3 | `admission` | `1` | 6 |
| `controller_restart` | 3 | `controller` | `1` | 5 |
| `strict_activation_replan` | 3 | `none` | `na` | 6 |
| `strict_evidence_completion` | 3 | `none` | `na` | 6 |

`restart_preserved=1` is observed only when the same live lease ID exists in
the current store snapshot and the persisted booking still references it
after the admission journal reopen or new-controller tick. V1's
`restart_preserved=1` on non-restart scenarios was a constant input, not an
observation.

## Baseline

[controller-admission-restart.md](controller-admission-restart.md) (v1, frozen
and unchanged) exercised the same loopback HTTP/file-journal controller
surface, but its `safety_violation` and `restart_preserved` CSV fields were
scenario assertion inputs rather than snapshot observations. V2 replaces those
with the snapshot observer, explicit restart kinds, and negative-control
tests; the v1 experiment directory, CSVs, repeat, and sidecar remain frozen
as history.

## Result

- Frozen CSV SHA-256:
  `08c8ddd7d15a6923ae41267d9768b587784414742fe7fb675eda7f7ed326036e`
  (15 data rows + header); repeat bytes are identical and have the same
  SHA-256. Clean `artifactmeta/v1` sidecars record source commit
  `c8f835df02b157a93076ac1ad283ea1666580671` and `working_tree_state=clean`
  (CSV bytes unchanged after the CancelHold identity fix; only the sidecar
  source commit was refreshed).
- 15/15 rows have `verdict=pass`, `terminal_state=completed`, `stuck=0`,
  `safety_violation=0`, `oracle_violation=0`, and `observations` between 5
  and 6 (84 observations total).
- `restart_kind=none` / `restart_preserved=na` on the 9 normal,
  strict-activation-replan, and strict-evidence rows; `restart_kind=admission`
  / `restart_preserved=1` on 3 admission-restart rows; `restart_kind=controller`
  / `restart_preserved=1` on 3 controller-restart rows.
- `rejection_handled=1` only on the 3 strict-activation rows, where the first
  pending lease is observed in terminal `failed`.
- Negative controls (`TestRestartV2SafetyObserverNegativeControls`) pass:
  two constructed live leases with duplicate allocation/claim/device/Pod
  identity produce non-zero `duplicate_live_*` violations; a terminal lease
  observed live again produces `terminal_lease_resurrected` (after a clean
  terminal observation recorded zero); a completed booking pointing at a live
  lease produces `terminal_booking_live_lease` and
  `terminal_booking_live_allocation`; a clean snapshot records zero
  violations.
- Green tests:
  `TestControllerAdmissionRestartV2Matrix`,
  `TestRestartV2SafetyObserverNegativeControls`,
  `TestFrozenControllerAdmissionRestartV2Artifacts`; the pre-existing v1
  `TestControllerAdmissionRestartMatrix` and
  `TestFrozenControllerAdmissionRestartArtifacts` remain green with unchanged
  frozen bytes.

## Boundary

- Single-process loopback HTTP, temporary file journal, deterministic fake
  runtime; no Kubernetes API server, kubelet, DRA/CDI, real admission cluster,
  real Pod/claim creation, GPU, or HA.
- Admission restart reopens the journal in the same host/process; controller
  restart constructs a new `Controller`/runtime in the same process. Neither
  is an OS process kill, power-loss storage proof, or multi-host failover.
- The safety observer covers the lease-store journal and reservation-queue
  file snapshots only; it does not prove real device/kubelet state or DRA
  allocation correctness outside those records.
- No throughput, latency, production-readiness, or security-certification
  claim.

## Reproduce

```bash
cd plugins/kube-scheduler
go test -tags k8s -race -count=1 \
  -run '^TestControllerAdmissionRestartV2Matrix$|^TestRestartV2SafetyObserverNegativeControls$|^TestFrozenControllerAdmissionRestartV2Artifacts$' \
  ./cmd/reservation-controller
CONTROLLER_RESTART_V2_OUT=experiments/controller-admission-restart-v2/data/tmp-v2.csv \
  go test -tags k8s -count=1 -run '^TestControllerAdmissionRestartV2Matrix$' ./cmd/reservation-controller
cmp experiments/controller-admission-restart-v2/data/tmp-v2.csv \
  experiments/controller-admission-restart-v2/data/controller-admission-restart-v2.csv
rm experiments/controller-admission-restart-v2/data/tmp-v2.csv
```

The frozen artifacts and sidecars are not rewritten by this page; the
temporary path above only verifies byte reproduction without modifying the
frozen files.
