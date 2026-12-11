# 0001: Reconcile measured state before bind

- Status: Accepted
- Date: 2026-12-12

## Context

Kubernetes admission trusts the declared request. A card can hold memory outside the declared ledger: a side process, a stale device-plugin cache, or a driver reservation. A pod that passes the declared check then fails at startup. The gap is measurable on a real single card (`1088 + H` MiB for a hidden hold `H`).

## Decision

Before a bind, the scheduler compares measured free memory minus a margin with the request. It rejects the card when the result is below the request or when telemetry is stale. The result is a `Decision` value with a reason, not an error.

## Alternatives

- Trust the declared ledger. Rejected: it is the failure the gate exists to catch.
- Bind and retry on startup failure. Rejected: the failure happens after the pod is scheduled, and the retry hides the unsafe decision.
- Put the check only in the device plugin. Rejected: the plugin allocates a device; it does not decide placement across cards.

## Consequences

- The scheduler needs a fresh measured view and a margin policy.
- A conservative margin can reject a placement that would have fit. The margin is configurable.
- The gate avoids a class of unsafe binds; it does not repair a card or a workload.
