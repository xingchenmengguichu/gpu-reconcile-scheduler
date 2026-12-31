# Prefill/decode role placement and lifecycle

Status: deterministic model defined by
[ADR 0034](../adr/0034-role-group-placement-and-lifecycle.md). It is a
placement and lifecycle boundary only; it does not run inference, route KV
traffic, or claim performance.

## Paired placement

A request contains one or more `(prefill, decode)` pairs, a card snapshot,
optional live leases, a topology, and one KV constraint. Placement returns the
first deterministic all-or-none assignment:

- each pair gets one prefill card and one decode card;
- each member appears once and each card is used at most once in the group;
- gate, feasibility, declared capacity, and live lease overlay are hard checks;
- every pair satisfies `MaxDistance` in the node/switch/rack/domain hierarchy
  and, when `AllowedLinks` is non-empty, a declared PCIe or NVLink link;
- pairs are searched in input order and cards in ascending ID order within
  `MaxPairs` and `MaxSearchNodes` bounds.

```text
pair 0: prefill --card-a--\
                           > KV constraint: distance <= MaxDistance, allowed link
        decode  --card-b--/
pair 1: ...
all pairs placed -> complete plan; otherwise no plan and input cards unchanged
```

Backtracking avoids the greedy false negative where an early pair consumes a
card needed by a later pair. It is a bounded deterministic search, not an
optimality proof.

## Group lifecycle

```text
pending --activate--> active --fail(member)--> failing --release evidence all members--> released
                                         \--compensate after evidence (hold policy)------^
```

| State | Meaning | Capacity |
|---|---|---|
| `pending` | Group exists but no member holds capacity | Not held |
| `active` | Every member is active | All member cards held |
| `failing` | At least one member failed, was preempted, or was lost | Still all held |
| `released` | Every member has terminal evidence and the group released | Returned once; terminal |

`release-all-on-failure` releases the group automatically when every member
has Pod-gone and device-release evidence. The `hold-for-operator` policy keeps
the group in `failing` until an explicit `Compensate` call approves release
after the same full evidence. A single failed member never releases a partial
group. Duplicate transitions and evidence are idempotent; conflicting replay
fails closed. `Activate`, `Fail`, and `Compensate` require a request id.

## Failure paths

| Failure | Effect |
|---|---|
| A pair is infeasible or topology constraint fails | No plan, no partial placement, input cards unchanged; the error names the failing pair, role, and member |
| Duplicate pod/member/card identity | Request rejected before search |
| Duplicate UUID or node-local PCI identity | Inventory rejected before search |
| Card assigned twice in one group | Not allowed; each member occupies a distinct card |
| Search bound exceeded | `ErrSearchLimit`; no plan |
| Member fails while active | Group enters `failing`; all member allocations stay held |
| Evidence missing or incomplete | Release rejected; capacity stays held |
| Evidence timestamp future or mismatched | Rejected fail-closed |
| Released group activation/failure | Rejected; terminal group cannot resurrect |
| Evidence before failure or duplicate conflicting evidence | Rejected fail-closed |

## Verification

```bash
go test -race ./pkg/roleplacement
```

Tests cover deterministic assignment, KV distance and link filtering,
backtracking across pairs, distinct-card enforcement, duplicate inventory
identity rejection, detailed unschedulable errors, lease overlay rejection,
atomic failure, evidence completeness, both failure policies, required request
ids, idempotent replay, and terminal-state protection.

## Boundary

The model does not create leases, watch Pods, call a runtime, or measure
inference performance. Wiring it to admission leases, observer evidence, and
an upstream PD runtime remains future owner-gated work.
