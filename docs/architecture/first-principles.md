# First principles

Kubernetes models a GPU as an extended resource. A pod requests a count or a memory amount, the scheduler trusts the request, and the kubelet hands the device to the container. That model works when the GPU is a scalar that only the device plugin allocates. It breaks when the card holds work the accounting layer does not see.

## Declared state and measured state

Two views exist for every card:

| View | Source | Strength | Weakness |
|---|---|---|---|
| Declared | Directory, device plugin, pod spec, quota | Stable, cheap, auditable | Blind to undeclared holders, stale caches, and driver reservations |
| Measured | Device query, telemetry sample | Reflects the card now | Noisy, delayed, and expensive to collect |

The two views drift. A side process holds memory outside Kubernetes. A device plugin cache lags a release. A driver keeps a context or a reserved region. A preemption race frees a slice after the scheduler reads the ledger.

The gap is visible and concrete. On a real single card, the declared free-memory view overstates the measured value by `1088 + H` MiB when an undeclared holder keeps `H` MiB. The fixed part comes from the platform; the variable part scales with the hidden hold. See [real-gap-anchor.md](../../evidence/real-gap-anchor.md).

## A worked example

A 24 GiB card advertises 20 GiB free. An undeclared process holds 9 GiB, so the device reports 11 GiB free. A pod requests 12 GiB. The declared check passes. The gate computes `11 − 0.5 = 10.5 GiB` and rejects the card. The pod waits. When the holder releases, the measured value returns to 20 GiB and the pod is admitted.

The arithmetic is simple. The hard part is making the measured value available, fresh, and trusted at the decision point.

## Four losses

The gap produces four failures that a scalar model cannot see:

| Loss | Mechanism | Observable |
|---|---|---|
| Startup failure | Declared fit passes; measured memory is insufficient at container start | The pod fails after bind; the scheduler reports success |
| Interference | A sensitive pod lands next to a noisy neighbor | Lower completion for the sensitive pod, even when memory fits |
| Idle occupancy | Capacity is held by a lease with no active work | Declared free memory stays low while the card is idle |
| Unfair accounting | Share is sampled at one instant and forgets history | A tenant that ran earlier gets a fresh share; long-run deviation grows |

Each loss has a scheduling decision behind it. None is fixed by a larger request, a restart, or a retry loop.

## The control loop

![The scheduling loop](../assets/loop.svg)

The loop is the product. Each stage answers one question and has one failure response.

| Stage | Question | Failure response |
|---|---|---|
| Observe | What do the declared and measured views say now? | Mark a stale card; the gate rejects it |
| Reconcile | Can the measured card satisfy the request plus margin? | Reject the card |
| Feasibility | Do the slices, declared memory, and freshness allow the card? The sharing form is carried but not checked. | Skip the card |
| Score | Which feasible card is the best neighbor? | Deterministic tie-break |
| Execute | Bind the pod and open a lease | Roll back; a partial bind is a defect |
| Reclaim | Does an active lease still have work? | Expire it and return capacity |
| Evaluate | What happened, and can it be replayed? | Keep the audit event |

## Design rules

| Rule | Why |
|---|---|
| Measure before bind | A declared fit is not a fit |
| Fail closed on stale or unknown telemetry | Guessing converts a visible rejection into a hidden failure |
| Separate hard feasibility from soft scoring | A score must never admit a pod that fails a hard constraint |
| Make every occupancy a contract | A lease has an owner, a placement, a start time, and a terminal state |
| Return capacity exactly once | A released lease must not keep slices or memory |
| Account over time | A cumulative ledger prevents a tenant from resetting its share by waiting |
| Reject stale channels | Admission requires a fresh measured sample; the gate checks measured free memory and sample age, not two-channel agreement |
| Keep the core small | The reference module is dependency-free and runs in one process |
| Simulate first | A deterministic scenario is cheaper than a cluster experiment and easier to replay |
| State the boundary | One card, one platform, and one controlled run do not describe a fleet |

## What reconciliation cannot fix

Reconciliation changes an admission decision. It does not repair a card, a driver, or a workload.

| Condition | Why the loop cannot fix it |
|---|---|
| Hardware fault | The gate can avoid a bad card but cannot recover it |
| Driver bug | The measured value may be wrong in a way the gate cannot detect |
| Privileged forgery | A node root can forge both channels |
| Network fabric | The scheduler does not see collective communication |
| Workload behavior | A pod can allocate after admission and exceed its request |
| Cluster misconfiguration | A wrong device plugin or kubelet setting is outside the loop |

The honest claim is narrow: a reconciliation step catches a class of unsafe binds before they happen. It does not make a cluster production-ready. See [boundaries.md](../../evidence/boundaries.md).

## Consequences for the code

The rules produce seven narrow interfaces: Directory, Reconciler, Feasibility, Scorer, Executor, LeaseManager, and Evaluator. Each has a small method set and no hidden state machine. The contracts are in [interfaces/README.md](../interfaces/README.md).

The core is in-memory and single-process by default. A JSON lease journal with a same-host advisory writer lock and revision guard, `RestoreFromJournal`, `recover`, the foreground `recover -watch` loop, and the single-writer `serve` admission API exist as opt-in durability primitives; multi-host leader election, distributed fencing, and HA deployment remain future work, not properties of the current code.
