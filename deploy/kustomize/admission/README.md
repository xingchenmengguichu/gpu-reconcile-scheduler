# Kustomize admission deployment

This directory is the kustomize counterpart of the Helm chart's admission
mode. It runs `gpu-reconcile-scheduler serve` with a single replica, a
`Recreate` rollout, a ReadWriteOnce journal PVC, a mounted trusted snapshot,
bearer auth, a bounded fsynced audit log, and 24h terminal-lease compaction.

It is a deployment skeleton, not a production install: the image tag is a
placeholder, the repository does not publish registry images, and the service
is single-writer with no leader election, distributed fencing, HA, or device
enforcement.

## Files

| File | Purpose |
|---|---|
| `kustomization.yaml` | Base resources for the admission service |
| `deployment.yaml` | One-replica `serve` Deployment with Recreate and PVC mount |
| `service.yaml` | ClusterIP Service on port 8080 |
| `pvc.yaml` | ReadWriteOnce journal/audit PVC |
| `../overlay/dev-admission/kustomization.yaml` | Namespace, `dev` image tag, dev label, shared-token Secret mode |
| `../overlay/dev-admission-hardened/kustomization.yaml` | Named-caller `-auth-config` Secret and TLS Secret, HTTPS probes, no shared-token env |

The base Deployment expects two external objects in the target namespace:

- Secret `gpu-reconcile-scheduler-admission-auth` with key `token` (bearer
  token for the admission API);
- ConfigMap `gpu-reconcile-scheduler-admission-snapshot` with key
  `snapshot.json` (the trusted telemetry snapshot shape produced by
  `gpu-reconcile-scheduler telemetry collect`).

The hardened overlay expects instead:

- Secret `gpu-reconcile-scheduler-admission-auth-config` with key
  `callers.json` (the `serve -auth-config` JSON with named callers/tenants);
- TLS Secret `gpu-reconcile-scheduler-admission-tls` with keys `tls.crt` and
  `tls.key`;
- the same snapshot ConfigMap.

## Deploy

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
  is unsupported (G-26).
- Kustomize does not add the Helm `resource-policy: keep` annotation. Do not
  delete the PVC casually; snapshot or copy the journal and audit file before
  pruning/replacing it.
- The base uses the single shared-token Secret mode and listens on HTTP.
  Use `overlay/dev-admission-hardened` for named callers via `-auth-config` and
  TLS on port 8080 (probes switch to HTTPS); or terminate TLS in front of the
  Service. TLS certificates are mounted from the TLS Secret and are not
  reloaded without a restart.
- The snapshot ConfigMap is static. Replace it with a projected volume,
  persistent volume, or sidecar update in environments where telemetry
  changes continuously; the service re-reads the file on every request.
- Authenticated callers can use named identities through the hardened
  overlay's `-auth-config`; the base uses the shared token from the Secret.
  See [RFC 0002](../../../docs/rfcs/0002-admission-service-integration.md)
  and [CLI](../../../docs/integrations/cli.md).
- No high availability, device enforcement, or production readiness is
  claimed.
