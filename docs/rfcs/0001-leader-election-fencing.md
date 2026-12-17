# 0001: Leader election and distributed fencing for the lease journal

- Status: Draft for discussion (not accepted; no ADR yet)
- Date: 2026-12-15
- Scope: multi-replica lease admission, reclaim, and journal ownership
- Tracking: [G-26](../operations/gap-register.md); related [persistence and HA boundary](../architecture/persistence-ha.md) and [ADR 0003](../adr/0003-lease-terminal-state.md)

## Summary

The active repository has a JSON lease journal with atomic replacement, an
ordered-handoff epoch guard, and a same-host advisory writer lock plus monotonic
revision guard. Those guards make restart, ordered handoff, and concurrent
writers sharing one lock-honoring filesystem safe. They do not provide multi-host
leader election or distributed fencing: two replicas on separate hosts can still
admit from the same stale snapshot and overcommit a card.

This RFC defines the failure model, the minimum safety requirements, the storage
options, and the acceptance tests that must be recorded before the project may
claim multi-replica consistency or high availability. It proposes no code change
and makes no HA claim.

## Failure model

Consider two replicas A and B sharing a lease store:

1. A is the current writer and reads card C with one free slice.
2. A pauses before writing the admission for pod P1.
3. A's ownership expires; B becomes the writer and admits pod P2 on C.
4. A resumes and writes or executes its earlier decision for P1.

The result is two admissions for one slice. The same interleaving applies to
reclaim, completion, eviction, compaction, and any other state transition. An
in-process mutex, a local file lock, or a remote `Renew` call alone does not stop
step 4: the old process can still reach local code or a different storage client
after its ownership was lost.

A Kubernetes `Lease` object is useful for choosing a holder and renewing
ownership, but it is not a fencing token. A paused old holder can resume after a
new holder is elected. Correctness requires that every state-changing operation
carries a token that the authoritative storage checks atomically with the
mutation, or that every downstream side effect rejects a stale token before
acting. Clock skew, process pauses, network partitions, and ambiguous renew
responses must all fail closed.

## Requirements

- **R1 Ownership.** At most one writer epoch may commit mutations. Ownership can
  move only through a recorded term/epoch transition.
- **R2 Linearizable compare-and-swap.** The authoritative store must atomically
  validate the caller's epoch/revision and apply the mutation. A read followed
  by a separate write in process memory is not sufficient.
- **R3 Fencing on every mutation.** Admission, activation, unreserve, abort,
  completion, eviction, reclaim, and compaction must all check the token before
  any side effect. A stale token must return a fenced error without mutation.
- **R4 Fail closed.** If ownership or commit outcome is uncertain, the replica
  must stop serving and must not write the journal or call mutating hooks until
  it reacquires ownership or reconciles from the authoritative store.
- **R5 Restart and handoff.** A new writer reads the latest committed state,
  rebuilds occupancy, runs reclaim under its token, and only then serves. Local
  journal files are not authoritative in a multi-host mode.
- **R6 Observability.** Expose current holder identity, epoch/revision, renew or
  commit failures, and fenced rejections; never log credentials or tokens.
  Partial status: the single-writer implementation exposes epoch/revision and an
  optional operator-supplied `holder` label on `/status` and
  `admission_journal_holder_info`, plus `admission_fenced_total`,
  `admission_stale_writer_total`, and `admission_commit_uncertain_total`
  counters. Distributed holder ownership, renew failures, and a cross-host
  fencing token remain unimplemented; the `holder` label is observability
  metadata, not leader election.
- **R7 Evidence gate.** G-26 closes only with tests against the real chosen
  storage primitive, including process pause/failure injection, and a recorded
  deployment configuration. Synthetic mocks alone do not satisfy the gate.
- **R8 Compatibility.** The existing single-writer file backend remains the
  default and is never silently treated as multi-replica safe. Moving a journal
  to a new backend is an explicit migration.

## Options

| Option | Ownership | Atomic fencing | Assessment |
|---|---|---|---|
| Kubernetes `Lease` + local journal | Yes | No | Not sufficient: a paused old leader can still write local state after a new holder is elected. Useful only for choosing which replica attempts a write. |
| Kubernetes `Lease` + transactional Kubernetes object | Yes | Yes, if every mutation is a `resourceVersion`-guarded API update | Viable for a Kubernetes-only deployment. Every admission becomes an API write; latency, object size, and API-server availability become part of the admission path. |
| External linearizable database or etcd | Yes | Yes, with a transaction or revision-guarded compare-and-swap and a monotonic term | Best fit for a general multi-replica store. Adds a deployment dependency and requires owner selection of the target backend and latency budget. |
| Shared filesystem with `flock`/`LockFileEx` | Same host / lock-honoring mount | Same host only | Implemented as G-35 for one shared journal. Locks are advisory, do not provide a durable fencing token across hosts, and are not a multi-replica protocol. |
| Last-writer-wins JSON journal | No | No | Rejected: concurrent writers can overcommit and overwrite newer state. |

## Proposed direction (for review)

Do not build multi-replica correctness on top of a shared file. If HA is
required, move lease state to a linearizable store with an explicit fencing
contract; use Kubernetes `Lease` election only as an ownership optimization,
not as the safety boundary.

A future backend should expose a separate interface rather than weakening the
single-writer `pkg/lease.Store` contract. An illustrative shape is:

- `Acquire(ctx, owner, ttl)` returns a fencing token containing a monotonically
  increasing term/epoch and expiry;
- `Renew(ctx, token)` extends ownership but never authorizes writes after a
  newer term is committed;
- `Admit(ctx, token, pod, placement, card, now)` validates token and live
  occupancy and commits the lease in one atomic operation;
- state transitions (`Activate`, `Unreserve`, `Abort`, `Complete`, `Evict`,
  `Reclaim`) and `Compact` each take the token and perform a token-checked
  compare-and-swap;
- every rejected stale write returns `ErrFenced` before mutating state or
  invoking an external hook.

The leader loop would acquire a token, reconcile from the authoritative store,
run reclaim under the token, and serve. A renewal failure or ambiguous response
would stop admissions immediately. Bind and eviction hooks would need
idempotency or their own fencing because a Kubernetes API call may have reached
the API server before a timeout.

## Acceptance for closing G-26

Close G-26 only after the owner selects the target deployment and a real
linearizable storage primitive, and the repository records:

1. A paused old leader test: the old leader is blocked after reading state and
   before committing; a new leader acquires a higher term and admits work; the old
   leader's write is rejected without side effects.
2. A concurrent-admission test under two replicas: exactly one admission per
   free capacity wins and the authoritative store has no overcommit.
3. A mutation matrix proving stale tokens are rejected for every transition and
   compaction, not only for admission.
4. An ownership-loss test proving renewal failure or loss of connectivity stops
   serving and does not write, while a new leader reconciles and continues.
5. Restart and retry tests proving committed state survives, idempotent retries
   do not double-count, and capacity is not returned twice.
6. A two-replica deployment run on the approved cluster target with recorded
   configuration, commands, raw logs, and failure injections. No HA claim is
   made before this evidence exists.

## Open questions

- Which deployment target and backend are in scope: Kubernetes-only transactional
  object, etcd, or a relational database?
- What is the acceptable per-admission latency and availability impact of a
  synchronous fencing commit on the critical path?
- Does the kube-scheduler framework adapter or the HTTP extender own the
  authoritative admission transaction? How are timeouts and retries mapped?
- How should an existing local journal be imported or drained during migration?
- Do cards, events, and metrics need durable storage in the same backend, or do
  they remain reconstructed views outside this RFC?
- How should a stale leader's already-in-flight bind or eviction call be
  reconciled with the runtime API?

## What this RFC does not do

- It does not change code, dependencies, configuration defaults, or deployment
  manifests.
- It does not close G-26; the gap stays open until the acceptance evidence exists.
- It does not weaken the same-host guarantee in G-35 or claim that the advisory
  file lock is a distributed fencing mechanism.
- It does not authorize real-cluster, GPU, registry, or release operations.
