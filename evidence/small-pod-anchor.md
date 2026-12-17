# Small-pod anchor: per-process cost of many small tenants

## Claim

On an RTX 4060 Laptop 8 GiB, each additional small CUDA process costs about
**90 MiB** of measured memory beyond its declared hold, independent of the hold
size: 8 processes holding 256 MiB each declare 2,048 MiB but measure 2,749 MiB
(gap 701 MiB, 34% over the declared sum). A declared allocator view that only
sums holds therefore underestimates a dense small-pod fleet by roughly 90 MiB
per tenant.

## Setup

- `experiments/small-pod-anchor/measure_many.py`: a parent process starts N
  worker processes (`1`, `2`, `4`, `8`); each worker allocates 256 or 512 MiB
  in 64 MiB chunks, never writes, and sleeps 8 seconds. The parent samples
  `nvidia-smi memory.used/free` every 200 ms.
- Baseline per group: the card's used memory measured immediately before the
  group starts (desktop and driver overhead, ~2.6 GiB at the time). The
  reported gap is `measured-used - baseline-used - sum(holds)`.
- One card, one driver state, one machine; the card's free memory was about
  5 GiB, so the 8×512 group was refused by the safety check.
- Raw data: `experiments/small-pod-anchor/data/small-pod-groups.csv` (142
  samples across five groups).

## Baseline

The baseline is the mere sum of the declared holds: what a declared-only
allocator view would count. The measured channel is `nvidia-smi`'s used
memory minus the pre-group baseline. The gap between the two is the per-process
context cost; comparing groups isolates its scaling with process count.

## Result

Per-group gap (MiB), baseline-subtracted:

| Group | Samples | Gap min | Gap median | Gap max | Gap per worker |
|---|---|---|---|---|---|
| 1×256 | 29 | 95 | 95 | 125 | 95 |
| 2×256 | 29 | 140 | 151 | 200 | 75.5 |
| 4×256 | 29 | 363 | 363 | 393 | 90.8 |
| 8×256 | 26 | 701 | 701 | 766 | 87.6 |
| 4×512 | 29 | 363 | 368 | 393 | 92.0 |

Reading:

- The gap grows with process count, not with hold size: 4×512 and 4×256 have
  the same gap (363–368 MiB). The per-worker marginal cost lands at 75–95 MiB.
- At eight tenants the declared sum (2,048 MiB) understates measured usage by
  701 MiB — 34% — which on a 4 GiB light-edge card is 17% of capacity.
- The per-group medians are tight (min/max within a few tens of MiB), so the
  cost is a stable per-process constant rather than a noisy allocation effect.

## Boundary

- One card, one laptop, one driver state; the baseline moved with the desktop
  session (roughly 2.6 GiB at the time). Different driver sessions or a headless
  node change the constant.
- These are processes holding memory, not Kubernetes pods; no device plugin,
  no MIG, no cgroup enforcement. The anchor measures the accounting channel the
  collector and the gate consume (`nvidia-smi`), not an OOM experiment.
- Windows WDDM overcommit: fitting does not imply that work would succeed; this
  page reports memory accounting only.
- The hold sizes (256/512 MiB) stand in for small light-edge pods; they are not
  a workload. No throughput, latency, or completion claim.
- One run per group; the parent refuses groups that would cross its reserve.
  Do not extrapolate to other GPU models without re-measuring.

## Reproduce

```bash
python experiments/small-pod-anchor/measure_many.py \
  --groups 1:256,2:256,4:256,8:256,4:512 \
  --hold-seconds 8 --sample-interval-ms 200 --reserve-mib 1024 \
  > experiments/small-pod-anchor/data/small-pod-groups.csv
# This page is itself checked by the provenance tests:
go test ./test/provenance
```

The CSV on stdout is the raw data; stderr prints the row and group counts. The
page's table is the per-group minimum, median, and maximum of the `gap_mib`
column, divided by the worker count for the last column.
