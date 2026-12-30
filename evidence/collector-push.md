# Collector push

## Claim

The collector image runs `telemetry collect` against a fixture nvidia-smi CSV, pushes the snapshot to the extender admin endpoint, and the standard kube-scheduler filter admits a pod from the free snapshot and rejects it from the full snapshot with `measured_shortfall`.

## Setup

- A single-node kind cluster; no GPU is required.
- The capacity extender Deployment from `test/e2e/kind/capacity-extender.yaml`: a telemetry directory, the admin listener on port 9091, `-margin-mib=0`, and `-max-age=0`.
- The collector image from `deploy/images/Dockerfile.collector`, loaded into kind. The CI run builds the image; a local run can use the extender image as the fixture when the local registry mirror cannot resolve the CUDA base, because both images contain the same `gpu-reconcile-scheduler` binary.
- Two ConfigMap fixtures: `0, 4096, 0, 4096` (free) and `0, 4096, 4096, 0` (full). The parser names the card `card-0` and stamps the node name from the pod.
- A one-shot Job invokes the binary directly with `-input /fixtures/gpu.csv`, `-node $(NODE_NAME)`, and `-push-url http://gpu-reconcile-capacity:9091/admin/telemetry?node=$(NODE_NAME)`. The token comes from the `capacity-token` Secret via `EXTENDER_ADMIN_TOKEN`.

## Baseline

The baseline is the free snapshot: one 4 GiB card with 4 GiB free, 8 slices, and a 1 GiB / 1 slice pod request. The tested case is the same card and request after the collector pushes a full snapshot: 4 GiB used, 0 free. The same standard filter endpoint handles both; only the telemetry file changes.

## Result

In the local and CI runs, the Job logs `wrote 1 card(s)` and `pushed 1 card(s)`. The extender metrics record `telemetry_ingest_total{result="ok"} 2` after both pushes. The free filter response names the node; the full filter response contains `measured_shortfall`, and the metrics record `reconcile_decisions_total{card="card-0",decision="reject",node="<node>",reason="measured_shortfall"} 1`.

There is no throughput or latency number in this page. The claim is the push-and-filter contract, not a performance result.

## Boundary

- The fixture CSV stands in for `nvidia-smi`; the DaemonSet's collect loop and a real GPU are not exercised. The parser itself is covered by `pkg/telemetry` tests.
- The kind e2e builds the collector image from the Dockerfile; v0.0.8 publishes the image on `ghcr.io` separately. The local fallback uses the extender image's identical CLI binary when the CUDA base is unavailable.
- The test runs on kind with synthetic devices and a single node. It does not prove multi-node delivery, DCGM/NVML behavior, or collector restart behavior.
- The admin endpoint is plain HTTP in this fixture; production TLS and caller identity are separate concerns.

## Reproduce

```bash
bash test/e2e/kind/collector.sh
go test ./test/provenance
```

The script needs Docker and kind. Set `KEEP_CLUSTER=1` to inspect the cluster, or `SKIP_CLUSTER_CREATE=1` with `CLUSTER_NAME` to reuse one. If the local registry mirror cannot resolve `nvidia/cuda:12.4.0-base-ubuntu22.04`, build the extender image and run with `COLLECTOR_IMAGE=gpu-reconcile-scheduler:collector-e2e SKIP_COLLECTOR_BUILD=1`; the pushed binary is the same.
