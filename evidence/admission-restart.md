# Admission restart cutover: live leases and concurrent load across restarts

> Module: C3/A1 admission restart evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.

## Claim

On a synthetic single-host loopback service, two recorded runs with 64 pods,
8 one-slot cards, 8 concurrent workers, and two in-process service restarts
completed with zero errors, preserved all 8 live leases across the first
restart, released all 64 leases in the reopened journal, and left a valid
rotated audit chain (4 segments, 321 events per run).

## Setup

- The shipped `pkg/admission` handler over `pkg/lease.Store` and the
  append-only audit log, driven through an in-process loopback HTTP server.
- Fixed inputs and pre-registered criteria are in
  `experiments/admission-restart/README.md`; the runner landed in a
  pre-registration commit before the two recorded runs.
- Phase A admits 8 pods (one per card) and leaves their leases active. The
  runner stops the old HTTP server, closes the audit log, probes the old URL
  (it must refuse connections), reopens the journal and audit log from disk,
  starts a new server, and verifies the same 8 lease IDs are still active
  through `/status`. It then replays admit, heartbeats, completes, and replays
  complete for those pods.
- Phase B runs the remaining 56 pods across 8 workers through the full
  admit/replay/heartbeat/complete/replay lifecycle and restarts the service a
  second time after 14 pods complete. Capacity 409 responses are retried only
  for `gate: measured_shortfall`; transport retries during the restart window
  are counted separately.
- Audit rotation is 16,384 bytes with 4 backups; the journal and audit log are
  reopened read-only after the run.

## Result

The pre-registered criteria and observed outcomes are:

| Hypothesis | Criterion | Result |
|---|---|---|
| H1 live leases survive restart | All phase-A leases remain active with the same IDs after restart; old URL probe fails on both restarts | Supported: 8/8 leases survived, 2/2 downtime probes failed as expected in both runs |
| H2 exactly-once lifecycle across restarts | Zero errors; request accounting holds; reopened journal has 64 released leases and 0 live | Supported: 0 errors, 324 requests = 4 status + 320 workload + 0 conflicts, reopened journal 64/0/64 in both runs |
| H3 audit chain across restarts | Audit reopens and validates; at least one rotated segment; last sequence ≥ 320 | Supported: 4 segments, last sequence 321 in both runs |
| H4 descriptive restart cost | Record transport retries, elapsed time, throughput, and percentiles with no pass/fail threshold | Recorded below; environment-specific loopback values, not an SLA |

| Run | Requests | Replays | Transport retries | Restarts / downtime probes | Elapsed (ms) | Throughput (req/s) | p50 / p95 / p99 (ms) | Journal | Audit |
|---|---|---|---|---|---|---|---|---|---|
| 1 | 324 | 129 | 138 | 2 / 2 | 1,023.945 | 316.423 | 8.045 / 75.853 / 147.876 | 64 released, 0 live | seq 321, 4 segments |
| 2 | 324 | 129 | 128 | 2 / 2 | 1,043.884 | 310.379 | 7.325 / 71.522 / 129.479 | 64 released, 0 live | seq 321, 4 segments |

The extra replay above the 128 explicit replays per run (two per pod) came
from one request retried after its response was lost around a restart; the
same `request_id` returned the existing lease instead of creating a duplicate.
Both runs were sequential on the recorded Windows host; timing and retry counts
differ between runs and are not byte-stable.

## Boundary

- Synthetic local loopback and in-process HTTP server restarts
  (`httptest.Server` close/reopen) — not an operating-system process kill,
  node failure, power loss, or arbitrary filesystem crash-consistency proof.
- Journal and audit files live on one local filesystem; this does not exercise
  fsync failure or storage reordering beyond the code's existing atomic writes.
- Single-writer, single-host only. It does not test multi-host leader
  election, distributed fencing (G-26), HA deployment, real cluster binds, GPU
  hardware, or an upstream comparison. It is also not a multi-minute soak.
- The 8-worker/8-card shape recorded zero capacity conflicts; capacity
  contention is covered separately by
  [admission-load.md](admission-load.md).

## OS process kill/restart integration test

`TestAdmissionProcessRestart` in `pkg/admission/process_restart_test.go`
covers an operating-system process kill instead of the in-process server
restart above. Both subtests start the real `admission.NewHandler` over a
`lease.OpenStore` file journal and a loopback `httptest.NewServer` in a
separate test-binary subprocess (`TestAdmissionProcessRestartHelper`), create
lease state over HTTP, force-kill the subprocess with `Process.Kill()`, check
that the journal file remains, and start a fresh subprocess against the same
journal path:

- `pending_lease_survives_process_kill`: `/reserve` creates a pending lease and
  `/bind` records claim/pod identity. After the kill, the reopened journal and
  the restarted `/status` report the same lease ID, pod, start time, claim ID,
  and pod UID. The restarted process starts without re-enabling strict mode,
  yet the journal-persisted strict evidence policy still rejects `/complete`
  without evidence with 409 `terminal_evidence_required`; strict completion
  with `PodGone` and `DeviceReleased` evidence then succeeds, capacity is
  restored for a new lease, and final status has two unique leases with no
  duplicate or lost record.
- `active_lease_survives_process_kill`: `/admit` creates an active lease.
  After the kill and restart, `/status` still reports the same active lease, an
  idempotent `/admit` replay returns the same lease with `replayed=true`
  without creating a duplicate, and strict completion with evidence succeeds
  after the un-evidenced completion is rejected.

The subprocess test still uses synthetic cards, `AllowRequestCards`, loopback
HTTP, and one local temporary journal file; it is not a real cluster/GPU run,
HA failover, power-loss test, or arbitrary filesystem crash-consistency proof.
It verifies that the OS releases the advisory writer lock on forced process
termination so the restarted process can reopen and write the journal.

```bash
go test -race -count=1 -run 'TestAdmissionProcessRestart' ./pkg/admission
```

## Reproduce

```bash
go run ./experiments/admission-restart -run 1 \
  -out experiments/admission-restart/data/admission-restart-run1.csv
go run ./experiments/admission-restart -run 2 \
  -out experiments/admission-restart/data/admission-restart-run2.csv
go test ./experiments/admission-restart -run TestAdmissionRestartInvariants -v
go test ./experiments/admission-restart -run TestEvidenceDataPinned -v
```

The runner exits non-zero if any restart, lease-preservation, replay, journal,
audit, or request-accounting invariant fails. It writes one CSV row only after
all checks pass.
