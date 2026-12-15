# Install on Kubernetes

The Helm chart is a deployment skeleton for the extender, not a one-command
production install. This page lists the prerequisites and the two ways to give
the extender a telemetry source. The repository does not publish registry
images; v0.0.6 is a published release with archived images, not a registry push.

## Prerequisites

- A Kubernetes cluster and Helm 3.
- An extender image you built and pushed to a registry the cluster can pull:
  `deploy/images/Dockerfile.extender`.
- A telemetry source: a mounted snapshot file, a per-node directory, or the
  optional collector DaemonSet with an image built from
  `deploy/images/Dockerfile.collector`.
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

The same Secret is used by the extender admin listener and the collector. The
token is compared in constant time and is not written to the chart values.

## Values

A minimal values file with a mounted snapshot and the admin listener:

```yaml
image:
  repository: registry.example/gpu-reconcile-scheduler
  tag: 0.0.6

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

## Install

```bash
helm upgrade --install gpu-reconcile-scheduler \
  deploy/helm/gpu-reconcile-scheduler \
  --namespace gpu-reconcile-system \
  -f values.yaml
```

## Verify

```bash
kubectl -n gpu-reconcile-system get pods
kubectl -n gpu-reconcile-system exec deploy/gpu-reconcile-scheduler -- \
  wget -qO- http://127.0.0.1:8080/readyz
kubectl -n gpu-reconcile-system exec deploy/gpu-reconcile-scheduler -- \
  wget -qO- http://127.0.0.1:8080/metrics | grep extender_requests_total
```

Point kube-scheduler at the Service with the configuration in
[kube-scheduler extender](../integrations/kube-scheduler-extender.md).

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
- **One replica.** There is no leader election, CRD, or admission webhook;
  lease persistence is opt-in via the single-writer journal, `recover`, and
  the `serve` admission API (Helm `admission.enabled` uses a ReadWriteOnce
  PVC and requires `admission.telemetry.snapshotPath` or `snapshotDir` mounted
  into the pod). There is no multi-host HA or distributed fencing. See the
  [roadmap](../../ROADMAP.md).
