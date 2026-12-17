# Admission restart cutover: restart during live leases and active load

> Status: recorded ｜ frozen: 2026-12-16 ｜ data: two runs recorded 2026-12-16.
>
> This file fixes the question, workload, metrics, and invariant criteria
> before the first run. The runner and invariant test land in this
> pre-registration commit; the recorded CSV rows and evidence page land in the
> following commit. If a criterion changes after data exists, it is a new
> pre-registration.

## Question

When the single-writer admission service is restarted from the same journal
and audit log while active leases are held and while concurrent lifecycle
clients are issuing requests, do live leases survive the first restart, do all
pods complete exactly once without duplicate leases or audit-sequence gaps, and
what restart-window latency and retry counts are observed on one host?

This is a synthetic single-host loopback test with an in-process service. It is
not a production benchmark, an HA test, a multi-node result, a crash-consistency
proof for arbitrary filesystems, or an upstream comparison. It exercises the
shipped `pkg/admission` handler, `pkg/lease.Store` journal, and `pkg/admission`
audit log directly through an in-process HTTP listener.

## Fixed inputs

| Input | Value | Source |
|---|---|---|
| Cards | 8, one slice and 1,024 MiB each | Runner defaults |
| Workers | 8 concurrent loopback clients for the load phase | Runner defaults |
| Pods | 64 total, 1 slice and 1,024 MiB each | Runner defaults |
| Pre-restart pods | 8 pods (one per card), admitted and left live | Runner defaults |
| Phase A | Admit the 8 pre-restart pods, restart, assert they are still live, replay admit, heartbeat, complete, replay complete | Runner |
| Phase B | 56 remaining pods across 8 workers; restart after 14 completions | Runner |
| Requests per pod | Admit, same-id admit replay, heartbeat, complete, same-id complete replay | Runner |
| Restarts | 2: one after phase-A admits; one during phase-B load | Runner |
| Downtime probe | After each restart, one GET to the old server URL must fail | Runner |
| Gate | Margin 0 MiB, max age 0 (disabled freshness) | Runner |
| Audit rotation | Max bytes 16,384, 4 backups, compression disabled | Runner defaults |
| Store operation timeout | 5 s | Runner |
| Transport | Loopback `httptest` server, shared bearer token, one HTTP client with idle pool | Runner defaults |

Every pod's first successful admit is non-replayed in phase A; a phase-B admit
retried after a lost response may return a replay and is accepted. Explicit
same-id admit and complete replays must return the same lease ID and expected
state. Capacity 409 responses are retried only when the error message contains
`gate: measured_shortfall`, with the same pod, card, and `request_id`; other
409 reasons fail the run. Transport failures and the restart window are
retried with the same request ID; those retries are counted in
`transport_retries`, not as request responses. The temporary journal, audit
log, and directory are removed after the run.

## Metrics

One summary CSV row per run:

```text
run, workers, pods, cards, pre_restart_pods, restarts, downtime_probes,
transport_retries, requests, status_requests, admit_conflicts, replays,
errors, elapsed_ms, throughput_rps, p50_ms, p95_ms, p99_ms, journal_leases,
journal_live, journal_terminal, audit_last_sequence, audit_segments,
go_version, goos, goarch, cpu
```

`requests` counts every observed HTTP response, including status polls and
capacity-conflict retries, but not transport retries that never produced a
response. `status_requests` counts the four explicit `/status` checks (before
restart, after restart, after phase-A completion, final). `replays` counts
every validated response with `replayed=true` (the two explicit replays per pod
plus any replay returned by a request retried after a lost response).
`elapsed_ms` starts after server readiness and ends after phase-B workers and
the load-phase restart finish. Percentiles use the nearest rank
`sorted[ceil(q*n)-1]` over all observed request latencies (0-based, clamped to
the sample bounds). `journal_*` comes from reopening the journal after
the server closes; `audit_last_sequence` and `audit_segments` come from
reopening the audit log with the same rotation options and counting retained
rotated files. Timing, conflict counts, and transport retries depend on host
scheduling and are not expected to be byte-identical across runs.

## Hypotheses and frozen criteria

**H1 (live leases survive restart).** Phase-A live leases are present in
`/status` before the restart, after the restart with the same lease IDs and
active state, and complete after the restart with replay/heartbeat/complete
replay. Supported only if all leases match and the old URL probe fails on both
restarts.

**H2 (exactly-once lifecycle across restarts).** Every run completes with zero
unexpected statuses, transport-terminal errors, replay mismatches, or
validation errors; the reopened journal has exactly `pods` leases, zero live
leases, and every lease released. Supported only if every run completes with
`errors=0`, `requests = status_requests + 5 * pods + admit_conflicts`, and the
reopened journal invariants hold.

**H3 (audit chain across restarts).** The audit log rotates at least once,
reopens and validates after the restarts, and `audit_last_sequence` is at
least `5 * pods`. Supported only if all three conditions hold in every run.

**H4 (descriptive restart cost).** Record `restarts`,
`downtime_probes`, `transport_retries`, `elapsed_ms`, `throughput_rps`, and
`p50_ms`/`p95_ms`/`p99_ms` for each run without a pass/fail threshold. Values
are environment-specific loopback measurements and are not an SLA.

## Validity checks

- **V1 request accounting.** `requests = status_requests + 5 * pods +
  admit_conflicts`; any mismatch invalidates the run.
- **V2 restart window.** Exactly two restarts; each old URL probe must fail
  with a transport error before the new server is used.
- **V3 persistence.** Journal and audit log are reopened read-only after
  close; the journal must contain every pod's released lease and the audit
  chain must validate with the same rotation options.
- **V4 platform.** Record Go version, OS, architecture, and CPU identifier
  (empty when unavailable). Report both runs; do not average or hide a failed
  run. Run the two passes sequentially with no other heavy work.

## Runner plan

`experiments/admission-restart/main.go` is a `package main` with flags for run
label, output path, workers, pods, cards, pre-restart pods, audit rotation
threshold/backups, and token. Defaults are the fixed inputs above. It fails
closed on any invariant failure and writes one CSV row only after all checks
pass. `main_test.go` runs a small 12-pod invariant pass and validates option
rejection. `evidence_test.go` pins the recorded CSV rows; see the
[evidence page](../../evidence/admission-restart.md) for the H1-H4 result and
boundary.

## Reproduce

```bash
go run ./experiments/admission-restart -run 1 \
  -out experiments/admission-restart/data/admission-restart-run1.csv
go run ./experiments/admission-restart -run 2 \
  -out experiments/admission-restart/data/admission-restart-run2.csv
go test ./experiments/admission-restart -run TestAdmissionRestartInvariants -v
go test ./experiments/admission-restart -run TestEvidenceDataPinned -v
```
