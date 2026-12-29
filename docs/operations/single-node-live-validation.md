# Single-node real-GPU validation preparation (Tier A)

> **Historical record (2026-12-28):** this owner-gated extender/collector
> preparation is retained for history. Current single-node validation is the
> preregistered experiment in [single-node README](../../experiments/single-node/README.md)
> and [Project scope](../scope.md).
>
> Status: preparation only; owner-gated ｜ last updated: 2026-12-21.
>
> This page prepared a small, owner-approved single-node real-GPU validation
> of the shipped standard kube-scheduler extender and collector. It does not
> claim that a run happened and does not authorize cluster writes by itself.

## Scope and non-claims

Tier A covers only the **node-level** path:

- existing single-node Kubernetes node with a real NVIDIA GPU;
- standard kube-scheduler extender (`/extender/{filter,prioritize,preempt}`)
  and per-node telemetry collection;
- gate, feasibility, and node-level admission/score decisions from a real
  `nvidia-smi` snapshot.

It explicitly does **not** prove:

- card-level device enforcement (the standard extender does not choose or
  attach a device; the device plugin or DRA driver does);
- concurrency safety under multiple simultaneous decisions (the standard
  extender is stateless and owns no reservations; use serialized workloads for
  this smoke and do not present concurrent results as concurrency evidence);
- MIG/vGPU isolation, real OOM behavior, multi-node scheduling, HA,
  registry/digest deployment, upstream comparison, or security certification.

For card-level reservation and device enforcement, the local synthetic
reservation-controller/DRA path exists with kind evidence (ADR 0017/0018,
run 50708508718); real-GPU/MIG hardware enforcement still needs an approved
validation (see [device enforcement](../architecture/device-enforcement.md)
and [real-GPU DRA/MIG protocol](real-gpu-dra-mig.md)). The earlier local
single-node k3s smoke in `experiments/k3s-gpu-smoke/` remains sanitized sample
evidence and does not broaden this scope.

## Preconditions and owner approvals

- [ ] Owner approves the exact cluster/context, namespace, time window, whether
      the cluster is disposable or shared, and whether the run may create
      workloads. Read-only observation is [G-04 preparation](read-only-cluster-validation.md);
      this page's workload steps are write operations and need separate approval.
- [ ] Owner approves node access and any node-side prerequisites: NVIDIA
      driver/container toolkit, runtime/containerd configuration, GPU device
      plugin or time-slicing setup, and exact GPU allocation. Do not change
      node drivers, runtimes, or device-plugin configuration without explicit
      approval.
- [ ] Kubernetes version matches the project's supported matrix (the chart
      declares `kubeVersion: ">=1.35.0-0"`); record any deviation instead of
      claiming conformance. The existing recorded smoke used k3s
      `v1.35.0+k3s1`.
- [ ] Images are built/loaded or pushed only in an owner-approved environment.
      The collector image is not in the release path and no registry image is
      published; a registry push/digest-pinned chart change is G-07 gated.
      Record image references and resolved digests.
- [ ] Authentication/TLS settings are approved; never copy kubeconfigs, tokens,
      or private CA material into the repository or evidence bundle. Prefer an
      isolated test namespace and a dedicated admin/ingest token Secret.
- [ ] Telemetry source is agreed: the shipped collector runs `nvidia-smi` and
      pushes per-node snapshots; DCGM/Prometheus live scraping is not shipped
      and is G-16 gated. If no trusted allocator/declared view is supplied,
      record that declared free equals measured free and the reconciliation
      gap is structurally zero rather than an observed real gap.
- [ ] Run the read-only bundle first when possible; record an empty write log
      for that phase. Keep all raw output outside the repository until
      sanitized.

## Preflight (operator-run, read-only first)

Run only in the approved context and record sanitized outputs outside the
repository (use placeholder aliases for node names, hostnames, addresses, and
GPU UUIDs before anything is checked in):

```bash
kubectl config current-context
kubectl version -o json
kubectl get nodes -o json
kubectl get pods -A -o json
kubectl get resourceslices,resourceclaims -A -o json
```

Record:

| Item | What to capture |
|---|---|
| Cluster/runtime | Kubernetes/k3s version, container runtime/containerd version, CNI/runtime notes |
| GPU node | Node labels/allocatable `nvidia.com/gpu`, GPU model/count, driver, container toolkit, sharing mode/timeslice replicas |
| Images | Extender/collector/workload image names and resolved digests; scheduler image and any mirror deviation |
| Storage/auth | Snapshot/admin endpoint mode, TLS/mTLS/CA decision, token handling (never the token value), namespace/PVC choice |
| Existing load | Other pods or processes holding the GPU; stop or schedule a quiet window |
| Build/load | Local image build/import path without registry push, or approved registry reference |

The preflight fails closed if a node has no GPU allocatable, the runtime/driver
does not expose GPU access to containers, the driver/GPU is shared by
unapproved work, any image is tag-only without a recorded digest, or the
approved scope does not cover the required writes.

## Tier A run procedure (owner-approved window)

1. **Prepare images and manifests.** Build or load the extender and collector
   binaries/images from the recorded commit. Use `deploy/images/Dockerfile.collector`
   only after reading [collector.md](collector.md); set explicit collector
   image fields if using the Helm chart. No registry push without G-07 approval.
2. **Collect telemetry.** Run the collector once (or the Helm DaemonSet with
   explicit image and node selector) and verify the admin endpoint receives the
   snapshot. Record sample timestamps and the raw CSV outside the repository;
   sanitize identifiers before storage in the repo.
3. **Run standard extender.** Start the extender with a trusted snapshot source
   (`-telemetry-snapshot`/`-telemetry-dir`), admin ingest token separation if
   used, and `-require-telemetry`. Configure kube-scheduler's extender
   `urlPrefix` to `/extender`, with `ignorable: false` for the decision path
   being tested. Record the exact scheduler configuration and image digest.
4. **Serialized GPU smoke.** Apply one small annotated GPU pod (for example
   `nvidia.com/gpu: "1"` and `gpu-reconcile/memory-mib: "1024"`) and one
   oversized pod (`"999999"`) in the approved namespace, **one scheduling
   decision at a time**, and record events/decisions. For a declared-only
   baseline, repeat in the same window with an approved scheduler profile that
   does not call the extender; do not mix configurations within one measured
   decision.
5. **Optional admission lifecycle.** The standard extender does not create
   leases. If testing the standalone `serve` admission lifecycle, use an
   explicit snapshot source and set `-idle-after=0`, or provide an external
   heartbeat/complete caller; do not leave the default fixed reclaim window
   active for a long-running test pod. This is a separate lifecycle check, not
   proof of extender-to-admission integration.
6. **Cleanup.** Delete only resources created for the run unless the owner
   approved keeping them; record every created/deleted resource and verify
   the test namespace returns to its pre-run state.

## Evidence bundle template

Store the bundle outside the repository first, then sanitize before committing
any summary:

```text
run-manifest.json
  run_id, started_at, cluster/version/context-alias, namespace, window,
  operator-approved scope, write-approval reference, config revision/digests,
  node/card aliases, image references + digests, telemetry source/timestamps,
  scheduler/extender args (no tokens), write-log path

raw/
  cluster-version.json
  nodes.sanitized.json
  gpu-allocatable.sanitized.json
  snapshot.json
  extender-config.sanitized
  scheduler-config.sanitized
  filter-decisions.log
  workload-events.sanitized.log
  collector-push.log
  write-log.txt          # must be empty for read-only phase

summary.md              # observed values, decisions, limitations, hashes
```

Checklist before any checked-in artifact:

- [ ] No Secrets, kubeconfig, bearer tokens, certificates, internal hostnames,
      RFC1918 addresses, GPU UUIDs, or real cluster aliases remain.
- [ ] Raw output and sample hashes are retained outside the repo; any checked-in
      excerpt has provenance/sha256 and an explicit sanitization note.
- [ ] The summary states the Tier A boundary and does not claim MIG, device
      enforcement, concurrency safety, multi-node, HA, upstream, or production.

## Stop conditions

Stop and report rather than improvise if a step would:

- read a Secret/credential or copy kubeconfig/token material anywhere;
- write outside the approved namespace/window or change node drivers,
  runtimes, device-plugin, MIG, or GPU settings without separate approval;
- push an image to a registry without G-07 approval;
- exceed the approved workload count or create concurrent GPU decisions when
  the run is defined as serialized;
- present a declared fallback (zero gap) as a measured reconciliation gap, or
  present a node-level decision as card-level device enforcement.

## Acceptance and current limit

This preparation closes no owner-gated gap by itself. A successful Tier A run
can support only a narrow claim: on the recorded real-GPU node, the shipped
standard extender and collector operated on fresh telemetry and produced
node-level gate/feasibility decisions for the recorded serialized pods. Any
stronger claim requires the adapter, DRA/MIG, HA, upstream, or registry work
described in the [gap register](gap-register.md) and related protocols.
