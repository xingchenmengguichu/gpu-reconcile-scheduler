# Lease state machine

The lease is the occupancy contract. Each lease starts in one of two live
states and ends in one absorbing terminal state. State changes are persisted
as an ordered transition history per lease.

## States

```text
                 reserve / admit              activate
  (creation) --------------------> pending -------------> active
                                      |                      |
                                      | unreserve            | complete
                                      | abort                | abort / evict
                                      | reclaim              | reclaim (legacy only)
                                      v                      v
                                   failed <-------------- released
                                      ^                       ^
                                      |                       |
                                      +------ reclaim --------+ expired

  Terminal states: released, expired, failed. No outgoing transition.
```

| State | Meaning | Capacity effect | Terminal |
|---|---|---|---|
| `pending` | Reservation hold with a placement but no running workload yet | Holds declared capacity; overlaid on card snapshots | No |
| `active` | Workload is bound and using the placement | Occupies declared capacity; overlaid until the snapshot reflects it | No |
| `released` | Workload completed normally | Capacity returned once; no overlay | Yes |
| `expired` | Reservation or legacy active lease ended by timeout or reclaim | Capacity returned once; no overlay | Yes |
| `failed` | Creation, abort, unreserve, or eviction failed the lease | Capacity returned once; no overlay | Yes |

## Creation sources

| Entry point | Created state | Operation | Pod identity |
|---|---|---|---|
| `Manager.Reserve`, `Store.Reserve` | `pending` | `reserve` | Optional `pod_uid` |
| `Manager.Acquire`, `Store.Admit` | `active` | `admit` | Required under the active policy |

`Manager.Acquire` and `Store.Admit` open an already-active lease and record the
creation timestamp as `activation_millis`. A reservation records creation and
leaves `activation_millis` zero until `Activate`.

## Transition table

`active` means the active identity and terminal-evidence policy
(`NewActive`, `OpenActiveStore`, or the admission active handler). `legacy`
means `New`, `OpenStore`, or the legacy handler.

| From | To | Operation | Legacy allowed | Active allowed | Evidence requirement | Capacity effect |
|---|---|---|---|---|---|---|
| creation | `pending` | `reserve` | Yes | Yes | None | Holds capacity |
| creation | `active` | `admit` | Yes | Yes with `pod_uid` | None | Occupies capacity |
| `pending` | `active` | `activate` | Yes | Yes with bound `pod_uid` and valid window | None | Hold becomes occupancy |
| `pending` | `released` | `release`, `claim` | Yes | Generic manager only; bound pending requires evidence | Complete release evidence for bound pending | Returns capacity once |
| `active` | `released` | `complete`, `release`, `claim` | Yes | Yes with complete evidence | `pod_gone` and `device_released` with ordered timestamps and identity echo | Returns capacity once |
| `pending` | `failed` | `unreserve`, `abort`, `claim`, `release` | Yes | Unbound pending: yes without evidence; bound pending: complete evidence | Bound pending requires complete evidence | Returns capacity once |
| `active` | `failed` | `abort`, `evict`, `claim`, `release` | Yes | Yes with complete evidence | `pod_gone` and `device_released` with ordered timestamps and identity echo | Returns capacity once |
| `pending` | `expired` | `reclaim`, `claim`, `release` | Yes for unbound reservations without device identity | Timer reclaim only for unbound reservations; bound pending requires complete evidence on an explicit transition | None for timer expiry; complete evidence for bound pending | Returns capacity once |
| `active` | `expired` | `reclaim`, `claim`, `release` | Yes | `reclaim` never expires an active lease; explicit evidence-based transitions only | Complete evidence for explicit terminal transition | Returns capacity once |
| `released` | any | rejected | Rejected | Rejected | None | Unchanged |
| `expired` | any | rejected | Rejected | Rejected | None | Unchanged |
| `failed` | any | rejected | Rejected | Rejected | None | Unchanged |

Store methods record their specific operation: `Complete` and
`CompleteWithEvidence` record `complete`; `Abort` and `AbortWithEvidence` record
`abort`; `Unreserve` and `UnreserveWithEvidence` record `unreserve`; `Reclaim`
records `reclaim`; `Activate` records `activate`; creation records `reserve` or
`admit`. Generic `Manager.Claim` and `Manager.Release` record `claim` and
`release`. The current eviction path in the executor reaches the generic
manager claim and therefore records `claim`; `evict` is accepted by restore
validation for a direct active-to-failed eviction record.

`Manager.MarkActive` (heartbeat) and `Store.BindWithOptions` do not change
state and do not append a transition record. They update `last_active_millis`
and `pod_bound_millis`/write-once identity fields only. `ActivateAll` validates
every lease under one lock and records `activate` for each lease only when the
whole group succeeds.

## Transition history

Each lease carries `transition_history` as lifecycle metadata. It is not part
of lease identity and does not affect conflict checks.

```go
type LeaseTransition struct {
    Sequence  int        `json:"sequence"`
    FromState LeaseState `json:"from_state,omitempty"`
    ToState   LeaseState `json:"to_state"`
    Operation string     `json:"operation"`
    AtMillis  int64      `json:"at_millis"`
    RequestID string     `json:"request_id,omitempty"`
}
```

| Field | Meaning |
|---|---|
| `sequence` | Position in the lease history, starting at 1 |
| `from_state` | State before the change; omitted only for the creation record |
| `to_state` | State after the change |
| `operation` | `reserve`, `admit`, `activate`, `complete`, `abort`, `unreserve`, `evict`, `reclaim`, `claim`, or `release` |
| `at_millis` | Transition clock, at or after `start_millis` |
| `request_id` | Caller idempotency key for the transition, when supplied |

Invariants enforced by the manager on write and by restore on load:

- `sequence` is contiguous from 1 and the history has at most 3 records
  (creation, activation, terminal).
- The first record has an empty `from_state` and creates `pending` or `active`,
  or starts a legacy suffix from a non-terminal state.
- Every later record has `from_state` equal to the previous `to_state`.
- A terminal `to_state` ends the history; no record follows it.
- The final `to_state` equals the lease `state`.
- `at_millis` is non-decreasing and at or after `start_millis`.
- `operation` is known and matches the `from_state`/`to_state` pair.
- An empty history is valid for a legacy lease. A legacy lease appends a
  suffix on its next transition; restore never fabricates missing records.
- Rejected transitions, idempotent replay, illegal evidence, and rolled-back
  saves do not append. `ErrCommitUncertain` and `ErrOutcomeUnknown` return the
  updated lease with its history because the transition may be durable.
- `Snapshot`, `Get`, `List`, `LiveLeases`, `Restore`, and admission lease views
  deep-copy the history slice so callers cannot mutate store state.

Restore fails closed on truncated chains, sequence gaps, non-contiguous
states, terminal-to-any transitions, timestamp regression, unknown operations,
or a final state mismatch. Journals written before transition history existed
load with an empty history and validate under both legacy and active policy.

## API views

`GET /status` returns `LeaseView`, which includes the copied
`transition_history` array. Mutation responses use the same view. `GET
/live-leases` returns the minimized `LiveLeaseView`, which intentionally omits
`transition_history`, tenant, caller, request ID, and terminal history.
History persists across admission restarts because it is part of each journal
lease record.

## Contract links

The state machine supports the active contract properties in
[formal-contract.md](formal-contract.md):

- C1 binding-time safety: activation and binding keep the identity and clock
  checks before the `pending` to `active` record.
- C2 allocation non-reinterpretation: terminal leases cannot resurrect, bind
  values are write-once, and replay does not append a second record.
- C3 terminal occupancy and conservation: one terminal exit is recorded per
  lease, strict mode requires complete release evidence, and capacity returns
  once.

The state and transition notation matches [math-model.md](math-model.md). The
fixed-hash [lifecycle experiment](../../experiments/active-lifecycle/README.md)
exercises the five-state matrix, evidence gate, replay/restart/compaction,
concurrent terminal completion, multi-card/node/zone occupancy, DRA claim
failure rollback, and role-group/ledger interactions with
`claim_grade=false`. See [glossary.md](../glossary.md) for lease terminology.
