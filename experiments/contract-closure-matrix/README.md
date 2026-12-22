# Contract closure matrix: local full-chain C1–C5 traces

> Status: pre-registered runner; last updated: 2026-12-22.
>
> Deterministic local loopback HTTP + file journal + synthetic device matrix.
> Not a real-cluster, kubelet, kube-scheduler, GPU/MIG, or HA claim.

## Question

Do a fixed set of local scenarios exercise the real exported components across
the chain—placement planning, admission HTTP, file-journal recovery, DRA
generation replacement, and two-phase eviction evidence—while each stage meets
its contract label?

## Grid

Four scenarios × three seeds = **66 stage rows**:

1. `strict_clean_reopen`: `PlanWindows` → HTTP `/reserve` → `/activate` →
   strict evidence gate and `/complete` with evidence → reopen journal →
   released terminal and zero live leases.
2. `stale_activation_replan`: fresh plan → pending hold → stale card causes
   HTTP 409 on `/activate` and keeps pending state → `/unreserve` terminal →
   reopen → fresh replan.
3. `strict_hard_end_restart`: active full-card lease with hard end →
   `PlanWindows(StrictHardEnd=true)` refuses premature reuse → missing evidence
   returns 409/active → evidence completes → reopen → capacity reusable.
4. `dra_stale_generation`: `pkg/dra` allocation at generation 1 → pool
   replacement generation 2 → stale claim blocks new allocation → explicit
   release re-enables allocation → two-phase `EvictionLifecycle` ordering.

## Criteria

Every row must match `expected == observed`, `pass=1`, `verdict=pass`; a
mismatch fails the run without writing a CSV. The runner is deterministic and
writes sorted rows; repeated runs must be byte-identical.

## Boundary

- Loopback HTTP and temporary file journals; controller/reservation runtime is
  not part of this matrix (see `controller-admission-restart` and
  `controller-loop`).
- Synthetic DRA devices and in-memory preemption lifecycle only; no real
  Kubernetes API, kubelet, kube-scheduler, GPU/MIG, etcd cluster, or HA.
- C4 progress is covered by `controller-loop`, `controller-progress`, and
  `controller-admission-restart`; this matrix focuses on cross-layer C1/C2/C3/C5
  wiring and recovery.

## Reproduce

```bash
go run ./experiments/contract-closure-matrix -out experiments/contract-closure-matrix/data/contract-closure-matrix.csv
go test -race -count=1 ./experiments/contract-closure-matrix
```
