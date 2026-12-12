# gpu-reconcile-scheduler

> Reconcile the books before scheduling.

[![ci](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml)
[![go](https://img.shields.io/badge/go-1.24-00ADD8)](https://go.dev)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![status](https://img.shields.io/badge/status-research%20prototype-orange)](#status)

Kubernetes schedules a GPU from a declared request. The card may already hold memory and compute that the request never sees. A pod that passes the declared check can still fail at startup; a sensitive job can land beside a noisy neighbor; capacity can sit in an occupancy record with no terminal state.

This repository makes reconciliation a scheduling stage. Before a bind, the scheduler compares declared and measured state, rejects a card the device cannot actually satisfy, gives every occupancy a lease with a terminal state, and accounts for fairness over the run rather than at one instant.

![The scheduling loop](docs/assets/loop.svg)

In the reference demo: placements `4/8 → 8/8`, sensitive completions `0/8 → 8/8`, idle leases `1 → 0`, share deviation `8.33 → 1.67 pp`.

## The failure, in one card

A 24 GiB card advertises 20 GiB free. A side process holds 9 GiB outside Kubernetes, so the device reports 11 GiB. A 12 GiB pod passes the declared check. Without a gate, the scheduler binds it and the container dies at startup.

![One card, two views](docs/assets/gap.svg)

With the gate:

```text
measured 11 GiB − margin 0.5 GiB = 10.5 GiB < request 12 GiB  → reject
```

The pod waits. When the holder releases, the same pod is admitted. The rest of the loop exists to make that decision consistent, auditable, and recoverable.

## What changes

| Failure | What the loop does | Reference demo (`make demo`) | Controlled study | Evidence |
|---|---|---|---|---|
| Startup failure | Reconcile measured free memory before bind; reject a stale card | `stock_placed=4/8` → `reconcile_placed=8/8` after the holder releases | average startup failures per run `8.7 → 0` | [reconcile-gate](evidence/reconcile-gate.md) |
| Neighbor interference | Score feasible cards by measured neighbor load | sensitive completions `0/8 → 8/8` | completion `8/16 → 16/16` | [interference](evidence/interference-placement.md) |
| Idle occupancy | A lease reaches a terminal state; reclaim returns capacity | `active_before=1 reclaimed=1 free_mib=6144->8192` | idle occupancy `26.9% → 0` | [idle-reclaim](evidence/idle-reclaim.md) |
| Unfair accounting | A cumulative ledger replaces the instantaneous share | max deviation `8.33 pp → 1.67 pp` | `9.51 → 1.19 pp`, completion `+29%` | [ledger](evidence/governance-ledger.md) |
| Declared/measured gap | A dual-track directory keeps both views | `gap = 1088 + H MiB` across the sweep | hardware anchor, Spearman `1.0` | [real-gap](evidence/real-gap-anchor.md) |

In the first row, the card, the pods, and the workload are identical. The gate changes only the decision point and the wait policy; the result is 8 placements instead of 4.

The two result columns use different inputs. The demo is deterministic and runs from this checkout. The controlled study is the research matrix behind the headline numbers. They are not averaged or converted into each other; each evidence page states both.

Cross-channel trust is a controlled result without a demo yet: four attack types `20/20 → 0/20`, honest requests `80/80`. See [trust-check](evidence/trust-check.md).

## Run the proof

```bash
git clone https://github.com/xingchenmengguichu/gpu-reconcile-scheduler.git
cd gpu-reconcile-scheduler
make demo
```

```text
scenario=reconcile-gate stock_placed=4/8 stock_unplaced=4 reconcile_placed=8/8 reconcile_unplaced=0
scenario=interference stock_sensitive=0/8 aware_sensitive=8/8
scenario=reclaim active_before=1 reclaimed=1 free_mib=6144->8192
scenario=ledger instantaneous=8.33pp cumulative=1.67pp
scenario=real-gap H=0..6144 gap=1088+H spearman=1.0
```

The `real-gap` scenario also prints one line per hidden hold, from `H=0MiB gap=1088MiB` to `H=6144MiB gap=7232MiB`.

| Line | Setup | What it shows |
|---|---|---|
| `reconcile-gate` | 4 cards, 8 pods, 3.7 GiB each; declared 8 GiB, measured 4 GiB; margin 0.5 GiB | Stock places 4; the gate waits for the holder and places 8 |
| `interference` | 2 cards, 16 pods, half sensitive | Stock mixes classes; the score keeps sensitive pods on the quiet card |
| `reclaim` | One 2 GiB lease, idle for 10 s | Reclaim expires the lease and returns 2 GiB |
| `ledger` | Fixed 12-round demand trace, 3 tenants | Stale-sample share vs cumulative share |
| `real-gap` | Arithmetic replay of the single-card anchor | Declared minus measured = 1088 + H MiB |

## The loop in seven questions

| Stage | Question | Code | Failure response |
|---|---|---|---|
| Observe | What do the declared and measured views say now? | `pkg/directory` | Mark stale; the gate rejects it |
| Reconcile | Can the measured card satisfy the request plus margin? | `pkg/reconcile` | Reject the card with a reason |
| Feasibility | Does the request fit the form, slices, and declared memory? | `pkg/feasibility` | Skip the card |
| Score | Which feasible card is the best neighbor? | `pkg/scoring` | Deterministic tie-break |
| Execute | Bind the pod and open a lease | `pkg/execute` | Roll back; a partial bind is a defect |
| Reclaim | Does an active lease still have work? | `pkg/lease`, `pkg/execute` | Expire it and return capacity |
| Evaluate | What happened, and can it be replayed? | `pkg/evaluate` | Keep the audit event |

The order is a contract: a score never overrides a hard constraint, and a stale card is rejected rather than guessed.

## What is actually new

1. **Reconciliation is an admission rule, not a metric.** The gate reads measured free memory, subtracts a margin, and rejects before bind. A declared fit is not a fit. (`pkg/reconcile`)
2. **Occupancy is a contract with a terminal state.** A lease has an owner, a placement, a start time, and exactly one exit. Reclaim returns capacity in the same operation, so an expired lease cannot keep holding memory. (`pkg/lease`, `pkg/execute`)
3. **Fairness is accounted over the run.** The cumulative ledger removes the reset that an instantaneous share gives a tenant that waits. (`pkg/ledger`)

The Kubernetes vocabulary and the extender/plugin surfaces are standard. The seven-stage split is this project's structure; the contribution is the reconciliation gate and the occupancy contract, not a new scheduling algorithm.

## Status

| Component | State | Notes |
|---|---|---|
| Reference core and simulator | stable | deterministic, no cluster required |
| Core exporter (reference) | stable | deterministic scenario; a production adapter replaces it |
| HTTP extender | beta | filter, prioritize, preempt; no bind |
| kube-scheduler plugin | scaffold | Filter/Score stubs; no Reserve, PreBind, or Bind |
| Real GPU cluster | not yet | single-card anchor only; no production claim |

## Why not X

| Project | What it does | What this project adds | What we do not claim |
|---|---|---|---|
| Volcano | batch pipeline, gang, queue, vGPU memory ratio | pre-bind reconciliation, measured interference, lease reclaim | no same-workload win over Volcano |
| Kueue | quota admission, cohort borrowing | device-level feasibility and reconciliation under the quota layer | does not replace Kueue |
| KAI | fractional GPU, consolidation | reconciliation-first admission and terminal occupancy | no better consolidation claim |
| HAMi | extender, per-pod device weights | declared-vs-measured gap, stale telemetry, terminal leases | no HAMi compatibility or win claim |

## Documentation

- [Quickstart](docs/getting-started/quickstart.md)
- [First principles](docs/architecture/first-principles.md)
- [Interfaces](docs/interfaces/README.md)
- [Evidence](evidence/README.md)
- [Design review](docs/architecture/design-review.md)
- [Comparisons](docs/comparisons/upstream.md)
- [Operations](docs/operations/README.md)
- [Metrics](docs/operations/metrics.md) · [Dashboards](deploy/dashboards/README.md)
- [Security](docs/security/threat-model.md)
- [Contributing](CONTRIBUTING.md) · [Review guide](docs/contributing/review.md)

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md), the [review guide](docs/contributing/review.md), and [AGENTS.md](AGENTS.md). The short version: small PRs, a test with every behavior change, conventional commits, DCO sign-off, and no opaque identifiers.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
