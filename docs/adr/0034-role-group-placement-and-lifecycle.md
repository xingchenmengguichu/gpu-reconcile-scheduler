# 0034: Prefill/decode role-group placement and lifecycle model

- Status: Accepted
- Date: 2026-12-31

## Context

Prefill/decode disaggregation adds placement constraints on top of card
capacity: roles are paired, KV transfer topology matters, and a half-failed
group must not permanently hold a partial set of cards. Inference engines, KV
routing, and request scheduling belong to upstream projects; this project only
owns the placement and lifecycle boundary.

## Decision

Add `pkg/roleplacement`, a dependency-free deterministic model with two parts.

### Paired placement

`PlanGroup` places a group of prefill/decode pairs over trusted cards, optional
live lease overlays, and a declared topology. Every pair gets one prefill card
and one decode card; every member has an immutable pod and card identity; each
card is used at most once in the group. Duplicate card, UUID, and node-local
PCI inventory identities are rejected before search. Gate and feasibility are
hard checks.

Each pair must satisfy a KV constraint: hierarchy distance at most
`MaxDistance` and, when `AllowedLinks` is non-empty, a declared link class in
that set. The planner uses bounded backtracking over pairs in input order and
cards in ascending ID order, returning the first deterministic complete
placement or failing all-or-none. Search work is capped by `MaxPairs` and
`MaxSearchNodes`.

### Group lifecycle

`Group` tracks immutable member identities, a failure policy, and ordered
transitions from `pending` to `active` to `failing` to `released`. Failed
members keep capacity held until every member has Pod-gone and device-release
evidence. `release-all-on-failure` releases automatically when all evidence is
present; `hold-for-operator` requires explicit compensation. `Activate`,
`Fail`, and `Compensate` require a request id for replay. Capacity returns once
at the group release transition, and a released group cannot be reactivated.

## Scope boundaries

This is a deterministic library and model only. It does not run inference,
route KV traffic, implement request scheduling, create leases, or replace
llm-d, Dynamo, Gateway API Inference Extension, Kueue, or Kubernetes DRA. No
inference throughput, latency, or production PD integration is claimed.

## Consequences

- PD placement, half-group failure, and compensation can be tested without a
  runtime or GPU.
- A later runtime integration must map leases and Pod events to group members
  and provide real evidence; that remains a separate decision and owner-gated
  environment.
