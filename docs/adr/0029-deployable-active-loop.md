# 0029: Deployable active single-node closed loop

Status: Accepted.

## Context

ADR 0027 and ADR 0028 define and guard the active single-node loop, and the
kind scenarios exercise its scheduling, evidence, recovery, and outage paths.
The loop is still not a deployable product:

- Only the root `extender` image and the DRA driver are in the image/build
  release matrix. The lease-gate controller, observer, and collector images
  are built ad hoc in tests and are not included in release SBOM, signature,
  or binary asset checks.
- Helm cannot install the closed loop: it has no lease-gate controller,
  webhook Service/Configuration, webhook TLS Secret, strict extender flags,
  observer read/evidence credentials, or shared telemetry input. The chart
  still accepts admission shared-token mode, which the active server rejects.
  Kustomize is an admission-only legacy overlay.
- Strict mode requires an explicit declared value but the experiment harness
  writes a fresh timestamp for a static total-capacity value on every sample,
  so declared freshness is synthetic. The card-wide release snapshot also
  cannot distinguish overlapping leases.
- The kind admission Deployment and the prepared native loop use an in-memory
  or emptyDir journal, so an admission restart discards occupancy.
- The webhook only adds a scheduling gate. A GPU Pod that keeps the default
  scheduler bypasses the measured gate, and an unscheduled activated Pod can
  pin the card unless the opt-in timeout is enabled.
- Native approval is a self-supplied flag, the clean-tree check ignores
  untracked files, the kind workflow is optional and accepts a manifest with
  pending scenarios, and the documented model count is stale.

This decision makes the active loop buildable, installable, persistent, and
verifiable without changing the native Linux claim-grade boundary.

## Decision

1. **One component and image matrix.** The supported active-loop artifacts are
   the root `extender` image (admission `serve` plus extender), the
   `lease-controller` image (owner/observer roles), the
   `lease-gate-controller` image (controller plus webhook), and the `collector`
   image. `hack/build-images.sh --list` is the single source for build, CI,
   SBOM, signing, release dry-run, and chart defaults. Every active image is
   built in required CI, smoke-started, checked for non-root execution and
   version/revision labels, and included in release SBOM/signature checks.
   Release binary archives include the root CLI and the nested controller
   commands. Deployment supports digest references
   (`repository@sha256:...`). Registry push requires an explicit owner-approved
   workflow; a build or dry-run never pushes.

2. **Helm `activeLoop` is the supported installer.** Helm renders admission
   with named callers and a persistent journal, the strict lease-aware
   extender, the lease-gate controller with webhook Service/TLS
   Secret/`MutatingWebhookConfiguration`, the observer with separate reader
   and evidence-observer credentials, and the collector sharing one atomic
   telemetry snapshot volume with admission/extender/observer. Rendering fails
   when active-loop credentials, persistent storage, webhook TLS, node/card
   identity, or telemetry input is missing, and rejects shared-token admission
   in the active-loop profile. External Secrets are referenced, never rendered
   as plaintext. Kustomize remains a legacy admission-only sample and is not a
   closed-loop installation claim.

3. **Explicit declared source.** Snapshot cards and declared views add
   `declared_source` with values `static-capacity` or `allocator`.
   `static-capacity` is an explicit immutable capacity declaration; it has no
   allocator identity and is not described as allocator state.
   `allocator` requires `allocator_id`, `allocator_epoch`,
   `allocator_sequence`, and a nonzero `declared_sampled_at_millis` within the
   configured declared maximum age. Strict `-require-lease` requires an
   explicit source and rejects legacy measured fallback, unknown sources, and
   stale allocator samples. The collector carries card UUID/PCI identity when
   available and passes the declared source through without synthesizing a
   fresh allocator timestamp.

4. **One live lease per card in the active loop.** Admission gains
   `-max-live-leases-per-card` (zero keeps legacy unlimited behavior);
   `activeLoop` sets it to one. The observer submits release evidence only
   after confirming the bound Pod UID is gone, no other live lease occupies
   the card, and a fresh card-baseline release sample was observed after that
   confirmation. Pod-gone means a terminal Pod phase (`Succeeded` or `Failed`)
   or direct API confirmation that the bound Pod UID is absent or replaced. A
   still-present Pod with a deletion timestamp, including a finalizer-stuck
   terminating Pod, is not Pod-gone and keeps capacity committed. Multi-lease
   sharing and per-allocation hardware release remain outside this loop and
   require a separate device/allocator probe.

5. **Enrollment and lifecycle safety.** In the active-loop profile the
   mutating webhook adds the lease scheduling gate and sets
   `schedulerName` to the configured closed-loop scheduler for matching GPU
   Pods. GPU Pods that explicitly request another scheduler are denied unless
   an explicitly configured exemption applies; namespace selection is part of
   the webhook configuration. The admission journal must be persistent.
   `-unscheduled-timeout` is positive in `activeLoop` and covers active and
   bound-pending leases. The observer confirms Pod absence by a direct API GET
   and UID comparison, not only an informer cache miss; a Pod still returned
   by the API with the bound UID remains present even when it carries a
   deletion timestamp. Single-replica
   single-writer operation, no leader election, and strict-mode
   no-preemption are explicit deployment boundaries with probes, PDB, and
   counters/events rather than accidental omissions.

6. **Evidence, approval, and release gates.** Required CI builds the full image
   matrix and installs the packaged chart in a kind closed-loop job. The kind
   scenario manifest must contain the exact scenario set with zero pending and
   zero failed scenarios and is retained with its commit and image digests.
   The native runner records `approved_by`, `approval_reference`,
   `approval_scope`, source commit/tree/archive hash, rejects untracked source
   files, and requires a separately recorded reviewer handoff. Native Linux
   single-GPU `collect`, `cluster`, and closed-loop runs remain owner-gated
   and unrun. Registry publishing, DRA, MIG, multi-node, and HA remain outside
   this decision.

7. **Scope adjustment.** Image build, packaging, Helm deployment, and
   verification of the active loop are active engineering scope. Registry
   publishing and supply-chain certification are not claimed until separately
   executed. The frozen-area table in `docs/scope.md` is updated accordingly.

## Alternatives

- **Keep hand-written kind manifests as the only deployment.** Rejected: they
  are test scaffolding with runtime-generated secrets and do not prove that a
  packaged install works.
- **Use the collector's total capacity as an allocator observation.** Rejected:
  it labels a static value as sampled allocator state and makes gap
  reconciliation circular.
- **Allow multiple leases per card and keep card-wide release evidence.**
  Rejected for the active loop; one lease per card makes the baseline probe
  meaningful. Multi-lease release needs a per-allocation source.
- **Require HA leader election before shipping the single-node loop.** Deferred;
  the loop is explicitly single-writer and non-HA. Probes, PDB, and fail-closed
  webhook behavior make that boundary observable without claiming availability.
- **Publish images automatically on every build.** Rejected: registry writes
  remain an explicit owner decision with digest outputs and verification.

## Consequences

- `hack/build-images.sh`, release workflows, CI, Helm, and kind tests consume
  one component list. Existing images gain version/revision labels and digest
  references.
- Telemetry snapshots and declared views gain source/identity fields; strict
  experiments must label static capacity instead of synthesizing allocator
  freshness.
- Admission and observer gain single-card occupancy checks; overlapping-lease
  tests need the new cap or an explicit unsupported-lease boundary.
- Helm becomes the supported full-loop installer; Kustomize documentation is
  narrowed to legacy admission-only use.
- Kind evidence becomes a required, packaged deployment check with strict
  scenario accounting; native evidence remains owner-gated and requires
  explicit approval/reviewer records.
