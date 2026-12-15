# Design review

This page interrogates the design: what is new, what is borrowed, what the evidence supports, and what breaks at scale. Read it before repeating a claim outside the repository.

> Current scorecard: [assessment-2026-12](assessment-2026-12.md). Owned gaps: [gap register](../operations/gap-register.md).

## The contribution in one sentence

A pre-bind reconciliation gate plus a terminal-state occupancy contract, expressed as seven narrow interfaces, with deterministic scenarios that show the mechanism.

## Claim ladder

| Level | Claim | Evidence | Status |
|---|---|---|---|
| Mechanism | The gate rejects a declared fit when measured free memory minus the margin is below the request | `make demo`, unit tests | Proven |
| Effect | Reference demos show 4 startup failures → 0 (eventual placement 8/8 in both paths), 0/8 → 8/8 sensitive isolated, 8.33 → 1.67 pp deviation, and 1 → 0 idle leases | `make demo`, evidence pages | Deterministic on small inputs; not a production result |
| Product | The scheduler can replace or extend a production scheduler | None | Not claimed |

## What is new and what is borrowed

| Mechanism | Prior art | What this project adds | Novelty |
|---|---|---|---|
| Declared vs measured state | Kubernetes resource accounting, device plugins, HAMi device views | A scheduling-time gate with a margin and a stale-data rejection | Integration, not a new measurement |
| Occupancy record | Kubernetes binding and assumed pods, Volcano pod groups | A five-state lease with one terminal exit and capacity return on reclaim | Contract clarity |
| Fairness accounting | DRF, quotas, queue weights | A cumulative ledger (`pkg/ledger`) instead of an instantaneous share | Policy choice, not a new algorithm |
| Seven interfaces | Scheduler framework stages | A dependency-free core that runs without a cluster | Low; an architecture choice |

The seven-stage vocabulary is this project's structure. The HTTP decision
service serves a card-based protocol and the standard kube-scheduler extender
protocol under `/extender`; the kube-scheduler framework adapter is a scaffold.
The contribution is the gate and the occupancy contract.

## What the evidence supports

- The demo numbers are deterministic and checked by `make docs-check` against the simulator, both README files, and the evidence pages.
- A larger controlled matrix from an earlier archive is not reproduced in this repository. The evidence pages state only what the shipped commands print; do not cite the earlier numbers as results of this repository.
- There is no same-workload comparison against HAMi, Volcano, Kueue, or KAI. The project does not claim one.
- There is no real-cluster validation and no real OOM measurement. The single-card anchor measures free-memory accounting only.

## Failure modes and scale limits

| Condition | What happens | What the design does not do |
|---|---|---|
| Stale telemetry | The gate rejects the card | It does not refresh or repair the source |
| Wrong measured value | The gate can reject a good card or admit a bad one | It does not validate the sensor |
| Process restart | Leases survive only with the opt-in journal; metrics and directory state are lost | `Snapshot`/`Restore` plus a single-writer journal exist; no service wiring, leader election, fencing, or reclaim-after-restart test (G-02, G-13) |
| Card removed from the cluster | Per-card gauges reset on each filter request | A concurrent request can overwrite the set; no cross-process TTL |
| Multiple replicas | Two schedulers can admit the same card | No leader election or distributed lock |
| Extender timeout | The caller decides whether to fall back | The extender has server timeouts and a request size limit, but no circuit breaker |
| Untrusted caller | The extender can serve TLS and check an optional bearer token; it does not identify the scheduler | It assumes a trusted in-cluster caller |
| Large candidate set | Scoring is linear in cards; the ledger grows with tenants | Benchmarks cover scoring, snapshots, and allocation; a 10k-card p99 budget is still open |
| Privileged forgery | A node root can forge both channels | The gate is not an authentication boundary |
| Multi-node fabric | The scheduler does not see collective communication | No topology model |

## Plugin readiness

| Hook | State | Missing work |
|---|---|---|
| Filter | `pkg/plugin` implements it; the kube-scheduler adapter is a stub | Kubernetes type conversion, conformance test |
| Score | `pkg/plugin` implements it; the kube-scheduler adapter is a stub | Weight normalization, tie-break tests |
| PreFilter | Absent | A snapshot source and a stale-data policy |
| Reserve | `pkg/plugin` creates a pending lease; the adapter is absent | Adapter wiring and failure injection |
| PreBind | `pkg/plugin` activates the pending lease; the adapter is absent | Adapter wiring and a bind-failure rollback path |
| Bind | `pkg/plugin` calls an injected callback; the adapter is absent | The plugin must not bind directly; the kubelet does |
| Preempt | `pkg/preempt` plans victims with gate/freshness checks | Eviction API integration and a transactional executor |

The plugin module is a scaffold behind a build tag. It does not import Kubernetes libraries in the default build. The tagged code is compiled and interface-conformance tested in CI, but the adapter hooks are still TODOs; see G-01 in the [gap register](../operations/gap-register.md).

## Comparison with upstream

| Project | Same-workload comparison | What this project adds | What it does not claim |
|---|---|---|---|
| HAMi | None | Declared-vs-measured gate, stale rejection, terminal leases | Compatibility or a win |
| Volcano | None | Pre-bind reconciliation under a gang/queue layer | A better batch scheduler |
| Kueue | None | Device-level feasibility under a quota layer | A replacement for quota admission |
| KAI | None | Reconciliation-first admission and terminal occupancy | Better consolidation |

The gate is complementary to these systems. It could sit inside a scheduler, under a quota layer, or beside an extender. The repository does not prove that composition.

## Open questions

1. Can the gate run inside kube-scheduler's PreFilter and Reserve without a separate extender?
2. What is the false-reject rate under noisy or delayed telemetry?
3. How should leases persist and recover after a restart? Partially answered: a single-writer journal and restart tests exist (G-02); leader election, fencing, service wiring, and reclaim after restore remain (G-13).
4. What is the p99 decision latency at 10,000 cards and 1,000 tenants?
5. Does the cumulative ledger compose with quota borrowing?
6. What margin policy fits each GPU model and driver version?

## How to falsify the claims

- Run `make demo`; a drifted line fails `make docs-check`.
- Re-run the reference scenarios; if you add a controlled matrix, keep its harness and raw output in the repository with a command.
- Add a same-workload HAMi or Volcano comparison; the project currently has none.
- Inject telemetry noise and measure false rejects.
- Run the plugin against a kind cluster and check Reserve/PreBind rollback.

## Bottom line

The repository contains a small, honest mechanism with reproducible demos. It is not a production scheduler. The next milestone is a real kube-scheduler plugin with Reserve, PreBind, and a persistence design, plus a same-workload comparison. The current scorecard and P0 findings are in [assessment-2026-12](assessment-2026-12.md); the owned gaps are in the [gap register](../operations/gap-register.md).
