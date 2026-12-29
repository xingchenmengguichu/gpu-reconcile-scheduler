# 0023 — Contract refinement, atomic activation, and concrete-model closure

- Status: Accepted
- Date: 2026-12-22

## Context

After ADR 0022, a source/contract audit found counterexamples that the frozen
bounded models v2/v3 did not cover:

- `lease.EffectiveCard` used the measured sample timestamp for both declared
  and measured overlays; a newer measured sample could make an active lease
  appear reflected in an older declared view;
- `Manager.restore` validated each lease but not duplicate live allocation,
  claim, claim-UID, exact-device, or partition occupancy across leases;
- strict activation revalidation ran outside the store writer lock and did not
  revalidate device binding/quarantine/generation;
- `dra.Allocator.ReplacePool` marked old claims stale but allowed their devices
  to be reallocated before explicit release/unprepare;
- `Store.SetRequireTerminalEvidence` did not persist until a later mutation;
- replay accepted changed terminal evidence for an already-terminal lease;
- pending exact-device reclaim protection depended on a `Source` string;
- `Gate.Disabled` could be combined with strict freshness/activation/slice
  options;
- the bounded models v2/v3 had known abstraction gaps (capacity resurrection
  after restore, active hard-ended window release, categorical evidence bounds,
  and progress without an explicit fairness assumption).

Frozen v2/v3 evidence cannot be edited, and no TLA+/Alloy/Coq toolchain is a
repository dependency.

## Decision

1. **Separate channel clocks.** `EffectiveCard` overlays declared fields using
   `DeclaredSampledAtMillis` (legacy fallback to `MeasuredAtMillis` only when
   absent) and measured fields using `MeasuredAtMillis`; pending and terminal
   semantics remain unchanged.
2. **Restore validates live cross-lease conflicts.** Restore rejects duplicate
   live allocation IDs, claim IDs/UIDs, exact devices, and `(card, partition)`
   entries; terminal history may repeat old identities. Partitions require a
   device ID.
3. **Atomic activation revalidation.** Add `lease.Store.ActivateWithCheck`; the
   check runs after reload under the same writer lock as the mutation, and
   admission revalidates gate/feasibility plus exact-device binding at
   activation. `LeaseStore` exposes the method and the handler passes a typed
   rejection through the existing HTTP error mapping.
4. **DRA stale blockers.** Stale claims from a previous pool generation keep
   blocking their exact device ID in both free and pinned allocations until
   `Release`/unprepare; same-claim re-pin at a new generation remains allowed.
5. **Durable strict policy immediately.** `Store.SetRequireTerminalEvidence`
   persists the policy under the writer lock and returns an error; admission
   startup aborts if persistence fails. Legacy/in-memory manager toggles remain
   for non-persistent users.
6. **Replay evidence integrity.** A replay that supplies evidence must match
   the persisted terminal record; altered/partial evidence is rejected, while
   payload-less idempotent retries still return the committed lease.
7. **Structural reclaim protection.** Any pending exact-device lease is
   protected from idle reclaim regardless of `Source` spelling; card-level
   pending leases keep the timer path.
8. **Strict config conflict rejection.** Admission, extender options/state/gate
   construction, and Helm templates reject `Gate.Disabled` combined with
   strict freshness/activation/window/slice options.
9. **Model v4 + concrete refinement.** Add dependency-free
   `experiments/contract-model-v4` (16 models, 62 arms, 16 primary invariant
   counters, fail-closed BFS caps) covering the fixed rules plus two-phase
   snapshot, etcd fencing, and fair bounded progress; add
   `experiments/contract-refinement` (10 concrete exported-API traces projected
   to abstract labels); add `docs/architecture/proof-obligations.md` mapping
   assumptions and obligations to code/tests/models/experiments. Frozen v2/v3
   artifacts are unchanged and remain historical; v4 supersedes their active
   semantics where they differ.
10. **Local integration evidence.** Add
    `experiments/controller-admission-restart` driving the real
    reservation-controller loop against a real loopback admission HTTP
    handler/client over a file journal with restart/replan/strict-evidence
    scenarios. No new TLA+/Alloy toolchain, no machine-proof claim.

## Alternatives considered

- **Fold fixes into v2/v3 model files.** Rejected: that would change frozen
  artifacts and break reproducibility; a new v4 model keeps history explicit.
- **Add TLA+/Alloy now.** Rejected: it is a new external toolchain/CI and
  reproducibility dependency; the Go bounded models + concrete refinement
  harness plus an obligation ledger improve coverage without hiding that
  decision.
- **Make global clock watermark mandatory.** Rejected for this round: it would
  be a broad behavior change; A2 is narrowed to per-lease monotonicity with an
  explicit operational assumption.
- **Require payload on replay.** Rejected for compatibility: matching supplied
  evidence is enforced, while omitted evidence stays an idempotent read of the
  committed result.

## Consequences

- Legacy defaults remain compatible; new strict checks are opt-in.
- Strict deployments that previously relied on source-string reclaim or
  out-of-lock activation checks now fail closed more conservatively.
- All old frozen experiments remain unchanged; new artifacts must be generated
  from a clean commit with clean `artifactmeta/v1` sidecars.
- G-26/G-106 stay `in-progress`; G-100/G-101/G-105 stay open; no real-cluster,
  GPU/MIG, HA, upstream, registry, or security-certification claim is added.
