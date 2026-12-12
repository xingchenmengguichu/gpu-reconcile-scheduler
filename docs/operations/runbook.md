# Runbook

Each alert below names the first checks. The order is deliberate: freshness
first, then the card, then the process, then the configuration.

## ReconcileGapHigh

The declared free memory exceeds the measured free memory by more than 2 GiB on
one card for 10 minutes.

1. Read `reconcile_gap_mib{node,card}` and `telemetry_sample_age_seconds`.
2. Check for an undeclared holder process on the node (`nvidia-smi`).
3. Check whether the telemetry file or adapter is stale.
4. Do not lower `reconcile.margin_mib` to clear the alert.

## StaleCardTelemetry

The extender received a card marked stale for 5 minutes.

1. Check `telemetry_stale_cards` and the snapshot timestamp.
2. Check the node clock and the collector interval.
3. If the card was removed, confirm the next request no longer includes it.
4. Do not disable the max-age check to restore admissions.

## TelemetrySampleOld

The file exporter sees a sample older than 30 seconds for 5 minutes.

1. Check the collector job or DaemonSet on the GPU node.
2. Check that `hack/collect-gpu-telemetry.sh` can run `nvidia-smi`.
3. Check the file path and permissions used by the exporter.
4. The gate will reject the card once `telemetry.max_age` is exceeded.

## ExtenderDown

Prometheus cannot scrape the extender.

1. Check the pod and service endpoints.
2. Check `/healthz` from inside the cluster.
3. Check the scrape annotation or ServiceMonitor and the port.
4. The recommended extender configuration uses `ignorable: false`, so a filter
   error or timeout blocks the pod; it does not fall back to stock placement.
   Confirm the scheduler configuration before changing anything.

## ExtenderErrorRateHigh

More than 5 percent of filter, prioritize, or preempt requests return 400 or
above for 10 minutes.

1. Check `extender_requests_total` and `extender_errors_total` by method.
2. A 401 means the shared token does not match.
3. A 400 means the request body is malformed or exceeds 1 MiB.
4. Check the extender logs and the scheduler's extender configuration.

## ExtenderLatencyHigh

The p95 request latency is above one second for 10 minutes.

1. Check the request rate and the node CPU.
2. Check whether card lists grew unexpectedly.
3. Confirm the scheduler timeout is larger than the observed p99.
4. Add a timeout and a fallback before raising concurrency.

## LeaseReclaimStalled

Active leases exist but no reclaim happened for 30 minutes. This alert is for a
real scheduler adapter; the reference exporter cannot fire it because its active
gauge is zero at scrape time.

1. List active leases and their `LastActiveMillis`.
2. Find leases whose pod is gone.
3. Call `Executor.Reclaim`; do not delete a lease record directly.
4. Fix the caller that stopped reporting activity.

## ShareDeviationHigh

The cumulative ledger is more than 10 percentage points from its target for 30
minutes. This alert is for a real adapter; the reference exporter replays a
fixed trace.

1. Compare the instantaneous and cumulative shares for the same arrivals.
2. Check the target shares and the demand trace.
3. Do not change the target to clear the alert.
