# Telemetry collector

The extender reads a telemetry snapshot keyed by node. A collector can push
one node's snapshot to the admin listener instead of requiring a shared
ReadWriteMany volume. This page covers the shipped push path, the optional
declared view, and the Helm DaemonSet template.

## Prerequisites

- The extender runs with `-admin-addr`, `-admin-token`, and `-telemetry-dir`;
  setting `-admin-ingest-token` (or Helm `admin.ingestTokenKey`) gives the
  collector an ingest-only credential that cannot read audit or change config.
  The directory is where the admin endpoint writes each node's file.
- The collector image contains both `nvidia-smi` and
  `gpu-reconcile-scheduler`. The repository builds it from
  `deploy/images/Dockerfile.collector` and publishes it as part of the
  five-image release matrix. v0.0.8 is available at
  `ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler:collector-0.0.8`; the
  verified digest is in the [v0.0.8 release record](releases/v0.0.8.md). Set
  `collector.image.repository` and either `collector.image.tag` or
  `collector.image.digest` to the image you deploy.
- The admin token is in a Secret. The chart reads `collector.existingSecret`
  and `collector.tokenKey`; an empty `collector.existingSecret` falls back to
  `admin.existingSecret`. When `admin.ingestTokenKey` is set and the shared
  admin Secret is used, the collector defaults to that ingest key and exports
  it as `EXTENDER_ADMIN_INGEST_TOKEN`; `collector.tokenKey` overrides it.

## One push

```bash
export EXTENDER_ADMIN_INGEST_TOKEN="$(cat /path/to/ingest-token)"
gpu-reconcile-scheduler telemetry collect \
  -input /tmp/gpu.csv \
  -output /tmp/snapshot.json \
  -node "$NODE_NAME" \
  -push-url "http://gpu-reconcile-scheduler:9091/admin/telemetry" \
  -push-token-env EXTENDER_ADMIN_INGEST_TOKEN
```

If the extender runs without `-admin-ingest-token`, use
`EXTENDER_ADMIN_TOKEN` with the admin token instead.

The admin endpoint requires the `node` query parameter. The CLI appends
`node=<node>` when the URL has no node query, accepts an explicit node query
that matches `-node`, and rejects a mismatch. `-node` is required for every
collection so card IDs are globally unique across nodes; an explicit
`?node=$NODE_NAME` is still accepted.

The collector generates card IDs as `<node>/card-<index>` (for example
`node-a/card-0`). This keeps the same GPU index on different nodes distinct
when snapshot directories are merged; it is not stable across GPU reordering
or MIG mode changes. A snapshot with no node is rejected.

The command writes the snapshot locally and then POSTs the same JSON to the
admin endpoint. The endpoint appends its own deterministic file name, validates
that every card belongs to `node`, and writes atomically. The token comes from
the environment variable named by `-push-token-env`; the flag never contains
the token.

When the admin listener uses TLS (`-admin-addr` with `-admin-tls-cert` and
`-admin-tls-key`, or Helm `admin.tls.enabled=true`), use an `https://`
`-push-url`. For a private CA, pass `-push-ca <pem>` (PEM bundle, requires an
https URL); the collector still verifies certificates unless that bundle or
the system roots trust them. If the admin listener also requires client
certificates (`-admin-client-ca`/Helm `admin.tls.clientCASecret`), the push
client needs a trusted client certificate; the shipped collector push flags do
not configure one, so use an mTLS-capable sidecar or keep admin mTLS off for
collector paths.

`-push-timeout` defaults to 10 seconds. A non-2xx response fails the command
with the status code.

Each snapshot carries a sample timestamp. `-sampled-at <unix-ms>` sets it
explicitly; when the flag is omitted, the parser/CLI record a conservative
collection timestamp rather than a later post-parse clock, so slow conversion
or push work cannot make an older sample look fresher. Generated and explicit
timestamps must be positive; the admin endpoint and gate policy reject future
timestamps. The Helm DaemonSet invokes the same `telemetry collect` command and
inherits this default behavior.

## Declared view and slices

`nvidia-smi` reports total, used, and free memory; it does not report the
allocator's declared channel or the slice occupancy. A component that knows
that state can write a small JSON file and pass it with `-declared-file`:

```json
{
  "cards": {
    "node-a/card-0": {"declared_free_mib": 6144, "used_slices": 2, "sensitive_used_mib": 512},
    "node-a/card-1": {"declared_free_mib": 7168, "used_slices": 1}
  }
}
```

The collector merges the file into the parsed snapshot before writing and
pushing. Rules:

- Every card ID must exist in the nvidia-smi output; an unknown ID is an error.
- `declared_free_mib` must be within `0..memory_mib`.
- `used_slices` must be within `0..slice_count`.
- `sensitive_used_mib` must be within `0..used_mib` and `0..memory_mib`.
- A field or a card that is omitted keeps the nvidia-smi fallback (`declared =
  free`, `used_slices = 0`, `sensitive_used_mib = 0`).
- Unknown JSON fields are rejected.

With this file, `reconcile_gap_mib` and the slice feasibility check see the
allocator view. Without it, the shipped collector still reports a zero gap and
zero used slices.

## Readiness

The extender can be used for the card API without any telemetry source. A
deployment that points kube-scheduler at `/extender` should add
`-require-telemetry` (for example through `extraArgs`) so `/readyz` returns 503
when neither `-telemetry-snapshot` nor `-telemetry-dir` is configured. When a
source is configured, `/readyz` parses it and aligns with ownership-filtered
and disabled-gate decision behavior: with the gate enabled it requires at least
one fresh lease-owned card (applying `-ownership-file` when set), returning 503
if every card is stale or filtered out; a disabled gate does not fail readiness
solely because cards are stale. Without the flag or a configured source,
`/readyz` is green and every GPU filter request fails with `no_cards`.

## Helm DaemonSet

```yaml
admin:
  enabled: true
  existingSecret: gpu-reconcile-admin
  tokenKey: token
collector:
  enabled: true
  image:
    repository: ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler
    tag: collector-0.0.8
  existingSecret: gpu-reconcile-admin
  interval: 5s
  declaredFile: /etc/gpu-reconcile/declared.json
  # Optional for an https admin endpoint with a private CA; the chart passes
  # -push-ca <path>. Mount the CA with extraVolumes/extraVolumeMounts.
  # pushCA: /etc/gpu-reconcile/ca.pem
  extraVolumes:
    - name: declared
      configMap:
        name: gpu-reconcile-declared
  extraVolumeMounts:
    - name: declared
      mountPath: /etc/gpu-reconcile
      readOnly: true
  nodeSelector:
    nvidia.com/gpu.present: "true"
  tolerations:
    - key: nvidia.com/gpu
      operator: Exists
      effect: NoSchedule
```

The DaemonSet runs a shell loop: `nvidia-smi` writes a CSV, the binary
converts, optionally merges the declared view, and pushes it, then
`sleep interval`. The chart fails to render if `collector.enabled` is true
without `admin.enabled`, an admin Secret, and an explicit
`collector.image.repository` plus `collector.image.tag` or
`collector.image.digest`. The v0.0.8 collector image is published on
`ghcr.io`; the chart does not inject a default image.

When `admin.enabled` is true and neither `telemetry.snapshotPath` nor
`telemetry.snapshotDir` is set, the chart mounts an `emptyDir` at
`admin.telemetryDir` (default `/var/lib/gpu-reconcile/telemetry`) and passes
`-telemetry-dir`; the admin endpoint writes each node's snapshot there and the
standard extender reads the same directory. Supply `extraVolumes` and
`extraVolumeMounts` for a shared or persistent directory. With the default
chart `pushURL`, `collector.enabled` is rejected when `telemetry.snapshotPath`
is set because admin ingestion needs a writable telemetry directory; use
`telemetry.snapshotDir` or set an explicit `collector.pushURL` instead. The
chart no longer hardcodes `-margin-mib` or `-max-age`; set them through the
`-config` ConfigMap or `extraArgs` (the binary defaults are 512 MiB and 10s).
The collector `securityContext` is a value so a custom image can override the
non-root read-only defaults.

## What the shipped collector does not report

Without a `-declared-file`, the CSV has four fields, so the snapshot reports
`used_slices: 0` and no `declared_free_mib`. Consequences:

- The slice feasibility check treats every card as empty. A deployment that
  admits by slice needs an allocator-aware declared view.
- `reconcile_gap_mib` is zero with this collector, so the gap alert cannot
  fire from this path.
- The measured free-memory check and the sample-age check still work.

The declared view carries `declared_free_mib`, `used_slices`, and
`sensitive_used_mib`. The nvidia-smi CSV has no process attribution, so the
collector cannot derive `sensitive_used_mib` from it; an allocator view may
supply the value and the parser validates and preserves it.

## Security and failure behavior

- The admin listener is a separate port. Keep it on a ClusterIP Service and
  restrict it with `networkPolicy.enabled` plus `adminFrom`; do not expose it
  through a public ingress.
- With the default shared token or an unscoped ingest identity, any token holder
  can overwrite any node's file. An `ingest` identity in `-admin-auth-config`
  may declare a `nodes` allow-list; posting a snapshot for a node outside that
  list returns `403` before a file is written. This is static per-node scoping,
  not full RBAC or token rotation, and it is an operator network, not a
  multi-tenant control plane.
- A failed push exits non-zero; the collect script logs the failure and
  retries on the next interval without exiting. A malformed snapshot is
  rejected with HTTP 400 and is not written; the same retry applies. A failed
  `nvidia-smi` call is also logged and retried, and its stderr is forwarded to
  the pod log.
- The standard extender catalog reads snapshot bytes on each standard request
  and re-parses only when the content SHA-256 digest changes; a same-size,
  same-mtime rewrite is still detected. An atomic rename by the admin endpoint
  is recommended; there is no watch.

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

- The chart, Dockerfile, and five-image release matrix are shipped; v0.0.8
  publishes the collector image on `ghcr.io`. A stock
  `collector.enabled=true` still requires an explicit
  `collector.image.repository` and either `collector.image.tag` or
  `collector.image.digest`; the chart fails fast when the repository or both
  tag and digest are empty.
- The kind e2e builds the collector image and runs `telemetry collect` against
  a fixture CSV, then asserts the free snapshot admits and the full snapshot
  rejects with `measured_shortfall` (`test/e2e/kind/collector.sh`). It does
  not run the DaemonSet's `nvidia-smi` loop or a real GPU; the push path is
  also covered by unit tests in `internal/cli`.
- There is no HA collector or aggregator. Each node pushes independently to
  the single extender admin listener.
