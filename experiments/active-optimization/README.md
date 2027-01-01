# Deterministic naive versus indexed algorithm comparison

> Status: deterministic model experiment; last updated: 2027-01-01.
>
> This experiment compares naive scans with indexed lookup structures over
> production catalogue, operation-record, and capacity-ledger contracts. It
> counts deterministic work units instead of wall-clock time and does not
> claim end-to-end production speedup, hardware results, or claim-grade
> evidence (`claim_grade=false`).

## Question

Do indexed identity lookups, operation-record buckets, and ledger idempotency
keys preserve exact production results while reducing deterministic work
units and avoiding quadratic scans on fixed inputs?

## Fixed inputs

| Input | Value |
|---|---|
| Seed | `20270101` |
| Evidence class | `deterministic_model` |
| Claim class | `claim_grade=false` |
| Catalogue sizes | 8, 32, 128, 512 generated cards with two known duplicate identity groups |
| Operation-record sizes | 120, 240 records; 17 single-field queries; page limit 7, offset 3 |
| Ledger history | 26 transactions (two openings plus eight reserve/settle/release cycles) |
| Property trials | 80 duplicate trials, 60 operation trials, 60 ledger trials |
| Benchmarks | `go test -run '^$' -bench ...` (optional local timing only) |

## Scenarios

| Scenario | Arms | What is compared |
|---|---|---|
| `catalog_duplicate_index` | `naive`, `indexed` | Pairwise duplicate UUID/PCI comparisons (`n*(n-1)/2`) versus map-backed identity indexing (`2*n` work units); duplicate groups/pairs and production `catalog.Reconcile` conflict counts must match |
| `operations_filter_index` | `naive`, `indexed` | Full-record scans per query versus field buckets with pre-sorted candidates; pages must equal `operations.FilterRecords` results and pagination |
| `ledger_idempotency_index` | `naive`, `indexed` | Linear key scan versus map index for replay lookup; replay, payload-conflict detection, revision stability, ledger verification, and balances must agree |

Every row records scenario, arm, size, `evidence_class=deterministic_model`,
metric, observed value, expected value, and pass flag.

## Results

The checked-in matrix has 3 scenarios, 79 checks, and 0 failures. The summary
records `claim_grade=false`, `criteria=pass`, and `repeat_matches=true`.

Selected deterministic totals:

- Catalogue size 8: naive `28` pair checks versus indexed `16` work units;
  size 512: naive `130,816` versus indexed `1,024`; duplicate groups `2`,
  duplicate pairs `2`, and production duplicate conflict differences `4`.
- Operation records size 120: naive `2,040` scans versus indexed `600` build
  steps plus `540` candidate steps (`1,140` total); size 240: `4,080` versus
  `2,280`; indexed pages match production for every query.
- Ledger history 26: naive `351` lookup steps versus indexed `26` build plus
  `26` lookup steps (`52` total); all `26` replays succeed, one conflicting
  payload is rejected, and balances stay at `4` free cards and `4` available
  quota cards.

```text
runner=experiments/active-optimization
csv_sha256=3b483ea7f75d623f90e2ee6a6d08f2b10ca0464ad376093c1dc646588a13471b
summary_sha256=5f881b02c9d0288d7895fd5d1d9bf802bbb79f880f68235db20389ec0fa0e64e
```

The CSV and summary are hash-pinned beside the runner without an
`artifactmeta/v1` sidecar; the package test replays and verifies both files.
They are deterministic model evidence and are not claim-grade.

## Property tests and benchmarks

```bash
go test -count=1 ./experiments/active-optimization
go test -run '^$' -bench '^Benchmark(DuplicateIndex|OperationsFilter|LedgerLookup)' -benchtime=100x ./experiments/active-optimization
```

The property tests vary fixture sizes and duplicate placement, compare indexed
outputs and pages with naive scans and production `operations.FilterRecords`,
and verify replay/conflict lookup equivalence. Benchmarks are optional local
timing aids and are not pinned or used as deterministic claims.

## Reproduce

```bash
go test -count=1 ./experiments/active-optimization
go run ./experiments/active-optimization
```

## Boundary

- The experiment uses fixed deterministic inputs and counted work units. It
  does not measure wall-clock latency, memory pressure, allocator behavior, or
  cluster scale.
- `operations.FilterRecords` remains the production read-model filter; the
  bucket index models and verifies an equivalence-preserving alternative.
- No telemetry collector, admission write, ledger storage, remote service,
  real GPU, cluster deployment, or claim-grade result is involved.
