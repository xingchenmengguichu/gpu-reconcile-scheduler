# Active admission loopback load and soak

> Status: timing experiment; last updated: 2026-12-30.
>
> This experiment drives the production `pkg/admission` active HTTP handler
> over a real file journal in a temporary directory with concurrent loopback
> workers. It records structural invariants plus descriptive latency,
> throughput, journal, memory, and open file descriptor metrics. It is a
> timing and loopback experiment only: it does not run a GPU, kubelet,
> scheduler, driver, or claim-grade workload.

## Question

Under fixed parameters and concurrent loopback traffic, does the production
active admission handler preserve capacity accounting across
reserve, bind, activate, terminal release, compaction, and restart while
allowing bounded lease IDs and a bounded journal? What latency percentiles,
throughput, journal size, memory, and file descriptor counts does one run
record on the host?

The experiment asserts structural behavior and records timing descriptively.
There is no absolute latency threshold as a pass criterion in CI or in the
CLI: timing and host metadata vary between runs and are excluded from byte
reproduction.

## Fixed defaults and flags

| Input | Default | Flag |
|---|---|---|
| Concurrent workers per trial | 8 | `-workers` |
| Workload lifecycle operations per trial | 64 | `-operations` |
| Independent trials with fresh journals | 2 | `-trials` |
| Fixed workload seed | 20261230 | `-seed` |
| Single-slot cards available to the workload | 4 | `-cards` |
| CSV output path | `experiments/active-load/active-load.csv` | `-out` |
| Summary output path | `experiments/active-load/summary.txt` | `-summary` |

Each card is one time slice and 1,024 MiB with 1,024 MiB measured free. Each
Pod requests one slice and 512 MiB. The gate margin is 128 MiB and telemetry
maximum age is 1,000 ms. The store uses the production `lease.OpenActiveStore`
path, the active handler uses named owner, observer (`evidence_observer`), and
reader (`read_only`) credentials, and the fake decision clock fixes logical
timestamps for deterministic structural metrics while wall-clock timestamps
measure request latency.

## Trial structure

Each trial creates a fresh temporary directory and a real journal file.

1. **Contention phase.** All workers start at one barrier and reserve the same
   single-slot card. Exactly one worker wins; the others receive conflict
   responses while the winner holds the pending lease. The winner then binds,
   activates, and completes through the observer credential. The expected
   result is one winner and `workers - 1` conflicts per trial.
2. **Workload phase.** A seeded task list assigns each operation to a card and
   chooses complete or abort. Workers pull tasks concurrently, retry only
   expected capacity conflicts by reissuing the same reserve, then bind,
   activate, and complete or abort with ordered terminal evidence. Every task
   finishes exactly once with zero unexpected statuses or transport errors.
3. **Compaction phase.** After all workload leases are terminal, the clock
   advances, one live lease is activated, and `CompactWithOptions` removes the
   earlier terminal leases. The result must retain exactly the live lease,
   shrink the journal, and leave no temporary files.
4. **Restart phase.** The handler and store are reopened with
   `OpenActiveStore` on the same journal. The live lease and strict policy must
   be recovered, capacity must stay occupied, release must still require
   evidence, a new lease must continue the preserved lease ID sequence rather
   than reuse removed IDs, and capacity must become reusable exactly once.

## Metrics and invariants

The CSV has one row per trial with seed and parameters, structural counts,
journal sizes, lease ID bounds, restart results, descriptive latency,
throughput, memory, and file descriptor metrics. The summary aggregates the
same values with `evidence_class=timing_loopback`, `claim_grade=false`, and
`no_absolute_latency_threshold=true`.

Pass criteria are structural only:

- zero errors and zero lost or duplicate capacity;
- every expected lease ID is unique, present, and bounded by the
  `lease-<sequence>` format and the expected maximum sequence and length;
- contention produces exactly one winner and the expected conflict count;
- compaction removes all earlier terminal leases, preserves the live lease,
  shrinks the journal, and leaves no temporary files;
- restart recovers the live lease and policy, rejects occupied capacity,
  continues the sequence, and returns capacity once.

`p50_ms` and `p99_ms` use the nearest-rank percentile over observed loopback
request latencies for the contention and workload phases; `elapsed_ms` covers
those phases. `throughput_operations_per_second` is completed workload
operations divided by elapsed seconds. `journal_bytes_*` come from the real
journal file, `journal_files` and `temporary_files` count directory entries,
`memory_alloc_bytes` is the Go heap after the trial, and
`open_file_descriptors` is the platform descriptor or handle count when the
platform exposes it. Timing, memory, and descriptor values are descriptive and
have no pass thresholds.

## Reproduce

```bash
make load-active
make load-active-soak
go test -count=1 ./experiments/active-load
```

`make load-active` runs a short single-trial smoke into a temporary directory
and is also run by required CI. `make load-active-soak` runs the longer soak
into `artifacts/active-load/` and is run by the nightly soak job.
`go run ./experiments/active-load` uses the defaults above and validates the
same structural invariants while writing the default CSV and summary paths.

The package test runs short parameter sets repeatedly and requires identical
structural metrics between runs while allowing timing, memory, and descriptor
values to differ. Timing outputs are excluded from byte comparison.

## Boundary

- Loopback and local temporary-directory timing only. The workload runs on one
  host and one process; it does not exercise a real network, GPU, kubelet,
  kube-scheduler, DRA driver, device release, or out-of-memory condition.
- Results are descriptive for the recorded host and parameters. They are not a
  service-level objective, a latency budget, a throughput guarantee, or
  evidence for another machine.
- The journal is a single-writer local file. The experiment does not claim
  multi-replica coordination, leader election, distributed fencing, or high
  availability.
- Structural metrics are deterministic for fixed parameters, but CSV and
  summary timing and host fields are expected to vary. This experiment is
  timing and loopback only, not claim-grade evidence, and not paper input.
