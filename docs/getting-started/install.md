# Install on Kubernetes

The Helm chart installs the extender, the single-writer admission service, or
an optional single-writer reservation-controller component, not a one-command
production install. `activeLoop.enabled=true` is the supported installer for
the active single-node closed loop defined in
[ADR 0029](../adr/0029-deployable-active-loop.md). This page lists the
prerequisites and how to give each mode its telemetry source; the
reservation-controller values and prerequisites are in the
[runbook](../operations/runbook.md#chart-deployment-of-reservation-controller).
The v0.0.8 release is published with signed GitHub Release archives and images
promoted to `ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler` by the separate
owner-gated workflow. Registry publishing remains owner-gated per release, and
supply-chain certification remains outside scope. The chart accepts
digest-pinned image references; use the verified digests recorded in the
[v0.0.8 release record](../operations/releases/v0.0.8.md).

## Prerequisites

- A Kubernetes cluster and Helm 3.
- An extender image you built and pushed to a registry the cluster can pull:
  `deploy/images/Dockerfile.extender`.
- A telemetry source: a mounted snapshot file, a per-node directory, or the
  optional collector DaemonSet with an image built from
  `deploy/images/Dockerfile.collector`. Admission mode requires a mounted
  snapshot source and a ReadWriteOnce journal PVC.
- A bearer-token Secret for the extender API or admission API; admission mode
  refuses to render without one unless `admission.allowUnauthenticated=true` is
  explicitly set.
- An admin token Secret if you enable the collector or the operator console.
- For `activeLoop`, digest-pinned component images for the extender,
  lease-controller, lease-gate-controller, and collector from the
  `hack/build-images.sh --list` matrix, plus existing Secrets for named callers
  and webhook TLS. Deployment accepts digest references
  (`repository@sha256:...`); a build or dry-run never pushes.

## Build the extender image

```bash
docker build -f deploy/images/Dockerfile.extender \
  -t registry.example/gpu-reconcile-scheduler:0.0.8 .
```

Registry push is a separate owner-approved step; this page does not push images.
The release image matrix is defined by `hack/build-images.sh --list` and builds
digest references for `extender`, `lease-controller`, `lease-gate-controller`,
`collector`, and `dra-driver`.

## Create the admin Secret

```bash
kubectl create namespace gpu-reconcile-system
kubectl -n gpu-reconcile-system create secret generic gpu-reconcile-admin \
  --from-literal=token="$(openssl rand -hex 16)"
```

The same Secret is used by the extender admin listener and the collector by
default. To give the collector a least-privilege ingest credential, add a
second key to that Secret and set `admin.ingestTokenKey` (and, for a custom
collector secret, `collector.tokenKey`). `/admin/config` and `/admin/audit`
continue to require `tokenKey`. The token is compared in constant time and is
not written to the chart values.

The admin listener stays on plain HTTP by default. Set `admin.tls.enabled=true`
and `admin.tls.secretName` (a TLS Secret with `tls.crt`/`tls.key`) to serve it
over TLS. When admin TLS is enabled, the chart collector uses an `https://` push
URL by default. Mount a private CA with
`collector.extraVolumes`/`collector.extraVolumeMounts` and set
`collector.pushCA` to its container path. If Prometheus scrapes TLS, set
`observability.serviceMonitor.tlsConfig` with the Prometheus Operator CA
secret; kubelet probes require the node to trust the server certificate.

## Values

A minimal values file with a mounted snapshot and the admin listener:

```yaml
registry: registry.example
image:
  repository: gpu-reconcile-scheduler
  tag: 0.0.8

auth:
  existingSecret: gpu-reconcile-admin
  key: token

admin:
  enabled: true
  existingSecret: gpu-reconcile-admin
  tokenKey: token

telemetry:
  snapshotPath: /var/lib/gpu/snapshot.json

extraVolumes:
  - name: telemetry
    hostPath:
      path: /var/lib/gpu
      type: Directory
extraVolumeMounts:
  - name: telemetry
    mountPath: /var/lib/gpu
    readOnly: true
```

For one file per node, set `telemetry.snapshotDir` instead of
`telemetry.snapshotPath`; the two are mutually exclusive. For a collector
push, see the multi-node note in
[kube-scheduler extender](../integrations/kube-scheduler-extender.md).

## Admission mode

Admission mode runs `gpu-reconcile-scheduler serve` instead of the extender. It
requires a trusted snapshot source, a bearer-token Secret (or explicit
`admission.allowUnauthenticated=true`), and one ReadWriteOnce journal PVC. The
chart forces a `Recreate` rollout so old and new pods do not overlap on the
journal, keeps a chart-created PVC on uninstall, and rejects extender-only
admin/collector/telemetry-snapshot/config options.

```yaml
registry: registry.example
image:
  repository: gpu-reconcile-scheduler
  tag: 0.0.8

auth:
  existingSecret: gpu-reconcile-admission
  key: token

admission:
  enabled: true
  journalPath: /var/lib/gpu-reconcile/leases.json
  telemetry:
    snapshotPath: /etc/gpu/snapshot.json
  persistence:
    mountPath: /var/lib/gpu-reconcile
    size: 1Gi
    keepOnUninstall: true

extraVolumes:
  - name: telemetry
    hostPath:
      path: /var/lib/gpu
      type: Directory
extraVolumeMounts:
  - name: telemetry
    mountPath: /etc/gpu
    readOnly: true
```

Create the admission token Secret:

```bash
kubectl -n gpu-reconcile-system create secret generic gpu-reconcile-admission \
  --from-literal=token="$(openssl rand -hex 16)"
```

For named callers, tenant allow-lists, and per-lease ownership, create a
Secret containing the `-auth-config` JSON and set `admission.authConfigSecret`
instead of `auth.existingSecret` (the two are mutually exclusive):

```bash
cat >callers.json <<'EOF'
{"callers":[{"name":"scheduler-a","token":"REPLACE_ME","tenants":["team-a"]}]}
EOF
kubectl -n gpu-reconcile-system create secret generic gpu-reconcile-callers \
  --from-file=callers.json=callers.json
```

```yaml
admission:
  enabled: true
  authConfigSecret: gpu-reconcile-callers
  authConfigKey: callers.json
```

The secret is mounted read-only at `/etc/gpu-reconcile/auth` by default and is
passed as `-auth-config`; no shared-token environment variable is rendered.
The chart keeps `auth.existingSecret` for the single shared-token mode.

The file-backed admission service is single-writer and single-replica; it has
no leader election, distributed fencing, or HA. TLS is optional but recommended
outside a trusted development network. Admission mode also enables the
append-only audit log at `/var/lib/gpu-reconcile/events.jsonl` on the same PVC
by default (`admission.auditLog`) and compacts terminal leases after 24h
(`admission.retention`); see [the audit log](../operations/audit-log.md).

### Etcd transactional mode (local render support only)

Set both `admission.enabled=true` and `admission.etcd.enabled=true` to run
`serve-etcd` with an external etcd cluster instead of the file journal. This
mode is render-tested only; it has not been validated on a real cluster and
makes no HA/SLA claim.

Requirements and consequences:

- `admission.etcd.endpoints` and `admission.etcd.prefix` are required; the
  prefix is durable lease/fence state, so changing it starts a separate
  namespace and sharing it between two authorities makes them election
  participants in one namespace.
- `admission.auditLog` must be empty; `serve-etcd` has no local audit log or
  shared durable audit sink. The journal PVC and `admission.persistence`
  settings are not used.
- The chart renders `admission.etcd.replicas` (default 2) with a `Recreate`
  rollout. The HTTP API still requires `auth.existingSecret`,
  `admission.authConfigSecret`, or explicit `allowUnauthenticated=true`.
- Etcd client TLS (`admission.etcd.tls.enabled/existingSecret`) and etcd
  credentials (`admission.etcd.auth.existingSecret` with `ETCD_USERNAME` and
  `ETCD_PASSWORD` env vars) are independent of the HTTP API TLS and auth.
  Leave `admission.etcd.holder` empty for multi-replica deployments.
- `serve-etcd` starts its HTTP listener only after acquiring leadership, so
  non-leader replicas are intentionally unready; the chart omits liveness
  probes for etcd mode and only the leader appears in Service endpoints.
  Mount an equivalent trusted snapshot source for every replica.

## Active-loop profile (`activeLoop`)

`activeLoop.enabled=true` installs the complete active single-node closed loop:
admission with named callers, a persistent journal PVC, and one live lease per
card; the strict lease-aware extender; the lease-gate controller with its
mutating webhook Service, TLS Secret, and `MutatingWebhookConfiguration`; the
independent observer with separate reader and `evidence_observer` credentials;
and the collector sharing one atomic telemetry snapshot volume. It is the
supported installer from ADR 0029. It is single-node and single-writer, with no
leader election or high availability claim; Kustomize remains a legacy
admission-only sample.

### Active-loop prerequisites

- A node name and card ID for the single node.
- Four digest-pinned images: extender/admission, observer
  (`leaseController.image`), lease-gate controller, and collector.
- A telemetry volume: set `activeLoop.telemetry.hostPath` explicitly to a
  directory writable by UID/GID 65532, or set
  `activeLoop.telemetry.existingClaim` to an existing Bound claim. Set one and
  leave the other empty; do not rely on the chart default.
- Journal storage: the chart creates `<fullname>-admission` by default, or pass
  an existing ReadWriteOnce claim through
  `activeLoop.admission.persistence.existingClaim`.
- Named caller credentials, webhook TLS, and the webhook CA bundle. The
  bootstrap script generates these and the values file.
- A scheduler that serves the `gpu-reconcile-scheduler` profile. Use the
  optional dedicated scheduler or add the profile to an existing scheduler.
- For the experimental multi-card mode (`activeLoop.multiCard.enabled=true`,
  default off): Kubernetes 1.35 DRA CRDs (`ResourceClaim`, `ResourceSlice`,
  `DeviceClass`), a `DeviceClass`, and an external DRA driver that publishes
  `ResourceSlices`. Real NVIDIA DRA is an external, owner-gated deployment and
  is not installed or bundled by the chart. The synthetic kind driver is only
  a test fixture. The preflight script checks discovery, not real hardware.

### Generate and apply first-install inputs

Generate the Secrets, values file, and optional dedicated scheduler manifests:

```bash
bash deploy/active-loop/bootstrap.sh generate \
  --namespace gpu-reconcile-system \
  --release gpu-reconcile-scheduler \
  --node node-a \
  --card node-a/card-0 \
  --scheduler-name gpu-reconcile-scheduler \
  --scheduler-image registry.k8s.io/kube-scheduler:v1.35.8@sha256:<kube-scheduler-digest> \
  --output-dir ./active-loop-install \
  --telemetry-host-path /var/lib/gpu-reconcile/telemetry \
  --journal-pvc active-loop-journal \
  --webhook-object-selector-label gpu-reconcile/webhook-inject=true \
  --extender-digest sha256:<extender-digest> \
  --lease-controller-digest sha256:<observer-digest> \
  --lease-gate-controller-digest sha256:<gate-controller-digest> \
  --collector-digest sha256:<collector-digest>
```

Use `--telemetry-pvc CLAIM` instead of `--telemetry-host-path PATH` for claim
storage, and `--skip-scheduler` when reusing an existing scheduler. If you omit
a digest flag, replace the generated `REPLACE_ME_*` value in
`values-active-loop.yaml` first. The script writes the output directory with
mode `0700` and files with mode `0600`. See
[`deploy/active-loop/README.md`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/deploy/active-loop/README.md)
for all options and generated files.

Apply the namespace, Secrets, and optional scheduler manifests, run the
read-only preflight, then install the chart:

```bash
kubectl create namespace gpu-reconcile-system
kubectl -n gpu-reconcile-system apply -f ./active-loop-install/credentials-secret.yaml
kubectl -n gpu-reconcile-system apply -f ./active-loop-install/webhook-tls-secret.yaml
kubectl apply -f ./active-loop-install/scheduler/
bash deploy/active-loop/preflight.sh \
  --namespace gpu-reconcile-system \
  --release gpu-reconcile-scheduler \
  --node node-a \
  --output-dir ./active-loop-install
helm upgrade --install gpu-reconcile-scheduler \
  deploy/helm/gpu-reconcile-scheduler \
  --namespace gpu-reconcile-system \
  -f ./active-loop-install/values-active-loop.yaml
```

`preflight.sh` only calls `kubectl get`. It checks the namespace and node,
credentials Secret keys and caller roles, the webhook certificate SANs and CA,
and scheduler Deployment availability. For a `hostPath`, it prints an explicit
manual check because `kubectl` cannot inspect node filesystem permissions.

The credentials Secret requires `callers.json`, `owner-token`, `observer-token`,
and `reader-token`. Keep the `read_only` caller: the extender and observer use
its token for `/live-leases` and `/status`. The webhook Service is
`<fullname>-lease-gate-controller`; the certificate SANs must cover
`<fullname>-lease-gate-controller.<namespace>.svc` and
`.svc.cluster.local`, and the values `caBundle` must match the certificate CA.
Regenerate the Secrets and values if the release fullname or namespace changes.

You must set `activeLoop.telemetry.hostPath` or
`activeLoop.telemetry.existingClaim` explicitly. The chart default for
`hostPath` is empty, so rendering fails until one source is chosen. A `hostPath`
directory must be writable by UID/GID 65532 because the collector runs as that
UID. A claim must be Bound before install; preflight checks it.

The generated values set `objectSelector.matchLabels` to
`gpu-reconcile/webhook-inject: "true"`. Label GPU Pods that should enter the
active loop; the webhook fails closed for matching Pods.

### Experimental multi-card DRA mode

The default `activeLoop` profile remains single-card and is unchanged. The
multi-card DRA path is default off (`activeLoop.multiCard.enabled=false`).
Enable it for one node with multiple cards, one card per Pod, and one live
lease per card. An optional multi-node extension
(`activeLoop.multiNode.enabled=true`, also default off) keeps one admission
authority inside one cluster and requires a shared telemetry volume visible on
every node. N cards per Pod, multiple clusters, high availability, and real
NVIDIA DRA, real multi-node GPU, or claim-grade validation are not supported.

Generate multi-card inputs by replacing `--card` with `--multi-card`:

```bash
bash deploy/active-loop/bootstrap.sh generate \
  --namespace gpu-reconcile-system \
  --release gpu-reconcile-scheduler \
  --node node-a \
  --multi-card \
  --device-class gpu-reconcile \
  --dra-driver-name dra.gpu-reconcile.io \
  --claim-prefix gpu-reconcile \
  --baseline-card gpu-0 \
  --baseline-card gpu-1 \
  --scheduler-name gpu-reconcile-scheduler \
  --scheduler-image registry.k8s.io/kube-scheduler:v1.35.8@sha256:<kube-scheduler-digest> \
  --output-dir ./active-loop-install \
  --telemetry-host-path /var/lib/gpu-reconcile/telemetry \
  --webhook-object-selector-label gpu-reconcile/webhook-inject=true \
  --extender-digest sha256:<extender-digest> \
  --lease-controller-digest sha256:<observer-digest> \
  --lease-gate-controller-digest sha256:<gate-controller-digest> \
  --collector-digest sha256:<collector-digest>
```

The generated values set `activeLoop.node`, leave `activeLoop.card` empty,
write `activeLoop.multiCard.{enabled,deviceClass,driverName,claimPrefix}`, and
render per-card `activeLoop.observer.deviceReleaseBaselines`. Set
`activeLoop.multiCard.deviceMapExistingConfigMap` to an existing ConfigMap
with the strict device mapping; admission mounts it and receives `-device-map`.

For multi-node mode leave `activeLoop.node` empty, set
`activeLoop.multiNode.enabled=true`, provide `activeLoop.multiNode.nodeZones`
when Pods use zone node selectors, and use a telemetry volume visible on every
node. Use
`--baseline-file FILE` for a JSON map that carries `uuid` and `pci_address` per
card; with no baseline flags the map is empty and the observer keeps the
global baseline flags. The lease-gate controller receives `-multi-card`,
`-claim-driver`, `-claim-device-class`, `-claim-attribute-domain`, and
`-claim-prefix` and creates exact ResourceClaims through the external DRA
driver. `activeLoop.multiCard.attributeDomain` defaults to
`gpu-reconcile.io` and can be set in values for another provider. The chart does not install a
DRA driver; install the DeviceClass and driver first. The scheduler manifests
include `resourceclaims/status` `update`/`patch` RBAC for Kubernetes 1.35 DRA.

The read-only preflight checks the multi-card CRDs, DeviceClass, ResourceSlice
driver discovery, observer baselines, and generated scheduler RBAC; it prints a
manual reminder for the multi-card node and does not validate real NVIDIA DRA,
real GPU hardware, or claim-grade behavior.

Optionally enable the read-only panel (`activeLoop.panel.enabled=true`, default
off). It uses the existing root image with the `panel` subcommand and a
ClusterIP Service only, reading the `read_only` reader token from the
credentials Secret. Forward it after install:

```bash
kubectl -n gpu-reconcile-system port-forward service/gpu-reconcile-scheduler-panel 8080:8080
```

The chart does not install kube-scheduler. Use one of two modes:

1. **Dedicated scheduler.** Apply the generated `scheduler/` manifests. The
   Deployment `active-loop-scheduler` uses
   `schedulerName: gpu-reconcile-scheduler`, `--leader-elect=false`, and the
   extender URL
   `http://<fullname>.<namespace>.svc.cluster.local:8080/extender`. Its RBAC
   includes read-only `resource.k8s.io` access for Kubernetes 1.35. See
   [`deploy/scheduler/active-loop/README.md`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/deploy/scheduler/active-loop/README.md).
2. **Existing scheduler.** Pass `--skip-scheduler`, add the profile and
   extender block to the existing `KubeSchedulerConfiguration`, and grant the
   same RBAC. See the
   [scheduler profile section](../integrations/kube-scheduler-extender.md#activeloop-profile-and-rbac).

After Helm finishes, check the workloads and run a smoke Pod through the
webhook:

```bash
kubectl -n gpu-reconcile-system get pods
kubectl -n gpu-reconcile-system get svc \
  gpu-reconcile-scheduler \
  gpu-reconcile-scheduler-admission \
  gpu-reconcile-scheduler-lease-gate-controller
```

Create a Pod labeled `gpu-reconcile/webhook-inject: "true"` that requests
`nvidia.com/gpu: "1"` and uses an image the cluster can pull. Confirm the
webhook adds `schedulerName: gpu-reconcile-scheduler` and the scheduling gate,
the gate controller reserves a lease, and the scheduler binds the Pod. Without
real GPU hardware or a matching collector snapshot, use the synthetic kind run
`bash test/e2e/active-loop/run.sh`; it uses synthetic telemetry and is not
claim-grade GPU evidence. The smoke sequence verifies wiring only, not
throughput or HA.

Every active-loop image must be digest-pinned, either with a component
`image.digest` value or a `repository@sha256:<64-hex>` reference:

```yaml
activeLoop:
  enabled: true
  node: node-a
  card: node-a/card-0
  schedulerName: gpu-reconcile-scheduler
  credentials:
    existingSecret: gpu-reconcile-active-loop
  telemetry:
    hostPath: /var/lib/gpu-reconcile/telemetry
    declaredSource: static-capacity
  leaseGateController:
    webhook:
      caBundle: <base64-ca-bundle>
      tls:
        existingSecret: gpu-reconcile-webhook-tls

image:
  repository: registry.example/gpu-reconcile-scheduler
  digest: sha256:<extender-digest>
leaseController:
  image:
    repository: registry.example/gpu-reconcile-scheduler
    digest: sha256:<lease-controller-digest>
leaseGateController:
  image:
    repository: registry.example/gpu-reconcile-scheduler
    digest: sha256:<lease-gate-controller-digest>
collector:
  image:
    repository: registry.example/gpu-reconcile-scheduler
    digest: sha256:<collector-digest>
```

The referenced Secrets are never rendered as plaintext. The credentials Secret
must provide `callers.json`, `owner-token`, `observer-token`, and `reader-token`;
the webhook TLS Secret must provide `tls.crt` and `tls.key` for the webhook
Service DNS names. The chart fails to render when digest pins, node/card
identity, credentials, persistent journal storage, webhook TLS, or the shared
telemetry volume are missing, and rejects shared-token admission in this
profile. `declaredSource` is `static-capacity` for an explicit immutable
capacity declaration, or `allocator` with an explicit declared view that
supplies allocator identity and a fresh timestamp. The chart defaults are in
`deploy/helm/gpu-reconcile-scheduler/values.yaml`.

## Kustomize alternative (admission)

A kustomize base and dev overlay provide the same single-writer admission
contract without Helm: one replica, `Recreate` rollout, ReadWriteOnce PVC,
trusted snapshot ConfigMap mount, bearer-token Secret, audit log, and 24h
retention. Create the namespace, auth Secret, and snapshot ConfigMap first:

```bash
kubectl create namespace gpu-reconcile-system
kubectl -n gpu-reconcile-system create secret generic \
  gpu-reconcile-scheduler-admission-auth \
  --from-literal=token="$(openssl rand -hex 16)"
kubectl -n gpu-reconcile-system create configmap \
  gpu-reconcile-scheduler-admission-snapshot \
  --from-file=snapshot.json=/path/to/snapshot.json
kubectl apply -k deploy/kustomize/overlay/dev-admission
```

For named callers and TLS, use the hardened overlay: create a Secret named
`gpu-reconcile-scheduler-admission-auth-config` with key `callers.json` and a
TLS Secret named `gpu-reconcile-scheduler-admission-tls` with `tls.crt`/`tls.key`,
then `kubectl apply -k deploy/kustomize/overlay/dev-admission-hardened`. It
removes the shared token env, passes `-auth-config`, mounts TLS, and switches
probes/annotations to HTTPS.

The base uses image tag `0.0.8` and the release image is published at
`ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler`; confirm the digest-pinned
reference in the [release record](../operations/releases/v0.0.8.md) before use,
and point your overlay or `kubectl set image` at a registry the cluster can pull. Kustomize does not
annotate the PVC to survive deletion, so back up the journal and audit file
before removing it. See `deploy/kustomize/admission/README.md` in the
repository for details and `bash hack/verify-kustomize.sh` for the local render
check. Kustomize remains a legacy admission-only sample and is not a
closed-loop installation claim; use Helm `activeLoop` for the closed loop.
The existing `deploy/kustomize/base` and `overlay/dev` remain the extender
deployment path.

## Install

```bash
helm upgrade --install gpu-reconcile-scheduler \
  deploy/helm/gpu-reconcile-scheduler \
  --namespace gpu-reconcile-system \
  -f values.yaml
```

## Verify

The image is distroless and has no shell or `wget`; verify through a port
forward:

```bash
kubectl -n gpu-reconcile-system get pods
kubectl -n gpu-reconcile-system port-forward service/gpu-reconcile-scheduler 8080:8080 &
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/metrics | grep -E 'extender_requests_total|admission_requests_total'
```

In extender mode, point kube-scheduler at the Service with the configuration
in [kube-scheduler extender](../integrations/kube-scheduler-extender.md). In
admission mode, call `/admit`, `/reserve`, `/complete`, `/abort`, `/activate`,
`/unreserve`, `/heartbeat`, and `/status` as documented in
[CLI](../integrations/cli.md).

## Pitfalls

- **Image references must match your registry.** The v0.0.8 images are
  published at `ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler`; activeLoop
  requires the digest-pinned values from the
  [release record](../operations/releases/v0.0.8.md). Override the image
  references for a mirror or another registry.
- **A green `/readyz` is not a working GPU path.** With no telemetry source,
  the extender is ready but every GPU filter request returns `no_cards` or an
  error. Mount a source or enable the collector.
- **The collector image uses its component tag.** Set
  `collector.image.repository=ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler`
  and `collector.image.tag=collector-0.0.8` or a verified digest; the chart
  still requires an admin Secret.
- **The extender is node-level.** It does not enforce a card; see
  [device enforcement](../architecture/device-enforcement.md).
- **File admission mode is single-writer, not HA.** A chart-created journal
  PVC is annotated `helm.sh/resource-policy: keep` by default; back up and
  restore the journal before recreating the release, and do not scale replicas
  above one. The opt-in etcd mode supports multiple replicas with election and
  transaction fencing, but it has local render/unit evidence only; it has not
  been validated on a real cluster and makes no HA claim. No CRD or admission
  webhook is included. Etcd mode has no shipped backup/restore workflow or
  shared audit sink yet; stop writers and take an external etcd snapshot you
  own until those are implemented. See the [roadmap](../../ROADMAP.md).
