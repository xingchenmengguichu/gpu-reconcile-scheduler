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
reference. Rendering fails when the digest, node/card identity, credentials,
persistent journal storage, webhook TLS, or telemetry volume is missing.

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

The named-caller file must contain a non-observer creator, an
`evidence_observer` caller, and a `read_only` caller. Shared-token admission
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

The webhook renders `-webhook-scheduler-name`, `-webhook-enforce-scheduler`,
optional `-webhook-exemption-label`, and a positive `-unscheduled-timeout` on
the lease-gate controller. The controller image must accept these flags.
Because `failurePolicy: Fail` blocks matching Pod creates while the webhook is
unavailable, configure `objectSelector` with an explicit opt-in label when
other Pods share the selected namespaces, or set an exemption label for Pods
that must bypass enrollment.

### Telemetry and declared source

The collector writes `<activeLoop.telemetry.mountPath>/<snapshotFile>`
atomically on the shared `hostPath` or `existingClaim` volume. Admission,
extender, and observer mount the same volume read-only. The host directory must
be writable by UID/GID 65532 when using `hostPath`.

`activeLoop.collector.source` is `nvidia-smi` (six-column query with UUID and
PCI identity) or `dcgm` (`dcgmURL` required; optional token Secret and CA).
`activeLoop.telemetry.declaredSource` is `static-capacity` or `allocator`.
`allocator` requires `activeLoop.collector.declaredFile`. The collector renders
`-declared-source=<declaredSource>` (static capacity fills an explicit total
when no declared file is supplied; allocator state requires the declared file
with identity, epoch, sequence, and timestamp). Strict admission and extender
validate the explicit source and allocator freshness directly from the shared
snapshot.

## Legacy modes

Without `activeLoop.enabled`, the chart preserves the extender, admission file,
etcd admission, lease-controller, collector, reservation-controller, and
placement-controller values documented in `values.yaml`. Legacy validation and
render fixtures are unchanged.
