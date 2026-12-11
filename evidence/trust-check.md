# Cross-channel trust

## Claim

Admission requires agreement between the declared and measured channels and fresh telemetry. Four attack types succeed 20/20 against a single-channel check and 0/20 against the cross-channel check. Honest requests are accepted 80/80.

## Setup

| Item | Value |
|---|---|
| Channels | Declared directory, measured device view, telemetry freshness |
| Attack suite | Four attack types against the admission path |
| Baseline | A single channel is trusted |
| Tested path | Admission requires the channels to agree and the sample to be fresh |
| Honest set | Requests that should be admitted |

An attack succeeds when the admission path accepts a request whose channels disagree or whose telemetry is stale. A false rejection on the honest set would show up as a value below 80/80.

The reference demo exercises the declared-versus-measured part of the check in the reconcile scenario. The full attack suite is part of the research matrix, not the demo.

## Result

| Path | Attack requests admitted | Honest requests admitted |
|---|---|---|
| Single-channel baseline | 20/20 | Not measured here |
| Cross-channel check | 0/20 | 80/80 |

The cross-channel check closes the attack path without rejecting the honest set. That is the claim. It is not a claim that the check catches every forgery.

## Boundary

- The attack suite is synthetic. It is not a security certification or a penetration test.
- The check does not cover a privileged node root, a compromised signing key, or kernel-level forgery. Those attackers can forge both channels.
- Honest 80/80 measures this set, not a false-positive rate over arbitrary traffic.
- The check is not authentication. It does not identify a tenant or a node.
- The full matrix stays in the research archive. The demo shows the mechanism on a smaller input. See [boundaries.md](boundaries.md).

## Reproduce

```bash
make demo
go run ./cmd/sim -scenario reconcile
```

The reconcile scenario shows the declared-versus-measured rejection. The attack counts come from the research matrix; this page records the result and the conditions. The gate implementation is in `pkg/reconcile/reconcile.go`.
