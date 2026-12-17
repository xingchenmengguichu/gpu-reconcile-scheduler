# Install on Kubernetes

The Helm chart is a deployment skeleton for the extender or the single-writer
admission service, not a one-command production install. This page lists the
prerequisites and how to give either mode its telemetry source. The repository
does not publish registry images; v0.0.6 is a published release with archived
images, not a registry push.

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

## Build the extender image

```bash
docker build -f deploy/images/Dockerfile.extender \
  -t registry.example/gpu-reconcile-scheduler:0.0.6 .
docker push registry.example/gpu-reconcile-scheduler:0.0.6
```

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
  tag: 0.0.6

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
  tag: 0.0.6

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

The admission service is single-writer and single-replica; it has no leader
election, distributed fencing, or HA. TLS is optional but recommended outside
a trusted development network. Admission mode also enables the append-only
audit log at `/var/lib/gpu-reconcile/events.jsonl` on the same PVC by default
(`admission.auditLog`) and compacts terminal leases after 24h
(`admission.retention`); see [the audit log](../operations/audit-log.md).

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

The base uses placeholder image tag `0.0.6`; point your overlay or
`kubectl set image` at a registry the cluster can pull. Kustomize does not
annotate the PVC to survive deletion, so back up the journal and audit file
before removing it. See `deploy/kustomize/admission/README.md` in the
repository for details and `bash hack/verify-kustomize.sh` for the local render
check.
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

- **No published image.** A stock `helm install` points at a registry that
  does not serve the chart's default tags. Override the image.
- **A green `/readyz` is not a working GPU path.** With no telemetry source,
  the extender is ready but every GPU filter request returns `no_cards` or an
  error. Mount a source or enable the collector.
- **The collector image is not published either.** Build it, push it, and set
  `collector.image`; the chart requires an admin Secret.
- **The extender is node-level.** It does not enforce a card; see
  [device enforcement](../architecture/device-enforcement.md).
- **Admission mode is single-writer, not HA.** A chart-created journal PVC is
  annotated `helm.sh/resource-policy: keep` by default; back up and restore the
  journal before recreating the release, and do not scale replicas above one.
- **One replica.** There is no leader election, CRD, or admission webhook;
  lease persistence is opt-in via the single-writer journal, `recover`, and
  the `serve` admission API (Helm `admission.enabled` uses a ReadWriteOnce
  PVC and requires `admission.telemetry.snapshotPath` or `snapshotDir` mounted
  into the pod). There is no multi-host HA or distributed fencing. See the
  [roadmap](../../ROADMAP.md).
