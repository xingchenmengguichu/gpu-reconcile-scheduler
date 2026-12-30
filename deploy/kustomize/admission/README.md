# Kustomize legacy admission sample

This directory is a **legacy, admission-only** Kustomize sample. It is not the
supported active-loop installer: the Helm chart `activeLoop` profile installs
the active single-node closed loop (admission, strict lease-aware extender,
lease-gate controller with mutating webhook, observer, and collector) as
described in [ADR 0029](../../../docs/adr/0029-deployable-active-loop.md).
Kustomize renders none of those active-loop components and makes no
closed-loop installation claim.

The admission base is a render sample for the historical single-writer
`serve` shape: one replica, a `Recreate` rollout, a ReadWriteOnce journal PVC,
a mounted trusted snapshot, bearer auth, a bounded fsynced audit log, and 24h
terminal-lease compaction. The image tag is a placeholder and this sample does
not reference the published active-loop images; v0.0.8 release images and
digests are recorded in [the v0.0.8 release record](../../../docs/operations/releases/v0.0.8.md).

## Files

| File | Purpose |
|---|---|
| `kustomization.yaml` | Base resources for the legacy admission sample |
| `deployment.yaml` | One-replica `serve` Deployment with Recreate and PVC mount |
| `service.yaml` | ClusterIP Service on port 8080 |
| `pvc.yaml` | ReadWriteOnce journal/audit PVC |
| `../overlay/dev-admission/kustomization.yaml` | Namespace, `dev` image tag, dev label, legacy shared-token Secret sample |
| `../overlay/dev-admission-hardened/kustomization.yaml` | Named-caller `-auth-config` Secret and TLS Secret, HTTPS probes, no shared-token env |

The legacy base Deployment expects these external objects in the target
namespace:

- Secret `gpu-reconcile-scheduler-admission-auth` with key `token` (the
  historical shared-token sample);
- ConfigMap `gpu-reconcile-scheduler-admission-snapshot` with key
  `snapshot.json` (the trusted telemetry snapshot shape produced by
  `gpu-reconcile-scheduler telemetry collect`).

The current active `serve` binary rejects shared-token authentication. The
shared-token base and `overlay/dev-admission` are retained only as a historical
render sample and must not be used to claim an active or closed-loop
deployment. Use the hardened overlay or Helm when deploying `serve` directly.

The hardened overlay expects instead:

- Secret `gpu-reconcile-scheduler-admission-auth-config` with key
  `callers.json` (the `serve -auth-config` JSON with named callers/tenants; the
  active path requires at least one creator and one `evidence_observer`
  caller, and may include a `read_only` caller);
- TLS Secret `gpu-reconcile-scheduler-admission-tls` with keys `tls.crt` and
  `tls.key`;
- the same snapshot ConfigMap.

## Deploy (historical render sample)

```bash
kubectl create namespace gpu-reconcile-system

kubectl -n gpu-reconcile-system create secret generic \
  gpu-reconcile-scheduler-admission-auth \
  --from-literal=token="$(openssl rand -hex 16)"

kubectl -n gpu-reconcile-system create configmap \
  gpu-reconcile-scheduler-admission-snapshot \
  --from-file=snapshot.json=/path/to/snapshot.json

# Point the overlay or Deployment at an image the cluster can pull, for
# example with `kubectl set image` or an overlay patch, then:
kubectl apply -k deploy/kustomize/overlay/dev-admission

# Hardened named-caller + TLS mode instead:
kubectl -n gpu-reconcile-system create secret generic \
  gpu-reconcile-scheduler-admission-auth-config \
  --from-file=callers.json=/path/to/callers.json
kubectl -n gpu-reconcile-system create secret tls \
  gpu-reconcile-scheduler-admission-tls --cert=tls.crt --key=tls.key
kubectl apply -k deploy/kustomize/overlay/dev-admission-hardened
```

To deploy without the dev overlay's namespace and image tag, edit the base or
create a site overlay that sets `namespace`, `images`, and any volume patches.
Verify local rendering without a cluster:

```bash
bash hack/verify-kustomize.sh
```

## Operations and boundary

- The journal is `/var/lib/gpu-reconcile/leases.json` and the audit log is
  `/var/lib/gpu-reconcile/events.jsonl` on the same ReadWriteOnce PVC.
- Rollouts use `Recreate` and one replica so old and new pods never overlap on
  the journal. Do not scale the Deployment up; a second writer on another host
  is unsupported.
- Kustomize does not add the Helm `resource-policy: keep` annotation. Do not
  delete the PVC casually; snapshot or copy the journal and audit file before
  pruning/replacing it.
- The base and `overlay/dev-admission` render the legacy shared-token mode and
  listen on HTTP. They are kept for historical render checks only and are not
  an active-loop installation path. `overlay/dev-admission-hardened` uses
  named callers via `-auth-config` and TLS on port 8080 (probes switch to
  HTTPS), or terminate TLS in front of the Service. TLS certificates are
  mounted from the TLS Secret and are not reloaded without a restart.
- The snapshot ConfigMap is static. Replace it with a projected volume,
  persistent volume, or sidecar update in environments where telemetry
  changes continuously; the service re-reads the file on every request.
- Kustomize has no lease-aware extender, lease-gate controller, webhook,
  observer, collector, or shared telemetry volume. Use Helm `activeLoop` for
  the supported closed loop, and see
  [RFC 0002](../../../docs/rfcs/0002-admission-service-integration.md) and
  [CLI](../../../docs/integrations/cli.md) for the admission API.
- No high availability, device enforcement, or production readiness is
  claimed.
