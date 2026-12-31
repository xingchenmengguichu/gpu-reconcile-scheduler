# Active single-node closed-loop kind e2e

This directory holds the single-node kind check for the opt-in closed loop in
[ADR 0027](../../../docs/adr/0027-active-single-node-closed-loop.md), the
closed-loop evidence and recovery paths in
[ADR 0028](../../../docs/adr/0028-closed-loop-evidence-and-recovery.md), and the
deployable packaged installer in
[ADR 0029](../../../docs/adr/0029-deployable-active-loop.md). The run installs
the Helm chart in `deploy/helm/gpu-reconcile-scheduler` with the `activeLoop`
profile, then exercises admission, the strict lease-aware extender, the
lease-gate controller and mutating admission webhook, the observer, and the
collector on one kind node. The evidence-class boundary is in
[docs/scope.md](../../../docs/scope.md#evidence-boundary).

## Scope and evidence boundary

The run uses synthetic telemetry snapshots and a synthetic device-release
snapshot. Both snapshot sources carry explicit `declared_free_mib` and
`declared_source: static-capacity` with no synthetic allocator timestamp, so
strict `-require-lease` evaluation has an explicit declared source without a
measured fallback or fabricated allocator freshness. It validates the packaged
Helm wiring, named credentials, webhook injection and denial, gate-controller
runtime readiness and metrics probes, scheduling gate, lease lifecycle,
admission restart durability, gate-controller recovery after a reserve without
bind, bind-time unscheduled timeout, finalizer-stuck terminating Pod capacity
occupancy, failure paths, and capacity return on one kind node with no GPU
hardware.

This is synthetic functional evidence only. It is not claim-grade
out-of-memory or GPU evidence, does not exercise real device release, and does
not replace the native Linux single-GPU experiment. Kind nodes do not expose
`nvidia.com/gpu`; the scheduler configuration keeps the existing
`ignoredByScheduler: true` entries for `nvidia.com/gpu` and `nvidia.com/gpumem`
so a Pod can bind and the lease loop can be exercised.

The first bound Pod requests the whole synthetic card memory (24576 MiB) on a
card configured with 8 slices and 24576 MiB. That makes the capacity assertion
meaningful: while the active lease is still held, a second Pod cannot be
admitted; after the terminal transition, a smaller Pod can use the returned
capacity. The active-loop profile sets `-max-live-leases-per-card` to one, so
scenarios release the card between cases and never expect two active leases on
the same card.

## Packaged Helm installation

The script replaces the old hand-written component manifests with a packaged
chart installation:

```sh
helm upgrade --install gpu-reconcile-scheduler \
  deploy/helm/gpu-reconcile-scheduler \
  --namespace "$NAMESPACE" \
  --values "$rendered_values" \
  --wait
```

`test/e2e/active-loop/values/active-loop.yaml` is the clearly structured test
values contract for the chart `activeLoop` profile. It uses placeholders that
`run.sh` renders from the run namespace, single node, card identity, locally
built image references, and the generated webhook CA bundle. The values file
references external Secrets by name and never renders plaintext credentials.

The packaged profile supplies:

- admission with a named-caller auth config Secret, `-max-live-leases-per-card=1`,
  and a persistent journal on a hostPath volume (the chart also accepts a
  PersistentVolumeClaim);
- separate named owner, observer, and reader Secrets plus the admission
  `callers.json` Secret;
- the strict lease-aware extender with `-require-lease`, the admission lease
  URL, and the read-only reader token;
- the lease-gate controller with `-unscheduled-timeout`, its metrics listener
  (`/readyz`, `/metrics`, and the `lease_gate_controller_ready` gauge), its
  webhook TLS Secret, Service, and `MutatingWebhookConfiguration`; the webhook
  adds `schedulerName: gpu-reconcile-scheduler` and the scheduling gate for
  matching GPU Pods, denies GPU Pods that explicitly request another scheduler,
  and uses namespace selection;
- the observer with separate evidence-observer and read-only reader
  credentials and its device-release snapshot path;
- the collector and one shared telemetry snapshot volume mounted into
  admission, extender, observer, and collector.

The kind test keeps only the no-GPU fixtures outside the chart:

- `manifests/scheduler.yaml` and `manifests/scheduler-rbac.yaml` run a second
  kube-scheduler with `schedulerName: gpu-reconcile-scheduler` and the extender
  URL rendered from the discovered packaged extender Service;
- `manifests/telemetry-feed.yaml` runs the collector image's
  `telemetry collect` command against a fixture CSV with a synthetic card
  UUID/PCI identity, a fresh declared timestamp, and
  `declared_source: static-capacity`. It atomically replaces `snapshot.json` in
  the shared volume because kind has no `nvidia-smi`. Readiness waits for a
  fresh, valid snapshot matching the configured card identity, and failure
  prints Deployment, Pod, log, and hostPath diagnostics;
- `run.sh` writes `release-snapshot.json` into the same shared volume so the
  observer's independent device-release source can be blocked or released by
  the scenarios.

The locally built images are loaded into kind and their Docker image digests
are recorded in the scenario manifest. Nothing is pushed.

## Prerequisites

- Docker daemon
- kind, kubectl, helm, curl, python3, base64, openssl
- `hack/build-images.sh` builds the active-loop image matrix:
  `extender`, `lease-controller`, `lease-gate-controller`, and `collector`.
  Nothing is pushed.

The admission service and the lease-aware extender both use the extender image;
the admission Deployment runs `serve`. The webhook TLS certificate is generated
by the script with a wildcard SAN for the namespace Service DNS names and
stored in a Kubernetes TLS Secret referenced by the chart. The Succeeded Pod
uses the in-cluster extender image with the `gpu-reconcile-scheduler version`
command instead of pulling an unpinned image.

## Environment variables

| Variable | Default | Purpose |
|---|---|---|
| `CLUSTER_NAME` | `gpu-reconcile-active-loop-<pid>` | kind cluster name |
| `NAMESPACE` | `gpu-reconcile-active-loop` | disposable test namespace |
| `RELEASE_NAME` | `gpu-reconcile-scheduler` | Helm release name |
| `CHART_DIR` | `deploy/helm/gpu-reconcile-scheduler` | packaged chart directory |
| `VALUES_TEMPLATE` | `test/e2e/active-loop/values/active-loop.yaml` | `activeLoop` values template |
| `EXPECTED_SCENARIOS` | `test/e2e/active-loop/expected-scenarios.json` | strict scenario set and minimum check counts |
| `EXTENDER_IMAGE` | `gpu-reconcile-scheduler:e2e` | extender and admission image tag |
| `LEASE_CONTROLLER_IMAGE` | `gpu-reconcile-scheduler:lease-controller-e2e` | observer image tag |
| `LEASE_GATE_CONTROLLER_IMAGE` | `gpu-reconcile-scheduler:lease-gate-controller-e2e` | gate-controller and webhook image tag |
| `COLLECTOR_IMAGE` | `gpu-reconcile-collector:e2e` | collector and telemetry fixture-feed image tag |
| `SCHEDULER_IMAGE` | pinned `kube-scheduler:v1.35.8` digest | second kube-scheduler image |
| `NODE_IMAGE` | pinned `kindest/node:v1.35.8` digest | kind node image |
| `WORKLOAD_IMAGE` | pinned `pause:3.9` digest | synthetic GPU Pod image |
| `CARD_ID` | `<node>/card-0` | configured node/card identity |
| `TELEMETRY_HOST_PATH` | `/var/lib/gpu-reconcile-active-loop/telemetry` | shared telemetry hostPath on the kind node |
| `JOURNAL_HOST_PATH` | `/var/lib/gpu-reconcile-active-loop/admission` | admission journal hostPath on the kind node |
| `SCENARIO_MANIFEST` | `artifacts/e2e/active-loop/scenario-manifest.json` | machine-readable scenario JSON manifest output |
| `SKIP_IMAGE_BUILD` | `0` | set to `1` to use prebuilt images from `hack/build-images.sh` |
| `SKIP_CLUSTER_CREATE` | `0` | reuse an existing `CLUSTER_NAME` cluster |
| `KEEP_CLUSTER` | `0` | keep the kind cluster after the run |
| `KEEP_RESOURCES` | `0` | keep the namespace and Helm release (and, for a script-created cluster, the cluster) for debugging |

`KUBECONFIG` is always redirected to a private temporary file. The script
never acts on the operator's default context and exports the kind cluster
kubeconfig explicitly. Port-forwards are killed on exit and are refreshed when
an observer or admission restart replaces its Pod.

## Run

```sh
bash test/e2e/active-loop/run.sh
```

With an existing cluster and images built through the single image script:

```sh
bash hack/build-images.sh
version="$(tr -d '[:space:]' < VERSION)"
prefix="ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler"
CLUSTER_NAME=my-kind NAMESPACE=active-loop SKIP_CLUSTER_CREATE=1 SKIP_IMAGE_BUILD=1 \
  EXTENDER_IMAGE="${prefix}:${version}" \
  LEASE_CONTROLLER_IMAGE="${prefix}:lease-controller-${version}" \
  LEASE_GATE_CONTROLLER_IMAGE="${prefix}:lease-gate-controller-${version}" \
  COLLECTOR_IMAGE="${prefix}:collector-${version}" \
  bash test/e2e/active-loop/run.sh
```

## Required CI path

The required CI path is the `kind active-loop chart` job in
`.github/workflows/ci.yml`. It runs on every CI event, builds the image matrix
with `bash hack/build-images.sh`, creates a single-node kind cluster, installs
the packaged Helm `activeLoop` chart through `run.sh`, and validates the
scenario manifest with `verify_manifest.py`. The `ci gate` aggregate job
depends on it, so the packaged kind e2e is a required merge check without a
ruleset edit. The workflow uploads `metadata.txt`, `transcript.log`, failure
logs, and `scenario-manifest.json` and retains the artifact for 30 days.

The `.github/workflows/active-loop-e2e.yml` workflow runs the same image build
and packaged chart e2e on a weekly schedule and manual dispatch. It has no
push or pull-request trigger; the required `ci` job `kind active-loop chart`
is the push and pull-request authority. The scheduled workflow also retains
its `kind-active-loop-artifacts` bundle for 30 days.

## What the script checks

| Scenario | Behavior checked |
|---|---|
| `packaged_chart_install` | Helm install of the packaged `activeLoop` chart; admission journal/auth/max-live flags; strict extender; gate-controller node/card/webhook/unscheduled-timeout flags and metrics Service port; observer role and separate credentials; collector image and shared telemetry volume; named Secrets; webhook Service/TLS/`MutatingWebhookConfiguration`; kind-only scheduler and telemetry fixture readiness; port-forward health; gate-controller `/readyz` returns HTTP 200 and `/metrics` contains `lease_gate_controller_ready 1` |
| `closed_loop_bind` | A gated GPU Pod becomes bound after the gate controller reserves, binds, and activates a lease, writes annotations, and removes the gate; owner `/status` and reader `/live-leases` report the active lease and Pod UID |
| `strict_lease_rejection` | A direct extender `/extender/filter` request for a lease-less GPU Pod returns `lease_missing`; a real GPU Pod without a gate or lease stays Pending and unbound |
| `evidence_rejections` | Owner, unauthenticated, read-only, missing, partial, and wrong-identity evidence is rejected with 401/403/409/400 without changing the active lease or admission revision |
| `terminal_evidence_gate` | Pod deletion with an occupied device-release snapshot blocks terminal evidence (`device_release_unconfirmed`), keeps the lease active, and blocks a second Pod while retaining its gate; after release the lease terminalizes and capacity returns once |
| `capacity_reuse` | A new gated Pod acquires a new active lease after the terminal transition, proving capacity reuse; the Pod is cleaned up to free the card |
| `idempotent_duplicate_retry` | Direct reserve, bind, activate, and complete succeed; replaying the complete request ID returns `replayed: true` without a revision change; a duplicate new request ID returns 409 and leaves the revision unchanged |
| `webhook_gate_injection` | Server-side dry run shows the mutating admission webhook injects the gate and `schedulerName: gpu-reconcile-scheduler` on a GPU Pod, leaves a CPU Pod unchanged, and denies a GPU Pod that explicitly requests `custom-scheduler`; the gate-controller `/metrics` endpoint records `lease_gate_controller_webhook_requests_total` after webhook requests; an actual opted-in GPU Pod without a gate or schedulerName completes the closed loop |
| `restart_while_pods_exist` | Gate-controller and observer restarts preserve the bound Pod UID, schedulerName, lease annotations, active lease, and unique live-lease ID; the observer port-forward is refreshed |
| `admission_outage_fail_closed` | Admission Service outage fails the extender closed with `lease_unavailable` and prioritize 503; a gated Pod keeps its gate without a lease and binds after recovery |
| `succeeded_pod_complete` | A terminating GPU Pod using the in-cluster extender image reaches `Succeeded`; observer `/complete` reaches `released`, increments the complete action once, and removes the live lease |
| `observer_hydration_after_pod_gone` | After Pod deletion and observer restart, the observer hydrates the live lease from `GET /live-leases` (`pod_id`, `pod_bound_millis`) and terminalizes it after a fresh release observation; missing hydration fields fail the scenario instead of producing a pending scenario |
| `admission_restart_state` | Admission restarts preserve a bound-pending lease, an active lease, and a terminal lease with Pod identity, placement, and capacity accounting; a second live lease stays rejected until the terminal state returns capacity; `/status` reports the persisted `transition_history` for the reserve, activate, and complete chain across the restart while `/live-leases` omits `transition_history` |
| `persistent_journal` | The admission Deployment mounts its journal on a persistent hostPath or PersistentVolumeClaim, the journal file or claim exists, and a terminal lease survives a fresh admission restart |
| `collector_fixture_telemetry` | The fixture feed uses the collector image, writes a fresh shared snapshot with the configured card ID, UUID/PCI identity, explicit declared provenance, and `declared_source: static-capacity`; admission and extender readiness accept it and the release snapshot carries the declared source |
| `unsatisfiable_unscheduled_timeout` | An unscheduled Pod holding an active lease is deleted after the gate controller's positive `-unscheduled-timeout`; release remains blocked until fresh evidence, capacity remains occupied while blocked, and a new Pod reuses capacity after evidence-gated release |
| `observer_direct_pod_gone` | After Pod deletion and same-name replacement with a new UID, the observer confirms Pod-gone by direct API GET and UID comparison, keeps the old lease blocked without release evidence, terminalizes it after release, leaves the replacement Pod untouched, and its ServiceAccount can GET Pods |
| `crash_after_reserve_before_bind` | Synthetic crash-after-reserve wiring: the gate controller is stopped after a Pod is gated, a pending reservation with the controller's create request ID is created directly, then the controller restarts, replays the same reservation, binds and activates that lease ID, annotates the Pod, removes the gate, schedules the Pod, and leaves exactly one lease for the Pod |
| `bound_pending_unscheduled_timeout` | Synthetic bound-pending wiring: a reservation starts, the run waits beyond the unscheduled timeout, then binds a Pod UID to make the lease bound-pending; the Pod survives beyond a window after bind, the controller deletes it only after `pod_bound_millis` plus the configured timeout, and the pending lease still holds capacity until observer evidence-gated terminalization |
| `finalizer_stuck_pod_keeps_lease` | A scheduled GPU Pod holds an active lease and then is deleted while carrying a finalizer so it stays `Running` with `metadata.deletionTimestamp`; even with a fresh free device-release snapshot the lease stays active and a second gated Pod cannot obtain the card capacity; after the finalizer is removed and the Pod is API-confirmed gone, the pre-gone snapshot still blocks release until a fresh release snapshot arrives, then the lease terminalizes and a new Pod acquires the returned capacity |

Waits poll bounded Kubernetes, admission, and observer conditions and print
targeted diagnostics on timeout; a failed condition fails the scenario rather
than being hidden by a retry wrapper.

The script prints a final line stating that the run is synthetic functional
evidence and not claim-grade OOM or GPU evidence.

## Scenario manifest

The run writes `SCENARIO_MANIFEST` (default
`artifacts/e2e/active-loop/scenario-manifest.json`) with schema
`active-loop-e2e-scenarios/v1`. `expected-scenarios.json` is the exact
scenario set with a minimum check count per scenario. The manifest records the
commit, workflow, run id, run attempt, event, ref, chart release/version,
configured image references and resolved `sha256` digests, per-scenario status,
check counts, minimum checks, aggregate counts, `scenario_set_complete`,
`minimum_checks_met`, `images_valid`, `evidence_class: synthetic_functional`,
and `claim_grade: false`.

`verify_manifest.py` rejects a manifest with a missing or unexpected scenario,
duplicate scenario, failed scenario, pending scenario, failed check, check
count below its minimum, missing commit/run metadata, or missing/invalid image
digest. The required CI job runs this verifier after `run.sh`. The manifest
must contain zero failed and zero pending scenarios; a missing hydration
contract or unsupported fixture fails the run instead of being recorded as
`pending_dependency`. The workflow uploads the manifest with the transcript
and failure logs.

## Cleanup

The run records ownership while it creates resources. `ensure_namespace_owned`
only marks the namespace as created when `kubectl create namespace` succeeds.
`record_resource_ownership` marks scheduler cluster roles, bindings, the
journal PersistentVolume, and the journal PersistentVolumeClaim as owned only
when they did not already exist.

Unless `KEEP_RESOURCES=1`, cleanup uninstalls the Helm release, deletes only
owned cluster-scoped resources and the owned journal claim and volume, and
deletes the namespace only when this run created it. A pre-existing namespace
and unrelated cluster-scoped resources are preserved. `test_cleanup.sh`
exercises this contract with fake `kubectl` and `helm` commands and is run by
`test/release/run.sh`.

Unless `KEEP_CLUSTER=1` or `KEEP_RESOURCES=1`, a cluster created by the script
is deleted on exit. With `SKIP_CLUSTER_CREATE=1` the script only exports the
existing cluster kubeconfig and never deletes that cluster. On failure the
script dumps Pods, events, workloads, Helm state, logs for every Deployment and
DaemonSet, and port-forward logs before cleanup and exits non-zero.
