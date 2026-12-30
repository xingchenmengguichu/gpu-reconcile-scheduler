# Read-only cluster validation (owner-gated)

> **Historical record (2026-12-28):** current scope is defined by
> [Project scope](../scope.md). This page retains the earlier G-04
> preparation as history; it is not a current requirement.
>
> Status: preparation only ｜ last updated: 2026-12-15.
>
> This page prepared G-04: a read-only validation run against a real cluster.
> It is not a claim that the run has happened. Every cluster action below
> required the owner's item-by-item approval; this repository has not applied
> the manifest and does not write to any cluster as part of the active work.

## Question

Can the extender's gate and feasibility decisions be checked against a real
cluster's node, pod, and GPU telemetry **without changing cluster state**?

## Preconditions (owner approval required)

1. Owner approves the cluster/context, namespace, and time window for a
   read-only run.
2. The operator applies `deploy/rbac/read-only.yaml`
   or an equivalent read-only ServiceAccount/ClusterRole in the approved
   namespace. The role grants only `get`, `list`, and `watch` on nodes, pods,
   and DRA ResourceSlices/ResourceClaims; it excludes secrets, exec, create,
   update, patch, and delete.
3. The operator provides the kubeconfig context name and cluster version, but
   never commits or echoes credentials. Do not copy kubeconfigs or tokens into
   the repository or evidence.
4. Telemetry comes from a read-only source: an existing node snapshot, a
   read-only collector export, or a recorded file with provenance. Do not
   install a node agent or run commands in production pods without separate
   approval.

## Read-only procedure

Run these only after approval, from an approved operator context:

```bash
kubectl config current-context
kubectl version -o json
kubectl auth can-i --list
kubectl get nodes -o json
kubectl get pods -A -o json
kubectl get resourceslices,resourceclaims -A -o json
```

Then evaluate recorded snapshots through the existing read-only surfaces
(`extender -telemetry-snapshot ...` filter/prioritize or `sim` fixtures). Do
not call bind, evict, drain, cordon, apply, delete, or a mutating admin path.

## What to record

| Field | Why |
|---|---|
| Cluster version and CNI/runtime notes | Bounds what the observation applies to |
| Node count, GPU model, driver, sharing form (MIG/time-slice/vGPU) | Makes the environment reproducible |
| GPU capacity and allocatable totals | Separates Kubernetes accounting from measured state |
| Pod requests vs measured free memory on sampled cards | Checks the declared/measured gap sign |
| Telemetry source and run timestamp | Distinguishes live read-only read from a fixture |
| Extender margin, max age, and score weights | Makes decisions reproducible |
| Gate/feasibility decisions and reasons | Evidence of read-only decision behavior |
| Explicit list of writes performed | Must be empty; any needed write aborts the run |

Suggested recorded bundle: `runs/read-only-<cluster>-<timestamp>/` with a
manifest, raw `kubectl` JSON, snapshots, and computed metrics from a checked-in
script. A run without the manifest and raw JSON does not count as evidence.

## Stop conditions

Stop immediately and report rather than improvising if a command would:

- create, update, patch, or delete any API object;
- read a Secret or credential;
- call exec, attach, port-forward into a production pod, or drain a node;
- run on a production cluster or schedule a real pod;
- reveal an internal host, user, token, or institution name.

## Acceptance and boundary

G-04 closes only after an owner-approved run has recorded the configuration,
read-only inputs, and decision outputs with an empty write log. This page and
the RBAC manifest only prepare that run. They do not prove real-cluster
behavior, device enforcement, production readiness, or a security certification.
A separate owner-approved single-node write smoke is prepared in
[single-node live validation](single-node-live-validation.md); it has a narrower
Tier A scope and does not broaden this read-only protocol.
