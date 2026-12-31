# First principles

Kubernetes models a GPU as an extended resource. A pod requests a count or a
memory amount, the scheduler trusts the request, and the kubelet hands the
device to the container. That model works when the GPU is a scalar that only the
device plugin allocates. It breaks when the card holds work the accounting layer
does not see.

> Scope: this page describes the active measured gate and evidence-gated
> terminal lease. The active contract is C1–C3 in the
> [formal contract](formal-contract.md) and the
> [Project scope](../scope.md). Interference, fairness, and older policy
> extensions are frozen historical records in
> [formal-contract-frozen.md](formal-contract-frozen.md) and
> [math-model-frozen.md](math-model-frozen.md).

## Declared state and measured state

Two views exist for every card:

| View | Source | Strength | Weakness |
|---|---|---|---|
| Declared | Directory, device plugin, pod spec, quota | Stable, cheap, auditable | Blind to undeclared holders, stale caches, and driver reservations |
| Measured | Device query, telemetry sample | Reflects the card now | Noisy, delayed, and expensive to collect |

The two views drift. A side process holds memory outside Kubernetes. A device
plugin cache lags a release. A driver keeps a context or a reserved region. A
preemption race frees a slice after the scheduler reads the ledger.

The gap is visible and concrete. On a recorded single card, the declared
free-memory view overstates the measured value by a platform offset plus the
hidden hold `H`. See
[real-gap-remeasurement.md](../../evidence/real-gap-remeasurement.md) and
[real-gap-anchor.md](../../evidence/real-gap-anchor.md).

## A worked example

A 24 GiB card advertises 20 GiB free. An undeclared process holds 9 GiB, so the
device reports 11 GiB free. A pod requests 12 GiB. The declared check passes.
The gate computes `11 − 0.5 = 10.5 GiB` and rejects the card. The pod waits.
When the holder releases, the measured value returns to 20 GiB and the pod is
admitted.

The arithmetic is simple. The hard part is making the measured value available,
fresh, and trusted at the decision point.

## Four losses

The gap produces four failures that a scalar model cannot see:

| Loss | Mechanism | Observable |
|---|---|---|
| Startup failure | Declared fit passes; measured memory is insufficient at container start | The pod fails after bind; the scheduler reports success |
| Interference | A sensitive pod lands next to a noisy neighbor | Lower completion for the sensitive pod, even when memory fits |
| Idle occupancy | Capacity is held by a lease with no active work | Declared free memory stays low while the card is idle |
| Unfair accounting | Share is sampled at one instant and forgets history | A tenant that ran earlier gets a fresh share; long-run deviation grows |

Each loss has a scheduling decision behind it. None is fixed by a larger
request, a restart, or a retry loop. The active claim covers the startup failure
(measured gate) and incomplete terminal occupancy (evidence-gated lease).
Interference and unfair accounting remain frozen historical explorations.

## The control loop

![The scheduling loop](../assets/loop.svg)

The loop is the product. Each stage answers one question and has one failure
response.

| Stage | Question | Failure response |
|---|---|---|
| Observe | What do the declared and measured views say now? | Mark a stale card; the gate rejects it |
| Reconcile | Can the measured card satisfy the request plus margin? | Reject the card |
| Feasibility | Do the declared slices and memory allow the card? Freshness is checked by the gate. | Skip the card |
| Score | Which feasible card is the best neighbor? | Deterministic tie-break |
| Execute | Bind the pod and open a lease | Roll back; a partial bind is a defect |
| Reclaim | Is a pending lease due for timeout, or does an active lease have both Pod-gone and device-release evidence? | Expire the pending lease; reject active release without evidence and keep capacity held |
| Evaluate | What happened, and can it be replayed? | Keep the audit event |

## Design rules

| Rule | Why |
|---|---|
| Measure before bind | A declared fit is not a fit |
| Fail closed on stale or unknown telemetry | Guessing converts a visible rejection into a hidden failure |
| Separate hard feasibility from soft scoring | A score must never admit a pod that fails a hard constraint |
| Make every occupancy a contract | A lease has an owner, a placement, a start time, and a terminal state |
| Return capacity exactly once | A released lease must not keep slices or memory |
| Never timer-reclaim an active lease | Elapsed idle time does not prove the pod is gone or the device is released; active release requires both evidence facts |
| Record every transition | An append-only lease transition history makes replay and terminal evidence auditable and prevents silent reinterpretation |
| Reject stale channels | Admission requires a fresh measured sample; the active CLI rejects a disabled gate and a non-positive max age, and the gate checks measured free memory and sample age rather than two-channel agreement |
| Keep the core small | The reference module is dependency-free and runs in one process |
| Simulate first | A deterministic scenario is cheaper than a cluster experiment and easier to replay |
| State the boundary | One card, one platform, and one controlled run do not describe a fleet |

## What reconciliation cannot fix

Reconciliation changes an admission decision. It does not repair a card, a
driver, or a workload.

| Condition | Why the loop cannot fix it |
|---|---|
| Hardware fault | The gate can avoid a bad card but cannot recover it |
| Driver bug | The measured value may be wrong in a way the gate cannot detect |
| Privileged forgery | A node root can forge both channels |
| Network fabric | The scheduler does not see collective communication |
| Workload behavior | A pod can allocate after admission and exceed its request |
| Cluster misconfiguration | A wrong device plugin or kubelet setting is outside the loop |

The honest claim is narrow: a reconciliation step catches a class of unsafe
binds before they happen. It does not make a cluster production-ready. See
[boundaries.md](../../evidence/boundaries.md).

## Consequences for the code

The rules produce seven narrow interfaces: Directory, Reconciler, Feasibility,
Scorer, Executor, LeaseManager, and Evaluator. Each has a small method set and
no hidden state machine. The contracts are in
[interfaces/README.md](../interfaces/README.md).

The active core runs in one process. A JSON lease journal with a same-host
advisory writer lock and revision guard, `RestoreFromJournal`, `recover`, the
foreground `recover -watch` loop, and the single-writer `serve` admission API
provide durability. Active lease terminalization requires Pod-gone and
device-release evidence, and idle timeout applies to pending leases only.
Multi-host leader election, distributed fencing, and HA deployment remain
outside this model and frozen historical work.
