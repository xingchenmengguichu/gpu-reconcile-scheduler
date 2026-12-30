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
collector secret, `collector.tokenKey`); `/admin/config` and `/admin/audit`
continue to require `tokenKey`. The token is compared in constant time and is
not written to the chart values. The admin listener stays on plain HTTP by
default; set `admin.tls.enabled=true` and `admin.tls.secretName` (a TLS Secret
with `tls.crt`/`tls.key`) to serve it over TLS. When admin TLS is enabled, the
chart collector uses an `https://` push URL by default; mount a private CA with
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
