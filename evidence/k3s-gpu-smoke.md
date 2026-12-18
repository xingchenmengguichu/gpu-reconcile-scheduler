# k3s single-node real-GPU smoke

## Claim

On one existing single-node k3s `v1.35.0+k3s1` node on WSL2 with one real
NVIDIA GeForce RTX 4060 Laptop GPU (8188 MiB, driver 566.24) and NVIDIA device
plugin `v0.17.4` time-slicing with 4 replicas, four GPU pods ran concurrently
and each `nvidia-smi -L` printed the same physical GPU; the collector pushed
the real CSV `0, 8188, 2557, 5401` to produce a `timeslice` card with
`slice_count` 4 and 5401 MiB free; the standard kube-scheduler extender
recorded 1 admit (`ok`) and 7 rejects (`measured_shortfall`), scheduling
`gpu-fit` (annotation `gpu-reconcile/memory-mib: "1024"`) while leaving
`gpu-too-big` (`"999999"`) Pending and unbound; and the optional standalone
admission smoke returned `lease-1` active then released. This is a local
single-node engineering smoke, not a real-cluster, MIG, real-OOM, or HA proof.

## Setup

- Environment: single-node k3s `v1.35.0+k3s1` on WSL2, Ubuntu 24.04 LTS,
  kernel `6.6.87.2-microsoft-standard-WSL2`, `containerd://2.1.5-k3s1`.
  Node and card identifiers are normalized below to `smoke-node` and
  `smoke-node/card-0`; raw hostnames, addresses, and GPU UUIDs are omitted.
- GPU: one NVIDIA GeForce RTX 4060 Laptop GPU, 8188 MiB total, driver 566.24.
- Device plugin: `v0.17.4`, digest
  `sha256:3c54348fe5a57e5700e7d8068e7531d2ef2d5f3ccb70c8f6bac0953432527abd`,
  configured for time-slicing with 4 replicas; node allocatable
  `nvidia.com/gpu: 4`.
- Scheduler: a second kube-scheduler instance using the repo extender
  `KubeSchedulerConfiguration` and `schedulerName: gpu-reconcile-scheduler`
  (`leaderElect: false`, `nvidia.com/gpu` and `nvidia.com/gpumem` ignored by
  that scheduler). Its image was
  `registry.aliyuncs.com/google_containers/kube-scheduler:v1.35.8`, resolved
  digest
  `sha256:773b2b5775a7f13c6dd9b681ba798d8918e2bd6489b0d69f4c0a74f04bf451dc`.
  This is a deviation from the repository's `registry.k8s.io/kube-scheduler:v1.35.8`
  pin: the recorded run pulled the same tag from the Aliyun mirror, not the
  canonical registry digest.
- Extender: local image `localhost/gpu-reconcile-scheduler:k3s-smoke` (digest
  `sha256:83eea705478cc692f97c9ccf55784739bf4c2ece740301c935f93a2d2e5049f4`)
  with admin ingestion on port 9091 and a telemetry directory.
- GPU workload image: `nvcr.io/nvidia/cuda@sha256:80d4d9ac041242f6ae5d05f9be262b3374e0e0b8bb5a49c6c3e94e192cde4a44`.
- Input: the real host CSV `0, 8188, 2557, 5401` pushed by one collector Job
  (`telemetry collect`, form `timeslice`, slice count 4) into the extender
  admin endpoint.
- Scheduling pods: `gpu-fit` with annotation
  `gpu-reconcile/memory-mib: "1024"` and `gpu-too-big` with `"999999"`, both
  requesting one `nvidia.com/gpu`.
- The runnable manifests and runner are in
  [experiments/k3s-gpu-smoke](../experiments/k3s-gpu-smoke/README.md); the
  checked-in sample files are sanitized excerpts with strict `artifactmeta/v1`
  sidecars.

## Result

| Check | Observed value |
|---|---|
| Node allocatable | `nvidia.com/gpu: 4` |
| Concurrent time-sliced pods | `ts-gpu-0`, `ts-gpu-1`, `ts-gpu-2`, `ts-gpu-3` all Running concurrently; each `nvidia-smi -L` printed the same physical GPU (raw UUID omitted) |
| Collector push | Real CSV `0, 8188, 2557, 5401`; `wrote 1 card(s)` and `pushed 1 card(s)`; card `smoke-node/card-0`, form `timeslice`, `slice_count` 4, `used_slices` 0, `memory_mib` 8188, `used_mib` 2557, `free_mib` 5401 |
| Extender requests | `extender_requests_total{method="standard_filter"} 8` |
| Extender decisions | `reconcile_decisions_total` admit with reason `ok` = 1; reject with reason `measured_shortfall` = 7 |
| Telemetry ingest | `telemetry_ingest_total{result="ok"} 1` |
| `gpu-fit` (`1024` MiB) | Scheduled onto the node by `gpu-reconcile-scheduler`, container ran (`nvidia-smi -L; sleep 60`), status `Succeeded`, exit code 0 |
| `gpu-too-big` (`999999` MiB) | Pending and unbound; scheduler event reports `0/1 nodes are available: 1 measured_shortfall` |
| Optional admission smoke | `serve` ready; `POST /admit` returned `lease-1` state `active` with card `smoke-node/card-0` and 1024 MiB; `POST /complete` returned `lease-1` state `released` |

The raw sampled artifacts are not stored in this repository. The checked-in
sample files under `experiments/k3s-gpu-smoke/data/` are minimal sanitized
copies; their node/card names were normalized to `smoke-node` and
`smoke-node/card-0` and their SHA-256 values are pinned by
`test/provenance`. The observed values above are unchanged besides that
identifier normalization.

## Boundary

- Local single-node engineering smoke on WSL2, one GPU model and driver. It is
  not real-cluster validation, not multi-node, and not a production or
  throughput claim.
- Time-slicing is soft time sharing with no isolation, no memory enforcement,
  and no device-level admission authority. The same physical GPU is visible to
  multiple pods by design.
- No MIG, no vGPU, and no real OOM measurement; the GPU device-plugin path was
  exercised, but OOM behavior was not.
- No HA, leader election, failover, multi-node scheduling, or durable admission
  claim. The scheduler ran with leader election disabled as a second instance.
- The kube-scheduler image came from `registry.aliyuncs.com` at the recorded
  mirror digest, not the repository's `registry.k8s.io` digest; this is an
  environment deviation, not a supported registry change.
- The optional admission smoke is a standalone `serve` lifecycle check; it
  does not prove cluster-wide admission integration, safe multi-writer
  ownership, or device enforcement.
- Owner-gated items G-30, G-05, and G-16 remain owner-gated and are not
  advanced by this smoke. No claim is made for real-cluster hardware
  enforcement, MIG partitioning, or multi-host HA.

## Reproduce

```bash
bash experiments/k3s-gpu-smoke/run.sh
RUN_ADMISSION_SMOKE=0 bash experiments/k3s-gpu-smoke/run.sh
REQUIRE_K3S_GPU=1 bash experiments/k3s-gpu-smoke/run.sh
go test ./test/provenance
```

The runner assumes an existing single-node k3s node with NVIDIA runtime and
device-plugin time-slicing (preconditions are listed in the
[experiment README](../experiments/k3s-gpu-smoke/README.md)). It skips cleanly
with exit 0 when a prerequisite is absent; `REQUIRE_K3S_GPU=1` makes a skip
fail. A full pass prints `k3s-gpu-smoke: passed`. `go test ./test/provenance`
verifies the sanitized sample hashes/sidecars and the evidence pin.
