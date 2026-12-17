# Admission concurrency load: mixed HTTP lifecycle under one writer

> Status: recorded ｜ frozen: 2026-12-16 ｜ data: two runs recorded 2026-12-16.
>
> This file fixed the question, workload, metrics, and invariant criteria
> before the first run. The runner and invariant test landed in the
> pre-registration commit; the recorded CSV rows and evidence page in the
> following commit. If a criterion changes after data exists, it is a new
> pre-registration.

## Question

Under concurrent loopback clients issuing real admission HTTP lifecycle
requests against the single-writer journal-backed service, with audit rotation
and a polling status reader, does every pod complete its
admit/replay/heartbeat/complete/replay lifecycle exactly once without errors,
5xx responses, duplicate leases, lost journal state, or audit sequence gaps?
What elapsed time, request rate, and latency percentiles does that run record
on one host?

This is a synthetic single-process loopback test, not a production benchmark,
an HA test, a multi-node result, or an upstream comparison. It exercises the
shipped `pkg/admission` handler and `serve` HTTP contract directly through an
in-process `httptest` listener.

## Fixed inputs

| Input | Value | Source |
|---|---|---|
| Cards | 8, one slice and 1,024 MiB each | Runner defaults |
| Workers | 16 concurrent loopback clients | Runner defaults |
| Pods | 128 pods, 1 slice and 1,024 MiB each | Runner defaults |
| Tenants | 4, assigned round-robin | Runner defaults |
| Card contention | Each worker is pinned to `worker % cards`, so two workers share each one-slot card | Runner defaults |
| Requests per pod | Admit, same-id admit replay, heartbeat, complete, same-id complete replay | Runner |
| Status reader | One goroutine GETs `/status` every 10 ms | Runner defaults |
| Gate | Margin 0 MiB, max age 0 (disabled freshness) | Runner defaults |
| Audit rotation | Max bytes 16,384, 4 backups, compression disabled | Runner defaults |
| Store operation timeout | 5 s | Runner |
| Transport | Loopback `httptest` server, shared bearer token, one HTTP client with idle pool | Runner defaults |

Every pod retries only on an HTTP 409 whose error message is the expected
capacity-shortfall conflict (`gate: measured_shortfall`) with a 500 µs sleep
until its card is free; other 409 reasons, unexpected statuses, transport
errors, or replay mismatches fail the run. The runner also enforces at least
one rotated audit segment in addition to sequence/reopen checks. The temporary
journal, audit log, and directory are removed after the run.

## Metrics

One summary CSV row per run:

```text
run, workers, pods, cards, requests, status_requests,
admit_conflicts, replays, errors, elapsed_ms, throughput_rps,
p50_ms, p95_ms, p99_ms, journal_leases, journal_live,
journal_terminal, audit_last_sequence, audit_segments,
go_version, goos, goarch, cpu
```

`requests` counts every observed HTTP call including status polls and retry
409s. `replays` counts only replay responses (admit replay plus complete
replay). `elapsed_ms` starts after server readiness and ends when all workers
finish; the status poller is stopped before final checks. Percentiles use the
nearest rank `sorted[ceil(q*n)-1]` over all observed request latencies (0-based,
clamped to the sample bounds). `journal_*` comes from
reopening the journal after the server closes; `audit_last_sequence` and
`audit_segments` come from reopening the audit log with the same rotation
options and counting retained rotated files. Timing and conflict counts depend
on host scheduling and are not expected to be byte-identical across runs.

## Hypotheses and frozen criteria

**H1 (protocol correctness).** Every run completes with zero unexpected statuses,
transport errors, replay mismatches, or validation errors, and every pod's
first admit is non-replayed and active. Supported only if every run completes
with `errors=0` and no invariant failure.

**H2 (exactly-once lifecycle).** Every run records two replays per pod (one
admit replay and one complete replay), and the reopened journal has exactly
`pods` leases, zero live leases, and every lease released. Reopened `/status`
before close reports `live=0`, `terminal=pods`, and exactly `pods` lease views.
Supported only if all conditions hold in every run.

**H3 (audit rotation under load).** The audit log rotates at least once under
the fixed small threshold, the reopened audit log validates the retained
segment chain, and `audit_last_sequence` is at least `5 * pods` because each pod
emits five audited requests plus conflict rejections. Supported only if every
run meets all three conditions.

**H4 (descriptive throughput and latency).** Record `elapsed_ms`,
`throughput_rps`, `p50_ms`, `p95_ms`, and `p99_ms` for each run without a
pass/fail threshold. Values are environment-specific loopback measurements and
are not an SLA. No optimization is applied mid-run.

## Validity checks

- **V1 workload accounting.** `requests = status_requests + 5 * pods +
  admit_conflicts`; any mismatch invalidates the run.
- **V2 conflict handling.** A capacity 409 is retried with the same pod,
  card, and `request_id`; any other status or a changed response invalidates.
- **V3 persistence.** The journal is reopened read-only after close and must
  contain every pod's released lease; the audit log is reopened and validated
  with the same rotation options.
- **V4 platform.** Record Go version, OS, architecture, and CPU identifier
  (empty when unavailable). Report both runs; do not average or hide a failed
  run. Run the two passes sequentially with no other heavy work.

## Runner plan

`experiments/admission-load/main.go` is a `package main` with flags for run
label, output path, workers, pods, cards, status interval, audit rotation
threshold/backups, and token. Defaults are the fixed inputs above. It fails
closed on any invariant failure and writes one CSV row only after all checks
pass. `main_test.go` runs a small 12-pod invariant pass and validates option
rejection. `evidence_test.go` pins the recorded CSV rows; see the
[evidence page](../../evidence/admission-load.md) for the H1-H4 result and
boundary.

## Reproduce

```bash
go run ./experiments/admission-load -run 1 \
  -out experiments/admission-load/data/admission-load-run1.csv
go run ./experiments/admission-load -run 2 \
  -out experiments/admission-load/data/admission-load-run2.csv
go test ./experiments/admission-load -run TestAdmissionLoadInvariants -v
go test ./experiments/admission-load -run TestEvidenceDataPinned -v
```
