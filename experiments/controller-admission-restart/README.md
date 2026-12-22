# Reservation controller + real admission HTTP/journal restart matrix

**Question.** When the real reservation-controller `Controller.Reconcile` loop
uses a real loopback `admission.Handler`/HTTP client over a file-backed
`lease.Store` journal (with a fake workload runtime for Pod/claim
observations), do normal lifecycle, admission-server restart, controller
restart, strict activation rejection/replan, and strict terminal-evidence
completion all reach the pre-registered terminal state without stuck state,
capacity resurrection, or lost live leases?

This experiment joins two previously separate local surfaces:
[controller-loop](../controller-loop/README.md) uses fake admission/runtime,
while [admission-load](../admission-load/README.md) and
[admission-restart](../admission-restart/README.md) exercise real HTTP/journal
without the reservation controller.
Frozen CSV SHA-256:
`aae5f240d379ec063f3e05d7e4e24d518dc29c42fec8b24e915623ae6f855d77`
(15 data rows + header; repeat identical; clean sidecars from source commit
`ed53248100a5f737f95b2dcd668210b793db8ec7`).

## Fixed inputs

- One card `card-a` on `node-a`, four slices, 4,096 MiB whole-card form; one
  4,096 MiB Pod per run, duration 1,000 ms; request start `base + 1,000`,
  `base = 20,000 + 1,000*seed`; seeds 1, 2, 3.
- Controller settings: hold-before 500 ms, reminder lead 1,000 ms, search
  horizon 100,000 ms, `PodStartTimeoutMillis=500`, no SMTP sender (dry-run
  outbox); real controller loop with a deterministic fake runtime for Pod
  observation, Pod deletion, and no-op claim cleanup.
- Admission: real `admission.NewHandler` + loopback HTTP server +
  `admissionclient.Client` + `lease.OpenStore` file journal; gate max age
  1,000 ms for activation freshness, controller telemetry snapshot sampled at
  `base` with max age 100,000 ms.
- Scenarios (3 seeds each = 15 rows):
  1. `normal_http_journal`: hold via HTTP reserve, activate, external complete,
     terminal sync.
  2. `admission_restart`: stop HTTP server after hold, reopen the same journal
     in a new store/handler/server, verify pending lease preservation, continue
     activation and completion.
  3. `controller_restart`: construct a new controller on the same queue,
     notification, and snapshot files after hold; continue from persisted
     booking/lease and complete.
  4. `strict_activation_replan`: enable `RequireFreshActivation`, make the card
     sample stale at activation, verify the real HTTP 409 rejection fails the
     pending lease, controller resets and replans, then complete after a fresh
     card sample.
  5. `strict_evidence_completion`: enable `RequireTerminalEvidence`, verify
     completion without evidence is rejected while the lease stays active, then
     complete with valid `PodGone`/`DeviceReleased` evidence.

## Criteria

- All 15 rows have `oracle_violation=0`, `safety_violation=0`,
  `stuck=0`, `verdict=pass`.
- Admission-restart rows record `restart_preserved=1` (same pending lease ID
  survives journal reopen).
- Controller-restart rows reuse the persisted lease (`restart_preserved=1`).
- Strict-activation rows record `rejection_handled=1` (first pending lease is
  failed/reset, later request completes) and strict-evidence rows complete only
  after evidence is supplied.
- Two runs in one test process produce byte-identical CSV.

## Run and reproduce

```bash
cd plugins/kube-scheduler
go test -race -count=1 -run '^TestControllerAdmissionRestartMatrix$' ./cmd/reservation-controller
```

Write the CSV under the experiment data path:

```bash
cd plugins/kube-scheduler
CONTROLLER_RESTART_OUT=experiments/controller-admission-restart/data/controller-admission-restart.csv \
  go test -count=1 -run '^TestControllerAdmissionRestartMatrix$' ./cmd/reservation-controller
```

The runner is a test in the reservation-controller package because that
controller is `package main`; `experiments/controller-admission-restart/`
holds the pre-registration, frozen data, and provenance.

## Boundary

- Single-process loopback HTTP, temporary file journal, deterministic fake
  runtime; no Kubernetes API server, kubelet, DRA/CDI, real admission cluster,
  real Pod/claim creation, GPU, or HA.
- Admission restart reopens a file journal in the same host; it is not an OS
  kill or multi-host replica test.
- Controller restart invokes a new `Controller` instance on the same files in
  the same process; it is not a process kill/restart.
- No throughput, latency, production-readiness, or security-certification claim.
