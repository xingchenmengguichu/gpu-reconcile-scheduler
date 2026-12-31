# 0036: Virtual GPU catalog reconciliation

- Status: Accepted
- Date: 2026-12-31

## Context

The active loop reconciles one telemetry snapshot at decision time, but the
wider control plane needs one deterministic virtual directory that merges
declared and measured views across clusters, nodes, and cards, then reports
available capacity, gaps, staleness, identity/ownership conflicts, and
difference from live leases. Merge order and tie-breaks must not depend on
input order.

## Decision

Add `pkg/catalog`, a dependency-free deterministic reconciliation core:

- samples are merged by the canonical key `(cluster, node, card id)`;
  declared and measured views may arrive in any order;
- within each view the highest `epoch` wins; ties use `sequence`, then sample
  time, then an injective deterministic canonical serialization tie-break;
  older samples are counted as superseded and equal-rank conflicts are reported;
- freshness uses configurable maximum ages for declared and measured views;
  missing, future, or stale samples never produce available capacity;
- available memory is the minimum of fresh declared and measured free memory;
  known measured slice accounting requires free plus used slices to equal the
  measured slice count, and available slices are the minimum of declared and
  measured free slices;
- UUID, PCI address, zone, owner, duplicate UUID, and node-local duplicate PCI
  conflicts across both views fail closed and set available capacity to zero;
- live lease projections are compared with measured usage by memory and slices;
  gaps are reported as deterministic differences, and leases without a catalog
  entry are reported as per-resource orphan lease differences;
- entries, conflicts, and differences are sorted deterministically.

## Scope boundaries

This is a pure model. It does not read telemetry files, mutate leases or the
capacity ledger, expose an API, or decide admission; callers adapt local
telemetry, inventory, and lease views into its typed inputs. It adds no new
dependency, storage, or deployment resource. [ADR 0037](0037-read-only-catalog-projection.md)
later adds the read-only admission and panel projection.

## Consequences

- Catalog reconciliation has deterministic, unit-testable behavior for stale,
  missing, out-of-order, conflicting, and lease-divergent inputs.
- The active admission gate and single-node/multi-node deployment behavior are
  unchanged until a later integration explicitly adopts this core.
