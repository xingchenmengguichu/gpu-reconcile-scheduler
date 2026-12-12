---
name: plugin-integration
description: Change or review the kube-scheduler plugin or HTTP extender path. Use when wiring Filter, Score, or Preempt to the reconciliation loop.
---

# Plugin integration

## When to use

- Editing the kube-scheduler plugin or the HTTP extender.
- Adding a filter, a score input, or a preemption hint.
- Wiring telemetry or the card directory into a scheduling request.
- Reviewing a plugin that binds, reserves, or caches state.

## Procedure

1. Read `docs/interfaces/README.md` and `docs/architecture/overview.md`.
2. Keep the plugin stateless per request. Read a fresh snapshot; do not cache a decision across pods.
3. Run the reconcile gate and feasibility check in Filter. The wire card carries `measured_at_millis`; a missing or old sample is rejected.
4. Normalize Score to the scheduler's expected range. A score never overrides a failed filter.
5. Leave binding to kube-scheduler. The plugin core creates a pending lease in `Reserve` and activates it in `PreBind`; the adapter supplies the bind callback and calls `Abort` if the callback fails.
6. Put a timeout on every external call. On timeout, reject instead of guessing.
7. Test with a fake client: stale card, old sample, measured shortfall, no feasible card, score tie, missing card.
8. Run the demo, the extender tests, and the plugin test suite. Record the version and the request shape in the pull request.

```bash
go test ./...
go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile
make verify
```

`pkg/plugin` implements the scheduler-agnostic Filter, Score, Reserve, PreBind,
Unreserve, and Bind-callback lifecycle. The kube-scheduler framework adapter is
a stub. The HTTP decision service serves the card API and the standard
kube-scheduler extender protocol under `/extender`; it never binds. Adding a new
framework hook is an interface change and needs an RFC.

## Pitfalls

- Binding inside a plugin. That bypasses the lease state machine.
- Caching a card snapshot across requests and serving stale state.
- Blocking on a slow telemetry call in Filter. Use a timeout and fail closed.
- Returning a score outside the expected range.
- Panicking on a missing card or an unknown sharing form.
- Assuming the extender and the plugin share memory. They do not.
- Claiming compatibility with a scheduler version that was not tested.

## Code pointers

- `pkg/model/interfaces.go`
- `pkg/reconcile/reconcile.go`
- `pkg/feasibility/feasibility.go`
- `pkg/scoring/scoring.go`
- `api/protocol/types.go`
- `pkg/extender/server.go`
- `pkg/scenarios/scenarios.go`

## Evidence

- `docs/architecture/overview.md`
- `docs/interfaces/README.md`
- `evidence/boundaries.md`
