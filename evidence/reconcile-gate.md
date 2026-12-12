# Pre-bind reconciliation gate

## Claim

A pre-bind gate that compares measured free memory with the request plus a margin rejects placements the declared view would admit. In the reference demo, the stock path places 4 of 8 pods and the gate places 8 of 8 after the holder releases. In the controlled study, average startup failures per run fall from 8.7 to 0.

## Setup

The reference demo builds four simulated cards and offers eight identical pods.

| Item | Value |
|---|---|
| Cards | 4, one node, 4 slices each |
| Declared free memory | 8192 MiB per card |
| Measured free memory | 4096 MiB per card, held by an undeclared process |
| Pod | 3700 MiB, 1 slice |
| Margin | 512 MiB |
| Release point | After the first admission pass, the holder releases all cards |

| Path | Admission rule | What happens |
|---|---|---|
| Stock | Declared free memory and free slices, then a measured startup check | Places one pod per card; the other four find no card whose measured free memory covers the request |
| Reconcile | Measured free memory minus margin, then declared fit | Rejects every card while the holder is present; admits all eight after the release |

The gate also rejects a card marked stale, and a card whose measured sample is older than the configured max age. The demo uses pre-set measured values and timestamps; it does not query a real device.

## Result

| Path | Placed | Unplaced | Startup failures |
|---|---|---|---|
| Stock | 4/8 | 4 | Not measured; the startup check prevents the bind |
| Reconcile gate | 8/8 | 0 | 0 |

Reference research result: average controlled startup failures per run `8.7 → 0`.

The demo and the controlled study use different baselines. The demo's stock path checks measured memory before it places a pod, so it strands capacity instead of binding an unsafe pod. The controlled study's baseline trusts the declared view and counts the pods that fail at startup. Both are failures of the same missing gate, but they are not the same measurement. Do not convert one into the other.

## Boundary

- The scenario is controlled. The holder releases at a known point; a real cluster may never release.
- The card shape and pod size are fixed. A different request mix can change the placement count.
- The demo shows a placement decision, not a real OOM. Real OOM cannot be measured on the single-card platform. See [boundaries.md](boundaries.md).
- The gate rejects stale telemetry by flag or by age; it does not repair the measurement source.
- The demo stamps `MeasuredAtMillis`; a real adapter must fill it from the sample time.
- No multi-node or production claim follows from this page.

## Reproduce

```bash
make demo
go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile
```

Expected line:

```text
scenario=reconcile-gate stock_placed=4/8 stock_unplaced=4 reconcile_placed=8/8 reconcile_unplaced=0
```

The gate implementation is in `pkg/reconcile/reconcile.go`. The margin is configured under `reconcile.margin_mib` in `pkg/config/config.go`.
