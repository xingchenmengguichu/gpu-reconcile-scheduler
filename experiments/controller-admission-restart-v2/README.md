# Reservation controller + real admission HTTP/journal restart matrix v2

> Status: pre-registered runner; last updated: 2026-12-22.
>
> This experiment supersedes the observation claims of the frozen v1
> [controller-admission-restart](../controller-admission-restart/README.md)
> matrix. The v1 directory, CSV, repeat, and sidecar remain unchanged as
> history. This directory holds the pre-registration, frozen v2 data, repeat,
> and clean `artifactmeta/v1` sidecars.

## Question

When the real reservation-controller `Controller.Reconcile` loop uses a real
loopback `admission.Handler`/HTTP client over a file-backed `lease.Store`
journal with a fake workload runtime that binds explicit claim/device/Pod
identities, can an independent observer compute zero safety violations from
real lease-store and reservation-queue snapshots at every tick/restart
boundary, report lease preservation only for scenarios that actually restart
admission/controller, and pass negative-control tests proving the observer is
not vacuously zero?

V1 recorded `safety_violation=0` and `restart_preserved=1` as literal scenario
assertion inputs (including `restart_preserved=1` on non-restart scenarios).
V2 replaces those constants with snapshot-derived observations and explicit
`restart_kind`/`restart_preserved` semantics.

## Fixed inputs

- One card `card-a` on `node-a`, four slices, 4,096 MiB whole-card form; one
  4,096 MiB Pod per run, duration 1,000 ms; request start `base + 1,000`,
  `base = 20,000 + 1,000*seed`; seeds 1, 2, 3.
- Controller settings and loopback admission setup match v1: hold-before
  500 ms, reminder lead 1,000 ms, search horizon 100,000 ms,
  `PodStartTimeoutMillis=500`, dry-run outbox, `admission.NewHandler` over
  `httptest.Server` with `admissionclient.Client` and `lease.OpenStore` file
  journal, gate max age 1,000 ms for activation freshness.
- V2 admission also configures an exact device source (`node-a/gpu-0` on
  `card-a`), and the fake runtime reserves with explicit `ClaimID`,
  rotating `ClaimUID`, `DeviceID`, and `AllocationID`; `EnsurePod` binds the
  created Pod UID to the live lease through the real `/bind` endpoint. This
  populates identities so the observer can check duplicate/conflicting live
  identities and booking/lease mismatches.
- Scenarios × 3 seeds = 15 rows:

| Scenario | `restart_kind` | `restart_preserved` semantics |
|---|---|---|
| `normal_http_journal` | `none` | `na` |
| `admission_restart` | `admission` | `1` only when the same live lease ID exists in the reopened store snapshot and the persisted booking still references it |
| `controller_restart` | `controller` | `1` only when the same live lease ID exists in the store snapshot and the new controller's booking still references it |
| `strict_activation_replan` | `none` | `na` (v1 incorrectly reported `1` here without any restart) |
| `strict_evidence_completion` | `none` | `na` |

## Safety observer

The observer (`TestRestartV2SafetyObserverNegativeControls` and the matrix
runner in `plugins/kube-scheduler/cmd/reservation-controller`) runs after
every controller tick and restart boundary. Each observation reads
`lease.Store.Snapshot()` and reloads the reservation queue file, then
accumulates violations across ticks (tracking previously observed terminal
lease states):

- more than one live lease sharing a non-empty allocation ID, claim ID,
  claim UID, device ID, or Pod UID;
- a lease previously observed terminal becoming live again (resurrection) or
  changing terminal state;
- a completed/cancelled booking still referencing a live lease or having a
  live lease with its allocation ID;
- a held/starting/active/cancelling/resetting booking with no lease ID or
  referencing a missing lease;
- booking/lease identity mismatch on allocation ID, claim UID, Pod UID, or
  claim name.

Because the observer state is fed only by real store/queue snapshots and the
CSV reports the observation count and violation total per row, a constant-zero
implementation cannot satisfy the negative controls.

### Observer negative controls

`TestRestartV2SafetyObserverNegativeControls` constructs and feeds the
observer:

1. two live leases with duplicate allocation/claim/device/Pod identity and
   requires non-zero duplicate violations;
2. a terminal lease followed by the same lease ID live again and requires a
   `terminal_lease_resurrected` violation (clean terminal observation must
   first record zero);
3. a completed booking pointing at a live lease and requires terminal-booking
   violations; a clean one-lease/no-booking snapshot records zero.

Only when both the contract rows are zero and every negative control is
detected does the experiment pass.

## Criteria

- 15 rows; every row has `terminal_state=completed`, `stuck=0`,
  `safety_violation=0`, `oracle_violation=0`, `verdict=pass`, and
  `observations > 0`.
- Non-restart scenarios have `restart_kind=none` and `restart_preserved=na`.
  `admission_restart` rows have `restart_kind=admission` and
  `restart_preserved=1`; `controller_restart` rows have
  `restart_kind=controller` and `restart_preserved=1`.
- `strict_activation_replan` rows record `rejection_handled=1` observed from
  the first pending lease reaching terminal `failed`; all other rows record
  `0`.
- Two sequential runs in one test process produce byte-identical CSV; the
  base and repeat files are checked in with clean `artifactmeta/v1` sidecars
  and a frozen SHA-256 test.
- The observer negative-control test passes with non-zero violations on
  constructed unsafe snapshots and zero on the clean snapshot.

## Frozen result

Frozen CSV SHA-256:
`08c8ddd7d15a6923ae41267d9768b587784414742fe7fb675eda7f7ed326036e`
(15 data rows + header; repeat identical with the same SHA-256). Clean
`artifactmeta/v1` sidecars record source commit
`c8f835df02b157a93076ac1ad283ea1666580671` and `working_tree_state=clean`
(CSV bytes unchanged; only the sidecar source commit was refreshed after the
CancelHold identity fix).
All 15 rows pass with `safety_violation=0`, `oracle_violation=0`, and 84
snapshot observations in total; the observer negative controls detect the
constructed duplicate, resurrection, and booking-inconsistency cases.

## Run and reproduce

Normal test run (no repository writes):

```bash
cd plugins/kube-scheduler
go test -tags k8s -race -count=1 \
  -run '^TestControllerAdmissionRestartV2Matrix$|^TestRestartV2SafetyObserverNegativeControls$|^TestFrozenControllerAdmissionRestartV2Artifacts$' \
  ./cmd/reservation-controller
```

Write base and repeat CSVs under the experiment data path:

```bash
cd plugins/kube-scheduler
CONTROLLER_RESTART_V2_OUT=experiments/controller-admission-restart-v2/data/controller-admission-restart-v2.csv \
  go test -tags k8s -count=1 -run '^TestControllerAdmissionRestartV2Matrix$' ./cmd/reservation-controller
CONTROLLER_RESTART_V2_OUT=experiments/controller-admission-restart-v2/data/controller-admission-restart-v2-repeat.csv \
  go test -tags k8s -count=1 -run '^TestControllerAdmissionRestartV2Matrix$' ./cmd/reservation-controller
```

The runner is a test in the reservation-controller package because that
controller is `package main`; `experiments/controller-admission-restart-v2/`
holds the pre-registration, frozen data, and provenance.

## Boundary

- Single-process loopback HTTP, temporary file journal, deterministic fake
  runtime; no Kubernetes API server, kubelet, DRA/CDI, real admission cluster,
  real Pod/claim creation, GPU, or HA.
- Admission restart reopens a file journal in the same host/process; controller
  restart invokes a new `Controller`/runtime in the same process. Neither is an
  OS process kill or multi-host failover.
- The safety observer covers the lease-store journal and reservation-queue
  file snapshots only; it does not prove real device/kubelet state or DRA
  allocation correctness outside those records.
- The v1 experiment remains frozen and unmodified; v2 supersedes its
  observation conclusions.
- No throughput, latency, production-readiness, or security-certification
  claim.
