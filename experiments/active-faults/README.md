# Deterministic active lease and admission failure matrix

> Status: deterministic failure matrix; last updated: 2026-12-31.
>
> This experiment injects local filesystem, writer-lock, clock, backup and
> restore, compaction, and restart faults against the production active lease
> store, admission HTTP handler, and backup/restore APIs. It runs without a
> GPU, kubelet, scheduler, or driver. It is deterministic functional evidence
> for fail-closed local behavior, not claim-grade evidence.

## Question

When a local journal dependency fails or is corrupted, does the active loop
fail closed without losing occupancy or returning capacity twice? Do backup
and restore, compaction, and restart preserve the live lease, strict policy,
lease ID sequence, and exact-once capacity return?

## Fixed inputs

| Input | Value |
|---|---|
| Seed | 20261230 |
| Logical clock start | 1,000,000 ms |
| Cards | `card-a` and `card-b`, one time slice and 1,024 MiB each, 1,024 MiB measured free |
| Pod request | one slice and 512 MiB |
| Gate margin | 128 MiB |
| Telemetry maximum age | 1,000 ms |
| Evidence maximum age | production default (`lease.DefaultEvidenceMaxAgeMillis`) |
| Callers | named owner, observer (`evidence_observer`), and reader (`read_only`) |
| Journal | real JSON journal file in a temporary directory per scenario |

All timestamps, request IDs, and lease IDs are fixed. The experiment writes no
wall-clock or host-specific values into its pinned CSV or summary.

## Failure matrix

| Scenario | Fault injection point | Required fail-closed result |
|---|---|---|
| `readonly_journal_directory` | Directory write denied with POSIX mode bits or a Windows deny-write ACL for the scenario, then restored | Readiness and writable probe reject; reserve returns an error; journal and revision are unchanged; the existing live lease is preserved; after restore, completion succeeds, duplicate completion is rejected, and capacity is reusable |
| `truncated_corrupt_journal_tail` | Copies of a valid journal with the closing tail truncated or the final byte corrupted | `OpenActiveStore` rejects both copies, their bytes stay unchanged, and the original journal still exposes its active lease |
| `writer_lock_busy` | `lease.TryLockWriter` holds the journal writer lock while the store has a bounded operation timeout | Writable probe and readiness reject, reserve returns unavailable with unchanged revision and journal, and backup refuses; after release, writable check succeeds and one retry creates exactly one lease without a duplicate |
| `clock_rollback` | Fake decision clock moves before activation, then advances again | Complete and heartbeat reject with a timestamp regression conflict and unchanged revision; capacity is not returned; after advancing, one completion succeeds, a duplicate is rejected, and capacity is reused once |
| `backup_restore` | `admission.CreateBackup`, `VerifyBackup`, and `RestoreBackup` on a mutated journal plus a tampered backup copy | Backup verifies; restore without force rejects; tampered verify and restore reject with the target unchanged; forced restore restores the active lease, removes the later lease, keeps capacity occupied, and returns capacity once |
| `compaction` | `CompactWithOptions` after three terminal leases (including a create request ID) plus one live lease | Compaction removes the terminal leases, preserves the live lease, shrinks the journal, leaves no temporary files, rejects the compacted request ID as a conflict without changing revision, and continues the lease ID sequence |
| `restart_recovery` | Reopen `OpenActiveStore` and a fresh active handler on the same journal before and after terminal release | Active lease and strict policy recover, occupied capacity and missing evidence reject, terminal state persists across another reopen, capacity is reused once with a continued lease ID, and a second capacity claim conflicts |

Read-only injection uses directory permissions: POSIX mode bits on Unix-like
systems and a Windows deny-write ACL on the directory (applied with the built-in
`icacls` tool). Both deny new temporary-file creation while allowing existing
journal reads, so the production write-failure path executes unchanged.

## Pinned outputs

`active-faults.csv` has one row per scenario, case, and metric with fixed
`evidence_class=deterministic_fault`; `summary.txt` records the seed, scenario
counts, failures, and CSV hash. Both files are generated twice in process and
required to be byte-identical, and the test pins their SHA-256 digests:

- `active-faults.csv`: `65b21c8f2e07be8cae7c748072c8cc7c616b1d0a0b23acd47a9d5aaf19dde77a`
- `summary.txt`: `d784f89f38785d9d8995e3a81d7ea891d4d91ffe9511ad496bda785b72a775ed`

The checked-in matrix has 7 scenarios, 84 checks, and 0 failures. Every row
asserts equality between the observed and expected value.

These files sit beside the runner and are hash-pinned by the package test;
they carry no `artifactmeta/v1` sidecar and are classified as runner-local
hash-pinned output in `experiments/README.md` and `test/provenance`.

## Reproduce

```bash
go run ./experiments/active-faults
go run ./experiments/active-faults \
  -out experiments/active-faults/active-faults.csv \
  -summary experiments/active-faults/summary.txt
go test -count=1 ./experiments/active-faults
```

`go run ./experiments/active-faults` writes the default CSV and summary in this
directory. The test runs the matrix twice, requires byte-identical output,
verifies the pinned digests and checked-in bytes, and fails on any failed
check.

## Boundary

- Deterministic local fault injection only. There is no GPU, kubelet,
  kube-scheduler, driver, device release, multi-node cluster, or real power
  loss, filesystem crash, or disk failure.
- The fault points are explicit and reproducible: directory permissions,
  truncated or corrupted journal copies, the production writer lock, a fake
  clock, production backup/restore, compaction, and reopen APIs. A real process
  crash or hardware page-cache loss is not simulated.
- Backup manifests use SHA-256 integrity records for accidental corruption and
  partial restore detection; they are not signatures.
- These results establish only fail-closed local behavior for the fixed
  scenarios. They are deterministic local fault evidence, not claim-grade
  native Linux evidence, not out-of-memory prevention evidence, and not paper
  input. The closed-loop hop mapping is in
  [closed-loop-trace](../../docs/architecture/closed-loop-trace.md); long-lived
  external validation boundaries are in
  [open-boundaries](../../docs/architecture/open-boundaries.md).
