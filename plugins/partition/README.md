# Partition planner

Status: **planner prototype; DRA ResourceSlice and CDI preparation are not implemented**. The command reads a card and pod inventory, plans a first-fit
placement for the group, and prints the plan. It is not a device plugin.
Scope is planner-only per [ADR 0005](../../docs/adr/0005-local-gap-scope.md)
(Accepted 2026-12-18): the command is not in the release image list
(`hack/build-images.sh`), is not archived, SBOMed, signed, or published as a
release image, and is not a deployable runtime component. Run it from source
with `go run` or run its tests with `go test ./plugins/partition`.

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

## Layout mode

`-mode layout` selects the planner-only partition layout/repartition mode
(default `-mode gang` preserves the existing placement behavior). The input is
strict JSON with one JSON object and no unknown fields:

```json
{
  "operation": "place",
  "catalog": {
    "name": "a100-80gb",
    "compute_slices": 7,
    "memory_mib": 81920,
    "profiles": [
      {"name": "1g.10gb", "slices": 1, "memory_mib": 10240, "align": 1, "max_per_gpu": 7},
      {"name": "2g.20gb", "slices": 2, "memory_mib": 20480, "align": 2, "max_per_gpu": 3}
    ]
  },
  "layouts": [
    {"gpu": "gpu-0", "instances": []}
  ],
  "profile": "2g.20gb"
}
```

For `"operation": "repartition"`, provide exactly one layout and an explicit
`"in_use": ["instance-id", ...]` list containing the caller's union of active
leases and allocated-but-unprepared claims. In-use instances are never
destroyed. The planner chooses the minimum destroyed instance count, then
minimum destroyed slice count, then lexicographic IDs, and returns the smallest
aligned legal start after destruction. It never mutates a device, DRA
ResourceSlice, CDI spec, kubelet, or persisted state; callers remain responsible
for verifying the plan and applying it through their own authority.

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
- Layout/repartition mode is a planner-only model from [ADR 0006](../../docs/adr/0006-local-identity-policy-and-archive-boundaries.md), not a MIG/DRA runtime implementation; malformed, unknown, overlapping, unaligned, or over-limit layouts fail closed with no partial plan.
