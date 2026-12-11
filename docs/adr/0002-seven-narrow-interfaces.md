# 0002: Seven narrow interfaces

- Status: Accepted
- Date: 2026-12-12

## Context

A scheduler loop has stages with different failure modes. A single package makes the stages hard to test and easy to couple. A plugin chain hides the order and the data each stage sees.

## Decision

The core is split into seven interfaces: Directory, Reconciler, Feasibility, Scorer, Executor, LeaseManager, and Evaluator. Each has a small method set. The domain types live in `pkg/model`; the core module has no third-party dependency.

## Alternatives

- One monolithic scheduler package. Rejected: tests would need the whole loop.
- A generic plugin chain. Rejected: the order is a contract, and a score must never override a hard constraint.
- A dependency on the Kubernetes scheduler framework in the core. Rejected: the core must run without a cluster.

## Consequences

- More wiring at the call site; the simulator shows the intended order.
- Each stage can be tested with deterministic inputs.
- A new method is a breaking change for every implementation; it needs an RFC.
