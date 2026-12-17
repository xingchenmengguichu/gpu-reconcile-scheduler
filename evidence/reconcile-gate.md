# Pre-bind reconciliation gate

## Claim

A pre-bind gate that compares measured free memory with the request plus a
margin rejects placements the declared view would admit. In the fair reference
demo, the stock path binds four pods on the first pass and four fail the
measured startup check; the gate defers all eight until the holder releases, so
none fail. Both paths eventually start 8/8. The difference is the admission
timing and the four failed starts avoided, not the eventual placement count.

## Setup

The reference demo builds four simulated cards and offers eight identical pods.

| Item | Value |
|---|---|
| Cards | 4, one node, 4 slices each |
| Declared free memory | 8192 MiB per card |
| Measured free memory | 4096 MiB per card, held by an undeclared process |
| Pod | 3700 MiB, 1 slice |
| Margin | 512 MiB |
| Release point | After the first admission pass, the holder releases 4096 MiB on every card |
| Retry | Both paths retry the remaining pods once at the release tick with the same budget |

## Baseline

The stock path binds a pod when declared free memory and free slices fit. It
does not subtract a margin before the bind; it runs the measured check as a
startup check. A pod that fails the startup check stays pending. The gated path
checks measured free memory minus the margin before the bind and defers every
pod while the holder is present.

Both paths use the same cards, pods, release tick, and retry pass. The only
change is when the measured check runs: before the bind, or at startup after
the bind. The demo is not a comparison of a retrying path with a path that
never retries.

## Result

| Path | First-pass starts | Measured startup failures | Eventual starts |
|---|---|---|---|
| Stock | 4/8 | 4 | 8/8 |
| Reconcile gate | 0/8 | 0 | 8/8 |

The stock path's four failures are declared-fit pods that cannot start. The
gate avoids them by waiting for the holder to release. After the retry pass,
both paths have eight active slices and 3168 MiB measured free across the four
cards (792 MiB per card). The demo does not claim more eventual placement.

The gate also rejects a card marked stale, and a card whose measured sample is
older than the configured max age. The demo uses pre-set measured values and
timestamps; it does not query a real device.

## Boundary

- The scenario is controlled. The holder releases at a known tick; a real cluster may never release.
- The startup check is modeled before the bind. A real kubelet failure, restart, or CrashLoopBackOff is not simulated.
- The card shape and pod size are fixed. A different request mix can change the counts.
- The demo shows admission decisions, not a real OOM. Real OOM cannot be measured on the single-card platform. See [boundaries.md](boundaries.md).
- The gate rejects stale telemetry by flag or by age; it does not repair the measurement source.
- The demo stamps `MeasuredAtMillis`; a real adapter must fill it from the sample time.
- No multi-node or production claim follows from this page.

## Reproduce

```bash
make demo
go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile
```

Expected line:

```text
scenario=reconcile-gate stock_started=8/8 stock_startup_failures=4 gate_started=8/8 gate_startup_failures=0
```

The gate implementation is in `pkg/reconcile/reconcile.go`. The default margin
is in `pkg/config/config.go`; the extender applies `-config` at startup and
`-margin-mib` wins over the file, with `/admin/config` for later changes.
