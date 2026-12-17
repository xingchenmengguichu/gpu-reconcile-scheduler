# Upstream same-workload comparison runbook

> Status: preparation only ｜ last updated: 2026-12-16.
>
> The result table in [README.md](README.md) is empty and stays empty until a
> run produces raw logs and a manifest. This runbook describes how to run it
> when the owner approves a real-GPU environment. It is not a claim that the
> run has happened.

## Preconditions (owner-gated)

The runner must obtain explicit approval for each of these items:

1. A cluster with at least four GPUs of the same model and driver, or an
   explicit recorded deviation from the protocol's four-GPU single-node shape.
2. Permission to install HAMi, Volcano, Kueue, or KAI on that cluster, and to
   schedule the fixed workload on real GPUs.
3. Registry access and pinned images/charts. Record every digest; a tag without
   a digest is not a pinned run.
4. A quiet measurement window; do not run other GPU or CPU-heavy jobs during a
   pass.
5. The owner's decision on which upstream systems are in scope. The protocol
   names HAMi and Volcano; Kueue and KAI are optional additions only if their
   configurations are recorded.

Do not run this on a production cluster. Do not write to a cluster without the
owner's item-by-item approval.

## Pinned manifest

For every run, create `runs/<scheduler>-<run-id>/manifest.json` (JSON, also
valid YAML 1.2) with the pinned fields:

```json
{
  "scheduler": "hami",
  "version": "recorded release or commit",
  "image": {
    "repository": "registry.example/upstream/image",
    "digest": "sha256:<64 lowercase hex characters>"
  },
  "chart": {
    "name": "chart name",
    "version": "chart version",
    "valuesOverrides": "path or inline summary"
  },
  "hardware": {
    "gpuModel": "recorded model",
    "gpuCount": 4,
    "driver": "recorded driver",
    "nodeCount": 1
  },
  "workload": {
    "csv": "experiments/upstream-comparison/workload.csv",
    "sha256": "<SHA-256 of the workload file>"
  },
  "config": {
    "marginMiB": 512,
    "maxAge": "10s",
    "notes": "scheduler-specific configuration"
  },
  "runs": 5,
  "metrics": {
    "placementRate": "definition from README.md",
    "startupFailures": "definition from README.md",
    "completion": "definition from README.md",
    "deadlineMisses": "definition from README.md",
    "p95DecisionLatency": "definition from README.md",
    "idleOccupancy": "definition from README.md"
  },
  "operator": {
    "approvedBy": "owner",
    "approvedAt": "2026-12-16T10:00:00Z",
    "environment": "recorded cluster/namespace"
  },
  "rawLogs": "runs/<scheduler>-<run-id>/logs/"
}
```

`operator.approvedAt` accepts RFC3339 or a date-only value; `config.maxAge` must be a
non-negative Go duration. The validator enforces four GPUs, one node, five runs,
and the six named metrics unless the manifest records an owner-approved
deviation in a non-empty `deviation` string. Without a recorded deviation the
manifest's `workload.csv` must be the canonical
`experiments/upstream-comparison/workload.csv`, and the file validator requires
the supplied `-workload` path to match it, in addition to the SHA-256 digest.
Validate the manifest and workload digest before adding any result row:

```bash
go run ./experiments/upstream-comparison/cmd/validate \
  -manifest runs/<scheduler>-<run-id>/manifest.json \
  -workload experiments/upstream-comparison/workload.csv
```

The directory also keeps the raw scheduler logs, workload controller logs,
metrics exports, and the exact chart values. A run without a manifest and raw
logs does not enter the result table.

## Procedure

1. Create the cluster with the same driver and device plugin for every run.
2. Install one scheduler at a time; do not run two schedulers on the same pods.
3. Apply `workload.csv` with the same arrival times and tenant labels.
4. Collect placement, startup failure, completion, deadline, latency, and idle
   occupancy from the scheduler and the workload runtime.
5. Repeat five times; report the median and the p95 across runs, plus per-run
   values.
6. Store raw logs and the manifest; write the raw event CSV with header
   `timestamp_ms,event,pod_id,latency_ms,idle_ms` and compute the metrics with
   the checked-in scorer, not by hand:

   ```bash
   go run ./experiments/upstream-comparison/cmd/score \
     -log runs/<scheduler>-<run-id>/logs/events.csv \
     -out runs/<scheduler>-<run-id>/score.json
   ```

   The event vocabulary and validation rules are in [README.md](README.md).
7. Run `go run ./experiments/upstream-comparison/cmd/validate -manifest <manifest.json>`
   and keep its `ok` output in the run bundle.
8. Fill the result table in README.md only after the raw bundle is complete.

## Fairness rules

- Same hardware, driver, device plugin, workload, arrival timing, and metric
  definitions for every scheduler.
- Record any tuning budget and apply the same number of scheduler-specific
  tuning attempts to each upstream as far as its documentation allows. Do not
  tune this project on the test seeds.
- If an upstream lacks a feature (for example, device-level reconciliation),
  report that as a mechanism difference, not as a failed metric.
- A missing upstream feature in public docs is not proof that it is absent
  internally; verify the configuration before claiming absence.

## Current status and boundaries

- Protocol and workload CSV exist; no harness run, no manifest, no raw logs,
  no result rows.
- The archived `gpu-sched-helper` calibration harness (`examples/upstream-bench`)
  is fake-GPU calibration from 2025 versions. It is not a current upstream
  result and is not copied into this table.
- The active extender decides a node, not a card; the DRA driver uses synthetic
  devices. A real-GPU run must record which device path was actually used.
- Without a real run, the only defensible statement is a mechanism difference
  from public documentation. Do not write a win, a throughput number, or a
  latency comparison.
