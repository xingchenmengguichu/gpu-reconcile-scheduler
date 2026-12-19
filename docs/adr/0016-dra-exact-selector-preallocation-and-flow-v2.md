# 0016: DRA exact-selector preallocation, driver adoption, and Flow v2

- Status: Accepted
- Date: 2026-12-19

## Context

The DRA-first path still created leases only in the kubelet driver at
`NodePrepareResources`, after the default scheduler had already allocated a
device. A conflict surfaced as a stuck `ContainerCreating` pod instead of a
pre-scheduling failure. ResourceSlice devices lacked stable node/device/card
selectors suitable for exact claims, and the reservation/placement flow was a
single-node, two-card happy path without stale/gap replan, hold failure,
backfill baseline, or loopback SMTP. The Helm chart does not ship the nested
controller binaries, so the local/kind boundary must stay explicit.

## Decision

1. **Preallocated claim lease identity.** `model.Lease`, admission
   create/view/status, the journal replay check, and the admission client carry
   optional `claim_id` (`namespace/name`). The placement/claim controller
   reserves a pending lease with `source=placement` and the exact
   node/card/device/partition plus `claim_id` **before** creating the claim.
2. **Exact ResourceClaim selectors.** The DRA publisher always publishes
   `gpu-reconcile.io/type`, `device_id`, `node`, and `card_id`, plus
   `partition_id` and mapped card identity attributes when present (attribute
   local names use C-identifier underscores because the Kubernetes API rejects
   hyphens; this supersedes the earlier `card-id` naming in ADR 0007).
   `plugins/kube-scheduler/claim` builds a v1 `ResourceClaim` whose
   `Exactly` request has one CEL selector matching driver, type, node,
   device_id, card_id, and optional partition_id; tests compile the selector
   with the Kubernetes DRA CEL compiler and prove only the target device
   matches. The package also builds an optional Pod referencing the claim and
   provides `Preallocator.Preallocate`: shared `placement.Planner` decision →
   pending admission lease → exact claim → optional Pod. Admission conflict
   fails before any claim is created; claim/Pod creation failure aborts the
   pending lease and cleans up partial resources; retries are idempotent via
   deterministic request IDs and existing-object verification.
3. **One-shot CLI and image.** `plugins/kube-scheduler/cmd/placement-controller`
   reads a strict request file, telemetry snapshot, optional topology, device
   mapping, and admission lease snapshot, then runs the preallocator. Its
   local image build is `deploy/images/Dockerfile.placement-controller`.
4. **Driver preallocation adoption.** During prepare the DRA driver matches a
   live `placement`/`reservation` lease by `claim_id` and exact
   node/card/device/partition, activates a pending lease (keeping the same
   lease ID), and records it in prepared state. A terminal, ambiguous, or
   mismatched claim lease fails closed before CDI. The lease protector excludes
   only that claim's own preallocation lease during its pinned allocation, while
   all other live leases remain protected. Unprepare completes/aborts the
   adopted lease before removing state; the generic lifecycle agent skips
   terminal actions for both `dra` and `placement` sources.
5. **Flow v2 and kind combined script.** `pkg/flow` now runs four cards across
   two nodes, proves explicit NVLink ranking changes placement relative to the
   no-link baseline, uses loopback SMTP (not a capture sender), asserts panel
   totals/truncation/live-wait/device consistency, and reports deterministic
   no-backfill vs backfill wait/idle-gap numbers plus stale-card rejection and
   hold-failure replanning. `test/e2e/dra/combined.sh` deploys admission + DRA
   driver + placement-controller in kind, verifies exact selector/CDI/lease
   identity, a competing unallocated claim, and lease release on unprepare.
   GitHub-hosted Actions run 50467158988 (job 155719872032) passed on synthetic
   kind devices (`lease-1` adopted active on `gpu-0`, CDI mount OK, competitor
   unallocated, unprepare released the lease); see
   [dra-preallocation-local.md](../../evidence/dra-preallocation-local.md).

## Alternatives

- Let the DRA driver create all leases at prepare: rejected because scheduling
  already picked the device and conflicts surface too late.
- Encode exact devices only by pool/device in claim status: rejected because
  the scheduler needs selectors before allocation; publisher attributes plus
  CEL selectors are the Kubernetes DRA v1 contract.
- Abort an existing preallocated lease when a retry sees an existing claim:
  rejected because idempotent retries must preserve the lease/claim pair;
  only a verified selector mismatch fails closed.
- Replace the kind scripts with local mocks: rejected; the combined script
  runs in the path-filtered DRA workflow on a real kind cluster.

## Consequences

- Preallocation conflicts are visible before claim creation; the driver
  verifies and activates the exact preallocated lease rather than creating a
  duplicate.
- The publisher's ResourceSlice attribute contract expanded (type, device_id,
  node, card_id, optional partition/card identity); docs and tests are updated.
- Combined kind conformance passed in GitHub-hosted Actions run 50467158988
  with synthetic devices; this is synthetic-kind evidence, not real GPU/MIG,
  multi-host HA, or real-cluster evidence. G-106 stays in progress pending
  framework-runtime/custom-scheduler conformance, real-environment evidence,
  and controller chart deployment. No assessment score or external
  email/Alertmanager claim changes.
