# Real single-card re-measurement

## Claim

A fresh 280-pair sweep on an RTX 4060 Laptop GPU (8 GiB) measured a
declared-versus-measured free-memory gap of `1089 + H` MiB for an undeclared
holder of `H` MiB, with a maximum absolute residual of 0 MiB across
`H = 0..6144` MiB. The historical anchor records `1088 + H`; the 1 MiB
difference is baseline and driver state, not a different model.

## Setup

| Item | Value |
|---|---|
| GPU | NVIDIA GeForce RTX 4060 Laptop GPU, 8188 MiB total |
| Baseline free | 7099 MiB before any holder |
| Holder | 256 MiB CUDA allocations made outside the declared view |
| Sweep | `H = 0..6144` MiB in 256 MiB steps |
| Samples | 25 heights x 11 repeats + 5 baseline runs = 280 |
| Declared view | Device total, as an allocator that cannot see the holder |
| Measured view | `cuMemGetInfo` via `torch.cuda.mem_get_info()` |
| Software | Python 3.12, PyTorch 2.5.1+cu121 |

The holder is released between samples. The script allocates but does not
write to the device, so it measures accounting, not a workload or an OOM.

## Baseline

The baseline is the same card with no holder. The declared view stays at the
device total; the measured free value starts at 7099 MiB and falls by `H` while
the holder is present. The fixed offset is the difference between the total and
the baseline free value: 8188 - 7099 = 1089 MiB. The historical run's baseline
was 1 MiB higher, which is why its offset was 1088.

## Result

| Hidden hold `H` | Declared free | Measured free | Gap |
|---|---|---|---|
| 0 MiB | 8188 MiB | 7099 MiB | 1089 MiB |
| 6144 MiB | 8188 MiB | 955 MiB | 7233 MiB |

The linear form `gap = 1089 + H` fits every row with a maximum absolute
residual of 0 MiB. The raw 280 rows are in
`experiments/real-gap-anchor/data/raw-real-gap.csv` (the `experiments/`
directory is excluded from the documentation staging, so the path is not a
site link).

This re-measurement confirms the form of the historical anchor and makes the
raw sweep reproducible. It does not replace the historical seven-row anchor:
the repository keeps both, and the 1 MiB difference is reported rather than
hidden.

## Boundary

- One card, one laptop, one driver state. The fixed offset can differ on
  another card, driver, or baseline occupancy.
- The holder is a controlled allocation. A workload that allocates after
  admission behaves differently.
- The measurement is free-memory accounting, not OOM. The platform overcommits
  memory through WDDM/WSL2, so a fit is not a guarantee of successful work.
- The holder is outside the declared view by construction; this is the failure
  mode under test, not a general device-plugin behavior.
- No multi-tenant, multi-node, or fleet claim follows from this page.
- A different baseline (another process, driver reservation, or context) shifts
  the fixed offset; compare slopes, not only the constant.

## Reproduce

```bash
python experiments/real-gap-anchor/measure.py > experiments/real-gap-anchor/data/raw-real-gap.csv
go run ./cmd/gpu-reconcile-scheduler sim -scenario real-gap
```

The Python script needs a CUDA-capable PyTorch install and an idle card. It
keeps `--reserve-mib` free and stops if the requested hold does not fit. The Go
scenario replays the historical seven-row arithmetic; it does not read a GPU.
