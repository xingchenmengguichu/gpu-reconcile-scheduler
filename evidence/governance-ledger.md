# Cumulative fairness ledger

## Claim

A cumulative tenant ledger reduces share deviation from 9.51 to 1.19 percentage points and raises completion by 29% in the controlled study. The reference demo computes the same accounting difference on a fixed 12-round trace: 8.33 to 1.67 percentage points.

## Setup

| Item | Value |
|---|---|
| Tenants | Three, target shares 50 / 30 / 20 |
| Demand trace | Twelve fixed rounds, ten slots per round |
| Instantaneous path | Allocates from the previous round's shares as a stale sample |
| Cumulative path | Updates the shares after every allocation |
| Deviation | Maximum absolute difference between achieved and target share, in percentage points |

The arrival pattern and the targets are fixed. The only change is the accounting window: a stale sample versus a running total. The reference demo computes both paths from the same trace; it does not print a stored result.

## Result

| Accounting | Demo max deviation | Controlled max deviation | Completion |
|---|---|---|---|
| Instantaneous | 8.33 pp | 9.51 pp | Baseline |
| Cumulative | 1.67 pp | 1.19 pp | +29% |

A cumulative ledger remembers earlier allocations. A tenant that ran early does not get a fresh share by waiting for the next sample. The deviation falls because the accounting matches the policy over the run, not at one instant.

## Boundary

- The demo trace and the controlled trace are different inputs. Do not average the two deviations or convert one into the other.
- The targets and arrivals are fixed. A different mix can produce a different deviation.
- Share deviation is a fairness proxy, not a user-perceived latency or a business metric.
- The completion change belongs to the controlled setup. It is not a general throughput claim.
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

The trace and the two policies are in `pkg/scenarios/scenarios.go`. The ledger policy is configured under `scoring` in `pkg/config/config.go`; the ledger itself is in `pkg/ledger`.
