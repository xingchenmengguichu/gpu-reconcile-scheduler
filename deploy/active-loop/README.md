# Active-loop first-install generator and preflight

`bootstrap.sh` prepares first-install inputs for the Helm `activeLoop` profile:
named caller credentials, webhook TLS material, a values file, and optional
kube-scheduler manifests. It writes files only under `--output-dir` and never
talks to a cluster. `preflight.sh` then runs read-only `kubectl` checks before
and after applying the resources.

The chart remains the installer. These scripts do not replace the Helm release,
do not apply manifests, and do not create a second control path. The install
steps are in [Install on Kubernetes](../../docs/getting-started/install.md);
the optional scheduler details are in
[deploy/scheduler/active-loop/README.md](../scheduler/active-loop/README.md).

## Generate

```bash
bash deploy/active-loop/bootstrap.sh generate \
  --namespace gpu-reconcile-system \
  --release gpu-reconcile-scheduler \
  --node node-a \
  --card node-a/card-0 \
  --scheduler-name gpu-reconcile-scheduler \
  --scheduler-image registry.k8s.io/kube-scheduler:v1.35.8@sha256:<64-hex-digest> \
  --output-dir ./active-loop-install \
  --telemetry-host-path /var/lib/gpu-reconcile/telemetry \
  --journal-pvc active-loop-journal \
  --webhook-object-selector-label gpu-reconcile/webhook-inject=true \
  --extender-digest sha256:<extender-64-hex> \
  --lease-controller-digest sha256:<observer-64-hex> \
  --lease-gate-controller-digest sha256:<gate-64-hex> \
  --collector-digest sha256:<collector-64-hex>
```

Pass `--skip-scheduler` when reusing an existing scheduler or adding only the
profile. Pass `--telemetry-pvc CLAIM` instead of `--telemetry-host-path PATH`
for shared PersistentVolumeClaim storage. Omit a digest flag to generate a
`REPLACE_ME_*` placeholder; replace it in `values-active-loop.yaml` before
`helm upgrade --install`.

### Multi-card DRA generation

The default single-card flow is unchanged. For the experimental multi-card DRA
mode, replace `--card` with `--multi-card`:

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
  --baseline-used-mib 0 \
  --baseline-used-slices 0 \
  --scheduler-image registry.k8s.io/kube-scheduler:v1.35.8@sha256:<kube-scheduler-digest> \
  --output-dir ./active-loop-install \
  --telemetry-host-path /var/lib/gpu-reconcile/telemetry \
  --extender-digest sha256:<extender-digest> \
  --lease-controller-digest sha256:<observer-digest> \
  --lease-gate-controller-digest sha256:<gate-controller-digest> \
  --collector-digest sha256:<collector-digest>
```

`--multi-card` writes `activeLoop.multiCard.enabled=true` with the device
class, DRA driver name, and claim prefix, leaves `activeLoop.card` empty, and
requires `--node`. `--baseline-card CARD` is repeatable and writes per-card
`used_mib`/`used_slices` baselines; use `--baseline-file FILE` for a JSON map
that also carries `uuid` or `pci_address` per card:

```json
{"gpu-0": {"used_mib": 0, "used_slices": 0, "uuid": "GPU-...", "pci_address": "0000:01:00.0"}}
```

With no baseline flags the generated `activeLoop.observer.deviceReleaseBaselines`
map is empty and the observer keeps the global
`deviceReleaseBaselineUsedMiB`/`deviceReleaseBaselineUsedSlices` values.
`--baseline-file` and `--baseline-card` are mutually exclusive. A
generated multi-card deployment needs an external DRA driver, a DeviceClass,
the Kubernetes 1.35 DRA CRDs, and the generated scheduler RBAC; the chart and
these scripts never install or bundle an NVIDIA DRA driver.

The scheduler image is always supplied by the caller and must be digest-pinned
(`repository:tag@sha256:<64 lowercase hex>`). The repository never carries a
default scheduler image or a hardcoded kind configuration.

## Generated files

| Path | Contents |
|---|---|
| `callers.json` | Named `owner` creator, `observer` with `evidence_observer: true`, and `reader` with `read_only: true` |
| `owner-token`, `observer-token`, `reader-token` | Random bearer tokens matching the callers |
| `ca.crt`, `webhook.crt`, `webhook.key` | Webhook CA certificate, server certificate, and server key |
| `credentials-secret.yaml` | Secret with `callers.json`, `owner-token`, `observer-token`, and `reader-token` |
| `webhook-tls-secret.yaml` | TLS Secret with `tls.crt` and `tls.key` |
| `values-active-loop.yaml` | Chart values referencing the two Secrets by name |
| `scheduler/*.yaml` | Optional ConfigMap, RBAC, and Deployment for `active-loop-scheduler` |

The output directory is mode `0700` and each file is mode `0600`. Tokens and
private keys are never printed to stdout or stderr, and the values file contains
neither. Use a new empty directory for each run; the script refuses to overwrite
a non-empty directory. The CA private key is discarded after signing, so rotate
by generating a new directory and updating the Secret and `caBundle` together.

## Certificate and Service contract

The webhook Service name is `<fullname>-lease-gate-controller` in the release
namespace. Its full DNS names are
`<fullname>-lease-gate-controller.<namespace>.svc` and
`<fullname>-lease-gate-controller.<namespace>.svc.cluster.local`. The generated
server certificate carries both names as SANs. `values-active-loop.yaml` sets
`activeLoop.leaseGateController.webhook.caBundle` to the single-line base64 of
`ca.crt`, and the chart writes that bundle into the `MutatingWebhookConfiguration`.

The credentials Secret must keep all four keys. The `read_only` caller is not
optional for the active loop: the strict extender and the observer read
`/status` and `/live-leases` with the reader token, while the gate controller
uses the owner token and the observer uses the observer token for evidence.

## Values decisions

- `activeLoop.telemetry.hostPath` and `activeLoop.telemetry.existingClaim` are
  written explicitly. The chart default for `hostPath` is empty; choose one and
  leave the other empty. A `hostPath` directory must be writable by UID/GID 65532
  because the collector runs as 65532. With `--telemetry-pvc`, preflight checks
  that the claim exists and is Bound.
- `activeLoop.admission.persistence.existingClaim` is set by `--journal-pvc`.
  Without it, the chart creates `<fullname>-admission` and retains it on
  uninstall; a later reinstall must adopt the retained claim with
  `existingClaim`.
- `objectSelector` defaults to `gpu-reconcile/webhook-inject=true`. Opt in Pods
  with that label instead of sending every Pod in the namespace through the
  fail-closed webhook. Change or clear it in values if other labels are used.
- Image fields are separate repository and digest values. The chart rejects
  malformed or missing digests at render time.

## Preflight

`preflight.sh` performs read-only checks only (`kubectl get`). It never applies,
creates, patches, or deletes resources.

```bash
bash deploy/active-loop/preflight.sh \
  --namespace gpu-reconcile-system \
  --release gpu-reconcile-scheduler \
  --node node-a \
  --output-dir ./active-loop-install \
  --scheduler-deployment active-loop-scheduler
```

The check verifies the namespace and node exist; the credentials Secret carries
the four keys and its tokens match the `owner`, `evidence_observer`, and
`read_only` caller roles; the local `callers.json` and token files match the
Secret; the webhook certificate covers both Service DNS names, matches
`tls.key`, and verifies against the expected CA (`ca.crt`/`--ca-file` or values
`caBundle`); and the scheduler Deployment exists and is available. Pass
`--skip-scheduler-check` or `--scheduler-deployment NAME` when reusing an
existing scheduler. Telemetry and journal PVCs are checked for `Bound`; a
`hostPath` prints an explicit manual check because `kubectl` cannot inspect node
filesystem permissions.

When the values enable `activeLoop.multiCard.enabled=true` (or `--multi-card`
is passed), the read-only preflight also checks:

- the observer baselines map is non-empty and carries valid card entries;
- the `resourceclaims.resource.k8s.io`, `resourceslices.resource.k8s.io`, and
  `deviceclasses.resource.k8s.io` CRDs exist;
- the configured `DeviceClass` exists and at least one `ResourceSlice` for the
  node advertises the configured DRA driver;
- the generated scheduler RBAC includes `resourceclaims/status`
  `update`/`patch` and the generated profile uses the configured
  `schedulerName`; when reusing an existing scheduler, preflight prints a
  manual check instead of claiming it verified that scheduler.

These multi-card checks only use `kubectl get`. They verify discovery, not real
NVIDIA DRA, real GPU hardware, or claim-grade behavior, and they print an
explicit reminder for the node's multi-card requirement. The single-card
preflight path is unchanged.

Run `bootstrap.sh preflight --help` for all flags.

## Tests

```bash
bash deploy/active-loop/test.sh
```

The test generates into temporary directories, checks file modes when the
filesystem exposes POSIX modes, validates caller roles, Secret keys, certificate
SANs and CA chains, values fields, scheduler manifests, multi-card generation
and preflight checks, and stdout hygiene. It uses a fake `kubectl` to check
positive and negative preflight paths without Docker, kind, or a real cluster.
