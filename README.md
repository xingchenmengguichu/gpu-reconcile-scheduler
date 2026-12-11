# gpu-reconcile-scheduler

> Reconcile the books before scheduling.

[![build](https://img.shields.io/badge/build-passing-brightgreen)](#)
[![go](https://img.shields.io/badge/go-1.24-00ADD8)](https://go.dev)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![status](https://img.shields.io/badge/status-research%20prototype-orange)](#status)

Kubernetes treats a GPU as a scalar. The scheduler trusts the declared request, but the card may already be holding memory and compute that nobody declared. That gap causes four concrete losses: startup OOM, neighbor interference, fragmentation, and idle occupancy.

This project makes reconciliation a first-class scheduling step. Before a pod is bound, the scheduler compares declared and measured state, checks hard feasibility, scores the remaining candidates, executes atomically, and gives every occupancy a terminal state.

```mermaid
flowchart LR
  O[Observe<br/>dual-track directory] --> R[Reconcile<br/>declared vs measured]
  R --> F[Feasibility<br/>shape / slices / memory]
  F --> S[Score<br/>interference / accounting]
  S --> E[Execute<br/>bind / gang / split]
  E --> C[Reclaim<br/>lease / idle / preempt]
  C --> V[Evaluate<br/>metrics / audit]
  V --> O
```

## What changes

| Change | Before | After | Where |
|---|---|---|---|
| Pre-bind reconciliation | declared fits, measured does not → startup failure | reject before bind; controlled startup failures 8.7 → 0 | [evidence/reconcile-gate.md](evidence/reconcile-gate.md) |
| Dual-track directory | declared ledger only | declared + measured; real single-GPU gap 1088 + H MiB | [evidence/real-gap-anchor.md](evidence/real-gap-anchor.md) |
| Interference-aware scoring | memory and card count only | neighbor measurement enters scoring; completion 8/16 → 16/16 | [evidence/interference-placement.md](evidence/interference-placement.md) |
| Lease-based occupancy | occupancy has no terminal state | five-state lease + reclaim; idle occupancy 26.9% → 0 | [evidence/idle-reclaim.md](evidence/idle-reclaim.md) |
| Cumulative fairness ledger | instantaneous share, deviation 9.51 pp | cumulative ledger, deviation 1.19 pp, completion +29% | [evidence/governance-ledger.md](evidence/governance-ledger.md) |
| Cross-channel trust | one channel can be forged | four attack types 20/20 → 0/20, honest 80/80 | [evidence/trust-check.md](evidence/trust-check.md) |

The numbers above come from the research matrix. The reference demos in this repository reproduce the same mechanisms on small deterministic scenarios; each evidence page states both the reference number and the research number, and the research archive holds the full matrix.

## Try it

```bash
git clone https://github.com/xingchenmengguichu/gpu-reconcile-scheduler.git
cd gpu-reconcile-scheduler
make demo
```

Expected output (abridged):

```text
scenario=reconcile-gate  stock=4/8  reconcile=8/8  startup_failures=4->0
scenario=interference    stock=0/8  aware=8/8
scenario=ledger          instantaneous=9.51pp  cumulative=1.19pp
scenario=real-gap        H=0..6144  gap=1088+H  spearman=1.0
```

## Status

| Component | State | Notes |
|---|---|---|
| Simulator / reference core | stable | deterministic, no cluster required |
| HTTP extender | beta | filter / prioritize / preempt, no bind |
| kube-scheduler plugin | scaffold | Filter/Score interfaces; implementation pending; no Reserve/PreBind/Bind |
| Real GPU cluster | not yet | single-GPU anchor only; no production claim |

## Why not X

| Project | What it does | What this project adds | What we do not claim |
|---|---|---|---|
| Volcano | batch pipeline, gang, queue, vGPU memory ratio | pre-bind reconciliation, measured interference, lease reclaim | we do not claim a same-workload win over Volcano |
| Kueue | quota admission, cohort borrowing | device-level feasibility and reconciliation under the quota layer | we do not replace Kueue |
| KAI | fractional GPU, consolidation | reconciliation-first admission and terminal occupancy | we do not claim better consolidation |
| HAMi | extender, per-pod device weights | declared-vs-measured gap, stale telemetry, terminal leases | we do not claim HAMi compatibility or a win |

## Documentation

- [Quickstart](docs/getting-started/quickstart.md)
- [Architecture](docs/architecture/overview.md)
- [Interfaces](docs/interfaces/README.md)
- [Evidence](evidence/README.md)
- [Comparisons](docs/comparisons/upstream.md)
- [Operations](docs/operations/README.md)
- [Contributing](CONTRIBUTING.md)

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md). The short version: small PRs, tests with every behavior change, conventional commits, DCO sign-off, and no opaque identifiers.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
