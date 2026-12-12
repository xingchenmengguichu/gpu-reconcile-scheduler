# Cumulative fairness ledger

## Claim

A cumulative tenant ledger reduces share deviation on a fixed 12-round trace: 8.33 to 1.67 percentage points in the reference demo. A larger controlled trace is not reproduced in this repository.

## Setup

| Item | Value |
|---|---|
| Tenants | Three, target shares 50 / 30 / 20 |
| Demand trace | Twelve fixed rounds, ten slots per round |
| Instantaneous path | Allocates from the previous round's shares as a stale sample |
| Cumulative path | Updates the shares after every allocation |
| Deviation | Maximum absolute difference between achieved and target share, in percentage points |

The arrival pattern and the targets are fixed. The only change is the accounting window: a stale sample versus a running total. The reference demo computes both paths from the same trace; it does not print a stored result.

## Baseline

The baseline is instantaneous accounting: each round allocates from the
previous round's shares as a stale sample. The tested path updates a cumulative
ledger after every allocation. Both consume the same 12-round trace and the
same 50/30/20 targets.

## Result

| Accounting | Max deviation |
|---|---|
| Instantaneous | 8.33 pp |
| Cumulative | 1.67 pp |

A cumulative ledger remembers earlier allocations. A tenant that ran early does not get a fresh share by waiting for the next sample. The deviation falls because the accounting matches the policy over the run, not at one instant.

## Boundary

- The targets and arrivals are fixed. A different mix can produce a different deviation.
- Share deviation is a fairness proxy, not a user-perceived latency or a business metric.
- The demo uses equal weights and no decay. `pkg/ledger` also has a weighted, half-life `ServiceLedger` with unit tests, but this page makes no weighted-result claim and no scheduler consumes either ledger.
- No production multi-tenant claim follows from this page. See [boundaries.md](boundaries.md).

## Reproduce

```bash
make demo
go run ./cmd/gpu-reconcile-scheduler sim -scenario ledger
```

Expected line:

```text
scenario=ledger instantaneous=8.33pp cumulative=1.67pp
```

The trace, the 50/30/20 targets, and the two policies are fixed in `pkg/scenarios/scenarios.go`; there is no ledger half-life or tenant-quota config. The allocator itself is in `pkg/ledger`.
