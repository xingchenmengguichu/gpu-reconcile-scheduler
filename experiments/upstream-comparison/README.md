# Upstream same-workload comparison

Status: **not run**. This environment has no GPU cluster, no HAMi or Volcano
images, and no registry access. The protocol is recorded so the result cannot
be claimed before it exists.

## Workload

| Item | Value |
|---|---|
| Cluster | One node, four GPUs, same model and driver |
| Pods | 80 pods, fixed arrival trace in `workload.csv` |
| Sizes | 1, 2, 4, and 8 GiB requests; 1 slice each |
| Tenants | Three tenants with a 50/30/20 target share |
| Sensitive pods | Half the pods carry the sensitive flag |
| Hidden hold | A side process holds 2 GiB per card for the first half of the run |
| Duration | Until all pods complete or the deadline passes |

`workload.csv` is checked in and must be identical for every scheduler.

## Configurations

| Scheduler | Version | Configuration |
|---|---|---|
| HAMi | Pin the release tag | Device sharing enabled; default scheduler extender settings |
| Volcano | Pin the release tag | Gang and queue defaults; vGPU memory mode |
| This project | The release under test | HTTP extender or plugin; margin 512 MiB; max age 10 s |

Record the image digests, chart versions, and any values override in the result.

## Manifest validation

Each run records a strict JSON manifest (`runs/<scheduler>-<run-id>/manifest.json`,
which is also valid YAML 1.2) matching `manifest.schema.json`. Validate one
offline before adding any result rows:

```bash
go run ./experiments/upstream-comparison/cmd/validate \
  -manifest runs/hami-run-1/manifest.json \
  -workload experiments/upstream-comparison/workload.csv
```

The validator rejects unknown fields, trailing JSON values, unsupported
scheduler names, unpinned image digests, missing chart/hardware/operator/raw-log
fields, invalid durations/timestamps, empty metric definitions, a workload path that
is not the canonical `experiments/upstream-comparison/workload.csv` without a
recorded deviation, a file-path mismatch between `-workload` and the manifest's
`workload.csv`, and a workload SHA-256 that does not match the supplied workload
file. By default it enforces
the protocol constants (four GPUs, one node, five runs, and the six named
metrics); an owner-approved deviation must be recorded in a non-empty
`deviation` field. It does not run a cluster or validate a result table, and the
result table stays empty until an owner-approved run produces the manifest and
raw logs.

## Raw log format and scorer

The raw event log for a run is a CSV with the exact header:

```text
timestamp_ms,event,pod_id,latency_ms,idle_ms
```

Rows must be in non-decreasing `timestamp_ms` order. Supported events:

| Event | Required fields | Meaning |
|---|---|---|
| `offered` | `pod_id` | Pod offered to the workload |
| `bound` | `pod_id` | Pod bound by the scheduler |
| `startup_failed` | `pod_id` | Bound pod failed before its first workload step |
| `completed` | `pod_id` | Pod finished before the deadline |
| `deadline_missed` | `pod_id` | Explicit record that a pod finished late or did not finish |
| `decision` | `latency_ms` | One scheduler decision latency sample |
| `idle` | `idle_ms` | One lease-held idle segment with no active work |

Pod events require an empty `latency_ms` and `idle_ms`; `decision` and `idle`
require an empty `pod_id` and their own numeric field. The scorer rejects
duplicate or out-of-order lifecycle events, negative values, and conflicts such
as a pod completing after a deadline miss. Compute the six protocol metrics
offline:

```bash
go run ./experiments/upstream-comparison/cmd/score \
  -log runs/hami-run-1/logs/events.csv
```

It prints JSON with `placementRate`, `startupFailures`, `completion`,
`deadlineMisses`, `p95DecisionLatency` (milliseconds), and `idleOccupancy`
(card-seconds). `deadlineMisses` counts every offered pod without a `completed`
event, including startup failures, explicit deadline misses, and pods that were
never bound. `p95DecisionLatency` uses the nearest-rank method. The checked-in
fixture `testdata/sample-log.csv` exercises the scorer; it is a format fixture,
not a comparison result. The scorer does not run a cluster or fill the result
table above.

## Metrics

| Metric | Definition |
|---|---|
| Placement rate | Pods bound divided by pods offered |
| Startup failures | Pods that bind and then fail before the first workload step |
| Completion | Pods that finish before the deadline |
| Deadline misses | Pods that finish after the deadline or not at all |
| p95 decision latency | Extender or plugin decision time |
| Idle occupancy | Card-seconds held by a lease with no active work |

## Procedure

1. Create the cluster with the same driver and device plugin for every run.
2. Install one scheduler at a time; do not run two schedulers on the same pods.
3. Apply `workload.csv` with the same arrival times.
4. Collect the metrics from the scheduler and the workload runtime.
5. Repeat five times; report the median and the p95.
6. Keep the raw logs and the configuration in the result bundle.

## Claim rules

- A comparison needs the same workload, hardware, metric definitions, and run count.
- A feature list is not a benchmark.
- A missing upstream feature in public docs is not proof that it is absent internally.
- Without the table below, the repository does not claim a win over HAMi or Volcano.

## Result

Not run. Do not cite a same-workload comparison until this table is filled.

| Scheduler | Placement rate | Startup failures | Completion | Deadline misses | p95 latency |
|---|---|---|---|---|---|
| HAMi | — | — | — | — | — |
| Volcano | — | — | — | — | — |
| This project | — | — | — | — | — |

## Boundary

- A single node is not a fleet.
- A synthetic arrival trace is not a production workload.
- A result from this protocol applies to the pinned versions and the recorded
  configuration, not to every deployment.
