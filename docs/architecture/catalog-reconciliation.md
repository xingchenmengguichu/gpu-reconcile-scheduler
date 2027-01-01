# Virtual catalog reconciliation

Status: deterministic core model defined by
[ADR 0036](../adr/0036-virtual-catalog-reconciliation.md), with a read-only
projection defined by [ADR 0037](../adr/0037-read-only-catalog-projection.md).
It merges declared and measured card views and reports gaps; it does not
create leases or change admission decisions.

## Inputs and key

`Reconcile` takes freshness configuration, declared samples, measured samples,
and live lease projections. Each sample identifies a card by `(cluster, node,
card id)`; UUID, PCI address, zone, form, owner, and capacity are validated
assertions. A static declared sample carries a fixed capacity with no sample
clock and requires a zero timestamp; allocator samples keep timestamps and
epoch/sequence identity. Samples may arrive in any order.

## Merge order and availability

```text
for each view and key:
  higher epoch wins
  then higher sequence
  then newer sample time
  then injective deterministic canonical tie-break
  equal-rank conflicting payloads -> conflict difference
```

The canonical tie-break quotes string fields, so delimiters inside identifiers
cannot reorder or hide equal-rank conflicts.

For each key, the result reports declared/measured presence, stale flags, gap,
available capacity, live lease totals, lease-use differences, conflicts, and a
status:

| Status | Meaning | Available capacity |
|---|---|---|
| `ok` | Both views fresh, no conflicts | `min(declared_free, measured_free)` memory; slices only when measured slices are known |
| `stale` | A present view is stale, future, or missing a timestamp | 0 |
| `missing_declared` | Only measured view exists | 0 |
| `missing_measured` | Only declared view exists | 0 |
| `conflict` | Identity/ownership/zone/duplicate/equal-rank conflict | 0 |

When measured slice accounting is known, measured free and used slices must
sum to the measured slice count and available slices are
`min(declared_free_slices, measured_free_slices)`. Unknown measured slice
accounting requires zero measured slice counts and yields no available slices.

## Differences

Differences are sorted by cluster, node, card id, kind, resource, and lease id.
They report stale or missing views, conflicting samples, UUID/PCI/zone/owner
mismatches, duplicate UUID or node-local PCI conflicts across both declared and
measured views, measured usage above or below live leases, and orphan leases
with per-resource memory and slice differences. They are reports, not automatic
repairs.

## Read-only projection

Admission exposes `GET /catalog` to full-visibility callers, including
`read_only` callers, and the panel adds `/catalog` and `GET /api/catalog`.
The endpoint adapts the trusted card source, node zones, gate freshness, and
pending or active store leases into the core inputs with cluster label `local`,
then returns the deterministic snapshot. Tenant-scoped and
`evidence_observer` callers are denied; request bodies are rejected. A zero
gate maximum age fails closed. The report never mutates leases or admission
state.

The read-only CLI `catalog` command and the panel API add optional node, zone,
status, and difference-kind filters plus entry pagination without rewriting the
snapshot or inventing a second authority. The panel preserves total and
matched entry/difference counts and renders explicit empty, unavailable, and
filtered states. Read-only operation logging can record the CLI query and
bounded output without exposing credentials.

## Boundaries and verification

No telemetry reader, lease authority, ledger mutation, or controller is added;
the read-only projection does not change admission decisions or add a write
route. Tests cover the core plus admission and panel projection behavior:

```bash
go test -race ./pkg/catalog ./pkg/admission ./internal/panel ./internal/cli
```

Core tests cover fresh merge, missing/stale/future views, epoch/sequence
supersession, delimiter-safe equal-rank conflict determinism,
identity/ownership/zone conflicts, duplicate identity detection across both
views, node-local PCI uniqueness, slice conservation, static declarations,
lease differences, per-resource orphan leases, invalid input rejection, and
input-order invariance.
