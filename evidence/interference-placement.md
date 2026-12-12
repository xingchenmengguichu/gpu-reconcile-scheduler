# Interference-aware placement

## Claim

Scoring a card by measured neighbor load keeps sensitive pods away from noisy ones. Completion rises from 8/16 to 16/16 in the controlled study.

## Setup

| Item | Value |
|---|---|
| Topology | Two simulated cards with equal slice counts |
| Workload | Sixteen pods, half sensitive and half noisy |
| Stock path | First-fit spreads both classes across both cards |
| Aware path | Noisy pods go to one card; sensitive pods use the score to choose the quieter card |
| Interference signal | Measured used memory on the candidate card |

The sensitive flag is an input to the scenario, not an inference. The score also includes accounting and fragmentation terms; the interference term is the one under test.

The demo prints sensitive completions out of eight. The controlled study prints total completions out of sixteen. Both come from the same mechanism on different inputs.

## Result

| Path | Sensitive completions (demo) | Total completion (controlled study) |
|---|---|---|
| Stock first-fit | 0/8 | 8/16 |
| Interference-aware | 8/8 | 16/16 |

The stock path mixes sensitive and noisy pods, so no sensitive pod completes on a quiet card. The aware path puts noisy load on one card and sends sensitive pods to the other, so all sensitive pods complete.

## Boundary

- The interference signal is measured memory use. It is a proxy, not a latency measurement.
- The topology is two cards on one simulated node. A larger topology changes the placement options.
- The sensitive flag is known in advance. A real workload may not declare it.
- The result is completion under a controlled scenario, not raw throughput. This project does not claim a throughput advantage. See [boundaries.md](boundaries.md).
- No real GPU contention benchmark or multi-node claim follows from this page.

## Reproduce

```bash
make demo
go run ./cmd/gpu-reconcile-scheduler sim -scenario interference
```

Expected line:

```text
scenario=interference stock_sensitive=0/8 aware_sensitive=8/8
```

The scorer is in `pkg/scoring/scoring.go`. The interference weight is configured under `scoring.interference_weight` in `pkg/config/config.go`.
