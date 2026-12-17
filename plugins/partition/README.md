# Partition planner

Status: **planner prototype; DRA ResourceSlice and CDI preparation are not implemented**. The command reads a card and pod inventory, plans a first-fit
placement for the group, and prints the plan. It is not a device plugin.
Scope is planner-only per [ADR 0005](../../docs/adr/0005-local-gap-scope.md)
(Proposed, G-99 open): release tooling can currently build a partition image
from this command, but it is not a deployable runtime component; removing it
from the release image list or explicitly labeling it prototype-only remains an
open owner follow-up.

## Run

```bash
go run ./plugins/partition -input request.json
cat request.json | go run ./plugins/partition
```

The request uses the `api/protocol` card and pod fields:

```json
{
  "cards": [
    {"id": "card-0", "node": "node-0", "slice_count": 2, "memory_mib": 8192, "declared_free_mib": 8192}
  ],
  "pods": [
    {"id": "pod-0", "slices": 1, "memory_mib": 2048}
  ]
}
```

## Output

```json
{"placements":[{"node":"node-0","card_id":"card-0"}]}
```

There is one placement per pod, in pod order. Cards are considered in card ID
order and capacity is consumed across the group. If any pod cannot be placed,
the command writes the reason to standard error and exits non-zero; it does not
emit a partial plan.

## Boundary

- The plan uses declared free memory and free slices. The reconciliation gate is
  disabled because the input is an inventory snapshot, but the feasibility check
  still rejects a stale card and a card that is too small.
- No `ResourceSlice`, CDI spec, device node, MIG profile, or kubelet call.
- No bind. The scheduler owns placement and binding.
- No persistent state. The plan goes to standard output only.
