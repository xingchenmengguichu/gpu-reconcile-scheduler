# k3s single-node real-GPU smoke

> Status: recorded 2026-12-18; historical local single-node engineering smoke.
>
> This experiment records one executed smoke on an existing k3s node with one
> real NVIDIA GPU. It is not a real-cluster, MIG, real-OOM, multi-node, or HA
> experiment. Sample data beside the runner is sanitized and pinned with
> `artifactmeta/v1` sidecars.
>
> The checked-in `data/` files and the 2026-12-18 result below predate the
> active admission migration and remain historical. The current runner uses
> the active named-caller path described under
> [Active admission smoke](#active-admission-smoke).

## Question

On one real-GPU k3s node whose NVIDIA device plugin is configured for
time-slicing, does the shipped path work end to end for a single physical card:
four concurrent GPU pods see the same GPU, `telemetry collect` pushes a real
`nvidia-smi` CSV through the admin endpoint, the standard kube-scheduler
extender admits a 1024 MiB annotated pod and rejects a 999999 MiB pod with
`measured_shortfall`, and the optional standalone admission lifecycle reports
`lease-1` active then released?

## Platform observed

| Item | Observed value |
|---|---|
| Cluster | single-node k3s `v1.35.0+k3s1` on WSL2 |
| Node OS / kernel | Ubuntu 24.04 LTS; `6.6.87.2-microsoft-standard-WSL2`; `containerd://2.1.5-k3s1` |
| GPU | NVIDIA GeForce RTX 4060 Laptop GPU, 8188 MiB total |
| NVIDIA driver | 566.24 |
| Device plugin | `v0.17.4`, digest `sha256:3c54348fe5a57e5700e7d8068e7531d2ef2d5f3ccb70c8f6bac0953432527abd`; time-slicing replicas 4 |
| Node allocatable | `nvidia.com/gpu: 4` |
| kube-scheduler image | `registry.aliyuncs.com/google_containers/kube-scheduler:v1.35.8`, resolved digest `sha256:773b2b5775a7f13c6dd9b681ba798d8918e2bd6489b0d69f4c0a74f04bf451dc` |
| Extender image | local `localhost/gpu-reconcile-scheduler:k3s-smoke`, digest `sha256:83eea705478cc692f97c9ccf55784739bf4c2ece740301c935f93a2d2e5049f4` |
| CUDA pod image | `nvcr.io/nvidia/cuda@sha256:80d4d9ac041242f6ae5d05f9be262b3374e0e0b8bb5a49c6c3e94e192cde4a44` |

The kube-scheduler image is a deviation from the repository's
`registry.k8s.io/kube-scheduler:v1.35.8` pin: the recorded run pulled the same
v1.35.8 tag from the `registry.aliyuncs.com` mirror and resolved to the digest
above. The runner defaults to that recorded mirror digest and accepts
`SCHEDULER_IMAGE` for the canonical image.

## Preconditions

The runner checks these before changing the cluster and skips with a notice
(exit 0) when one is absent unless `REQUIRE_K3S_GPU=1`:

- An existing, reachable single-node k3s cluster (`kubeletVersion` contains
  `+k3s`) with a `Ready` node.
- NVIDIA container runtime and driver visible to GPU containers on that node.
- NVIDIA device plugin v0.17.4 or compatible, configured for time-slicing with
  4 replicas for all devices, so the node advertises `nvidia.com/gpu` and its
  allocatable value is at least 4.
- No other workload holding the four GPU replicas for the duration of the run.
- `nvidia-smi --query-gpu=index,memory.total,memory.used,memory.free --format=csv,noheader,nounits`
  works on the host, or `GPU_CSV_FILE` points at a CSV in that format.
- `kubectl` points at that k3s cluster. The script creates the `scheduler`
  service account, two cluster-scoped RBAC objects, and namespaced workloads;
  use only a disposable local k3s node.
- Either Docker and the `k3s` CLI are available to build/import
  `EXTENDER_IMAGE`, or the image is already loaded into the k3s containerd
  image store and `SKIP_EXTENDER_BUILD=1` is set. The CUDA and scheduler images
  must be pullable or preloaded.
- Standard tools `kubectl`, `curl`, `base64`, and `od`.

The runner creates fresh random admin, admission owner, and admission observer
tokens per run, stores only temporary files under `mktemp -d`, and deletes the
named resources it created unless `KEEP_RESOURCES=1`. It never writes raw GPU
UUIDs, pod IPs, node addresses, or kubeconfig material into repository files.

## Manifests

| File | Purpose |
|---|---|
| `manifests/extender.yaml` | Extender Deployment and Service with admin port 9091 and writable telemetry directory |
| `manifests/scheduler-config.yaml` | `KubeSchedulerConfiguration` for `gpu-reconcile-scheduler`; extender URL uses the Service DNS name |
| `manifests/scheduler.yaml` | Secondary kube-scheduler ServiceAccount, RBAC, and Deployment |
| `manifests/collector-job.yaml` | One-shot `telemetry collect` Job pushing one card to the extender |
| `manifests/timeslicing-pods.yaml` | Four concurrent GPU pods (`ts-gpu-0` through `ts-gpu-3`) |
| `manifests/scheduling-pods.yaml` | `gpu-fit` (annotation `gpu-reconcile/memory-mib: "1024"`) and `gpu-too-big` (`"999999"`) |
| `manifests/admission.yaml` | Optional standalone `serve` Deployment and Service for the admission lifecycle segment |

The runner applies the timeslice pods first, waits for all four to run
concurrently, records their GPU identity, deletes them, then pushes telemetry
and applies the scheduling pods so the four replicas are free for `gpu-fit`.

## Active admission smoke

The optional admission segment runs the active `serve` contract:

- `manifests/admission.yaml` sets `-max-age=10m` and
  `-auth-config=/etc/admission-auth/callers.json` and mounts the
  `admission-auth` Secret read-only.
- The runner writes `callers.json` with fresh per-run random tokens for a
  non-observer `owner` and an `observer` with `"evidence_observer": true`,
  creates the Secret, and deletes it on cleanup.
- Before creating the telemetry ConfigMap, the runner rewrites both
  `sampled_at_millis` fields in the snapshot to the current time so the
  positive max-age passes.
- `POST /admit` sends the owner Bearer token and a non-empty `pod_uid`.
- An owner self-attested `POST /complete` with complete terminal evidence must
  return HTTP 403. The observer then sends matching complete evidence
  (`lease_id`, `pod_uid`, `card_id`, `node`, `observed_at_millis`, `pod_gone`,
  `device_released`) with the observer Bearer token and releases `lease-1`.

The extender manifest also uses `-max-age=10m`; the collector pushes a fresh
snapshot during the run. The checked-in `data/admission-admit-summary.json` and
`data/admission-complete-summary.json` files record the earlier
compatibility-path run; they predate this active caller migration and remain
historical.

## Sample data

The checked-in files are minimal sanitized samples of the recorded run. Node
and card identifiers are normalized to `smoke-node` and `smoke-node/card-0`;
raw hostnames, addresses, and GPU UUIDs are omitted. Raw log files are not
stored in the repository. Each sample has a strict `artifactmeta/v1` sidecar
`<artifact>.meta.json` recording the SHA-256, source commit, working-tree
state, generation time, command, runner, and host Go/OS/architecture/CPU.

| File | Sanitized content | SHA-256 |
|---|---|---|
| `data/gpu.csv` | `0, 8188, 2557, 5401` | `0f626ecc26ae6b914d0787dbf9ef76fb2e0f18c7d4c303d3bc4d37a69495d1b3` |
| `data/snapshot.json` | Collector output: `smoke-node/card-0`, form `timeslice`, `slice_count` 4, `used_slices` 0, memory 8188 MiB, used 2557 MiB, free 5401 MiB | `c0bdeb02bb99642fdac15987a33166625cf65e62ab1b4cfc34bd1ddfa574662a` |
| `data/metrics-summary.txt` | `extender_requests_total{method="standard_filter"} 8`; admit/reason=`ok` 1; reject/reason=`measured_shortfall` 7; `telemetry_ingest_total{result="ok"} 1` | `a06874c1a23e79496ea31be9746345be818884bf12bb62a1c54a54d2730676f6` |
| `data/admission-admit-summary.json` | `lease-1` active on `smoke-node/card-0`, 1024 MiB | `ff0f3e3d5cbe501b6f6dcc8a2f5500c9e157ef0ada8388860cdb63930e97915c` |
| `data/admission-complete-summary.json` | `lease-1` released on `smoke-node/card-0`, 1024 MiB | `725265441c07e95b0fbfa65ac7d6f4edbd0755422cdf6adc3b9f621e66e2da77` |

## Result

- Four GPU pods (`ts-gpu-0` through `ts-gpu-3`) ran concurrently; each
  `nvidia-smi -L` printed the same physical GPU.
- The real CSV `0, 8188, 2557, 5401` pushed through the collector produced one
  card with form `timeslice`, `slice_count` 4, free 5401 MiB, used 2557 MiB,
  and memory 8188 MiB.
- Extender metrics recorded
  `extender_requests_total{method="standard_filter"} 8`,
  `reconcile_decisions_total` admit with reason `ok` = 1, and reject with reason
  `measured_shortfall` = 7.
- `gpu-fit` (1024 MiB annotation) was scheduled onto the node and ran;
  `gpu-too-big` (999999) stayed Pending/unbound with
  `0/1 nodes are available: 1 measured_shortfall`.
- Historical 2026-12-18 optional admission smoke (pre-migration): `serve`
  became ready; `POST /admit` returned `lease-1` active (`card_id`
  `smoke-node/card-0`, 1024 MiB); `POST /complete` returned `lease-1` released.

See [the evidence page](../../evidence/k3s-gpu-smoke.md) for the full result
and boundary statements.

## Boundary

This is a local single-node engineering smoke on WSL2. Time-slicing is soft
sharing with no isolation and no GPU memory enforcement. No MIG or vGPU was
used. No real OOM was measured. No multi-node, HA, leader-election, production
soak, throughput, or real-cluster validation is claimed. The optional
admission lifecycle is a standalone check, not proof of cluster-wide admission
integration or device enforcement. Owner-gated items G-30, G-05, and G-16
remain owner-gated and are not advanced by this smoke.

## Reproduce

```bash
bash experiments/k3s-gpu-smoke/run.sh
REQUIRE_K3S_GPU=1 bash experiments/k3s-gpu-smoke/run.sh
RUN_ADMISSION_SMOKE=0 bash experiments/k3s-gpu-smoke/run.sh
go test ./test/provenance
```

The script prints a skip notice and exits 0 when its prerequisites are absent;
`REQUIRE_K3S_GPU=1` turns a skip into a failure. A full pass ends with
`k3s-gpu-smoke: passed`. `go test ./test/provenance` checks the sanitized sample
bytes, their SHA-256 sidecars, the evidence page pins, and the repository docs
index/navigation.
