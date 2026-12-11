---
name: reconcile-gate
description: Change or review the pre-bind reconciliation gate. Use when editing admission checks, telemetry freshness, or the memory margin in pkg/reconcile.
---

# Reconcile gate

## When to use

- Editing `pkg/reconcile/reconcile.go`.
- Changing `reconcile.margin_mib`, `reconcile.enabled`, or `reconcile.mode`.
- Reviewing a rejection reason or a stale-telemetry path.
- Adding a scenario that depends on declared-versus-measured admission.

## Procedure

1. Read `evidence/reconcile-gate.md` and the gate source before editing.
2. Keep `Check` pure. It reads the pod and the card; it does not bind, acquire a lease, or mutate the directory.
3. Reject a stale card first. Do not fall back to declared memory.
4. Compare measured free memory minus margin with the request. Never compare declared free memory in the gate.
5. Return a reason that names the failed condition. The reason is part of the audit record.
6. Add table-driven tests: exact fit, one MiB short, stale, missing margin, zero request.
7. Run the demo and compare the stock and reconcile lines with the evidence page.

```bash
go test ./pkg/reconcile
go run ./cmd/sim -scenario reconcile
make verify
```

## Pitfalls

- Subtracting the margin twice: once in the gate and once in feasibility.
- Using `DeclaredFreeMiB` because the measured value is noisy. The gate exists to reject noise, not to hide it.
- Admitting a stale card with `Reason: "ok"`.
- Changing the default margin to make a demo pass. Fix the scenario or the measurement.
- Returning an empty reason, which makes a rejection impossible to diagnose.

## Code pointers

- `pkg/reconcile/reconcile.go`
- `pkg/model/interfaces.go`
- `pkg/model/types.go`
- `pkg/config/config.go`
- `cmd/sim/main.go`

## Evidence

- `evidence/reconcile-gate.md`
- `evidence/real-gap-anchor.md`
- `evidence/boundaries.md`
