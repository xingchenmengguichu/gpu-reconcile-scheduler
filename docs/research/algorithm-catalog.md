# Algorithm and mechanism index

> Status: curated index ｜ last updated: 2026-12-18.
>
> Archive paths refer to `gpu-sched-helper` at
> `r84-partition-readability@6e7bbd63`; active paths are in this repository.
> This page records which ideas are implemented here, as an opt-in library, or
> archive-only. It does not report archive measurements.

| Mechanism | Archive reference | Active status | Active location / boundary |
|---|---|---|---|
| Fixed pre-bind reconciliation gate | `docs/design/reconcile_gate.go`, `simulator/reconcile_gate.go` | implemented (default) | `pkg/reconcile/reconcile.go`; measured memory minus margin and stale checks |
| Sequential CUSUM gate | `simulator/reconcile_gate.go`, `docs/design/idle-detection.md` | partial (opt-in) | `pkg/reconcile/cusum.go` hysteresis/baseline modes; fixed gate remains default; not in the service path |
| Cross-channel telemetry trust | `simulator/telemetry_trust.go` | partial (opt-in) | `pkg/trust/trust.go`; timestamp/source/memory/lease/self-report checks; collusion not detected; not wired into the default gate |
| Four-signal scoring | `docs/design/scoring-model.md`, `simulator/policy_l1.go` | partial | `pkg/scoring/scoring.go` implements interference/gap/packing; no topology dimension; `pkg/topology` is a separate opt-in model and is not blended into `Scorer.Score` |
| Terminal lease lifecycle | `simulator/directory.go`, `docs/design/gpu-virtual-directory.md` | implemented in core | `pkg/lease`, `pkg/execute`; five states, reclaim, single-writer journal, `RestoreFromJournal` |
| Idle CUSUM + cleanup buffer | `simulator/directory.go`, `docs/design/idle-detection.md` | partial (opt-in) | `pkg/execute/idle.go`; injected activity samples; fixed-window `Reclaim` remains default |
| Cumulative tenant ledger | `simulator/usage_ledger.go` | partial | `pkg/ledger`; experiment wiring in `experiments/ledger-wiring` (fairness H1 not supported); no production queue/scorer wiring |
| Gang all-or-none planning | `simulator/gang.go` | partial (library) | `pkg/gang` planner/reservation; no scheduler wiring |
| Preemption planning | `simulator/preemption.go` | partial | `pkg/preempt` planner; transactional `ExecuteWithHooks` with rollback; local HTTP `policy/v1` Eviction client and hook adapter with `httptest` tests; no kubeconfig/cluster conformance |
| Multi-leg split | `simulator/splitplan.go` | archive-only | Not in active scope; do not claim active multi-leg support |
| DRA allocation and pool generation | archive `scheduler/dra.go` projection | implemented in fixture | `pkg/dra`, `plugins/dra-driver`; real GPU/MIG remains owner-gated |
| Quota/queue boundary | archive governance notes | design record | `docs/architecture/quota-boundary.md` + contract test; no queue controller/CRD |
| Topology / collective-awareness | archive tuning notes | partial (opt-in model only) | `pkg/topology` validates a bounded Node -> Switch -> Rack -> Domain hierarchy and explicit PCIe/NVLink links, with deterministic integer distance, constraint filtering, and locality/fault-domain/bandwidth ranking. Not wired into the default gate, scorer, plugin, or partition planner; no collective communication, fabric discovery, bandwidth measurement, or real-cluster validation |

The archive catalogue may contain more mechanisms and experiments; use the
archive commit and inventory before migrating any of them, and do not treat this
index as proof of performance.
