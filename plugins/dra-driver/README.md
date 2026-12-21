# DRA driver (conformance fixture)

A kubelet Dynamic Resource Allocation driver built on the repository's
allocation core (`pkg/dra`, see [the DRA core design](../../docs/architecture/dra-core.md)).
This plugin is a **nested Go
module**: it carries the Kubernetes dependencies (`k8s.io/api`,
`k8s.io/apimachinery`, `k8s.io/client-go`, `k8s.io/kubelet`,
`google.golang.org/grpc`) so the root module stays dependency-free.

## What it does

1. **Registers with kubelet**: one unix socket in the kubelet plugin
   directory serves both `pluginregistration.Registration` and
   `dra.v1.DRAPlugin`; `PluginInfo.Endpoint` is empty, which upstream
   kubelet resolves by reusing the registration socket.
2. **Publishes a ResourceSlice** per node (`resource.k8s.io/v1`): pool
   name = node name, one slice per pool. The allocation core owns the pool
   generation; the publisher adopts the stored slice generation or replaces
   the pool at a newer generation when the device set changes. While any
   prepared claim is recorded, the publisher refuses a device-set change or
   generation bump instead of dropping old-generation state, so a pre-restart
   container's device cannot be freed or reused. If kubelet removes the slice
   while the plugin is deregistered, the publisher rebuilds it at the common
   generation recorded by the prepared claims when the desired device set
   still contains every recorded device; mixed generations or missing devices
   fail closed. For mapped publishers this missing-slice rebuild is refused
   while any prepared claim is recorded, because persisted state does not
   carry mapped card identity and a changed mapping under the same device name
   could otherwise be republished at the recorded generation. A concurrent
   create race (`AlreadyExists`) is retried so the
   stored generation and device set are compared/updated instead of being
   reported as success.
3. **Prepares claims**: on `NodePrepareResources` the driver reads the
   scheduler's `AllocationResult`, and for each result naming this driver it
   pins that exact device in the allocation core — exclusivity, health,
   readiness, pool identity, and capacity are all enforced by `pkg/dra`.
   Each prepared device yields a CDI device ID
   `<driver>/gpu=<device>`.
4. **Writes CDI spec files**: one atomically written YAML file per claim in
   the CDI directory; a device maps to one env var and one injected device
   node. The node must pre-create the stand-in character devices
   (`/dev/gpu-reconcile-fake-<device>`, character device `1:3` by default);
   CDI injects them under the same path because CDI device nodes cannot be
   renamed. The kind conformance script creates them with `mknod`.
   `NodeUnprepareResources` removes the CDI spec, then removes the persisted
   state entries, and only then releases the devices. A CDI or state-removal
   failure returns a per-claim error and keeps the claim allocated so the
   kubelet retry can finish without leaving stale state that could resurrect a
   released device.
5. **Persists prepared claims**: every prepare appends one entry to a JSON
   state file next to the plugin socket (`-state-file`), and every unprepare
   removes the entries. On restart the driver replays the entries through the
   allocation core's pinned path and rewrites one complete CDI spec per claim
   containing every valid device (a multi-device claim is not overwritten one
   device at a time), so a restart neither frees a device a running container
   still uses nor loses a prepared claim. Recovery validates every entry
   against the active pool generation and device set before allocating
   anything; an unknown device, stale generation, or duplicate device across
   claims fails closed and preserves the state entries and CDI specs for
   operator resolution instead of dropping them. Kubelet must unprepare old
   claims before a device-set change can proceed. A corrupt state file fails
   reads and writes closed rather than being silently rewritten. A prepare
   that fails partway releases its allocations and removes its partial CDI
   spec and state entries; it never reports success with an incomplete
   recovery record.

## Card identity mapping and mutual exclusion

By default the driver keeps the legacy synthetic `gpu-N` devices on node
`node-a`-style pools. Two optional strict JSON files add canonical card
identity and a deployment mutual-exclusion contract; unrelated timing,
retry, and legacy behavior is unchanged while both flags are absent.

- `-device-map <file>` maps each DRA `(pool, device)` to a canonical card
  identity `(node, card_id, UUID, PCIAddress, Form)` and capacity. The file is
  one JSON object; unknown fields, trailing data, invalid identifiers,
  cross-node mappings, duplicate devices, duplicate/conflicting canonical card
  IDs, UUIDs, or node-local PCI addresses, and invalid capacities/forms fail
  closed. A mapping file may carry entries for several nodes; each driver uses
  only its own node's entries and fails if none match.
- `-ownership-file <file>` declares canonical cards owned by `dra` or `lease`.
  Startup fails closed unless every card the driver publishes is assigned to
  `dra` and its node, card ID, UUID, and PCI address exactly match the
  manifest. Overlaps, duplicates, conflicting identities, and unknown owners
  are rejected by the manifest loader.

```json
{
  "devices": [
    {
      "pool": "node-a",
      "device": "gpu-0",
      "node": "node-a",
      "card_id": "node-a/card-0",
      "uuid": "GPU-0000",
      "pci_address": "0000:01:00.0",
      "form": "whole",
      "memory_mib": 8192,
      "slice_count": 1
    }
  ]
}
```

```json
{
  "cards": [
    {
      "node": "node-a",
      "card_id": "node-a/card-0",
      "uuid": "GPU-0000",
      "pci_address": "0000:01:00.0",
      "owner": "dra"
    }
  ]
}
```

Every ResourceSlice device publishes `gpu-reconcile.io/type`,
`gpu-reconcile.io/device_id`, `gpu-reconcile.io/node`, and
`gpu-reconcile.io/card_id`; mapped devices add
`gpu-reconcile.io/card_uuid`, `gpu-reconcile.io/card_pci_address`,
`gpu-reconcile.io/form`, and `gpu-reconcile.io/partition_id` when present.
These attributes are the exact-selector contract used by the placement/claim
controller. When the driver has `-admission-url` and a preallocated
`source=placement` lease matches the claim's `claim_id` and exact
node/card/device/partition, prepare activates or adopts that same lease instead
of creating a new one; a terminal or mismatched claim lease fails closed. The
publisher preserves the mapped card identity
for allocator pool replacement. Enabling or changing a mapping changes the
device set and bumps the pool generation, so existing claims must be
unprepared and the node drained before rollout; persisted prepared claims fail
closed against a changed device set.

The ownership manifest is a static deployment contract, not a shared atomic
occupancy authority. Operators must assign disjoint canonical cards to `dra`
and `lease`, configure the admission/lease path with the complement, and start
the driver with the manifest. The DRA driver validates its own cards at
startup; since ADR 0008 the shared `pkg/cardownership` manifest is also
enforced bilaterally by admission new creates, extender decisions, and the
tagged kube-scheduler adapter's local/remote/direct paths (preserving
idempotent replays). Shared atomic DRA/lease occupancy remains open.

See [ADR 0007](../../docs/adr/0007-live-lease-form-and-dra-identity.md) and
[ADR 0008](../../docs/adr/0008-console-roles-ownership-rate-limit-and-evidence.md).

## Optional exact-device lease coupling

`-admission-url <base>` opts the driver into the shared lease authority. It
requires `-node-name` and optionally reads a bearer token from
`-admission-token-env` (default `ADMISSION_TOKEN`), a CA bundle from
`-admission-ca`, and tenant metadata from `-admission-tenant`. The token is
never logged. During `NodePrepareResources`, under the allocator lifecycle lock
and before writing CDI, the driver reserves and activates one pending-to-active
lease per allocated device using the canonical card ID, qualified device
identity `<pool>/<device>`, optional `partition_id`, pod UID from
`ReservedFor`, and a deterministic request ID. A gate/capacity conflict fails
prepare closed: the allocation and any partial CDI/state are rolled back and the
pod does not start. `NodeUnprepareResources` completes an active lease or
aborts a pending one before removing the prepared-claim state, and recovery
repopulates the claim-to-lease map from persisted `leaseId` entries. Re-prepare
uses the same request IDs, so an already-active lease is replayed instead of
creating a duplicate. Without `-admission-url`, the driver remains in its
original synthetic-fixture mode and makes no lease-coupling claim. This is
local/loopback evidence; owner-cluster admission + DRA validation remains open.

`-device-map` also accepts an optional `partition_id` field. Mapped devices
publish it as the `gpu-reconcile.io/partition_id` ResourceSlice attribute, and
the driver copies it into the lease metadata. Exact device exclusivity still
comes from the device ID; time-slicing remains counted capacity rather than
hardware-isolated time slots.

## Scope and limits

- The devices are synthetic. There is no real GPU: a prepared container gets
  an env var and one stand-in character device node. This proves the
  scheduler → driver → kubelet → CDI → runtime path, nothing about hardware.
- The driver is a single in-memory replica with a file-backed prepared-claim
  journal. There is no leader election and no reclaim controller; a node
  restart clears the state file and the stand-in device nodes, so kubelet
  re-prepares everything after such a restart.
- Publishing the same device set keeps the slice generation. A changed device
  set (for example a different `-device-count`) is refused while any prepared
  claim is recorded; after those claims are unprepared, a restart replaces the
  allocator pool at generation+1 so the slice and allocation core cannot
  disagree. The driver DaemonSet runs as non-root UID 65532 with a read-only
  root filesystem and `RuntimeDefault` seccomp; a narrow root initContainer with
  only CAP_CHOWN creates and hands the node's plugin-registry and CDI host
  directories to that UID before the driver starts (the kind e2e scripts no
  longer pre-chown them).
- `NodePrepareResources` errors are per-claim strings in the response, which
  is the kubelet retry contract.

## Build and conformance

```bash
cd plugins/dra-driver
go test ./...                      # unit + gRPC-over-socket conformance
docker build -f deploy/images/Dockerfile.dra-driver -t dra-driver:dev .
bash test/e2e/dra/run.sh           # kind single-node conformance (docker, kind, kubectl)
bash test/e2e/dra/run-multi.sh     # kind two-node conformance
```

The kind run uses the Kubernetes 1.35 GA DRA defaults (`DynamicResourceAllocation`
is locked on, `resource.k8s.io/v1` is served by default), patches containerd's
CDI support on, deploys the driver DaemonSet plus RBAC, a DeviceClass, a
ResourceClaim with the `exactly` request schema, and a test pod, and asserts the
pod runs with the injected device node and env in place, then asserts a second
claim stays Pending once both devices are held. Before restarting the driver it
removes the host CDI specs so recovery must reconstruct them from the persisted
state, and it asserts the old pods stay Running while a device-set change
(`-device-count=1`) is refused without changing the slice generation, state, or
CDI specs; restoring `-device-count=2` recovers the original claims. A second
script, `test/e2e/dra/run-multi.sh`, runs the same stack on a two-node cluster
(`deploy/dra/kind-config-multi.yaml`): one driver replica and one node-named
ResourceSlice per node, four devices across two pools, and a three-pod workload
that spans both nodes (`multi-node DRA conformance passed`). The kind node image
is the digest-pinned `kindest/node:v1.35.8`; the module pins all `k8s.io/*`
dependencies to v0.35.12.
