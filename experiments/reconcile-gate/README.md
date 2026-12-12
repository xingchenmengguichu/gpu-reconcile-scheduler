# Reconcile gate

**Question.** Can a pre-bind check prevent startup failures caused by undeclared occupancy?

**Run.**

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile
```

**Reference output.**

```text
scenario=reconcile-gate stock_started=8/8 stock_startup_failures=4 gate_started=8/8 gate_startup_failures=0
```

**What happens.** Four cards report 8192 MiB declared free but hold 4096 MiB of undeclared memory. The stock path binds on the declared view: four pods start, four fail the measured startup check, and the failed pods retry after the holder releases. The reconcile path compares measured free memory minus a 512 MiB margin before binding, defers all eight while the holder is present, and starts all eight after the release. Both paths eventually start 8/8; the gate avoids the four failed starts.

**Boundary.** This is a reference scenario. A larger controlled matrix from an earlier archive is not reproduced in this repository.
