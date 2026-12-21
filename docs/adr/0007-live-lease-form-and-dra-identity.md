# 0007: Opt-in card form policy, live lease visibility, and DRA card identity

- Status: Accepted
- Date: 2026-12-18

## Context

Three local P1 gaps remained after ADR 0006:

- `model.Card.Form` was parsed and validated but ignored by feasibility,
  scoring, gang, admission, and DRA, so `whole` and `vgpu` cards could be
  shared through aggregate slice/memory counters (G-104).
- Remote and direct kube-scheduler adapters tracked pending leases only in one
  process. After a restart or on another replica, Filter/Score could not see
  those leases; the existing `/status` response is tenant-scoped, includes
  terminal history, and cannot be used safely as a full-visibility capacity
  view (G-103).
- DRA devices used synthetic `gpu-N` identities and a separate occupancy
  model from telemetry/admission cards, so the two paths could double-book a
  card (G-102).

## Decision

### 1. Card form enforcement is opt-in and defaults to legacy

`pkg/feasibility` defines a zero-value-compatible `FormPolicy` (`""`/`legacy`
or `strict`) and `Checker.Validate`; an invalid policy fails closed. The
legacy policy preserves every existing aggregate decision.

In `strict` mode, `timeslice` keeps aggregate slice/memory sharing. `whole`
and `vgpu` are exclusive single-lease full-card forms: the card must have
positive capacity and be empty (`UsedSlices == 0` and
`DeclaredFreeMiB == MemoryMiB`), and the pod must reserve all card slices
(`Slices == SliceCount`) with a positive memory request no larger than card
capacity (`0 < MemoryMiB <= card.MemoryMiB`). The normal gate margin, freshness,
and measured-free check and the feasibility declared-memory check still apply
to that memory request. **Amended by [ADR 0010](0010-local-correctness-and-integration-hardening.md):**
the original text required `MemoryMiB == card.MemoryMiB`, which conflicted with
the default margin and real usable capacity; ADR 0010 replaces that condition
with the slice-reservation rule. Empty or unknown forms fail closed. The same
canonical check is used by feasibility, scoring, scheduling policy, gang,
admission commit checks, the plugin core, preempt planning/execution, the
extender card and standard paths, MCP scoring, and the kube-scheduler adapter's
local, remote, and direct reserve paths. A rejected card receives reason
`form_policy` or score zero.

The policy is configured with `-form-policy` on `extender`, `serve`, and
`serve-etcd`, the optional `form_policy` config field, adapter
`Config.FormPolicy`, and optional Helm `extender.formPolicy` /
`admission.formPolicy` values. Unset or empty omits the flag and preserves
legacy behavior. Telemetry snapshot parsing retains its historical missing-form
default of `timeslice`; strict rejection of an empty form applies to callers
that carry an empty `model.Card.Form` directly.

### 2. Cross-replica live lease visibility is explicit and read-only

`pkg/admission` adds `GET /live-leases`, authenticated by the existing auth
configuration. It accepts an optional exact `node` query and returns only
`pending` and `active` lease summaries (`id`, `node`, `card_id`, `state`,
`start_millis`, `slices`, `memory_mib`) sorted by lease ID. It omits pod,
tenant, caller, request id, and terminal history. Shared/admin credentials,
named callers without a tenant restriction, and the legacy unauthenticated
mode may read it; named callers with a tenant allow-list receive 403. The
existing `/status` response is unchanged so older strict clients remain
compatible.

`pkg/admission/client` adds `LiveLeases(ctx, node)`. The kube-scheduler
adapter accepts explicit `HydrateLeases` and `LeaseRefresh` settings, disabled
by default. In remote mode `Config.Admission` must also implement the optional
`LiveLeaseSource`; in direct mode the adapter reads the authoritative store
snapshot. Hydration is merged through the single `effectiveCards` path,
keyed and deduplicated by lease ID, cached per node with a TTL, and invalidated
on local lifecycle transitions. Network reads stay outside the cache lock, and
a refresh failure with no fresh cache fails closed when hydration is enabled.
Commit-time admission/store validation remains the authority; this provides
advisory cross-replica and restart visibility, not a distributed lease lock.

### 3. DRA identity mapping and a static mutual-exclusion contract

`pkg/dra` adds strict optional mapping from `(pool, device)` to canonical
`(node, card_id, uuid, pci_address, form, capacity)`. Mapping validation
reuses the shared card identity rules (global UUID/card uniqueness, node-local
PCI uniqueness, node/pool consistency, valid form and positive capacity).
The DRA driver accepts the mapping through `-device-map`; without it the legacy
synthetic `gpu-N` output is unchanged. Mapped identities are preserved through
pool replacement and published as ResourceSlice device attributes
(`gpu-reconcile.io/card-id`, `card-uuid`, `card-pci-address`, `form`). Changes
to the published set use the existing `sameDeviceSet` generation bump; enabling
or changing a mapping requires unprepare/drain. A mapped publisher refuses to
rebuild a missing ResourceSlice while prepared claims remain recorded because
persisted state does not store the mapped card identity.

A strict ownership manifest (`-ownership-file`) assigns canonical cards to
`dra` or `lease` and rejects duplicate, conflicting, or overlapping entries.
At startup the DRA driver requires every published card to be assigned to
`dra` with matching identity. **Updated by [ADR 0008](0008-console-roles-ownership-rate-limit-and-evidence.md):**
the initial ADR 0007 scope enforced this manifest only in the DRA driver;
ADR 0008 extended it bilaterally through the shared `pkg/cardownership`
package so admission new creates, extender decisions, and the tagged
kube-scheduler adapter's local/remote/direct paths enforce `lease` ownership
while preserving replays. All processes must share the same manifest. This
remains a static deployment mutual-exclusion contract, not a shared atomic
occupancy authority; deployments using both paths must use disjoint card sets
and preserve the documented drain preconditions.

## Alternatives

- Make strict form enforcement the default: rejected for this change because
  existing whole/vGPU data and aggregate deployments would change placement
  without a migration period.
- Reuse `/status` for hydration with a shared token: rejected because it
  returns terminal history, exposes tenant/pod metadata, can exceed the strict
  client's 4 MiB limit, and has no explicit visibility marker.
- Add a shared transactional lease/DRA occupancy authority: deferred; it needs
  a cross-component transaction contract and real-cluster evidence beyond this
  local fixture scope.
- Infer DRA identity from device-number order: rejected because IDs are not a
  stable mapping to UUID/PCI identity and would silently alias cards.

## Consequences

- G-103 and G-104 close with local tests and default-parity coverage; G-102
  closes for the explicit identity mapping and tested mutual-exclusion
  deployment contract. Shared atomic occupancy, real GPU/MIG identity, and
  real-cluster conformance remain out of scope (G-05/G-30 owner-gated; G-26
  unchanged).
- Default scheduling, admission, extender, and DRA behavior remains unchanged
  unless the new policy, hydration, mapping, or ownership options are enabled.
- No high availability, real-device enforcement, production readiness, or
  security-certification claim follows.
