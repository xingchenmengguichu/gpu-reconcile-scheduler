---
name: reconcile-gate
description: Change or review the pre-bind reconciliation gate. Use when editing admission checks, telemetry freshness, or the memory margin in pkg/reconcile.
---

# Reconcile gate

## When to use

- Editing `pkg/reconcile/reconcile.go`.
- Changing `reconcile.margin_mib`, `reconcile.enabled`, or `telemetry.max_age`.
- Reviewing a rejection reason, a stale-telemetry path, or the sample-age check.
- Adding a scenario that depends on declared-versus-measured admission.

## Procedure

1. Read `evidence/reconcile-gate.md` and the gate source before editing.
2. Keep `Check` pure. It reads the pod and the card, plus `Gate.NowMillis` and `Gate.MaxAgeMillis`; it does not bind, acquire a lease, or mutate the directory.
3. Reject a card marked stale, and reject a sample older than the max age. A card without `MeasuredAtMillis` is stale when the age check is on.
4. Compare measured free memory minus margin with the request. Never compare declared free memory in the gate.
5. Return a stable reason code (`stale_telemetry`, `measured_shortfall`, `ok`). The reason is part of the audit record and the metrics labels.
6. Add table-driven tests: exact fit, one MiB short, stale flag, old sample, missing timestamp, zero request.
7. Run the demo and compare the stock and reconcile lines with the evidence page.

```bash
go test ./pkg/reconcile
go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile
make verify
```

## Pitfalls

- Subtracting the margin twice: once in the gate and once in feasibility.
- Using `DeclaredFreeMiB` because the measured value is noisy. The gate exists to reject noise, not to hide it.
- Admitting a stale card with `Reason: "ok"`.
- Leaving `MeasuredAtMillis` at zero when the age check is on. The card is rejected, not treated as fresh.
- Mixing clocks: the sample timestamp and `NowMillis` must use the same source.
- Changing the default margin or max age to make a demo pass. Fix the scenario or the measurement.
- Returning an empty reason, which makes a rejection impossible to diagnose.

## Code pointers

- `pkg/reconcile/reconcile.go`
- `pkg/model/interfaces.go`
- `pkg/model/types.go`
- `api/protocol/types.go`
- `pkg/config/config.go`
- `pkg/scenarios/scenarios.go`

## Evidence

- `evidence/reconcile-gate.md`
- `evidence/real-gap-anchor.md`
- `evidence/boundaries.md`
