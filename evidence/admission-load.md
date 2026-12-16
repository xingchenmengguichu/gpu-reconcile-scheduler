# Admission concurrency load: mixed HTTP lifecycle under one writer

## Claim

On one recorded Windows host, 16 concurrent loopback workers drove 128 pods
through the real admission HTTP lifecycle (admit, same-id admit replay,
heartbeat, complete, same-id complete replay) across 8 one-slot cards, with
188 and 207 capacity conflicts retried, 256 replays, and zero errors. Both runs
left 128 released leases in the reopened journal, zero live leases, and a
valid rotated audit chain; elapsed time was 2,145-2,191 ms with observed p99
request latency 242-245 ms. These are single-host loopback measurements, not
production, HA, GPU, or upstream results.

## Setup

The experiment is pre-registered in
[experiments/admission-load/README.md](../experiments/admission-load/README.md).
It uses the shipped `pkg/admission` handler over an in-process loopback
`httptest` server, a single journal file, and a rotating audit log in a
temporary directory removed after the run.

- Fixed inputs: 8 cards of one slice / 1,024 MiB, 16 workers, 128 pods of one
  slice / 1,024 MiB across 4 round-robin tenants, each worker pinned to
  `worker % cards` so two workers share each one-slot card, gate margin 0,
  max age disabled, status polling every 10 ms, audit rotation at 16,384 bytes
  with 4 backups, store operation timeout 5 s, shared bearer token.
- Per pod: one successful non-replayed `/admit`, one `/admit` retry with the
  same `request_id` expecting a replay, one `/heartbeat`, one `/complete`, and
  one same-id `/complete` replay. A 409 from the shared card is retried after
  500 µs with the same pod/card/request id; any other status or mismatch fails
  the run.
- Validity checks: request accounting must equal status polls + 5 per pod +
  admit conflicts; the journal is reopened after server close and must contain
  only released leases; the audit log is reopened with the same rotation
  options and must validate with last sequence at least 5 per pod. The two
  runs are sequential and independent; timing and conflict counts depend on
  host scheduling.

## Baseline

The baseline is a single-writer journal-backed service with no other load: all
requests serialize on the store writer lock, and one polling reader takes
consistent `/status` snapshots. There is no multi-host or offline baseline;
the comparison is internal consistency across two sequential runs and the
pre-registered zero-error/exactly-once criteria.

## Result

**H1 (protocol correctness): supported.** Both runs completed with
`errors=0`; no unexpected status, transport error, replay mismatch, or
validation failure occurred.

**H2 (exactly-once lifecycle): supported.** Both runs recorded 256 replays
(two per pod), 128 reopened journal leases, 0 live leases, and 128 released
leases; final `/status` reported `live=0`, `terminal=128`, and 128 released
lease views.

**H3 (audit rotation under load): supported.** Both runs rotated the audit log
to 4 retained segments, reopened and validated the chain, and recorded
`audit_last_sequence` 828 and 847 (workload events plus 188/207 reject events).

**H4 (descriptive throughput and latency): recorded.** No pass/fail threshold
was pre-registered; values are environment-specific.

| Run | Requests | Status polls | Admit conflicts | Replays | Elapsed (ms) | Throughput (req/s) | p50 (ms) | p95 (ms) | p99 (ms) | Audit seq | Audit segments |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 1 | 893 | 65 | 188 | 256 | 2,144.8 | 416.4 | 8.313 | 143.979 | 244.827 | 828 | 4 |
| 2 | 908 | 61 | 207 | 256 | 2,190.6 | 414.5 | 9.413 | 146.590 | 241.732 | 847 | 4 |

Platform recorded in both CSVs: `go1.24.0`, `windows/amd64`, Intel64 Family 6
Model 186 Stepping 2. `status_requests` varies with scheduling; the request
identity `requests = status_requests + 640 + admit_conflicts` holds in both
rows.

## Boundary

- Synthetic single-process loopback traffic on one host; no network, kubelet,
  kube-scheduler, real GPU, DRA device enforcement, or multi-replica
  coordination is exercised.
- The single writer serializes all mutations; results do not claim horizontal
  scaling, leader election, distributed fencing, or high availability (G-26).
- Audit rotation is size-based plain JSONL; compression, encryption,
  tamper-evidence, upload, and live backup safety are not part of this page.
- Latency includes HTTP loopback, JSON encode/decode, audit fsync, and status
  snapshot serialization on the recorded machine; it is not an SLO or a
  latency budget for another host.
- The workload is fixed small pods with immediate completion and injected
  one-slot card contention; sustained multi-minute soak behavior, larger
  status bodies, and failure injection remain broader follow-up evidence.

## Reproduce

```bash
go run ./experiments/admission-load -run 1 \
  -out experiments/admission-load/data/admission-load-run1.csv
go run ./experiments/admission-load -run 2 \
  -out experiments/admission-load/data/admission-load-run2.csv
go test ./experiments/admission-load -run TestAdmissionLoadInvariants -v
go test ./experiments/admission-load -run TestEvidenceDataPinned -v
```

Expected: both runs print a summary line with `pods=128`, `replays=256`,
`errors=0`, `audit_segments=4`, and the pinned-data test PASSES. Timing,
conflict counts, and status-poll counts vary by run.
