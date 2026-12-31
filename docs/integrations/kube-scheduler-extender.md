# kube-scheduler extender

The extender serves the standard kube-scheduler extender protocol under the
`/extender` prefix:

| Endpoint | Request | Response |
|---|---|---|
| `POST /extender/filter` | `ExtenderArgs` | `ExtenderFilterResult` |
| `POST /extender/prioritize` | `ExtenderArgs` | `HostPriorityList` |
| `POST /extender/preempt` | `ExtenderPreemptionArgs` | `ExtenderPreemptionResult` |

The card-based protocol on `/filter`, `/prioritize`, and `/preempt` is unchanged.
A scheduler configuration points its `urlPrefix` at `/extender`, so both
surfaces coexist on one listener. The JSON shapes follow the upstream structs,
which have no JSON tags: `Pod`, `Nodes`, `NodeNames`, `FailedNodes`, `Error`.
The implementation does not import `k8s.io/api`; it decodes only the fields it
uses and ignores unknown fields.

## Enable it

1. Collect a telemetry snapshot that contains cards for every GPU node. Each
   card must carry its node name; the standard protocol keys capacity by node.
   For a multi-node cluster, write one `*.json` snapshot per node into a
   directory and let the extender merge them.
2. Start the extender with one telemetry source:

   ```bash
   # One aggregated file
   gpu-reconcile-scheduler extender \
     -addr=:8080 \
     -telemetry-snapshot=/var/lib/gpu/snapshot.json \
     -margin-mib=512 \
     -max-age=10s

   # Or one file per node; card IDs must be unique across the directory
   gpu-reconcile-scheduler extender \
     -addr=:8080 \
     -telemetry-dir=/var/lib/gpu/snapshots \
     -margin-mib=512 \
     -max-age=10s
   ```

   The two flags are mutually exclusive. The extender merges the directory in
   file-name order and rejects a card ID that appears in two files, so a
   restarted collector cannot silently double a node's capacity.

3. Point kube-scheduler at the service:

   ```yaml
   apiVersion: kubescheduler.config.k8s.io/v1
   kind: KubeSchedulerConfiguration
   clientConnection:
     kubeconfig: /etc/kubernetes/scheduler.conf
   extenders:
     - urlPrefix: "http://gpu-reconcile-scheduler.gpu-reconcile-system.svc.cluster.local:8080/extender"
       filterVerb: "filter"
       prioritizeVerb: "prioritize"
       preemptVerb: "preempt"
       weight: 1
       nodeCacheCapable: false
       httpTimeout: 5s
       ignorable: false
       managedResources:
         - name: nvidia.com/gpu
           ignoredByScheduler: true
         - name: nvidia.com/gpumem
           ignoredByScheduler: true
   ```

   Both GPU resources are managed by the extender. A pod that requests only
   `nvidia.com/gpumem` is not sent to the extender unless that resource is
   listed here; the scheduler would otherwise reject it before the extender is
   consulted.

   `ignoredByScheduler: true` lets the extender own the `nvidia.com/gpu`
   budget. Keep `ignorable: false` so a filter error blocks the pod instead of
   silently oversubscribing. The extender is the only component that checks the
   measured channel, so skipping it on error would remove the admission step.

The telemetry source is read on every standard request and parsed again only
when its content SHA-256 digest changes; a same-size, same-mtime rewrite is
still detected. An atomic rename by the collector is recommended; the extender
does not watch it. `/readyz` reads the source directly and aligns with
ownership-filtered and disabled-gate decision behavior: it reports 503 when a
configured source cannot be read, is empty, or has no fresh lease-owned card
under the gate when the gate is enabled (applying `-ownership-file`), while a
disabled gate does not fail readiness solely because cards are stale.
`/healthz` stays a liveness probe. The Helm chart uses `/readyz` for readiness.

## ActiveLoop profile and RBAC

The Helm `activeLoop` profile sets `schedulerName: gpu-reconcile-scheduler` on
matching GPU Pods through its mutating webhook, but the chart does not install
kube-scheduler. The optional manifests in
[`deploy/scheduler/active-loop`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/deploy/scheduler/active-loop/README.md)
deploy a dedicated `active-loop-scheduler` with one profile named
`gpu-reconcile-scheduler`, `--leader-elect=false`, and an extender URL of
`http://<fullname>.<namespace>.svc.cluster.local:8080/extender`. The extender
Service is the chart's `<fullname>` Service on port 8080. Keep both
`nvidia.com/gpu` and `nvidia.com/gpumem` in `managedResources`.

The scheduler's ClusterRole grants informer reads, Pod binding and status
writes, event writes, delegated token and subject access reviews, read-only
`resource.k8s.io` access to `resourceclaims`, `resourceclaimtemplates`,
`resourceslices`, and `deviceclasses`, and `update`/`patch` on
`resourceclaims/status` for Kubernetes 1.35 DRA allocation. It also binds
`system:kube-scheduler` to cover permissions that differ across releases, and
it grants no Secret access. The pod runs non-root with a read-only root
filesystem and seccomp `RuntimeDefault`; its kubeconfig reads the projected
service account token file instead of a long-lived token Secret. Pass a
digest-pinned kube-scheduler image to `bootstrap.sh`; the templates contain no
default image.

Kubernetes 1.35 runs the standard DynamicResources plugin in this profile. The
experimental multi-card path (`activeLoop.multiCard.enabled=true`, default off)
needs the `resource.k8s.io/v1` DRA CRDs, a `DeviceClass`, and an external DRA driver
that publishes `ResourceSlices` for the node. Real NVIDIA DRA is an
external, owner-gated deployment; the chart and scheduler manifests do not
install or bundle a DRA driver, and the synthetic kind driver is a test fixture
only. The multi-card path remains single-node, one card per Pod, one live lease
per card, with no N-card Pod, multi-node, high availability, or claim-grade
validation claim. The scheduler RBAC already covers this path, so reuse or
regenerate the manifests with `bootstrap.sh generate --multi-card`.

To reuse an existing scheduler instead, pass `--skip-scheduler`, add the same
profile and extender block to its `KubeSchedulerConfiguration`, and grant its
ServiceAccount the same RBAC, including `resourceclaims/status` `update`/`patch`
on Kubernetes 1.35. Keep `--leader-elect=false` when the existing scheduler
must not contend for the control-plane kube-scheduler lease. The first-install
commands and the experimental multi-card prerequisites are in
[Install on Kubernetes](../getting-started/install.md#active-loop-profile-activeloop).

## Pod contract

A GPU pod is identified by a positive request for `nvidia.com/gpu` or
`nvidia.com/gpumem`. A pod with neither is admitted on every node, so enabling
the extender does not change CPU-only scheduling.

| Pod field | Extender field | Rule |
|---|---|---|
| `nvidia.com/gpu` (containers + restartable sidecars, max with regular init containers) | `Slices` | Exact non-negative integer quantity; fractional results such as `500m` are rejected. |
| `nvidia.com/gpumem` (same Kubernetes aggregation, plus `spec.overhead`) | `MemoryMiB` | Exact non-negative integer MiB. |
| `metadata.namespace/name` | `ID` | Used in reasons and logs. |
| `spec.priority` | `Priority` | Preemption ordering. |
| `gpu-reconcile/slices` | `Slices` | Raises the extended resource; a lower value is rejected. |
| `gpu-reconcile/memory-mib` | `MemoryMiB` | Raises the extended resource; a lower value is rejected. |
| `gpu-reconcile/sensitive` | `Sensitive` | Boolean; enables the interference score. |
| `gpu-reconcile/tenant` | `Tenant` | Free-form tenant label. |
| `gpu-reconcile/card` | victim card | Preemption simulation only. |

The whole-GPU case needs a slice count that matches the card. If the card has
eight slices, a pod that must own the device sets `gpu-reconcile/slices: "8"`;
requesting `nvidia.com/gpu: 1` means one slice.

**Contract warning.** This mapping differs from the usual meaning of the
`nvidia.com/gpu` extended resource, where `1` means one whole device. A pod
that asks for `nvidia.com/gpu: 1` is treated as one sharing slot and can be
admitted on a card with one free slot and little free memory. Do not mix this
extender with a device plugin that treats the same count as a whole GPU unless
the deployment defines the contract explicitly; use a distinct resource name or
the `gpu-reconcile/slices` annotation for whole-device requests.

## Decision semantics

- **Filter** checks the reconcile gate (measured free memory, margin, sample
  freshness) and the hard feasibility rules (free slices, declared memory) on
  every card of a node. A node passes when at least one card passes. A node
  with no card in the snapshot fails with `no_cards`.
- **Prioritize** scores the best card on each node and maps the 0..100 internal
  score to the extender range 0..10. A non-GPU pod receives 10 on every node.
- **Preempt** simulates full victims only when every victim carries a
  `gpu-reconcile/card` annotation that matches a card in the snapshot. If any
  victim has no annotation or an unknown card, the node passes through. Meta
  victims that carry only a UID are resolved through the optional pod inventory;
  without one they pass through unchanged. Duplicate victim UIDs are counted
  once, and a victim whose resources exceed the card also passes the node
  through. The standard path does not rank victims by priority, restart cost,
  or PDB violations; it only asks whether one card fits after releasing the
  attributed victims. The extender never removes a node it cannot evaluate,
  and it never binds.
- **No bind.** The scheduler owns binding. The extender has no `/bind` route.

### Card form policy

The extender and its standard path accept `-form-policy` (or config
`form_policy`) with `legacy` (default, omitted) or `strict`. Strict mode keeps
`timeslice` cards on aggregate slice and memory sharing. It treats `whole` and
`vgpu` cards as exclusive full-card leases: the card must be empty, the pod
must reserve all card slices (`slices` equal the card slice count), and its
memory request may be any positive value up to the card capacity
(`0 < memory_mib <= card memory`).

The normal gate margin, freshness, and measured-free check still applies to that
memory request; the pod no longer has to request total card memory. Empty or
unknown forms fail with `form_policy`; legacy behavior is unchanged.

The same policy is available in the admission service, plugin core, MCP
scoring, and kube-scheduler adapter. Telemetry snapshots that omit `form` keep
their historical `timeslice` default; callers that pass an empty
`model.Card.Form` directly are rejected in strict mode.

### Live lease visibility for the tagged adapter

The admission service exposes read-only `GET /live-leases` (optional exact
`node=` filter) returning only pending/active summaries to full-visibility
credentials; tenant-scoped named callers receive 403, and the existing
`/status` response is unchanged. The tagged adapter can opt into hydration with
`Config.HydrateLeases` and `Config.LeaseRefresh` (disabled by default): remote
mode reads `/live-leases` through an `AdmissionClient` that implements the
optional `LiveLeaseSource`, while direct mode reads its authoritative store
snapshot. Hydrated leases are merged through `effectiveCards` with per-node TTL
caching, lease-ID dedupe, and local-transition cache invalidation; commit-time
store checks remain authoritative. Hydration does not provide a distributed
lease lock or HA guarantee.

### Adapter topology inventory and DRA claims

When the tagged adapter enables the opt-in fragmentation/topology weights, it
requires and evaluates the full-cluster card inventory rather than only the
node-local card set, so node/rack/domain headroom is computed against all known
cards and missing or inconsistent cluster coverage fails closed. The lease
scheduler plugin treats pods that request devices through DRA resource claims
as unmanaged and passes them through so the separate DRA path can handle them
instead of globally rejecting them; no lease or card capacity is consumed.
Remote admission requests and responses also use hardened validation and error
classification.

### Static ownership policy

An optional strict ownership manifest (`-ownership-file` on the extender,
`serve`, and `serve-etcd`; `Config.Ownership` on the adapter) declares each
canonical card as owned by `dra` or `lease`, with node, card_id, UUID, and PCI
identity matching. It binds identity only, not form or capacity.

With it enabled, the extender standard path keeps only `lease`-owned snapshot
cards and rejects caller-supplied DRA, unlisted, or conflicting card-API cards.
Admission rejects new creates for non-lease cards with `card_ownership` without
mutating the journal while preserving idempotent replays and transitions.
Adapter node cards and Filter/Score/Reserve paths (local, remote, and direct)
enforce `lease` ownership. The DRA driver checks its published cards are
`dra`-owned.

All processes must share the same manifest. A stale or mismatched manifest
remains a deployment risk because this is a static configuration agreement, not
a shared atomic occupancy authority. Helm `ownership.file` optionally renders
the flag; mount the manifest with
`extraVolumes`/`extraVolumeMounts`.

### Meta victims and the optional inventory

`-pod-inventory` points at a JSON file:

```json
{
  "sampled_at_millis": 1760000000000,
  "pods": [
    {"uid": "5f1c...", "card": "card-0", "slices": 1, "memory_mib": 1024}
  ]
}
```

The file is written by the controller that knows the pod-to-card placement. The
extender uses it only when every UID in a `NodeNameToMetaVictims` entry is
present and its card is on the node. A missing UID, a stale or future timestamp,
or a card that is not on the node makes the node pass through; duplicate UIDs
are deduplicated so the node remains evaluable. Helm mounts it through
`telemetry.inventoryPath` plus `extraVolumes`/`extraVolumeMounts`.

### Multi-node telemetry ingestion

A collector can push one node's snapshot to the admin listener instead of
requiring a shared ReadWriteMany volume:

```bash
curl -fsS -X POST \
  -H "Authorization: Bearer $EXTENDER_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  --data-binary @snapshot.json \
  "http://gpu-reconcile-scheduler:9091/admin/telemetry?node=$NODE_NAME"
```

The endpoint requires `-admin-addr`, an admin token, and `-telemetry-dir`. It
validates that every card belongs to the named node, rejects duplicates, future
timestamps, and invalid memory values, and writes one deterministic per-node
file atomically; the standard catalog groups by the card's `node` field, not by
the file name. Helm exposes this through `admin.enabled`, `admin.existingSecret`,
`admin.tokenKey`, and `admin.port`; the admin port is a ClusterIP Service and
should be restricted to the collector network. A missing `-telemetry-dir`
returns HTTP 409.

## Failure behavior

- A malformed request or a non-integer GPU value returns HTTP 400.
- A GPU request with no configured snapshot returns HTTP 200 with `Error` set,
  which makes the scheduler fail the cycle. This is deliberate: silently
  admitting every node would remove the measured-memory gate.
- A missing or stale card appears as `stale_telemetry` in `FailedNodes`.
- Standard requests appear in `extender_requests_total` with
  `method="standard_filter"`, `"standard_prioritize"`, or `"standard_preempt"`.

## Security

The standard routes use the same optional `-auth-token` as the card API. The
token is read from `EXTENDER_AUTH_TOKEN`; the chart wires it from an existing
Secret. The scheduler's v1 extender configuration does not document a custom
header field, so if the token is enabled, place the extender behind an
authenticating proxy or use a NetworkPolicy that admits only the scheduler. Do
not put a token literal in the scheduler configuration file.

## Limitations

- The shipped `telemetry collect` command writes one node's cards and can POST
  the snapshot with `-push-url`. The Helm chart ships a collector DaemonSet
  template and `deploy/images/Dockerfile.collector`; the collector is part of
  the five-image release matrix, and v0.0.8 publishes it on `ghcr.io` with a
  recorded digest. The chart still requires an explicit collector image
  reference. See [telemetry collector](../operations/collector.md).
- `nvidia-smi` does not expose allocator or sharing state, so the shipped
  collector writes `used_slices: 0` and no `declared_free_mib`. A deployment
  that admits by slice must use an allocator-aware snapshot that reports
  `used_slices`; otherwise the slice check treats every card as empty. The
  measured-memory check is unaffected, but `reconcile_gap_mib` stays zero with
  this collector.
- The extender itself has no device plugin, CDI, MIG, or DRA enforcement. The
  separate `plugins/dra-driver` fixture implements ResourceSlice publication,
  CDI specs, and a synthetic device lifecycle; MIG and real GPU enforcement
  remain absent. Another component must make the device available to the container.
- Victim placement is known only from the `gpu-reconcile/card` annotation or the
  optional pod inventory. A scheduler that sends meta victims without an
  inventory receives a pass-through response.
- A request that carries full Node objects is capped at 4 MiB, which covers
  roughly several hundred nodes. Set `nodeCacheCapable: true` so the scheduler
  sends `NodeNames` only; the extender reads node capacity from the snapshot
  and does not need the node objects.
- There is no HA or leader election, and the score resolution is 0..10.
- `test/e2e/kind/run.sh` runs a real kube-scheduler instance with this extender
  in kind and asserts that a fitting GPU pod is bound to the node while an
  oversized pod is rejected with `measured_shortfall`. It needs Docker and
  kind; the workflow installs kind and skips with a notice when Docker is
  unavailable. The script itself hard-fails if kind is missing. The current
  e2e runs with `-margin-mib=0` and `-max-age=30m` to isolate the filter and
  measured-shortfall path; those policies are unit-tested, not cluster-tested.
