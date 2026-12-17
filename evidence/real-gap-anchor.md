# Real single-card gap anchor

## Claim

On a real single GPU, the declared free-memory view overstates measured free memory by `1088 + H` MiB when an undeclared holder keeps `H` MiB. The declared and measured free-memory series keep the same rank order across the sweep (Spearman 1.0).

## Setup

| Item | Value |
|---|---|
| Platform | One GPU on one host |
| Holder | A side process that allocates `H` MiB outside Kubernetes |
| Declared view | Free memory reported by the allocator and the directory |
| Measured view | Free memory read from the device query |
| Sweep | `H` from 0 to 6144 MiB |
| Gap | Declared free minus measured free |

The holder is the only controlled variable. The fixed offset comes from the platform. The anchor does not decompose it into driver, allocator, or reserved-memory components. The variable part is the hidden hold.

The reference demo replays the arithmetic. It does not read a GPU. The
repository ships seven historical aggregate rows in
`experiments/real-gap-anchor/data/real-gap.csv`. The historical 280-pair raw
log is not in this repository; a fresh 280-pair re-measurement is shipped in
[real-gap-remeasurement.md](real-gap-remeasurement.md) and
`experiments/real-gap-anchor/data/raw-real-gap.csv` (gap `1089 + H`, max
residual 0).

## Result

| Hidden hold `H` | Declared minus measured |
|---|---|
| 0 MiB | 1088 MiB |
| 6144 MiB | 7232 MiB |
| General | `1088 + H` MiB |

Spearman rank correlation between the declared and measured free-memory series: 1.0.

The linear form matters more than either endpoint. A scheduler that trusts the declared view undercounts the hidden hold by a fixed offset plus the hold itself.

## Boundary

- One card, one platform, one driver version. The fixed offset can differ on another card or driver.
- The historical raw 280-pair log is not shipped; the seven aggregate rows are the historical subset. A fresh 280-pair log is shipped in [real-gap-remeasurement.md](real-gap-remeasurement.md). The demo replays the historical rows, not the hardware run.
- The holder is a controlled process, not an arbitrary workload. A workload that allocates after admission behaves differently.
- The anchor measures free-memory accounting, not OOM. Real OOM cannot be measured on the single-card platform. See [boundaries.md](boundaries.md).
- The sweep is not a multi-tenant or multi-node experiment.
- The Spearman value describes this sweep, not a general correlation across clusters.

## Reproduce

Reference demo:

```bash
make demo
go run ./cmd/gpu-reconcile-scheduler sim -scenario real-gap
```

Expected line:

```text
scenario=real-gap H=0..6144 gap=1088+H spearman=1.0
```

Hardware anchor:

1. Reserve one GPU and stop all other GPU work.
2. Read the declared free memory for the card.
3. Start a side process that holds `H` MiB.
4. Read the measured free memory from a device query, for example `nvidia-smi` on an NVIDIA host.
5. Subtract measured from declared and repeat across the sweep.

The demo reproduces the arithmetic over the seven historical rows, not the
hardware measurement. The historical 280-pair log is not in this repository; a
fresh 280-pair sweep is reproducible with `experiments/real-gap-anchor/measure.py`
and is recorded in [real-gap-remeasurement.md](real-gap-remeasurement.md). A
hardware rerun needs a GPU host and a controlled holder.
