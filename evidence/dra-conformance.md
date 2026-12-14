# DRA driver kind conformance

## Claim

The DRA driver module (`plugins/dra-driver`) passes single-node kind conformance on Kubernetes 1.32: a real kubelet discovers the driver through plugin registration, the default scheduler allocates `ResourceClaim` objects against the driver's published `ResourceSlice`, the driver prepares devices through `NodePrepareResources`, and the container runtime injects the CDI devices into the pod. Two claims bind to distinct devices; a third claim stays unallocated because both devices are held.

## Setup

- kind cluster `gpu-reconcile-dra` from `deploy/dra/kind-config.yaml`: `kindest/node:v1.32.0`, the `DynamicResourceAllocation` feature gate on the API server, scheduler, controller manager, and kubelet, and containerd CDI spec dirs.
- Driver image `dra-driver:e2e`, built from `deploy/images/Dockerfile.dra-driver` (repo-root context, nested module) and loaded into kind. The image is built locally and never pushed.
- `deploy/dra/`: RBAC (ResourceSlice write, ResourceClaim read), `DeviceClass gpu-reconcile` selecting `device.driver == 'dra.gpu-reconcile.io'`, and the driver DaemonSet publishing two synthetic devices per node with 8 GiB each.
- `deploy/dra/workload.yaml`: three claims and three pods. Pods 1 and 2 print their `GPU_RECONCILE_FAKE_DEVICE` env var, read the injected device node at `/dev/<device>`, and sleep; pod 3 must never start.

The devices are synthetic: the node pre-creates stand-in character devices `/dev/gpu-reconcile-fake-<device>` (`mknod`, major 1 minor 3, the null device), and a prepared container gets one env var plus the stand-in device injected under the same path. This proves the scheduling and device plumbing with the same CDI injection mechanism real GPU drivers use, not GPU hardware.

## Baseline

Without a registered driver, the scheduler cannot allocate the claims: pods 1 and 2 stay Pending with `unsatisfiable` claims and nothing proves the CDI path. The tested run deploys the driver DaemonSet before the workload, so the only difference is the driver being present and registered.

## Result

`bash test/e2e/dra/run.sh` exits 0. The driver DaemonSet becomes ready, the driver publishes `ResourceSlice` `dra-gpu-reconcile-io-<node>` with devices `gpu-0` and `gpu-1` at pool generation 1, kubelet registers the plugin on the registration socket, and the two workload pods reach `Running` with distinct injected devices. The third claim receives no `status.allocation` and pod 3 stays Pending for the full 120-second window.

The run's own assertions cover each step: exactly two published devices, `DEVICE=gpu-0 ... MOUNT_OK` in pod 1 and `DEVICE=gpu-1 ... MOUNT_OK` in pod 2 (distinct devices, each `MOUNT_OK` meaning the pod read its injected `/dev/gpu-reconcile-fake-<device>` node), no allocation for the over-subscribed claim, and a driver-pod restart that keeps both claims bound (the state journal is replayed, the CDI spec files are rewritten, and the unchanged device set keeps generation 1). The passing run's log ends:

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

## Boundary

- Synthetic devices. No GPU hardware, no CUDA, no real memory accounting: the injected nodes are stand-in null devices and the env var is a label.
- Single node, single driver replica, single run. No multi-node pool collision and no pool refresh under a live claim.
- The driver keeps a file-backed journal of prepared claims and replays it on a driver-pod restart; a node restart clears the journal and the stand-in nodes, so kubelet re-prepares everything after that. There is no leader election and no reclaim controller.
- This is a fixture proving the DRA path, not a production driver. The card-level enforcement claim on real GPUs remains open; see [evidence/boundaries.md](boundaries.md).
- The kind run needs Docker, kind, kubectl, and network access to pull `kindest/node:v1.32.0`, `golang:1.27-bookworm`, `gcr.io/distroless/static-debian12:nonroot`, and `busybox:1.36`.

## Reproduce

```bash
export PATH="$(go env GOPATH)/bin:$PATH"   # kind must be on PATH
bash test/e2e/dra/run.sh
# Optional, for the unit and gRPC socket conformance:
(cd plugins/dra-driver && go test ./...)
```

The script builds the driver image, creates and deletes the kind cluster, deploys `deploy/dra/`, and prints `== DRA conformance passed ==` on success. `KEEP_CLUSTER=1` keeps the cluster for inspection; `SKIP_CLUSTER_CREATE=1` reuses an existing cluster created with `deploy/dra/kind-config.yaml`.
