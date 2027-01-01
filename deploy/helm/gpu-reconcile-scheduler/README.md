# gpu-reconcile-scheduler chart

The chart installs the scheduler extender, the single-writer admission service,
and optional supporting components. `activeLoop.enabled=true` is the supported
installer for the active single-node closed loop defined in
[ADR 0029](../../../docs/adr/0029-deployable-active-loop.md). Kustomize remains
a legacy admission-only sample; it does not install the closed loop.

## Active-loop profile

`activeLoop.enabled=true` renders all five active-loop components:

| Component | Workload | Purpose |
|---|---|---|
| Admission | Deployment `<fullname>-admission` + PVC | Active `serve` with named callers, persistent journal, audit log, max one live lease per card |
| Extender | Deployment `<fullname>` | Strict lease-aware standard extender (`-require-lease`) |
| Lease-gate controller | Deployment `<fullname>-lease-gate-controller` | Creates leases from gated GPU Pods and serves the mutating webhook |
| Observer | Deployment `<fullname>-observer` | Independent Pod-gone and device-release evidence observer |
| Collector | DaemonSet `<fullname>-collector` | Writes the shared atomic telemetry snapshot |

All Deployments are single-replica with a `Recreate` strategy and a
`maxUnavailable: 0` PodDisruptionBudget. There is no leader election and no HA claim;
single-writer boundaries are explicit. Every component image must be
digest-pinned, either with
`image.digest`/`<component>.image.digest` or with a `repository@sha256:<64 hex>`
reference. Rendering fails when the digest, node identity, single-card card
identity, credentials, persistent journal storage, webhook TLS, or telemetry
volume is missing. `activeLoop.card` is required only in the default
single-card mode; set `activeLoop.multiCard.enabled=true` for the experimental
multi-card DRA path and leave `activeLoop.card` empty. The frozen `dra-driver`
compatibility image is not part of the active-loop profile or the multi-card
path. The chart does not install kube-scheduler or a DRA driver; see the
[installation guide](../../../docs/getting-started/install.md) for scheduler
placement.

`activeLoop.admission.marginMiB` and `activeLoop.extender.marginMiB` default to
`512`, matching the binary defaults, and must be integers greater than or
equal to zero. Positive duration fields reject zero, negative, and
multi-segment zero values such as `0m0s`. Boolean fields such as
`activeLoop.leaseGateController.webhook.enforceSchedulerName` must be booleans,
and integer fields must be whole integers; string overrides through
`--set-string` or fractional numbers fail render.

### Multi-card DRA mode (experimental)

`activeLoop.multiCard.enabled` defaults to false and the default single-card
render is unchanged. Enable it only for one node with multiple cards, one card
per Pod, one live lease per card (`max-live-leases-per-card=1` remains
required), and exact DRA ResourceClaim binding. The mode is experimental and
default off.

Prerequisites outside the chart:

- Kubernetes 1.35 DRA (`resource.k8s.io/v1`) CRDs: `ResourceClaim`,
  `ResourceSlice`, and `DeviceClass`.
- An external DRA driver and DeviceClass. Real NVIDIA DRA is an external,
  owner-gated deployment; the chart does not install or bundle an NVIDIA DRA
  driver. The synthetic kind driver is a test fixture only.
- A kube-scheduler profile that serves `activeLoop.schedulerName` with the
  standard DynamicResources plugin and the DRA RBAC in
  [deploy/scheduler/active-loop](../../scheduler/active-loop/README.md).

Values:

```yaml
activeLoop:
  enabled: true
  node: node-a
  card: ""
  multiCard:
    enabled: true
    deviceClass: gpu-reconcile
    driverName: dra.gpu-reconcile.io
    attributeDomain: gpu-reconcile.io
    claimPrefix: gpu-reconcile
    deviceMapExistingConfigMap: gpu-device-map
    deviceMapKey: device-map.json
    deviceMapMountPath: /etc/gpu-reconcile/device-map
  observer:
    deviceReleaseBaselines:
      gpu-0:
        used_mib: 0
        used_slices: 0
        uuid: "GPU-..."
        pci_address: "0000:01:00.0"
```

In this mode:

- Admission, extender, observer, and collector read the shared multi-card
  snapshot; admission enforces one live lease per card and exposes the
  selection/reservation and read-only card/event interfaces.
- The lease-gate controller receives `-node`, `-multi-card`,
  `-claim-driver=<driverName>`, `-claim-device-class=<deviceClass>`,
  `-claim-attribute-domain=<attributeDomain>`, `-claim-prefix=<claimPrefix>`,
  and the webhook flags; it does not receive
  `-card`. Its namespaced Role also gains create/update/patch/delete on
  `resourceclaims` so it can create the deterministic exact claim and clean it
  up with UID preconditions.
- The observer receives
  `-device-release-baseline-file=/etc/gpu-reconcile/baselines.json` when
  `activeLoop.observer.deviceReleaseBaselines` is non-empty. The chart renders
  the map into the `<fullname>-observer-baselines` ConfigMap and mounts it
  read-only at that path. An empty map mounts no baseline file and keeps the
  global `deviceReleaseBaselineUsedMiB`/`deviceReleaseBaselineUsedSlices`
  flags. Allowed baseline fields are `used_mib` and `used_slices`
  (non-negative integers) and `uuid` and `pci_address` (strings).
- Scheduler RBAC includes `resourceclaims/status` update/patch for Kubernetes
  1.35 DRA allocation. The chart adds no Secret permissions.

This mode does not claim N cards per Pod, high availability, leader election,
real GPU or NVIDIA DRA validation, or claim-grade evidence. The default
signature remains single-node, single-writer, and experimental.

Multi-card renders require `activeLoop.multiCard.deviceMapExistingConfigMap`.
The chart mounts that existing ConfigMap's `deviceMapKey` at
`deviceMapMountPath` and passes `-device-map` to admission; a multi-card render
without a device map fails closed.

### Multi-node and multi-zone mode (experimental)

`activeLoop.multiNode.enabled` defaults to false. Enable it with
`activeLoop.multiCard.enabled=true`, `activeLoop.node` empty, and a shared
telemetry volume visible on every node. Each collector writes
`<mountPath>/<node-name>.json`; admission and extender receive
`-telemetry-dir`, and the observer receives `-device-release-snapshot-dir`.
The gate controller omits `-node` and accepts the node selected by admission.

`activeLoop.multiNode.nodeZones` is an optional node-to-zone map. When set, the
chart renders a ConfigMap and passes `-node-zones-file` to admission; Pods with
`topology.kubernetes.io/zone` node selectors are constrained to matching nodes.
`activeLoop.observer.deviceReleaseSnapshot` must be empty in this mode. The
chart still runs one admission replica and one gate controller; it does not
create shared storage, multi-cluster planning, or HA.

### Read-only panel

`activeLoop.panel.enabled=true` renders an optional read-only panel Deployment,
Service, and ServiceAccount using the existing root image with the `panel`
subcommand. It is disabled by default and exposes a ClusterIP Service only;
no Ingress is rendered. The panel container runs non-root with a read-only root
filesystem and `RuntimeDefault` seccomp, and reads the admission token from
the credentials Secret (`activeLoop.panel.readerTokenKey`, default
`reader-token`) into `ADMISSION_TOKEN`; no token is rendered in the chart.

Defaults are `activeLoop.panel.port=8080`, `activeLoop.panel.timeout=5s`, and
component readiness probes for admission, extender, lease-gate controller, and
observer. Override `activeLoop.panel.components` with a map of component name
to `http://` or `https://` URL to change the probes. The panel only issues GET
requests and sends its bearer token to the admission URL. Pages cover overview,
leases with transition history, cards, filterable catalog reconciliation,
nodes/zones topology, component readiness, audit events, and read-only
Operations; the topology page groups cards by node and the optional zone
returned by admission from `activeLoop.multiNode.nodeZones`.

The local image also supports `-operations-log` and `-rbac-file` for the
read-only Operations view and local Basic role visibility. This chart does not
yet render an operations-log volume, RBAC credential Secret, or Feishu/alert
Secret; those additions remain default-off local engineering until an
owner-approved cluster deployment and write-operation contract exist.

Port-forward the panel after install:

```bash
kubectl -n gpu-reconcile-system port-forward service/gpu-reconcile-scheduler-panel 8080:8080
```

### Metrics and readiness

Each active-loop Deployment carries the standard pod scrape annotations
(`prometheus.io/scrape`, `prometheus.io/port`, `prometheus.io/path`) and
publishes its listener on the matching Service. The lease-gate controller
listens on `leaseGateController.metricsPort` (default `9094`) for `/metrics`,
`/healthz`, and `/readyz`; its Service exposes both the webhook port and the
metrics port. The controller readiness probe reads `/readyz` and its liveness
probe reads `/healthz` on the metrics port, so readiness reflects the controller
cache sync (or the webhook-only serving state) instead of only the webhook TLS
socket. Set `leaseGateController.metricsPort` to a different port other than
the webhook port when `9094` collides with another listener.

The observer listens on `leaseController.metricsPort` (default `9093`) for
`/metrics`, `/healthz`, and `/readyz`; its Service exposes the `metrics` port.
The observer readiness probe reads `/readyz`, which returns 503 until its Pod
informer cache syncs, while the liveness probe reads `/healthz` and stays 200
during startup. The readiness state is exported as `lease_controller_ready`.

`observability.serviceMonitor.enabled=true` renders endpoints for both port
`http` (admission and extender) and port `metrics` (lease-gate controller and
observer) with the shared interval and TLS settings, keeping
`jobLabel: app.kubernetes.io/component`. Services without a `metrics` port
render unchanged; Prometheus Operator skips an endpoint whose named port is
absent on a Service. `observability.prometheusRule.enabled=true` renders the
admission and reconcile/extender groups in `activeLoop` mode plus
`LeaseGateControllerDown`, `LeaseGateControllerNotReady`, `ObserverDown`, and
`ObserverNotReady`. Both Prometheus Operator resources are optional and remain
disabled by default.

### Retained admission PVC

`activeLoop.admission.persistence.keepOnUninstall` defaults to true, so the
chart keeps `<fullname>-admission` when the release is uninstalled. A reinstall
or fresh install that would create the same PVC checks for an existing claim
with Helm `lookup`. When the retained claim exists, rendering fails before any
resource is applied with a message that names
`activeLoop.admission.persistence.existingClaim`; set it to the retained claim
(for example the generated `<fullname>-admission` name) to reuse the journal
volume. An `existingClaim` render never creates a PVC and never deletes data.
Upgrades of the existing release continue to manage the claim they own. The
legacy admission file mode applies the same lookup guard and reports
`admission.persistence.existingClaim`.

### Secret key contract

The chart references existing Secrets and never renders Secret content. The
`activeLoop.credentials.existingSecret` Secret must contain these keys
(configurable under `activeLoop.credentials`):

| Key | Value |
|---|---|
| `callers.json` | Admission `-auth-config` JSON with named callers |
| `owner-token` | Creator bearer token used by the lease-gate controller |
| `observer-token` | `evidence_observer` bearer token used by the observer |
| `reader-token` | `read_only` bearer token used by the extender and observer reads |

Admission validates at startup that the named-caller file contains a
non-observer creator and an `evidence_observer` caller; `read_only` is not
required by admission validation. The `activeLoop` profile also expects a
`read_only` caller because the strict lease-aware extender and the observer use
the reader token for admission reads (`GET /live-leases`); the `read_only` role
permits only `GET /status` and `GET /live-leases`. Shared-token admission
(`auth.existingSecret` or `ADMISSION_AUTH_TOKEN`) is rejected in this profile.
The four key names must be distinct.

### Webhook TLS and CA contract

The `activeLoop.leaseGateController.webhook.tls.existingSecret` Secret must
contain `tls.crt` and `tls.key` issued for the webhook Service DNS names,
including `<fullname>-lease-gate-controller.<namespace>.svc` and
`<fullname>-lease-gate-controller.<namespace>.svc.cluster.local`.
`activeLoop.leaseGateController.webhook.caBundle` must be the single-line
base64 CA bundle that verifies that certificate. The chart mounts the
Secret read-only and writes `caBundle` into the `MutatingWebhookConfiguration`;
it does not generate, rotate, or render certificates. The webhook fails closed
(`failurePolicy: Fail`), selects Pod CREATE in the configured
`namespaceSelector`, and defaults that selector to the active-loop namespace.
`activeLoop.leaseGateController.webhook.path` must be `/mutate`, the only
handler the controller serves; rendering rejects other paths instead of
leaving the API server with a missing handler under `failurePolicy: Fail`.

The lease-gate controller watches the configured active-loop namespace and
renders its RBAC there. With an empty `namespaceSelector` and no
`exemptNamespaces`, the webhook renders `matchLabels:
kubernetes.io/metadata.name: <namespace>`. When `exemptNamespaces` is
non-empty, the empty selector renders `matchExpressions` with key
`kubernetes.io/metadata.name`, operator `In`, and values containing the watched
namespace and every exempt namespace in sorted, deduplicated order.

A custom `namespaceSelector` is accepted only in two forms. A single
`matchLabels` entry `kubernetes.io/metadata.name: <watched namespace>` is valid
only while `exemptNamespaces` is empty; otherwise the webhook would not match
exempt namespaces. A single `matchExpressions` entry must use key
`kubernetes.io/metadata.name`, operator `In`, and a non-empty duplicate-free
value list that includes the watched namespace and every exempt namespace and
selects no unlisted namespace. Mixed selectors, other labels or keys, other
operators, empty or repeated values, invalid namespace names, and unlisted
namespaces fail render.

The webhook renders `-webhook-scheduler-name`, `-webhook-enforce-scheduler`,
optional `-webhook-exemption-label`, optional
`-webhook-exempt-namespaces=<comma-separated list>` from
`activeLoop.leaseGateController.webhook.exemptNamespaces` (omitted when the
list is empty), and a positive `-unscheduled-timeout` on the lease-gate
controller. Namespace entries must be valid Kubernetes namespace names;
duplicates collapse, and values validation rejects empties, commas, invalid
names, and non-list input before render. The controller image must accept
these flags. Because `failurePolicy: Fail` blocks matching Pod creates while
the webhook is unavailable, configure `objectSelector` with an explicit opt-in
label when other Pods share the selected namespaces, or set an exemption label
for Pods that must bypass enrollment.

### Telemetry and declared source

The collector writes `<activeLoop.telemetry.mountPath>/<snapshotFile>`
atomically on the shared telemetry volume. `activeLoop.telemetry.hostPath`
defaults to empty; set exactly one of `hostPath` (node-local directory
writable by UID/GID 65532) or `existingClaim` (existing
PersistentVolumeClaim) before rendering. Admission, extender, and observer
mount the same volume read-only.

`activeLoop.collector.source` is `nvidia-smi` (six-column query with UUID and
PCI identity) or `dcgm` (`dcgmURL` required; optional token Secret and CA).
`activeLoop.telemetry.declaredSource` is `static-capacity` or `allocator`.
`allocator` requires `activeLoop.collector.declaredFile`. The collector renders
`-declared-source=<declaredSource>` (static capacity fills an explicit total
when no declared file is supplied; allocator state requires the declared file
with identity, epoch, sequence, and timestamp). Strict admission and extender
validate the explicit source and allocator freshness directly from the shared
snapshot.

The collector DaemonSet carries a `checksum/collector-config` Pod-template
annotation equal to the SHA-256 of the rendered `collect.sh` ConfigMap content.
The ConfigMap script and the annotation use the same script helper, so changing
`activeLoop.collector` values, the telemetry snapshot path, or the script
template triggers a Pod rollout when the ConfigMap script changes.

`activeLoop.collector.interval` must be a positive Go duration in whole
seconds, for example `5s` or `1m30s`; it renders as an integer `sleep` argument
(`sleep 5`, `sleep 90`). Sub-second, fractional, zero, and malformed durations
fail render.

The observer renders `-device-release-source=<resolved source>`.
`activeLoop.observer.deviceReleaseSource` overrides the value when set;
otherwise it defaults to `activeLoop.telemetry.declaredSource`. Both accept
`static-capacity` or `allocator`, and rendering fails when neither source is
set. When `activeLoop.observer.deviceReleaseSnapshot` is unset or equals the
shared collector snapshot, a differing resolved source fails render; configure
a distinct `activeLoop.observer.deviceReleaseSnapshot` to use a different
source. The observer still requires a fresh release sample at or below the
configured baselines before it submits release evidence.

## Legacy modes

Without `activeLoop.enabled`, the chart preserves the extender, admission file,
etcd admission, lease-controller, collector, reservation-controller, and
placement-controller values documented in `values.yaml`. Legacy renders fail
when `extender.reconcileEnabled=false`, `extender.maxAge` is zero or negative,
`extender.allowNoMaxAge=true`, `admission.maxAge` is zero or negative, or
`admission.allowNoMaxAge=true`, because the active CLI path rejects those
combinations.
