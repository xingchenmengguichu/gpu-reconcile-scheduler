# Scale 10k: decision latency and sustained admission

## Claim

At 10,000 cards and 1,000 tenants, one full decision that snapshots the
directory and scans all 10,000 candidates through the gate and scored paths
has p99 1.51-2.00 ms on the recorded Windows machine, below the pre-registered
25 ms p50 / 100 ms p99 budgets. On the fixed 1,000-pod trace, the gate admits
1,000/1,000 pods with zero startup failures at both 1,000 and 10,000 cards.
The two deterministic trace passes are byte-identical; the full trace grid
takes about 2.5 s per run, inside the 45-minute cap.

## Setup

The experiment is pre-registered in `experiments/scale-10k/README.md`. It is
a single-process synthetic trace and a wall-clock probe, not a throughput,
SLA, or GPU measurement.

- Fixed inputs: 4,096 MiB cards, 8 slices, 8 cards per node, 1,000 pods, 60
  ticks, arrivals through tick 20, hidden hold 512 MiB for 10 ticks, stale
  window 20 ticks, pod sizes 256/512/1,024 MiB, 1,000 tenants round-robin,
  sensitive every 10 pods, gate margin 128 MiB, weights interference 1 / gap 1
  / packing 0.5, paths declared, gate, scored.
- Trace cells: C1 = 1,000 cards; C2 = 10,000 cards. The runner uses the
  deterministic seed-0 trace generator (`replay.RunPath`) and does not alter
  the published demo pins.
- Latency probe: 10,000 cards, 1,000 tenants, 20 discarded warm-up decisions,
  500 measured decisions per path, cycling through the fixed pod set. Every
  decision calls `directory.Snapshot` and `replay.Decide` over all 10,000
  cards; the runner records the scanned count and exits as invalid if any
  sample scans fewer.
- Percentiles use the rounded-index quantile `sorted[round((n-1)q)]` on sorted
  samples (0-based, `math.Round` half away from zero). Memory is `MemStats`
  `Alloc` and `Sys` after a forced GC at the end of each path.

## Baseline

The control cell C1 (1,000 cards) separates "10k cards is slow" from "the trace
is slow at any size"; if C1 fails H1, the C2 comparison is reported invalid.
The declared-only path is the admission baseline for the trace. The latency
budget is absolute, not a comparison with an upstream scheduler; the declared
path's timing is recorded but is not part of H2.

## Result

**H1 (gate correctness at scale): supported.** Both C1 and C2 have gate
started 1,000/1,000 and gate startup failures 0 (at least 95% of offered pods
and zero failures). The declared path also starts 1,000/1,000 with zero
startup failures on this oversized-capacity trace; this trace does not create
the declared-only failure surface seen in the smaller dense cells.

**H2 (decision latency): supported.** Every gate and scored row in both runs
meets p50 ≤ 25 ms and p99 ≤ 100 ms:

| Run | Path | p50 (ns) | p99 (ns) |
|---:|---|---:|---:|
| 1 | `declared` | 0 | 1,504,300 |
| 1 | `gate` | 0 | 1,999,100 |
| 1 | `scored` | 518,200 | 1,576,000 |
| 2 | `declared` | 0 | 1,506,900 |
| 2 | `gate` | 0 | 1,506,700 |
| 2 | `scored` | 520,600 | 1,505,600 |

The p50 values are quantized by the Windows monotonic clock, as anticipated in
V4; the budgets are far above that resolution. Each row has 500 samples,
10,000 cards, 1,000 tenants, and heap values recorded (about 2.0 MB `Alloc`;
`Sys` 21.9 MB in run 1 and 34.5 MB in run 2).

**H3 (determinism): supported.** The two deterministic trace CSVs are
byte-identical with SHA-256
`bfce117b874d5043b25a06d3ab7c732628f001bf8ca56e866a490907f6047e23`.
Both runs satisfy H1. The latency CSVs are environment-specific and have
different hashes, as pre-registered.

**H4 (scale cost, exploratory): supported.** The trace grid finished in
2.521 s (run 1) and 2.501 s (run 2), well under 45 minutes per run; no cell
(all three paths for one card count) approached the 15-minute stop threshold,
so the "engine not viable at this size" branch was not triggered.

Trace rows (deterministic):

| Cards | Declared started/failures | Gate started/failures | Scored started/failures | Scored place p50/p95 ticks | Slice peak % | Mem peak % | Cards peak | Pods/card | Stale pp | Cumulative pp |
|---:|---|---|---|---|---|---:|---:|---:|---:|---:|---:|
| 1,000 | 1,000/0 | 1,000/0 | 1,000/0 | 0/0 | 3.750 | 3.862 | 63 | 5.263 | — | 0.084 |
| 10,000 | 1,000/0 | 1,000/0 | 1,000/0 | 0/0 | 0.375 | 0.386 | 63 | 5.263 | — | 0.084 |

The 10k cell spreads the same 1,000 pods over more cards, so the peak fill
drops by roughly 10x while placement wait stays zero. The final 20-tick stale
window has no active pods, so its share is undefined (blank) rather than
0.00pp; cumulative active-memory occupancy deviates by 0.084 pp. Fairness
targets are arrival-count shares from the fixed tenant plan, while the measured
units are active memory occupancy in MiB. After the frozen registration,
fairness accounting was corrected from bind-tick totals to per-tick active
occupancy and both deterministic passes were rerun; H1-H4 and the latency files
are unchanged in scope.

## Boundary

- Synthetic single-process trace and a wall-clock probe; no throughput,
  production capacity, GPU performance, or upstream scheduler claim.
- Windows timing quantization makes sub-millisecond p50 uninterpretable; the
  p99 values are above the tick and the pass/fail budgets are coarse.
- The latency probe repeats a fixed 10k-card view with fresh, non-stale cards;
  it does not include bind, API calls, network, or concurrent load.
- The trace has ample capacity at both cells, so both declared and gate start
  every pod; this page does not claim a start-rate advantage over declared.
- Timing is environment-specific (Go 1.24.0, windows/amd64, recorded CPU); do
  not compare p99 across machines as a benchmark.
- No memory threshold is set; memory is recorded only.

## Reproduce

```bash
go run ./experiments/scale-10k -run 1 \
  -out experiments/scale-10k/data/scale-10k.csv \
  -latency-out experiments/scale-10k/data/scale-10k-latency-run1.csv
go run ./experiments/scale-10k -run 2 \
  -out experiments/scale-10k/data/scale-10k-repeat.csv \
  -latency-out experiments/scale-10k/data/scale-10k-latency-run2.csv
sha256sum experiments/scale-10k/data/scale-10k.csv experiments/scale-10k/data/scale-10k-repeat.csv
go test ./experiments/scale-10k -run TestFrozenCriteria -v
```

Expected: two trace rows, matching trace SHA-256, three latency rows per run,
and `TestFrozenCriteria` PASS. Run the two passes sequentially with no other
CPU-heavy work.
