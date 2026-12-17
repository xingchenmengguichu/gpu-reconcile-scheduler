# Active negative results ledger

> Status: index of negative findings ｜ last updated: 2026-12-17.
>
> This page collects results that did not meet their pre-registered criteria or
> expose a careful boundary. They remain part of the active evidence and get the
> same space as positive claims. Each entry links the full page and the test
> that keeps the result from drifting.

| Area | Negative or bounded result | Full page | Pinned by |
|---|---|---|---|
| Dense sensitivity | The pre-registered H1a floor (24/27) was not met; packing differences are small and directionally mixed | [dense-sensitivity](../../evidence/dense-sensitivity.md) | `TestFrozenCriteria` in the experiment |
| Dense capacity | Shortfall criteria H2 and H3 were not met; margin 64 vs 256 leaves starts identical | [dense-capacity](../../evidence/dense-capacity.md) | `TestFrozenCriteria` in the experiment |
| Comparison matrix | Tight-load gate arms have more deadline misses than declared (64.55-65.85 vs 21.35); completion is equal | [comparison-matrix](../../evidence/comparison-matrix.md) | `TestFrozenCriteria` in the experiment |
| Telemetry noise | Margin-band accepts (18.59% at σ=64, margin 128) are a cost of the margin; synthetic independent noise only | [telemetry-noise](../../evidence/telemetry-noise.md) | `TestFrozenCriteria` in the experiment |
| Trust check | Collusion and in-tolerance false reports are not detected; check is opt-in | [trust-check](../../evidence/trust-check.md) | `TestGateDoesNotCompareChannels` |
| Ledger wiring | H1 fairness improvement was not supported: the retired endpoint metric was identical (0.839 pp tight), and the new pre-registered per-tick active-occupancy metric is worse for the ledger (10.714 vs 5.681 pp tight; H1' not supported) | [ledger-wiring](../../evidence/ledger-wiring.md) | `TestFrozenCriteria` in the experiment |
| Trace replay | Final stale window has no active pods (undefined n/a); cumulative occupancy fairness deviates 3.20 pp on the fixed trace | [trace-replay](../../evidence/trace-replay.md) | replay tests |
| Real-gap anchors | Single-card platform only; no fleet/production false-OOM claim | [real-gap-anchor](../../evidence/real-gap-anchor.md), [re-measurement](../../evidence/real-gap-remeasurement.md) | anchor tests |
| Scale 10k | Single-process Windows probe; ample-capacity trace; not a production SLA or fleet result | [scale-10k](../../evidence/scale-10k.md) | `TestFrozenCriteria` in the experiment |
| Security scan | External scan incomplete (`scanner_enobufs`); no certification claim | [scan-limitations](../security/scan-limitations.md) | status guard / document check |
| Upstream comparison | No same-workload upstream run; result table remains empty | [upstream](../comparisons/upstream.md) | provenance/CI policy |

## Why this page exists

A supported mechanism can fail a criterion or carry a visible cost. The active
repository reports both without turning an exploratory difference into a win.
New negative results should be added here when an evidence page records one.
Archive-only weakness ledgers at `docs/design/competitive-weakness-ledger.md` in
`gpu-sched-helper@6e7bbd63` are a reading reference only, not active evidence.
