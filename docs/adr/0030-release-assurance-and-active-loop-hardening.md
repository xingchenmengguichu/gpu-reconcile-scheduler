# 0030: Release assurance and active-loop hardening

Status: Accepted.

## Context

ADR 0027, ADR 0028, and ADR 0029 define the active single-node loop and its
packaged deployment. A release audit found concrete contract, deployment, and
CI gaps that must be closed before a new release can be called complete:

- The release image matrix has five images, while the supported active-loop
  deployment uses four. The DRA driver is still built and released although
  DRA is outside the active claim.
- Gate-controller retries can replay a terminal create request after an
  unbound lease expires and block a Pod indefinitely. A half-open scheduled
  window can create an empty lease and advance the journal revision.
- `/status` omits `pod_bound_millis`, so a bound-pending timeout can fall back
  to the reservation start. The Helm chart accepts namespace exemptions and a
  device-release source without wiring them to the components.
- Required CI does not enforce image pinning or version synchronization, tool
  versions float, and the registry publish workflow does not verify the tag,
  sign or attest pushed images, or verify registry digests.
- The repository's OpenSSF Scorecard score contains structural limits that
  cannot be repaired from code, while several local checks can be improved.

This decision makes release assurance explicit without changing the native
Linux claim-grade boundary.

## Decision

1. **Release matrix and active-loop support.** The release image matrix keeps
   five images: `extender`, `lease-controller`, `lease-gate-controller`,
   `collector`, and `dra-driver`. The supported active-loop deployment and
   claim use the first four. `dra-driver` is a frozen compatibility image that
   remains built, tested, packaged, and released for repository continuity but
   is outside the active-loop claim. The partition planner remains excluded.

2. **Release and registry publication.** GitHub release packaging, signing,
   and publication are active engineering work governed by `RELEASE.md` and
   require per-release owner approval. Registry publication is a separate
   owner-gated workflow. A published image must have a recorded digest,
   signature, SBOM, and provenance; the chart continues to accept
   digest-pinned references. A release environment approval is required before
   assets are attached or images are pushed. The package visibility follows
   the public repository unless the owner records a different decision.

3. **Admission and lease contract.** Invalid scheduled windows are rejected
   before any lease state or journal revision changes. An idempotent create
   replay that resolves to a terminal lease is reported distinctly so a
   controller can choose a fresh request ID; it is never treated as an
   invalid response or silently turned into a new lease. Lease status views
   preserve `pod_bound_millis` so bound-pending timeouts use the bind time.

4. **Deployment wiring.** Helm `activeLoop` must pass namespace exemptions and
   the device-release declared source to the components that enforce them.
   A retained admission PVC needs an explicit existing-claim path and an
   actionable failure when a reinstall cannot adopt it. The deployment stays
   single-node, single-writer, and non-HA.

5. **CI and supply-chain checks.** Required CI includes image-reference
   pinning and version synchronization checks. Tool versions and Python
   dependencies are pinned; release assets carry provenance; dependency review
   applies explicit severity, scope, and license policy. Structural Scorecard
   limits such as repository age, missing external reviewers, or absent
   external contributors are recorded as limits rather than gamed.

## Alternatives

- Remove `dra-driver` from the release matrix: rejected to avoid dropping a
  frozen compatibility artifact without a separate migration decision.
- Push registry images from the release workflow: rejected to keep release
  attachment and registry publication under separate owner approvals.
- Accept a terminal create replay as a new lease: rejected because it hides
  identity reuse and can return capacity twice.
- Require external approvals or register external badges solely to raise
  Scorecard: rejected because those are project-governance decisions, not
  engineering evidence.

## Consequences

The active-loop image, chart, experiment, and evidence boundaries stay
unchanged. New regression tests cover the lease window, replay, status, chart
wiring, build-pin, and end-to-end failures. Release notes record the actual
assets, registry digests, verification commands, and remaining owner-gated
limits. Native Linux claim-grade runs, real hardware allocator or device
probes, DRA, MIG, multi-node, HA, and security certification remain outside
this decision.
