# Interference-aware placement

## Claim

Scoring a card by measured neighbor load keeps sensitive pods away from noisy ones. In the reference demo, sensitive pods isolated on a quiet card rise from 0/8 to 8/8.

## Setup

| Item | Value |
|---|---|
| Topology | Two simulated cards with equal slice counts |
| Workload | Sixteen pods, half sensitive and half noisy |
| Stock path | First-fit packs both classes onto the first card |
| Aware path | Noisy pods go to one card; sensitive pods use the score to choose the quieter card |
| Interference signal | Measured used memory on the candidate card |

The sensitive flag is an input to the scenario, not an inference. The demo
isolates the interference term: both cards have the same free slice count and
no accounting gap, so the measured-load difference is what changes the score.

A larger controlled matrix is not reproduced in this repository.

## Baseline

The baseline is first-fit on the declared view: both classes fill the first
card in arrival order, with no score. The tested path binds the noisy half to
one card first, then scores each sensitive pod and sends it to the quieter
card. Both paths use the same pods and card shape.

## Result

| Path | Sensitive pods on the quiet card |
|---|---|
| Stock first-fit | 0/8 |
| Measured-load score | 8/8 |

The stock path mixes sensitive and noisy pods on the first card, so no sensitive
pod is isolated. The aware path puts noisy load on one card and sends sensitive
pods to the other.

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

The scorer is in `pkg/scoring/scoring.go`. The default interference weight is
in `pkg/config/config.go`; the extender applies `-config` at startup and the
`/admin/config` store afterwards, with explicit flags taking precedence.
