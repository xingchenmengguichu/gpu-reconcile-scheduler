# Active single-node closed-loop kind e2e

This directory holds the single-node kind smoke for the opt-in closed loop in
[ADR 0027](../../../docs/adr/0027-active-single-node-closed-loop.md) and
[ADR 0028](../../../docs/adr/0028-closed-loop-evidence-and-recovery.md). One
namespace runs the active admission service, the lease-aware standard extender,
a second kube-scheduler using `schedulerName: gpu-reconcile-scheduler`, the
`lease-gate-controller`, and the observer role of `lease-controller`. The
evidence-class boundary is in
[docs/scope.md](../../../docs/scope.md#evidence-boundary).

## Scope and evidence boundary

The run uses synthetic telemetry snapshots and a synthetic device-release
snapshot. It validates the component wiring, credentials, scheduling gate,
lease lifecycle, and capacity return on one kind node with no GPU hardware.

This is synthetic functional evidence only. It is not claim-grade
out-of-memory or GPU evidence, does not exercise real device release, and does
not replace the native Linux single-GPU experiment. Kind nodes do not expose
`nvidia.com/gpu`; the scheduler configuration keeps the existing
`ignoredByScheduler: true` entries for `nvidia.com/gpu` and `nvidia.com/gpumem`
so a Pod can bind and the lease loop can be exercised.

The bound Pod requests the whole synthetic card memory (24576 MiB) on a card
configured with 8 slices and 24576 MiB. That makes the capacity assertion
meaningful: while the active lease is still held, a second Pod cannot be
admitted; after the terminal transition, a smaller Pod can use the returned
capacity.

## Prerequisites

- Docker daemon
- kind, kubectl, curl, python3, base64
- The images are built locally from `deploy/images/Dockerfile.extender`,
  `deploy/images/Dockerfile.lease-controller`, and the new
  `deploy/images/Dockerfile.lease-gate-controller`. Nothing is pushed.

The admission service and the lease-aware extender both use the extender image;
the admission Deployment overrides the entrypoint to run `serve`.

## Environment variables

| Variable | Default | Purpose |
|---|---|---|
| `CLUSTER_NAME` | `gpu-reconcile-active-loop-<pid>` | kind cluster name |
| `NAMESPACE` | `gpu-reconcile-active-loop` | disposable test namespace |
| `EXTENDER_IMAGE` | `gpu-reconcile-scheduler:e2e` | extender and admission image tag |
| `LEASE_CONTROLLER_IMAGE` | `gpu-reconcile-scheduler:lease-controller-e2e` | observer image tag |
| `LEASE_GATE_CONTROLLER_IMAGE` | `gpu-reconcile-scheduler:lease-gate-controller-e2e` | gate-controller image tag |
| `SCHEDULER_IMAGE` | pinned `kube-scheduler:v1.35.8` digest | second kube-scheduler image |
| `NODE_IMAGE` | pinned `kindest/node:v1.35.8` digest | kind node image |
| `WORKLOAD_IMAGE` | pinned `pause:3.9` digest | synthetic GPU Pod image |
| `SKIP_CLUSTER_CREATE` | `0` | reuse an existing `CLUSTER_NAME` cluster |
| `KEEP_CLUSTER` | `0` | keep the kind cluster after the run |
| `KEEP_RESOURCES` | `0` | keep the namespace (and, for a script-created cluster, the cluster) for debugging |

`KUBECONFIG` is always redirected to a private temporary file. The script
never acts on the operator's default context and exports the kind cluster
kubeconfig explicitly. Port-forwards are killed on exit.

## Run

```sh
bash test/e2e/active-loop/run.sh
```

With an existing cluster:

```sh
CLUSTER_NAME=my-kind NAMESPACE=active-loop SKIP_CLUSTER_CREATE=1 \
  bash test/e2e/active-loop/run.sh
```

The optional workflow `.github/workflows/active-loop-e2e.yml` creates a kind
cluster and runs this script with `SKIP_CLUSTER_CREATE=1`.

## What the script checks

1. **Closed-loop bind.** A GPU Pod carrying the
   `gpu-reconcile/lease-bound` scheduling gate is watched by the gate
   controller. The controller reserves a pending lease, binds the real Pod UID,
   activates it, writes `gpu-reconcile/lease-id`, `gpu-reconcile/lease-card-id`,
   and `gpu-reconcile/lease-node`, and removes the gate. The scheduler then
   binds the Pod on the single node. The script verifies the active lease and
   matching Pod UID through owner `/status` and reader `/live-leases`.
2. **Strict lease rejection.** A direct extender `/extender/filter` request for
   a GPU Pod with no matching live lease returns `lease_missing` and no node.
   A real GPU Pod without a gate or lease stays `Pending` and unbound.
3. **Terminal evidence gate.** The bound Pod is deleted while the observer
   device-release snapshot still reports 4096 MiB used. The observer records a
   blocked terminal action (`device_release_unconfirmed`), the lease remains
   active, and a second gated Pod cannot acquire capacity or a lease. After the
   observer snapshot is patched to zero used memory, the observer submits
   complete terminal evidence through its dedicated credential; the lease
   reaches a terminal state (missing-Pod observer transitions use `/abort`, so
   the terminal state is `failed`) and capacity is returned once.
4. **Capacity reuse.** A new gated GPU Pod is scheduled, annotated, and bound
   with a new active lease, proving the terminal lease no longer blocks
   capacity.

The script prints a final line stating that the run is synthetic functional
evidence and not claim-grade OOM or GPU evidence.

## Cleanup

Unless `KEEP_RESOURCES=1`, the script deletes its test namespace on exit.
Unless `KEEP_CLUSTER=1` or `KEEP_RESOURCES=1`, a cluster created by the
script is deleted on exit.
With `SKIP_CLUSTER_CREATE=1` the script only exports the existing cluster
kubeconfig and never deletes that cluster. On failure the script dumps Pods,
events, deployment logs, the observer ConfigMap, and port-forward logs before
cleanup and exits non-zero.
