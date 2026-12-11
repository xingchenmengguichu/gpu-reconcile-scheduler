# Pre-bind reconciliation gate

## Claim

A pre-bind gate that compares declared and measured free memory rejects placements the declared ledger would admit. In the controlled scenario, startup failures fall from 8.7 to 0.

## Setup

The reference demo builds a small set of simulated cards. Each card advertises declared free memory that includes an undeclared holder; the measured free memory is lower. Eight identical pods are offered.

| Path | Admission rule | What happens |
|---|---|---|
| Stock | Declared free memory and free slices | First-fit admits while the ledger looks free |
| Reconcile | Measured free memory minus margin, then declared fit | Rejects while the holder is present; admits after the holder releases |

The gate also rejects a card marked stale. The reference demo uses pre-set measured values; it does not query a real device.

## Result

| Path | Admitted | Startup failures |
|---|---|---|
| Stock, declared only | 4/8 | 4 |
| Reconcile gate | 8/8 | 0 |

Reference research result: controlled startup failures 8.7 → 0.

The demo shows the mechanism: the stock path binds pods that the measured card cannot hold, while the reconcile path waits for the holder to release and then admits all pods. The research number and the demo count come from different inputs. Do not convert one into the other.

## Boundary

- The scenario is controlled. The holder releases at a known point; a real cluster may never release.
- The card shape and pod size are fixed. A different request mix can change the admission count.
- The result is about unsafe binds, not about real OOM. Real OOM cannot be measured on the single-card platform. See [boundaries.md](boundaries.md).
- The gate rejects stale telemetry; it does not repair the measurement source.
- No multi-node or production claim follows from this page.

## Reproduce

```bash
make demo
go run ./cmd/sim -scenario reconcile
```

Expected line:

```text
scenario=reconcile-gate stock=4/8 reconcile=8/8 startup_failures=4->0
```

The gate implementation is in `pkg/reconcile/reconcile.go`. The margin is configured under `reconcile.margin_mib` in `pkg/config/config.go`.
