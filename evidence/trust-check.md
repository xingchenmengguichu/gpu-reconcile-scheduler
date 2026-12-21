# Cross-channel trust (opt-in check)

**Status: opt-in check implemented in `pkg/trust`; not wired into the default
gate or the extender.** The gate still admits on the measured value alone.

## Claim

The optional `pkg/trust` check deterministically detects the modeled
declared/measured inconsistencies on the tested single-card inputs and fails
closed on malformed inputs, while remaining explicit about the untested
collusion/in-tolerance cases and not being wired into the default gate.

## Setup

The default gate in `pkg/reconcile` checks three things:

1. the card is not marked stale;
2. the measured sample is not older than the configured max age;
3. measured free memory minus the margin covers the request.

It does **not** compare the declared channel with the measured channel.
`TestGateDoesNotCompareChannels` pins that behavior.

`pkg/trust` adds an opt-in, deterministic consistency check over one card
sample, its live leases, and an optional self-reported usage value:

| Check | Failure reason |
|---|---|
| Card ID/capacity present, memory and slice fields in range | `invalid_sample` |
| Stale flag, positive sample timestamp, age and future clock | `stale_sample`, `future_sample` |
| Optional source card ID matches the card | `source_mismatch` |
| Optional inner timestamp matches the card timestamp | `timestamp_mismatch` |
| Measured free + measured used equals capacity within tolerance | `memory_sum_mismatch` |
| Sensitive used does not exceed measured used | `sensitive_exceeds_used` |
| Declared used equals the live-lease memory total within tolerance | `declared_lease_mismatch` |
| Card used slices equals the live-lease slice total within tolerance | `slice_sum_mismatch` |
| Optional self-report does not exceed measured used | `self_report_exceeds_measured` |
| Live leases have IDs, no duplicates, non-negative resources, and fit card capacity | `invalid_lease` |

The check is deterministic and fails closed on any violation. It is model-level
consistency, not attestation.

**Declared-channel fallback:** when the collector has no allocator-supplied
declared view, telemetry defaults `declared_free_mib` to the measured free
memory and `used_slices` to zero (`docs/operations/collector.md`). In that
fallback the declared/lease memory equality and slice conservation checks are
structurally satisfied but carry no independent information; the declared
channel is meaningful only when a declared view is supplied. The trust API
does not change under the fallback.

## Result

The unit tests pin both directions and the limits:

- a consistent sample passes;
- a self-report above the card aggregate is rejected;
- a self-report **below** the measured aggregate is accepted because it can be
  the declared-versus-measured gap, not a forgery;
- stale/future timestamps, source/timestamp mismatches, memory-sum errors,
  sensitive-over-used, declared/lease mismatches, invalid card slice fields,
  and lease-slice/used-slice mismatches are rejected;
- a colluding sample whose card and self-report agree with each other passes,
  because no independent channel exists to contradict it.

## Boundary

- Not wired into the default gate, extender, or collector; it is a library with
  tests. A caller must supply the sample, leases, source metadata, and
  self-report.
- No 20/20 attack result, 0/20 result, or 80/80 honest-set number. Those numbers
  belong to the archived repository and are not reproducible here.
- No immunity to collusion, low-reporting, or an adversary that stays inside
  the tolerance.
- No security certification.

## Reproduce

```bash
go test ./pkg/reconcile -run TestGateDoesNotCompareChannels -v
go test ./pkg/trust -v
```

Expected: the gate test still pins measured-only admission; the trust tests
pass the checks and the collusion boundary above.

## Where to work on it

Wiring the check into a scheduling path needs a second independently sourced
channel and a threat model for what each channel can forge. Until that exists,
the active claim stays "opt-in consistency check", not "forgery defense".

See [boundaries.md](boundaries.md) for the current claim boundary.
