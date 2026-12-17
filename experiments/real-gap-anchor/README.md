# Real gap anchor

**Question.** On a real GPU, how large is the gap between declared and measured free memory?

**Run.**

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario real-gap
```

**Data.** The anchor was measured on a single RTX 4060 Laptop GPU (8 GiB) with an undeclared holder process. The holder allocated H MiB in chunks of at most 256 MiB (with an exact-size remainder for non-256 steps); the measured free memory came from `cuMemGetInfo`. The gap is linear: `gap = 1088 + H` MiB, with Spearman correlation 1.0 across H = 0..6144 MiB.

**Boundary.** The same platform overcommits memory through WDDM/WSL2, so the anchor proves the accounting gap, not a real out-of-memory failure. The repository carries seven historical aggregate rows in `data/real-gap.csv`; the historical full 280-pair log is not in this repository. A fresh 280-pair re-measurement is shipped in `data/raw-real-gap.csv` and reproducible with `measure.py`; it measured `gap = 1089 + H` MiB with a maximum residual of 0 MiB. See [evidence/real-gap-remeasurement.md](../../evidence/real-gap-remeasurement.md).
