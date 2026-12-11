# Architecture overview

`gpu-reconcile-scheduler` is a reconciliation-first GPU scheduler for Kubernetes. It is a research prototype, not a production scheduler. The core loop is Observe, Reconcile, Feasibility, Score, Execute, Reclaim, and Evaluate.

The repository separates the scheduling loop into seven stages. Each stage has one package, one interface, and a narrow responsibility.

```mermaid
flowchart TB
  subgraph Core
    D[Directory<br/>pkg/directory] --> R[Reconciler<br/>pkg/reconcile]
    R --> F[Feasibility<br/>pkg/feasibility]
    F --> S[Scorer<br/>pkg/scoring]
    S --> E[Executor<br/>pkg/execute]
    E --> L[LeaseManager<br/>pkg/lease]
    L --> V[Evaluator<br/>pkg/evaluate]
  end
  M[pkg/model<br/>types and interfaces] --- D
  M --- R
  M --- F
  M --- S
  M --- E
  M --- L
  M --- V
  C[pkg/config<br/>surface and defaults] --- Core
```

## Stages

| Stage | Package | Responsibility | Failure response |
|---|---|---|---|
| Observe | `pkg/directory` | Keep declared and measured card state; return an immutable snapshot | Mark a stale card; the gate rejects it |
| Reconcile | `pkg/reconcile` | Compare measured free memory and the request plus margin | Reject the card with a reason |
| Feasibility | `pkg/feasibility` | Check form, free slices, declared memory, and freshness | Skip the card |
| Score | `pkg/scoring` | Rank feasible cards by interference, accounting, and fragmentation | Deterministic tie-break |
| Execute | `pkg/execute` | Bind the pod, update the directory, open a lease, record the event | A partial bind is a defect; stop and repair it |
| Reclaim | `pkg/lease` | Track five lease states; expire idle active leases | Caller returns capacity after expiry |
| Evaluate | `pkg/evaluate` | Record audit events and aggregate metrics | Keep the event |

The domain types live in `pkg/model/types.go`. The interfaces live in `pkg/model/interfaces.go` and are documented in [interfaces/README.md](../interfaces/README.md).

## Control flow

A scheduling attempt follows this order:

```text
snapshot := directory.Snapshot()
for each card in snapshot:
    if gate.Check(pod, card) rejects: continue
    if !feasibility.Fits(pod, card): continue
    rank card by scorer.Score(pod, card)
select the best card
executor.Bind(pod, placement, now)
recorder.Record(event)
```

The order matters. A cheap declared pre-check may skip a card before the gate; it never replaces the gate. The gate runs before feasibility, and feasibility runs before scoring. A score cannot rescue a card that fails the gate or a hard constraint.

The reference simulator in `cmd/sim/main.go` wires the directory, gate, scorer, executor, lease manager, and recorder for the scenarios it exercises.

## State

| State | Owner | Lifetime | Notes |
|---|---|---|---|
| Cards | `directory.Directory` | Process | Declared and measured counters, guarded by a read-write lock |
| Snapshot | Caller | One decision | A copy; later directory changes do not mutate it |
| Leases | `lease.Manager` | Process | In-memory map, guarded by a mutex |
| Events and metrics | `evaluate.Recorder` | Process | In-memory slices and counters, guarded by a mutex |

A restart loses leases and metrics. The reference core has no persistence, leader election, or multi-replica coordination. Treat those as future work, not hidden behavior.

## Configuration

`pkg/config/config.go` defines the public surface:

| Group | Keys | Effect |
|---|---|---|
| Cluster | `nodes`, `cards_per_node`, `memory_mib`, `slice_count` | Simulated shape |
| Telemetry | `max_age`, `sample_interval` | Freshness policy |
| Reconcile | `enabled`, `margin_mib`, `mode` | Pre-bind gate |
| Scoring | `interference_weight`, `accounting_weight`, `fragmentation_weight` | Score weights |
| Governance | `deadline_aware`, `ledger_half_life`, `tenant_quota` | Deadline and fairness |
| Fault | `retry_limit`, `cooldown` | Retry behavior |
| Feature gates | `gang_preemption`, `split_placement`, `defragmentation` | Experimental mechanisms, off by default |

Defaults live in `config.Default()`. A change to a default is a behavior change and needs a test and an evidence update.

## Failure modes

| Failure | Where it appears | Response |
|---|---|---|
| Stale telemetry | `Card.Stale` or an old sample | Reject the card; do not fall back to declared state |
| Measured shortfall | Gate check | Reject before bind |
| Slice exhaustion | Feasibility check | Skip the card |
| Partial bind | Executor and directory update | Release the lease and restore the directory |
| Lease leak | Active lease with no work | Expire after the idle window, then return capacity to the directory |
| Double release | Executor or caller | Check the state before release; return false on an unknown or inactive lease |
| Clock skew | Idle calculation | Use one clock source; log the sample time |
| Lost state | Process restart | Drain admissions; rebuild from the cluster |

## Integration surfaces

| Surface | State | Contract |
|---|---|---|
| Reference core and simulator | Stable | Seven interfaces; deterministic scenarios |
| HTTP extender | Beta | Filter, prioritize, preempt; no bind |
| kube-scheduler plugin | Alpha | Filter and Score hooks are stubs; no Reserve, PreBind, or Bind |

The extender is a separate process. It reads a directory and returns decisions. The plugin adapter is a skeleton. Neither owns leases; the core does. A deployment that moves lease ownership into a plugin needs an RFC and a persistence design.

## Design boundaries

The architecture is deliberately small. It does not model network topology, collective communication, GPU model differences, or multi-node placement. Those are research questions, not implemented features. The claim boundary is in [boundaries.md](../../evidence/boundaries.md).
