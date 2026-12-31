# Optional kube-scheduler for the activeLoop profile

`deploy/scheduler/active-loop` holds optional manifests for a dedicated
kube-scheduler that serves the `gpu-reconcile-scheduler` profile. The Helm
chart installs admission, extender, lease-gate controller, observer, and
collector; it does not install a scheduler. Add this scheduler only when the
cluster does not already have a kube-scheduler configuration with this profile.

## Why this stays outside the chart

kube-scheduler is a cluster-level component. Clusters already run a
control-plane scheduler, often as a static Pod, and a second scheduler needs
cluster-scoped RBAC and a separate profile. Keeping it out of the chart lets
the operator choose between a dedicated Deployment and adding a profile to an
existing scheduler. It also keeps `--leader-elect=false` explicit so the new
instance never competes for the default kube-scheduler lease.

The manifests are optional and not part of the Helm release. The chart keeps
its single-node, single-writer boundary and makes no HA claim.

## What the manifests contain

| File | Contents |
|---|---|
| `templates/scheduler-config.yaml` | ConfigMap with `KubeSchedulerConfiguration` and a kubeconfig that reads the service account token file |
| `templates/scheduler-deployment.yaml` | Deployment `active-loop-scheduler` with one replica, non-root UID 65532, read-only root filesystem, seccomp `RuntimeDefault`, and `--leader-elect=false` |
| `templates/scheduler-rbac.yaml` | ServiceAccount, minimal ClusterRole, ClusterRoleBinding, and a binding to `system:kube-scheduler` |

The profile is:

```yaml
profiles:
  - schedulerName: gpu-reconcile-scheduler
extenders:
  - urlPrefix: "http://gpu-reconcile-scheduler.gpu-reconcile-system.svc.cluster.local:8080/extender"
    filterVerb: "filter"
    prioritizeVerb: "prioritize"
    preemptVerb: "preempt"
    ignorable: false
    managedResources:
      - name: nvidia.com/gpu
        ignoredByScheduler: true
      - name: nvidia.com/gpumem
        ignoredByScheduler: true
```

The URL uses the chart's extender Service `<fullname>` on port 8080 with the
`/extender` prefix. `bootstrap.sh` replaces the Service, namespace, scheduler
name, and image placeholders. Do not apply the raw templates.

The ClusterRole grants informer reads for pods, nodes, and scheduling inputs,
Pod binding and status writes, event writes, delegated authentication and
authorization reviews, read-only `resource.k8s.io` access to `resourceclaims`,
`resourceclaimtemplates`, `resourceslices`, and `deviceclasses`, and
`update`/`patch` on `resourceclaims/status` so the Kubernetes 1.35
DynamicResources plugin can record an allocation. It grants no Secret access.
The binding to `system:kube-scheduler` covers permissions that differ between
Kubernetes releases, including Kubernetes 1.35.

## DRA profile and external driver

The dedicated scheduler runs the standard Kubernetes 1.35 plugin set,
including the DynamicResources plugin, for the profile above. DRA-enabled
clusters need the `resource.k8s.io/v1` CRDs, a `DeviceClass`, and an external
DRA driver that publishes `ResourceSlices` for the node. The chart and these
manifests do not install or bundle a DRA driver. Real NVIDIA DRA is an
external, owner-gated deployment; the synthetic kind driver used by local
tests is a fixture and does not validate real GPU or claim-grade behavior.

For the experimental multi-card mode, pass `--multi-card` to
`bootstrap.sh generate` and keep this scheduler profile and RBAC. The
lease-gate controller creates exact `ResourceClaim` objects with the
configured device class, driver, and claim prefix; the scheduler allocates the
pinned device through its normal DynamicResources plugin. Admission and the
observer keep one live lease per card and per-card release baselines.

The kubeconfig embeds no token. It points `tokenFile` at the projected service
account token and `certificate-authority` at the pod CA path. No long-lived
token Secret is created.

## Generate and apply

Use `deploy/active-loop/bootstrap.sh` to generate the values, Secrets, and
these scheduler manifests in one directory:

```bash
bash deploy/active-loop/bootstrap.sh generate \
  --namespace gpu-reconcile-system \
  --release gpu-reconcile-scheduler \
  --node node-a \
  --card node-a/card-0 \
  --scheduler-name gpu-reconcile-scheduler \
  --scheduler-image registry.k8s.io/kube-scheduler:v1.35.8@sha256:<64-hex-digest> \
  --output-dir ./active-loop-install
```

`--scheduler-image` is required unless `--skip-scheduler` is set. Pass a
digest-pinned kube-scheduler image that the cluster can pull. The templates
carry no default image. To generate multi-card values, use `--multi-card`
instead of `--card` and optionally pass `--device-class`, `--dra-driver-name`,
`--claim-prefix`, `--baseline-card`, or `--baseline-file`; see
[deploy/active-loop/README.md](../../active-loop/README.md).

After the namespace exists, apply the Secrets and the scheduler directory
before or with the Helm install:

```bash
kubectl create namespace gpu-reconcile-system
kubectl -n gpu-reconcile-system apply -f ./active-loop-install/credentials-secret.yaml
kubectl -n gpu-reconcile-system apply -f ./active-loop-install/webhook-tls-secret.yaml
kubectl apply -f ./active-loop-install/scheduler/
```

Then install the chart as described in
[Install on Kubernetes](../../../docs/getting-started/install.md). The
bootstrap guide is in [deploy/active-loop/README.md](../../active-loop/README.md).

## Reuse an existing scheduler

Pass `--skip-scheduler` to generate only Secrets and values. Add the profile
and extender block above to the existing `KubeSchedulerConfiguration`, keep
`leaderElect: false` when that instance should not contest the default lease,
and grant the scheduler ServiceAccount the same RBAC. Do not apply the
dedicated Deployment in this mode.

The scheduler configuration is static. Restart the existing scheduler after
changing it. Check the extender Service name and port from the rendered chart
(`kubectl -n <namespace> get service <fullname>`) before editing the URL.

## Verify

Run the local deployment tests without a cluster:

```bash
bash deploy/active-loop/test.sh
```

After applying, run the read-only preflight from
[deploy/active-loop/README.md](../../active-loop/README.md) with
`--scheduler-deployment active-loop-scheduler` (or pass the existing scheduler
Deployment name). Confirm the Deployment is available and that a gated Pod
with `gpu-reconcile-scheduler` reaches Bound. A synthetic kind run is available
in `test/e2e/active-loop/run.sh`; it uses synthetic telemetry and is not
claim-grade GPU evidence.

## Failure modes

- Missing RBAC leaves the scheduler informer cache unsynchronized; check its
  logs and bind `resource.k8s.io` reads plus `resourceclaims/status`
  `update`/`patch` on Kubernetes 1.35.
- Missing DRA CRDs, DeviceClass, or an external driver leaves exact claims
  unallocated. The preflight script checks discovery only; it does not validate
  real NVIDIA DRA or multi-card hardware.
- Wrong Service name, namespace, or port makes extender calls fail. With
  `ignorable: false`, a failing extender blocks GPU Pods instead of admitting
  them.
- A second scheduler with leader election enabled can compete with the
  control-plane scheduler for the same lease. Keep `--leader-elect=false`.
- Pods without `schedulerName: gpu-reconcile-scheduler` stay on the default
  scheduler. The activeLoop webhook sets the name for opted-in GPU Pods.
