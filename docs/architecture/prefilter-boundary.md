# PreFilter and card-source boundary

> Status: design decision ｜ last updated: 2026-12-15.

The tagged kube-scheduler adapter in `plugins/kube-scheduler/` implements
`PreFilter` as pod validation and conversion caching. It deliberately does not
prune nodes and `PreFilterExtensions()` returns `nil`. This page records why that
is the current contract, what is tested, and which work remains owner-gated.

## Current behavior

`PreFilter` converts the `v1.Pod` once, rejects invalid requests (including
fractional GPU values), and stores the shared `model.Pod` in `CycleState` for
`Filter`, `Score`, and `Reserve`. Pods that request devices through DRA
resource claims are treated as unmanaged and pass through so a separate DRA
path can handle them instead of being globally rejected on the lease path; no
lease or card capacity is consumed. `PreFilter` returns a nil `PreFilterResult`,
so the framework evaluates all nodes. `Filter` then applies the reconciliation
gate and hard feasibility checks per node, attaching the node-specific failure
reason (`stale_telemetry`, `no_cards`, `measured_shortfall`, slice or memory
failures).

The adapter accepts static, file, or test card sources through `CardSource`.
`SnapshotCardSource` reads a single telemetry snapshot file or a directory of
`*.json` snapshots through `pkg/telemetry.Load` on each call, rejects duplicate
card IDs across files, and leaves stale flags for `Filter` to reject.

## Why PreFilter does not prune nodes

1. **Preserve per-node failure reasons.** A missing or stale node snapshot is a
   node-level `Unschedulable` outcome. Turning it into an excluded `NodeNames`
   set at PreFilter time would make excluded nodes `UnschedulableAndUnresolvable`
   in scheduler accounting and could remove candidates from preemption, even
   though only that node's telemetry was unavailable.
2. **Avoid duplicating lifecycle state.** `PreFilterExtensions` (`AddPod` and
   `RemovePod`) must mirror the incremental pod add/remove view used during
   preemption. The current adapter has no live informer or workload cache to keep
   that incremental card view consistent; a half-implemented extension would be
   less safe than evaluating current node cards in `Filter`.
3. **Keep the admission boundary in one place.** The gate, feasibility checks,
   pending-lease overlay, and fail-closed missing-source handling already live in
   `Filter`/`Score`/`Reserve` over `pkg/plugin`. Moving a second copy into
   `PreFilter` would create two paths that could disagree about stale telemetry
   or pending capacity.

Any future node-pruning change needs a design decision, a live card source with
informer wiring, and a real kube-scheduler conformance test that proves the
node set matches `Filter` outcomes, including preemption candidates and
telemetry outages.

## Remaining boundary

- **Live card source.** `SnapshotCardSource` is file-backed; a DCGM/Prometheus
  or Kubernetes informer source is not implemented and is tracked with the
  owner-gated telemetry work (G-16).
- **Real cluster conformance.** Tagged CI covers conversion, PreFilter
  validation/cache, snapshot/static sources, DRA-claim pass-through/fractional
  rejection, and the reserve/bind/unreserve lifecycle with fakes. No real
  kube-scheduler cluster run or device enforcement is claimed (G-30).
- **No node pruning / `PreFilterExtensions`.** Deferred by this record (G-29);
  revisit only with the design and conformance evidence above.

## Verification

```bash
(cd plugins/kube-scheduler && go test -tags k8s ./...)
```

`TestPreFilterValidatesAndCachesPod` covers validation/caching, and
`TestPreFilterDoesNotPruneOrRequireCardSource` pins the nil result, nil
extensions, and per-node `Unschedulable` behavior when no card source exists.
