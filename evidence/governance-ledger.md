# Cumulative fairness ledger

## Claim

A cumulative tenant ledger reduces share deviation from 9.51 to 1.19 percentage points and raises completion by 29% in the controlled study.

## Setup

| Item | Value |
|---|---|
| Tenants | A small set with target shares |
| Instantaneous path | Allocates from a share sampled at one instant |
| Cumulative path | Allocates from usage accumulated over time |
| Deviation | Maximum absolute difference between achieved and target share, in percentage points |
| Completion | Completed pods under the same arrivals |

The arrival pattern and the targets are fixed. The only change is the accounting window: a snapshot versus a running total. The reference demo prints the deviation for both paths.

## Result

| Accounting | Max share deviation | Completion |
|---|---|---|
| Instantaneous | 9.51 pp | Baseline |
| Cumulative | 1.19 pp | +29% |

A cumulative ledger remembers earlier allocations. A tenant that ran early does not get a fresh share by waiting for the next sample. The deviation falls because the accounting matches the policy over the run, not at one instant.

## Boundary

- The targets and arrivals are fixed. A different mix can produce a different deviation.
- Share deviation is a fairness proxy, not a user-perceived latency or a business metric.
- The completion change belongs to this controlled setup. It is not a general throughput claim.
- The reference demo shows the accounting difference; the completion result comes from the research matrix.
- No production multi-tenant claim follows from this page. See [boundaries.md](boundaries.md).

## Reproduce

```bash
make demo
go run ./cmd/sim -scenario ledger
```

Expected line:

```text
scenario=ledger instantaneous=9.51pp cumulative=1.19pp
```

The ledger policy is configured under `governance` in `pkg/config/config.go`. The deviation calculation in the simulator is in `cmd/sim/main.go`.
