# 0037: Read-only catalog projection

- Status: Accepted
- Date: 2026-12-31

## Context

ADR 0036 added the deterministic catalog reconciliation core without reading
telemetry or exposing an API. Operators need to inspect declared, measured,
and live-lease differences from the existing admission authority and the
read-only panel without adding a writer or a second occupancy authority.

## Decision

Admission adds `GET /catalog` for full-visibility callers, including
`read_only` callers. The endpoint reads the trusted card source and current
store snapshot, adapts them to catalog inputs with cluster label `local`, and
returns the deterministic `catalog.Snapshot`. Tenant-scoped and
`evidence_observer` callers are denied; requests require GET with no body or
query. A zero gate maximum age fails closed because freshness cannot be
evaluated.

`pkg/catalog` gains a static declaration flag for fixed declared capacity with
no sample clock. Static declarations require a zero sample timestamp and do not
age stale. Allocator declarations keep their timestamp and epoch/sequence
identity.

The read-only panel adds `/catalog` and `GET /api/catalog` backed only by
admission `GET /catalog`. It renders reconciled entries, differences, and
summary counts; it adds no write route or mutation control.

## Alternatives

- Deriving the catalog view in the panel from `/cards` and `/live-leases`
  duplicates reconciliation logic and loses upstream freshness configuration.
- Adding a separate catalog service introduces another authority before a
  deployed multi-node catalog exists.

## Consequences

- The catalog core is exercised through a read-only admission endpoint and
  panel page over real admission card and lease snapshots.
- Static-capacity and allocator declarations remain distinguishable without
  fabricating a declared timestamp.
- Admission decisions, leases, and deployment defaults are unchanged. The
  endpoint is read-only and claims no cross-cluster or claim-grade result.
