# Reconcile gate

**Question.** Can a pre-bind check prevent startup failures caused by undeclared occupancy?

**Run.**

```bash
go run ./cmd/sim -scenario reconcile
```

**Reference output.**

```text
scenario=reconcile-gate stock=4/8 reconcile=8/8 startup_failures=4->0
```

**What happens.** Four cards report 8192 MiB declared free but hold 4096 MiB of undeclared memory. The stock path trusts the declared view; the second pod on each card fails at startup. The reconcile path compares measured free memory minus a 512 MiB margin before binding, rejects while the holder is present, and admits all eight pods after the holder releases.

**Boundary.** This is a reference scenario. The research matrix reports 8.7 → 0 startup failures over its controlled scenarios; the full matrix is in the private research archive.
