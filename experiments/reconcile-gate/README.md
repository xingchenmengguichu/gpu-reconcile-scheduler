# Reconcile gate

**Question.** Can a pre-bind check prevent startup failures caused by undeclared occupancy?

**Run.**

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile
```

**Reference output.**

```text
scenario=reconcile-gate stock_placed=4/8 stock_unplaced=4 reconcile_placed=8/8 reconcile_unplaced=0
```

**What happens.** Four cards report 8192 MiB declared free but hold 4096 MiB of undeclared memory. The stock path places one pod per card; the other four find no card whose measured free memory covers the request. The reconcile path compares measured free memory minus a 512 MiB margin before binding, rejects while the holder is present, and admits all eight pods after the holder releases.

**Boundary.** This is a reference scenario. The research matrix reports 8.7 → 0 startup failures over its controlled scenarios; the full matrix is in the private research archive.
