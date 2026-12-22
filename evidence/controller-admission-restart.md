# Reservation controller + real admission HTTP/journal restart matrix

> Module: C3/C4/C5 local wiring evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Pre-registration: `experiments/controller-admission-restart/README.md` ｜ Frozen CSV: `experiments/controller-admission-restart/data/controller-admission-restart.csv` ｜ Sidecar: `experiments/controller-admission-restart/data/controller-admission-restart.csv.meta.json`.

## Claim

The real reservation-controller `Controller.Reconcile` loop drives a real
loopback admission HTTP handler/client over a file-backed lease journal
(with a deterministic fake workload runtime) through 15 deterministic rows:
normal lifecycle, admission-server/journal reopen, controller restart on the
same queue/journal, strict activation rejection/replan, and strict terminal
evidence completion. All 15 rows reach `completed` with zero stuck/safety/
oracle violations; admission and controller restart rows preserve the same
live lease ID. This is local loopback/file-journal evidence, not a cluster run.

> **Superseded observation note (2026-12-22).** In this v1 matrix the
> `safety_violation` and `restart_preserved` columns were scenario assertion
> inputs passed as literals into the row constructor, not independently
> observed from lease-store/queue snapshots (which is why
> `restart_preserved=1` appeared on non-restart scenarios). The v2 matrix in
> [controller-admission-restart-v2.md](controller-admission-restart-v2.md)
> supersedes this page's conclusion with a real-snapshot observer, explicit
> `restart_kind=none|admission|controller`, non-restart `n/a` semantics, and
> observer negative controls. V1 CSV bytes and the frozen hash below remain
> unchanged as history. V2 frozen CSV SHA-256:
> `08c8ddd7d15a6923ae41267d9768b587784414742fe7fb675eda7f7ed326036e`
> (15 data rows + header); green tests:
> `TestControllerAdmissionRestartV2Matrix`,
> `TestRestartV2SafetyObserverNegativeControls`,
> `TestFrozenControllerAdmissionRestartV2Artifacts`.

## Setup

- Card `card-a` / node `node-a`, 4 slices, 4,096 MiB whole-card; one 4,096 MiB
  Pod per run, duration 1,000 ms; request start `base + 1,000`,
  `base = 20,000 + 1,000*seed`; seeds 1–3.
- Controller: real `Controller.Reconcile` with hold-before 500 ms, reminder
  lead 1,000 ms, search horizon 100,000 ms, `PodStartTimeoutMillis=500`,
  dry-run outbox; fake runtime models `AcquireHold` via real HTTP Reserve,
  Pod observation/deletion, and no-op claim cleanup.
- Admission: `admission.NewHandler` + `httptest.Server` +
  `admissionclient.Client` + `lease.OpenStore` file journal; gate max age
  1,000 ms for activation freshness; controller telemetry snapshot sampled at
  `base`.
- Scenarios × 3 seeds = 15 rows:
  - `normal_http_journal`: reserve/hold → activate → external complete → sync;
  - `admission_restart`: stop HTTP server after hold → reopen same journal in
    new store/handler/server → verify pending lease preserved → complete;
  - `controller_restart`: new Controller instance on same queue/notification/
    snapshot files after hold → continue activation/complete;
  - `strict_activation_replan`: `RequireFreshActivation`; stale card at
    activation produces real HTTP 409, pending lease fails, controller resets/
    replans, completes after fresh sample;
  - `strict_evidence_completion`: `RequireTerminalEvidence`; no-evidence
    complete rejected while lease stays active, evidence complete succeeds.

## Baseline

[controller-loop](controller-loop.md) exercises the real controller loop with
fake admission/runtime and [admission-restart](admission-restart.md) exercises
real HTTP/journal without the reservation controller. This matrix joins those
surfaces using real HTTP + file journal + real reconcile loop, with only the
workload runtime faked.

## Result

- Frozen CSV SHA-256:
  `aae5f240d379ec063f3e05d7e4e24d518dc29c42fec8b24e915623ae6f855d77`
  (15 data rows + header); repeat bytes are identical.
- 15/15 `verdict=pass`, `terminal_state=completed`, `stuck=0`,
  `safety_violation=0`, `oracle_violation=0`; `restart_preserved=1` in 15/15;
  `rejection_handled=1` in the 3 strict-activation rows.
- `go test -race -count=1 -run '^TestControllerAdmissionRestartMatrix$' ./cmd/reservation-controller`
  passed; hash pinned by `TestFrozenControllerAdmissionRestartArtifacts`.

## Boundary

- Single-process loopback HTTP, temporary file journal, deterministic fake
  runtime; no Kubernetes API server, kubelet, DRA/CDI, real admission
  cluster, real Pod/claim creation, GPU, or HA.
- Admission restart reopens a file journal in the same host/process; controller
  restart constructs a new controller in the same process. Neither is an OS
  kill or cross-host failover.
- No throughput, latency, production-readiness, or security-certification
  claim.

## Reproduce

```bash
cd plugins/kube-scheduler
CONTROLLER_RESTART_OUT=experiments/controller-admission-restart/data/controller-admission-restart.csv \
  go test -count=1 -run '^TestControllerAdmissionRestartMatrix$' ./cmd/reservation-controller
cd ../..
bash hack/verify-evidence-repro.sh
```
