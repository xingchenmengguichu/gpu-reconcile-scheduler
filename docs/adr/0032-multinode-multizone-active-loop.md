# 0032: Multi-node and multi-zone active loop within one cluster

- Status: Accepted
- Date: 2026-12-31

## Context

ADR 0031 defines an opt-in, default-off multi-card path on one node with one
card per Pod, one live lease per card, and exact DRA binding. The next step is
one Kubernetes cluster with multiple nodes and availability zones. The active
single-node loop and its evidence boundary are unchanged.

A multi-node loop adds three missing pieces:

- Telemetry from each node must reach one admission authority. A single shared
  snapshot file describes one node's cards; it cannot hold cards from multiple
  nodes without a merge step.
- Selection must choose cards on any eligible node and, when a Pod requests a
  zone, restrict candidates to nodes in that zone. The DRA claim must bind the
  chosen node, card, and device.
- The gate controller and observer must not assume a fixed node. A Pod-gone
  release needs a fresh sample for the lease card's node.

## Scope

The opt-in, default-off capability in this decision covers:

- one Kubernetes cluster with multiple nodes;
- whole cards, one card per Pod, one live lease per card;
- one admission service that remains the single lease authority and single
  writer for the journal;
- one shared telemetry directory with one snapshot file per node;
- optional node-to-zone mapping for zone-constrained selection;
- a multi-card gate controller that selects across nodes without a fixed
  `-node` scope;
- an observer that loads per-node release snapshots from the same directory;
- exact DRA claims that pin node, device, and canonical card identity;
- synthetic kind verification on two nodes.

Non-goals for this decision:

- multiple lease authorities, leader election, or high availability;
- cross-cluster or regional scheduling, quota transfer, or federation;
- N cards per Pod;
- time slicing or MIG;
- real multi-node GPU hardware, real NVIDIA DRA, or claim-grade evidence;
- changing the default single-card or single-node behavior.

## Decision

### Telemetry directory merge

In multi-node mode each collector writes `<mountPath>/<node-name>.json` to a
shared volume visible on every node. Admission and the extender receive
`-telemetry-dir` and load every `*.json` file in sorted order. The observer
receives `-device-release-snapshot-dir` and merges the same files for release
evidence.

Each file is validated independently. A stale node marks only its own cards
stale. Duplicate card IDs across files and card identity conflicts fail closed.
Cards retain node-qualified canonical IDs `<node>/card-<index>` or the IDs
declared in the device mapping. A collector or node that stops publishing
makes its cards unavailable after the configured maximum age; the gate and
activation checks keep applying per card.

The shared volume must be a read-write-many volume or a host directory visible
to every node. The chart never creates shared storage. The admission journal
stays single-writer and single-node; moving it to shared storage is a separate
decision.

### Zone-constrained selection

Admission accepts an optional strict node-to-zone JSON catalog through
`-node-zones-file`:

```json
{"zones":{"node-a":"zone-a","node-b":"zone-b"}}
```

The `/reserve-selection` request carries an optional `zone` field. When it is
present, only cards whose node maps to that zone are candidates. A request with
a zone but no configured catalog fails with 400; a zone with no candidate card
fails with 409. An empty zone keeps all feasible cards eligible. Selection
still happens under the admission writer lock with the live-lease overlay,
gate, feasibility, and exact device checks.

The gate controller passes the Pod's `topology.kubernetes.io/zone`
`nodeSelector` value as the selection `zone`. The admitted lease records the
selected node, card, and device, and the generated ResourceClaim selector pins
that node, device, and card. Kubernetes node selectors keep the Pod on a node
in the requested zone, while the claim keeps it on the selected device.

### Multi-node gate controller

When multi-card mode runs without `-node`, the gate controller resolves no
fixed node. It selects a lease through admission, accepts the lease's node,
and uses that node for the exact claim, annotations, and gate-removal
checks. An explicitly configured `-node` still narrows selection and rejects a
lease on another node.

Annotated retries use the annotated node, or require it to match the
configured node when present. Unscheduled-timeout handling uses the lease's
node and refuses a lease whose node disagrees with a configured fixed node.

### Observer over a directory

The observer's release source accepts exactly one of a single snapshot path or
a snapshot directory. In directory mode every fresh snapshot file contributes
cards; missing, stale, or future samples remain unreleased. Release evidence
still requires the bound Pod UID gone, a fresh sample ordered after Pod-gone,
and the card's measured occupancy at or below its baseline. Terminal state is
recorded only through the admission evidence endpoint.

### Verification

Unit tests cover directory merge, duplicate rejection, zone filtering,
catalog validation, observer directory loading, multi-node selection and
fixed-node rejection. The two-node kind script
[`test/e2e/multinode/run.sh`](../../test/e2e/multinode/run.sh) runs the
production admission service, gate controller, synthetic DRA driver, and
observer. It checks zone placement, distinct card assignment, zone saturation
while another zone is free, an unzoned Pod using the remaining card, and
capacity return after evidence-gated terminal release.

The run is synthetic functional wiring with `claim_grade=false`. It does not
validate real GPU hardware, real NVIDIA DRA, cross-node networking, or zone
failure.

## Consequences

- Default single-card and single-node renders and tests are unchanged.
- Multi-card chart renders now require
  `activeLoop.multiCard.deviceMapExistingConfigMap`; the chart mounts the
  mapping and passes `-device-map` to admission. A multi-card render without a
  device map fails closed.
- Multi-node mode is default off. It requires multi-card mode, an empty
  `activeLoop.node`, a shared telemetry volume, and an existing device map.
- Failure modes keep explicit outcomes: a missing zone catalog rejects
  zone-constrained selection; a saturated zone leaves the Pod gated; a node
  with stale telemetry contributes no feasible cards; released capacity returns
  only after terminal evidence.
- Multi-cluster accounting, regional quotas, PD role groups, and the remaining
  active panel operations are separate decisions.
