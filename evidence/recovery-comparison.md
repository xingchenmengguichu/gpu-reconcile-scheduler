# Recovery comparison: pre-bind reconciliation and post-hoc reclaim

## Claim

On the fixed 3-load × 20-seed synthetic trace (240 runs), `gate` and
`gate_contract` record zero startup failures and zero unsafe-occupancy
card-ticks, while `declared_only` records 32,785 startup failures and 924
unsafe card-ticks and `posthoc_reclaim` records 33,147 startup failures and 849
unsafe card-ticks. `posthoc_reclaim` evicts 56 pods across its 60 runs with a
mean recovery latency of 2.70 ticks per eviction; it reduces mean unsafe
card-ticks only modestly and costs completion and deadline misses. The
lifecycle contract separates the gate arms: `gate` records 10,917 combined
duplicate-device/premature-release violations, while `gate_contract` records
zero. All five pre-registered hypotheses are supported; the safety of the gate
arms is paid for by more waiting, more deadline misses, lower completion, and
(for `gate_contract`) lower utilization.

## Setup

The question, fixed inputs, trace model, metrics, and criteria were
pre-registered in
[experiments/recovery-comparison/README.md](../experiments/recovery-comparison/README.md).
The run is a local deterministic fixed-clock trace simulator; it uses the
production `pkg/reconcile.Gate`, `pkg/feasibility.Checker`, and `pkg/lease`
lease lifecycle without modifying production code.

| Input | Value |
|---|---|
| Cards | 4,096 MiB, 8 slices, 1 slice per pod |
| Pod sizes | 512, 1,024, 1,536, 2,048 MiB |
| Pod duration | 4..10 ticks |
| Horizon / arrival window / deadline | 60 / 20 / arrival + 35 ticks |
| Gate margin | 512 MiB |
| Hidden occupancy | 8 of every 16 ticks per card; 256/384/512 MiB by load |
| Telemetry refresh / sample age limit | every 2 ticks / 2 ticks |
| Lifecycle evidence | Pod-gone at termination + 1 tick; unprepare at +2 ticks |
| Reconcile scan / recovery delay | every 4 ticks / 2 ticks after detection |
| Seeds | 1..20 fixed |
| Grid | 3 loads × 20 seeds × 4 arms = 240 runs |

Loads: `light` (8 cards, 80 pods, 256 MiB hidden), `medium` (6 cards, 140 pods,
384 MiB hidden), `heavy` (4 cards, 200 pods, 512 MiB hidden). Every arm in a
load/seed cell receives the same generated trace.

Arms:

- `declared_only`: optimistic declared admission with a true-capacity startup
  check; no recovery.
- `posthoc_reclaim`: optimistic declared admission followed by a periodic scan
  that detects `running pod memory + hidden > card memory` and evicts pods
  after a 2-tick delay until safe.
- `gate`: measured reconciliation gate (512 MiB margin and freshness) plus
  feasibility before bind.
- `gate_contract`: `gate` plus the terminal lifecycle contract; slots and
  committed capacity stay held until Pod-gone and unprepare evidence complete
  and release/rebind fail closed.

**Caveat.** `posthoc_reclaim` is our simplified model of a Ghost-Occupancy-style
post-hoc/multi-signal recovery approach, not the original authors'
implementation. Its source is unresolved in
[related-work.md](../docs/comparisons/related-work.md); no numerical claim is
made about that work.

## Baseline

`declared_only` is the baseline for paired comparisons: it binds on optimistic
declared capacity and uses the measured/true startup check only at startup. The
other arms use the same trace and differ in admission, recovery, or release
policy. `posthoc_reclaim` is the post-hoc recovery baseline; `gate` isolates
pre-bind reconciliation; `gate_contract` tests the conjunction of the gate with
the terminal/lifecycle contract. See
[formal-contract.md](../docs/architecture/formal-contract.md).

## Result

Validity and determinism passed:

- V0: 240 data rows (3 loads × 20 seeds × 4 arms), no duplicate cells.
- V1: two sequential runs produced byte-identical CSV files; the checked-in
  repeat file matches. Both SHA-256 values are
  `7cb42ff67895f422a44d8b6b6b4bbe75ace769cd434fc8ddf14c1f877354b56f`.
- V2: all 60 `gate_contract` rows have zero duplicate-device, zero
  premature-release, and zero combined violations.
- V3: each load/seed cell shares one generated trace across its four arms.

Frozen verdicts:

| Hypothesis | Criterion | Observed | Verdict |
|---|---|---|---|
| H1 | gate arms zero startup failures; declared and posthoc positive in `heavy` | 0 in 120 gate-arm rows; heavy declared 25,341, posthoc 25,528 | **supported** |
| H2 | gate arms zero unsafe card-ticks; posthoc mean at most declared in every load and strictly less in `heavy` | 0 in 120 gate-arm rows; means 8.45 vs 9.70, 18.75 vs 20.65, 15.25 vs 15.85 | **supported** |
| H3 | posthoc recovery events and latency positive in `heavy`; gate arms zero recovery | heavy 13 events, 35 latency ticks; 0 recovery events in 120 gate-arm rows | **supported** |
| H4 | `gate_contract` zero combined violations; each non-contract arm positive total | 0 in 60 contract rows; totals 11,395 / 11,439 / 10,917 | **supported** |
| H5 | heavy waiting of gate and gate_contract greater than posthoc; heavy utilization of gate_contract less than declared | 6,446.00 and 7,055.55 vs 6,091.10; 64.703% vs 94.055% | **supported** |

Per-load means over 20 seeds (activity, safety, and waiting):

| Load | Arm | Started | Startup failures | Unsafe card-ticks | Recovery events | Recovery latency ticks | Completed | Deadline misses | Waiting pod-ticks |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| light | declared_only | 80.00 | 23.90 | 9.70 | 0.00 | 0.00 | 80.00 | 0.00 | 81.80 |
| light | posthoc_reclaim | 80.00 | 23.50 | 8.45 | 0.80 | 2.05 | 79.20 | 0.80 | 79.45 |
| light | gate | 80.00 | 0.00 | 0.00 | 0.00 | 0.00 | 80.00 | 0.00 | 166.45 |
| light | gate_contract | 80.00 | 0.00 | 0.00 | 0.00 | 0.00 | 80.00 | 0.00 | 348.45 |
| medium | declared_only | 140.00 | 348.30 | 20.65 | 0.00 | 0.00 | 138.00 | 12.60 | 1723.10 |
| medium | posthoc_reclaim | 140.00 | 357.45 | 18.75 | 1.35 | 3.75 | 136.90 | 13.15 | 1713.20 |
| medium | gate | 136.15 | 0.00 | 0.00 | 0.00 | 0.00 | 128.00 | 29.05 | 2154.95 |
| medium | gate_contract | 117.80 | 0.00 | 0.00 | 0.00 | 0.00 | 108.85 | 51.30 | 2933.80 |
| heavy | declared_only | 122.95 | 1267.05 | 15.85 | 0.00 | 0.00 | 111.05 | 119.05 | 6099.60 |
| heavy | posthoc_reclaim | 124.10 | 1276.40 | 15.25 | 0.65 | 1.75 | 111.00 | 119.70 | 6091.10 |
| heavy | gate | 113.00 | 0.00 | 0.00 | 0.00 | 0.00 | 101.75 | 126.25 | 6446.00 |
| heavy | gate_contract | 93.70 | 0.00 | 0.00 | 0.00 | 0.00 | 84.30 | 139.45 | 7055.55 |

Per-load means over 20 seeds (capacity return, utilization, and lifecycle
violations):

| Load | Arm | Capacity returned MiB | Utilization % | Duplicate device violations | Premature release violations | Combined violations |
|---|---|---:|---:|---:|---:|---:|
| light | declared_only | 102246.4 | 36.262 | 45.900 | 80.000 | 125.900 |
| light | posthoc_reclaim | 102246.4 | 36.053 | 46.100 | 80.000 | 126.100 |
| light | gate | 102246.4 | 36.262 | 48.750 | 80.000 | 128.750 |
| light | gate_contract | 102246.4 | 36.262 | 0.000 | 0.000 | 0.000 |
| medium | declared_only | 173696.0 | 83.472 | 103.500 | 138.000 | 241.500 |
| medium | posthoc_reclaim | 174028.8 | 83.023 | 103.400 | 138.250 | 241.650 |
| medium | gate | 155212.8 | 77.380 | 102.400 | 128.000 | 230.400 |
| medium | gate_contract | 120243.2 | 62.771 | 0.000 | 0.000 | 0.000 |
| heavy | declared_only | 124672.0 | 94.055 | 91.300 | 111.050 | 202.350 |
| heavy | posthoc_reclaim | 125798.4 | 94.068 | 92.550 | 111.650 | 204.200 |
| heavy | gate | 108595.2 | 81.750 | 84.950 | 101.750 | 186.700 |
| heavy | gate_contract | 82278.4 | 64.703 | 0.000 | 0.000 | 0.000 |

Recovery activity by load (posthoc_reclaim only): `light` 16 events, 41
latency ticks, mean 2.56 ticks per eviction; `medium` 27 events, 75 ticks, mean
2.78; `heavy` 13 events, 35 ticks, mean 2.69. The gate arms have zero recovery
events in every run.

Reading and trade-offs:

- **Pre-bind safety eliminates the optimistic failure modes.** Gate arms have
  zero startup failures and zero unsafe card-ticks in all 120 gate-arm rows.
  In contrast, `declared_only` records 32,785 startup failures and 924 unsafe
  card-ticks in total; `posthoc_reclaim` records 33,147 startup failures
  (recovery does not prevent optimistic startup failures) and 849 unsafe
  card-ticks.
- **Post-hoc recovery has a real but small transient benefit and a visible
  cost.** Recovery events total 56 / 60 posthoc runs; mean unsafe card-ticks
  fall slightly in every load (8.45 vs 9.70, 18.75 vs 20.65, 15.25 vs 15.85).
  Paired direction against `declared_only` is mixed: posthoc unsafe is
  better/ties/worse in 8/10/2 (light), 11/6/3 (medium), and 7/11/2 (heavy)
  seeds. Evicting pods reduces completion in light (79.20 vs 80.00) and medium
  (136.90 vs 138.00), leaves heavy nearly equal (111.00 vs 111.05), and raises
  deadline misses in all three loads (0.80 vs 0.00, 13.15 vs 12.60, 119.70 vs
  119.05).
- **The gate's safety costs throughput and deadlines.** In `heavy`, gate and
  gate_contract wait longer than posthoc (6,446.00 and 7,055.55 vs 6,091.10
  waiting pod-ticks), complete fewer pods (101.75 and 84.30 vs 111.00), and
  record more deadline misses (126.25 and 139.45 vs 119.70). Gate and
  gate_contract wait longer than declared in 20/20 seeds in every load.
  `gate_contract` also lowers heavy utilization (64.703% vs 94.055% declared)
  and returns less capacity within the horizon (82,278.4 vs 124,672.0 MiB)
  because capacity stays held through unprepare evidence.
- **The lifecycle contract is a separate safety axis.** `gate` alone has
  10,917 combined violations (4,722 duplicate-device and 6,195 premature
  release), because it releases capacity at termination without waiting for
  unprepare evidence. `gate_contract` has zero in every cell; `declared_only`
  and `posthoc_reclaim` have 11,395 and 11,439 respectively.
- These are deterministic simulator counts, not statistical estimates; the
  paired direction counts are reported without a significance claim.

## Provenance notes

- The CSV is deterministic and has no wall-clock or environment columns. The
  checked-in primary and repeat files are byte-identical with SHA-256
  `7cb42ff67895f422a44d8b6b6b4bbe75ace769cd434fc8ddf14c1f877354b56f`.
- The sidecar `experiments/recovery-comparison/data/recovery-comparison.csv.meta.json`
  was written with the `artifactmeta` CLI (`artifactmeta/v1`): it records the
  artifact path and SHA-256, source commit
  `7f1ef877ef0c1fb41346c68879782a56ac5fd9d5`, `working_tree_state: dirty`
  (the experiment files and other worktree changes were uncommitted at
  capture), `generated_at: 2026-12-21T03:31:10Z`, the runner/command, and
  Go 1.27.5 / windows / amd64 / `Intel64 Family 6 Model 186 Stepping 2,
  GenuineIntel`. `TestArtifactSidecarMatchesArtifact` verifies the sidecar hash
  against the CSV.

## Boundary

- Local, synthetic, deterministic simulator only: no real GPU, no cluster, no
  wall-clock measurement, no real OOM or device failure.
- `posthoc_reclaim` is our simplified model of a post-hoc/multi-signal recovery
  approach, not the original Ghost Occupancy implementation; its source is
  unresolved in [related-work.md](../docs/comparisons/related-work.md) and its
  reported percentages are not used or verified here. No claim is made about
  original Ghost Occupancy code or upstream benchmarks.
- Hidden occupancy is a synthetic periodic memory-only occupant; the gate
  safety observed here depends on the fixed 512 MiB margin covering the maximum
  512 MiB hidden pulse. Changing the margin, hidden pulse, refresh period, or
  evidence delays is a new pre-registration.
- The lifecycle is a discrete-tick evidence model: Pod-gone evidence arrives
  after 1 tick and unprepare evidence after 2 ticks; post-hoc evictions assume
  termination at the eviction tick and do not gate release/rebind on evidence.
- The trace has a single node view of synthetic cards and does not model
  Kubernetes scheduling, MIG, networking, or multi-node behavior.
- The result is a fixed-grid policy comparison; it is not a fleet, production,
  or upstream scheduler comparison.

## Reproduce

```bash
go run ./experiments/recovery-comparison -out experiments/recovery-comparison/data/recovery-comparison.csv
go run ./experiments/recovery-comparison -out experiments/recovery-comparison/data/recovery-comparison-repeat.csv
sha256sum experiments/recovery-comparison/data/recovery-comparison.csv experiments/recovery-comparison/data/recovery-comparison-repeat.csv
go test -race ./experiments/recovery-comparison -v
```

Expected: 240 data rows, identical SHA-256
`7cb42ff67895f422a44d8b6b6b4bbe75ace769cd434fc8ddf14c1f877354b56f` for both
CSV files, and all tests pass.
