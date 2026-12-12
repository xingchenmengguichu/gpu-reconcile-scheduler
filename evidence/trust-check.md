# Cross-channel trust (not implemented)

**Status: not implemented in this repository.** This page is kept as a
historical note so the claim is not repeated as a current result.

## What the code does today

The gate in `pkg/reconcile` checks three things:

1. the card is not marked stale;
2. the measured sample is not older than the configured max age;
3. measured free memory minus the margin covers the request.

It does **not** compare the declared channel with the measured channel, and it
does not ship an attack suite. A card whose declared and measured values
disagree is admitted when the measured value still covers the request. The
gate is an admission rule, not an authentication or attestation mechanism.

## Result

The gate admits when the measured value covers the request even if the
declared value does not, and rejects when the measured value is short even if
the declared value covers the request. `TestGateDoesNotCompareChannels` pins
both directions. No cross-channel comparison or attack suite is implemented.

## Reproduce

```bash
go test ./pkg/reconcile -run TestGateDoesNotCompareChannels -v
```

Expected: `PASS`, with the two assertions above. The test is a negative pin,
not evidence of a trust mechanism.

## What is not claimed

- No 20/20 attack result, no 0/20 result, and no 80/80 honest-set result. Those
  numbers came from outside this repository and are not reproducible here.
- No claim that forged telemetry is detected beyond the stale-sample check.
- No security certification.

## Where to work on it

A real cross-channel check needs a second, independently sourced channel and a
threat model for what each channel can forge. That is a design change, not a
documentation edit. Open an RFC before adding a claim or a switch.

See [boundaries.md](boundaries.md) for the current claim boundary.
