# Lease reclaim

**Question.** Does an idle lease return its capacity without leaving occupancy behind?

**Run.**

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario reclaim
```

**Reference output.**

```text
scenario=reclaim active_before=1 reclaimed=1 free_mib=6144->8192
```

**What happens.** One 2 GiB pod binds on an 8 GiB card and opens an active lease. After the idle window, `Executor.Reclaim` expires the lease and returns the 2 GiB to the directory in the same operation.

**Boundary.** This reference scenario uses the in-memory lease store; the shipped `serve -journal` admission service persists leases through the journal and runs a background reclaim loop. A larger controlled trace from an earlier archive is not reproduced in this repository.
