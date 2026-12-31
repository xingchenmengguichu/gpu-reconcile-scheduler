# Virtual catalog reconciliation

Status: deterministic core model defined by
[ADR 0036](../adr/0036-virtual-catalog-reconciliation.md). It merges declared
and measured card views and reports gaps; it does not read telemetry, create
leases, or change admission behavior.

## Inputs and key

`Reconcile` takes freshness configuration, declared samples, measured samples,
and live lease projections. Each sample identifies a card by `(cluster, node,
card id)`; UUID, PCI address, zone, form, owner, and capacity are validated
assertions. Samples may arrive in any order.

## Merge order and availability

```text
for each view and key:
  higher epoch wins
  then higher sequence
  then newer sample time
  then deterministic canonical tie-break
  equal-rank conflicting payloads -> conflict difference
```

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

## Differences

Differences are sorted by cluster, node, card id, kind, resource, and lease id.
They report stale or missing views, conflicting samples, UUID/PCI/zone/owner
mismatches, duplicate UUID or node-local PCI conflicts, measured usage above or
below live leases, and orphan leases. They are reports, not automatic repairs.

## Boundaries and verification

No telemetry reader, API, lease authority, ledger mutation, or controller is
added. Tests cover fresh merge, missing/stale/future views, epoch/sequence
supersession, equal-rank conflict determinism, identity/ownership/zone
conflicts, node-local PCI uniqueness, lease differences, orphan leases, invalid
input rejection, and input-order invariance:

```bash
go test -race ./pkg/catalog
```
