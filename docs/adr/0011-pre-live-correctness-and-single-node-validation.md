# 0011: Pre-live correctness closure and Tier A single-node validation preparation

- Status: Accepted
- Date: 2026-12-19

## Context

The post-ADR-0010 read-only assessment found remaining local gaps before any
owner-approved live test: a topology policy that accepted a partial cluster
inventory, lease creation using request-arrival time rather than commit time,
remote lease responses that did not verify returned resources, remaining
strict-JSON inconsistencies in admission/extender inputs, and a preemption
clock check that accepted negative max-age. The active repository also lacks a
declarative test protocol for the smallest honest real-GPU validation: the
standard extender's node-level path.

## Decision

1. **Complete topology inventory is fail-closed.** `Topology.AnalyzePlacements`
   requires the supplied inventory to cover every declared topology endpoint
   (`ErrIncompleteInventory`) as well as rejecting unknown/malformed/duplicate
   cards. The tagged adapter's topology policy requires a `ClusterCardSource`
   and merges the full lease-owned cluster inventory with the current node's
   effective cards; missing coverage errors instead of shrinking residual
   scopes. Topology declarations for an ownership-filtered path must describe
   the eligible cards.
2. **Lease create timestamps use the commit clock.** `lease.CreateOptions`
   accepts an optional `Now` clock and a `CheckAt` callback under the writer
   lock. Admission and direct-mode adapter creates use them so
   `StartMillis`/`LastActiveMillis` reflect commit time rather than the time a
   request was parsed or a snapshot was loaded; idempotent replays return the
   committed lease unchanged.
3. **Remote lease responses verify requested resources.** The admission client
   and adapter compare returned slices/memory (and adapter pod/tenant/sensitive
   fields) with the reserve request, in addition to placement, identity, state,
   and timestamp validation.
4. **Input and clock hardening.** Admission and extender request bodies,
   caller/admin auth config, and admin request JSON use the shared
   duplicate-key/unknown-field `pkg/strictjson` decoder. Preemption planners
   reject negative gate margin/age/clock values. The extender adds
   `NewHandlerChecked` for non-panicking validation while `NewHandler` keeps its
   legacy signature. Restore and adapter effective-card construction use
   `directory.NewChecked`.
5. **Tier A validation protocol.** [single-node-live-validation.md](../operations/single-node-live-validation.md)
   defines the owner-gated, single-node, node-level standard-extender/collector
   smoke: scope, approvals, read-only preflight, serialized workloads, evidence
   bundle template, stop conditions, and explicit non-claims. It does not
   authorize cluster writes or claim card-level enforcement, MIG, concurrency
   safety, multi-node, HA, upstream, registry, or production behavior.

## Alternatives

- Keep partial inventories and let callers supply only candidate cards: rejected
  because topology scope scores silently change with missing nodes/cards.
- Use one wall clock captured before snapshot loading for lease creation:
  rejected because lock wait or snapshot I/O can make a committed lease look
  idle immediately.
- Accept any structurally valid remote lease response: rejected because wrong
  resource values corrupt local overlay accounting.
- Add duplicate-key checks only in documentation: rejected because the API
  already claims strict request/config handling.

## Consequences

- Local validation, topology scoring, remote lifecycle, and admission timing
  are more strictly fail-closed; existing clients/adapters must cover all
  declared topology endpoints and use the new commit-clock options when they
  need accurate lease start times.
- The Tier A document is preparation only. No cluster/GPU/HA/registry/upstream
  or security-certification evidence is created; G-04–G-07, G-16, G-26, G-30,
  G-100, G-101, and G-105 retain their existing owner-gated or open boundaries.
