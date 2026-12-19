# DRA driver kind conformance

## Claim

The DRA driver module (`plugins/dra-driver`) targets Kubernetes 1.35 with the GA `resource.k8s.io/v1` and `dra.v1` APIs, and the kind fixtures are pinned to `kindest/node:v1.35.8` (digest pinned). The path is conformance-tested on one node and on two: a real kubelet discovers the driver through plugin registration, the default scheduler allocates `ResourceClaim` objects against the driver's published `ResourceSlice`, the driver prepares devices through `NodePrepareResources`, and the container runtime injects the CDI devices into the pod. On one node, two claims bind to distinct devices and a third claim stays unallocated because both devices are held; a driver-pod restart keeps both claims bound. On two nodes, each node publishes its own node-named pool and the workload spans both. The Kubernetes 1.35 fixture passed the strengthened `dra-e2e` single-node and multi-node workflows in CI on 2026-12-17 (`over-subscribed claim correctly unallocated`, `driver restart recovered both claims`, `== DRA conformance passed ==`, `published devices: 4 across 2 pools`, all three workload pods Running with device/mount logs, `nodes hosting workloads: 2`, `== multi-node DRA conformance passed ==`). An earlier multi-node result counted driver pods as workload pods and did not verify the third pod; after fixing the workload's control-plane toleration and per-pod check, the multi-node run now actually asserts three workload pods across both nodes. The log excerpt below was recorded on the previous Kubernetes 1.32 fixture.

> Evidence upkeep note (2026-12-19): the 1.35 CI claim above comes from the
> strengthened `dra-e2e` workflows; the excerpt immediately below is the
> previous Kubernetes 1.32 fixture excerpt, kept only as a labeled historical
> sample. A 2026-12-19 GitHub-hosted CI run captured full 1.35 transcripts as
> workflow artifacts, and the [1.35 CI transcript excerpt](#135-ci-transcript-excerpt-2026-12-19)
> below records verified lines and artifact hashes from that run. Durable
> raw-log storage remains open under G-101 (see
> [ADR 0005](../docs/adr/0005-local-gap-scope.md), Accepted).

## Setup

- kind cluster from `deploy/dra/kind-config.yaml`: kind v0.33.0 with `kindest/node:v1.35.8` (digest pinned), Kubernetes 1.35 GA DRA defaults (`DynamicResourceAllocation` locked on, `resource.k8s.io/v1` served by default), and containerd's CDI support. The default cluster name carries the script PID so concurrent runs cannot collide, and every `kubectl` call runs against a throwaway kubeconfig.
- Driver image `dra-driver:e2e`, built from `deploy/images/Dockerfile.dra-driver` (repo-root context, nested module) and loaded into kind. The image is built locally and never pushed.
- `deploy/dra/`: RBAC (ResourceSlice write, ResourceClaim read), `DeviceClass gpu-reconcile` selecting `device.driver == 'dra.gpu-reconcile.io'`, and the driver DaemonSet publishing two synthetic devices per node with 8 GiB each. A narrow root initContainer with only `CAP_CHOWN` prepares the plugin-registry and CDI host directories for UID 65532 before the non-root driver starts.
- `deploy/dra/workload.yaml`: three claims and three pods. All three pods print their `GPU_RECONCILE_FAKE_DEVICE` env var, read the injected device node at `/dev/gpu-reconcile-fake-<device>`, and sleep. On the single-node cluster (two devices) pod 3 has no device and stays Pending; on the two-node cluster the pods tolerate the control-plane taint so all three run and span both nodes.
- `deploy/dra/kind-config-multi.yaml`: the same stack plus a worker node for the two-node run; Kubernetes 1.35 DRA needs no per-component feature-gate patch.

The devices are synthetic: the node pre-creates stand-in character devices `/dev/gpu-reconcile-fake-<device>` (`mknod`, major 1 minor 3, the null device), and a prepared container gets one env var plus the stand-in device injected under the same path. This proves the scheduling and device plumbing with the same CDI injection mechanism real GPU drivers use, not GPU hardware.

## Baseline

Without a registered driver, the scheduler cannot allocate the claims: pods 1 and 2 stay Pending with `unsatisfiable` claims and nothing proves the CDI path. The tested runs deploy the driver DaemonSet before the workload, so the only difference is the driver being present and registered.

## Result

`bash test/e2e/dra/run.sh` exits 0. The driver DaemonSet becomes ready, the driver publishes `ResourceSlice` `dra-gpu-reconcile-io-<node>` with devices `gpu-0` and `gpu-1` at pool generation 1, kubelet registers the plugin on the registration socket, and the two workload pods reach `Running` with distinct injected devices. The third claim receives no `status.allocation` and pod 3 stays Pending for the full 120-second window. The driver pod restart replays the persisted journal and keeps both claims bound.

The run's own assertions cover each step: exactly two published devices, `DEVICE=gpu-0 ... MOUNT_OK` in pod 1 and `DEVICE=gpu-1 ... MOUNT_OK` in pod 2 (distinct devices, each `MOUNT_OK` meaning the pod read its injected `/dev/gpu-reconcile-fake-<device>` node), no allocation for the over-subscribed claim, and a driver-pod restart that keeps both claims bound (the state journal is replayed, the CDI spec files are rewritten, and the unchanged device set keeps generation 1). The previous Kubernetes 1.32 fixture's passing run ended with this historical excerpt (not the 1.35 run):

```text
pod1: DEVICE=gpu-0 CLAIM=1e11da31-7d98-437e-a580-4b3d9a5dff0d MOUNT_OK
pod2: DEVICE=gpu-1 CLAIM=1071d1d0-5758-4aad-96b3-b897e3fa6bc7 MOUNT_OK
over-subscribed claim correctly unallocated (pod phase: Pending)
== restarting the driver pod ==
pod "dra-driver-c8cds" deleted from dra-driver namespace
daemon set "dra-driver" successfully rolled out
driver restart recovered both claims (pods Running, CDI specs rewritten, generation 1)
== DRA conformance passed ==
```

The claim UIDs are per-run kube object UIDs and differ between runs.

The multi-node script (`test/e2e/dra/run-multi.sh`) runs the same stack on a two-node cluster (`deploy/dra/kind-config-multi.yaml`) and exits 0 with:

```text
gpu-reconcile-dra-multi-992201-control-plane gpu-reconcile-dra-multi-992201-control-plane
gpu-reconcile-dra-multi-992201-worker gpu-reconcile-dra-multi-992201-worker
published devices: 4 across 2 pools
nodes hosting workloads: 2
== multi-node DRA conformance passed ==
```

Each node publishes one ResourceSlice whose pool name equals its node name (so pools cannot collide), and the three-pod workload spans both nodes. The script selects only pods labelled `app=dra-conformance`, requires all three Running, asserts `DEVICE=gpu-...` and `MOUNT_OK` in each pod's log, and derives node spread only from those pods, so driver DaemonSet pods can no longer make the assertions pass vacuously.

### 1.35 CI transcript excerpt (2026-12-19)

GitHub-hosted workflow run
[50430233983](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/runs/50430233983)
(CI merge-ref commit `cce75c1c89bbc7073624b672ac0bc1617f7a72bc`, PR #253 head
`ade7e63857269cd737c75049ad0f91becccb9f14`) ran the 1.35 single-node and
multi-node `dra-e2e` jobs. The workflow uploaded `kind-dra-transcript`
(transcript SHA-256
`d870c457599c5851639ece6ccfb37885c59abc0208f331c82adc2373f4449fcd`) and
`kind-dra-multi-transcript` (transcript SHA-256
`e2c0b57d06137f4507ae1c1827ddc718fa2833df39424a8bba4437d5765e48cf`);
artifacts have 14-day retention. Verified excerpt lines:

```text
published devices: gpu-0 gpu-1
pod1: DEVICE=gpu-0 CLAIM=893b5291-6668-4275-a106-5aa3c8d8deee MOUNT_OK
pod2: DEVICE=gpu-1 CLAIM=feb3a97a-2718-4b20-a784-08d5669d9593 MOUNT_OK
over-subscribed claim correctly unallocated (pod phase: Pending)
driver restart reconstructed both CDI specs from state; old pods stayed Running at generation 1
driver refused device-set change and kubelet removed the stale ResourceSlice; state and CDI specs remain authoritative
driver recovered original claims after restoring device-count=2
== DRA conformance passed ==
```

Multi-node excerpt:

```text
gpu-reconcile-dra-multi-control-plane gpu-reconcile-dra-multi-control-plane
gpu-reconcile-dra-multi-worker gpu-reconcile-dra-multi-worker
published devices: 4 across 2 pools
nodes hosting workloads: 2
== multi-node DRA conformance passed ==
```

The 1.35 single-node run also exercises the driver restart, stale-slice
device-set refusal, and recovery after restoring the device count; the
multi-node run asserts node-named pools and all three workload pods across two
nodes. Both jobs succeeded after uploading the transcripts; the artifact hash
and excerpt provenance above are from the downloaded artifact files.

## Boundary

- Synthetic devices. No GPU hardware, no CUDA, no real memory accounting: the injected nodes are stand-in null devices and the env var is a label.
- Two nodes is the largest run. No larger-cluster pool collision testing and no pool refresh under a live claim.
- The driver keeps a file-backed journal of prepared claims and replays it on a driver-pod restart; a node restart clears the journal and the stand-in nodes, so kubelet re-prepares everything after that. There is no leader election and no reclaim controller.
- This is a fixture proving the DRA path, not a production driver. The card-level enforcement claim on real GPUs remains open; see [evidence/boundaries.md](boundaries.md).
- The kind runs need Docker, kind v0.33.0, kubectl, and network access to pull `kindest/node:v1.35.8`, `golang:1.27-bookworm`, `gcr.io/distroless/static-debian12:nonroot`, and `busybox:1.36`.

## Reproduce

```bash
export PATH="$(go env GOPATH)/bin:$PATH"   # kind must be on PATH
bash test/e2e/dra/run.sh                   # single node, includes the restart segment
bash test/e2e/dra/run-multi.sh             # two nodes
# Optional, for the unit and gRPC socket conformance:
(cd plugins/dra-driver && go test ./...)
```

The scripts build the images, create and delete their kind clusters, deploy `deploy/dra/`, and print `== DRA conformance passed ==` / `== multi-node DRA conformance passed ==` on success. `KEEP_CLUSTER=1` keeps a cluster for inspection; `SKIP_CLUSTER_CREATE=1` reuses an existing cluster created with the matching config file.
