# Multi-node and multi-zone active loop flow

Status: experimental flow defined by
[ADR 0032](../adr/0032-multinode-multizone-active-loop.md). The default
single-card and single-node paths are unchanged. This page describes one
cluster with multiple nodes, one live lease per card, and exact DRA binding.

## Components and boundaries

| Component | Responsibility | Boundary |
|---|---|---|
| Collector | Writes `<mountPath>/<node-name>.json` atomically for its node | One writer per node snapshot file; shared volume must be visible on every node |
| Admission | Loads `*.json` telemetry directory, filters by optional zone, selects one card and device under its writer lock, and owns the journal | Single lease authority and single writer; no HA |
| Gate controller | Enrolls Pods through the webhook, calls selection without a fixed node when configured, creates the exact claim, binds and activates the lease, and removes the gate | One controller process; claim targets come from the admitted lease |
| Scheduler and DRA | Schedules the Pod against the exact claim and prepares the selected device on the chosen node | Kubernetes DRA and the external driver; the chart does not bundle a driver |
| Observer | Loads the same telemetry directory and submits evidence after Pod-gone and per-card release | Evidence is card-baseline scoped; per-allocation release remains separate |
| Extender | Filters Pods with the merged card inventory and live-lease overlay | Optional strict path; exact claim still pins node and device |

## Sequence

```text
Collectors (node-a, node-b) --> shared telemetry directory (one file per node)
                                      |
Admission <--- directory + device map + node zones + single-writer journal
    ^
    | select (zone?) + bind + activate
Gate controller --> create exact ResourceClaim --> remove scheduling gate
    |
    v
kube-scheduler allocates the exact device on the selected node
    |
    v
kubelet + DRA driver prepare the device; Pod runs
    |
    v
Pod gone + fresh release sample for the lease card --> Observer evidence --> terminal lease
```

Selection runs under the admission writer lock. The live lease overlay
removes occupied cards before placement. The response carries node, card, and
device identity; the ResourceClaim selector pins all three so a scheduler
decision cannot drift to another node or device.

## Failure paths

| Failure | Pod | Lease | Capacity |
|---|---|---|---|
| Zone requested without a configured catalog | Remains gated | None | No card committed |
| Zone has no free card | Remains gated and retries | None for this Pod | Other zones remain selectable |
| Node telemetry missing or stale | Candidate cards are unavailable | Existing leases stay live | Capacity does not move until fresh data and terminal evidence |
| Gate controller configured with a fixed node and admission selects another | Reconciliation error; gate stays | Lease on the other node is not adopted | Not reused silently |
| Claim create, bind, or activation fails | Gate stays | Pending cleanup or bound retry follows the multi-card path | No device prepare until gate removal |
| Pod deleted or missing | Pod absent | Observer requires ordered Pod-gone and release evidence | Returned once on terminal transition |
| Node or collector stops publishing | Selection skips the node's cards after staleness | Active leases remain committed | Capacity is not reassigned without evidence |

## Configuration summary

The chart expects:

- `activeLoop.multiCard.enabled=true` and an existing device-map ConfigMap.
- `activeLoop.multiNode.enabled=true` with `activeLoop.node` empty for
  multi-node selection.
- A telemetry volume visible on all nodes. The collector writes
  `<mountPath>/<node-name>.json`; admission and the extender read the
  directory; the observer reads the directory for release evidence.
- `activeLoop.multiNode.nodeZones` when Pods use
  `topology.kubernetes.io/zone` node selectors.

## Verification

Local synthetic verification:

```bash
go test ./pkg/telemetry ./pkg/admission ./internal/cli
(cd plugins/kube-scheduler && go test ./cmd/lease-gate-controller ./cmd/lease-controller)
bash hack/verify-chart.sh
bash test/e2e/multinode/run.sh
```

The kind script uses two nodes, two synthetic cards per node, a fake workload
image, synthetic telemetry snapshots, and the production admission, gate, and
observer binaries. It records `claim_grade=false`. It does not prove real
GPU, real NVIDIA DRA, multi-zone failure behavior, or cluster-wide HA.
