# Telemetry collector

The extender reads a telemetry snapshot keyed by node. A collector can push
one node's snapshot to the admin listener instead of requiring a shared
ReadWriteMany volume. This page covers the shipped push path and the Helm
DaemonSet template.

## Prerequisites

- The extender runs with `-admin-addr`, `-admin-token`, and `-telemetry-dir`.
  The directory is where the admin endpoint writes each node's file.
- The collector image contains both `nvidia-smi` and
  `gpu-reconcile-scheduler`. The repository ships
  `deploy/images/Dockerfile.collector`; it does **not** publish the image
  because the release is paused. Build and push it to a registry you control,
  then set `collector.image.repository` and `collector.image.tag`.
- The admin token is in a Secret. The chart reads it through
  `collector.existingSecret` and `collector.tokenKey`.

## One push

```bash
export EXTENDER_ADMIN_TOKEN="$(cat /path/to/admin-token)"
gpu-reconcile-scheduler telemetry collect \
  -input /tmp/gpu.csv \
  -output /tmp/snapshot.json \
  -node "$NODE_NAME" \
  -push-url "http://gpu-reconcile-scheduler:9091/admin/telemetry" \
  -push-token-env EXTENDER_ADMIN_TOKEN
```

The command writes the snapshot locally and then POSTs the same JSON to the
admin endpoint. The endpoint appends its own deterministic file name, validates
that every card belongs to `node`, and writes atomically. The token comes from
the environment variable named by `-push-token-env`; the flag never contains
the token.

`-push-timeout` defaults to 10 seconds. A non-2xx response fails the command
with the status code.

## Helm DaemonSet

```yaml
admin:
  enabled: true
  existingSecret: gpu-reconcile-admin
  tokenKey: token
collector:
  enabled: true
  image:
    repository: registry.example/gpu-reconcile-collector
    tag: v0.0.6
  existingSecret: gpu-reconcile-admin
  interval: 5s
  nodeSelector:
    nvidia.com/gpu.present: "true"
  tolerations:
    - key: nvidia.com/gpu
      operator: Exists
      effect: NoSchedule
```

The DaemonSet runs a shell loop: `nvidia-smi` writes a CSV, the binary
converts and pushes it, then `sleep interval`. The chart fails to render if
`collector.enabled` is true without `admin.enabled` and an admin Secret.

## What the shipped collector does not report

`nvidia-smi` does not expose allocator or sharing state. The shipped CSV has
four fields, so the snapshot reports `used_slices: 0` and no
`declared_free_mib`. Consequences:

- The slice feasibility check treats every card as empty. A deployment that
  admits by slice needs an allocator-aware collector.
- `reconcile_gap_mib` is zero with this collector, so the gap alert cannot
  fire from this path.
- The measured free-memory check and the sample-age check still work.

A collector that knows the allocator view can add `used_slices` and
`declared_free_mib` to the snapshot; the parser accepts both. It can also add
`sensitive_used_mib` when it can attribute memory to sensitive pods.

## Security and failure behavior

- The admin listener is a separate port. Keep it on a ClusterIP Service and
  restrict it with `networkPolicy.enabled` plus `adminFrom`; do not expose it
  through a public ingress.
- The token is shared, not per-node. Any token holder can overwrite any node's
  file. This is an operator network, not a multi-tenant control plane.
- A failed push exits non-zero; the shell loop continues on the next interval.
  A malformed snapshot is rejected with HTTP 400 and is not written.
- The extender catalog re-parses a file when its mtime or size changes. An
  atomic rename by the admin endpoint is enough; there is no watch.

## Verify

```bash
kubectl logs -l app.kubernetes.io/component=collector
kubectl exec deploy/gpu-reconcile-scheduler -- \
  wget -qO- http://127.0.0.1:8080/metrics | grep telemetry_ingest_total
```

The `telemetry_ingest_total{result="ok"}` counter increments after each
accepted push. A `rejected` result means the node name, card ownership, or
snapshot values failed validation.

## Boundary

- The chart and Dockerfile are shipped; the image is not. A stock
  `collector.enabled=true` needs a registry you control.
- The kind e2e exercises the extender and scheduler, not the collector
  DaemonSet. The push path is covered by unit tests in `internal/cli`.
- There is no HA collector or aggregator. Each node pushes independently to
  the single extender admin listener.
