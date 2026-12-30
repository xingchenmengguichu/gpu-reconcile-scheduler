# 0028: Closed-loop evidence ordering, observer recovery, and strict scheduler paths

Status: Accepted.

## Context

ADR 0027 connects the standard kube-scheduler, the lease-gate controller, the
admission authority, and an independent observer into an opt-in single-node
closed loop. The happy path works, but four failure boundaries remain weak:

- A terminal evidence record has one aggregate timestamp. It cannot show that
  device release was observed after Pod-gone, and admission does not bound how
  old a release observation may be when the terminal transition commits.
- The observer discovers leases from mutable Pod annotations. If the observer
  restarts after a Pod disappears, or the annotation is lost, no candidate is
  produced and an active lease cannot return capacity.
- Strict lease enforcement is applied in the standard extender filter and
  prioritize paths. Legacy filter, prioritize, and preemption routes can still
  plan against cards without the live-lease overlay.
- The gate controller patches Pods without UID and resourceVersion
  preconditions, trusts persisted lease annotations without checking the Pod
  request, and can leave a lease active forever when a Pod never schedules.
  The strict closed loop also accepts a declared-free value that was copied
  from measured free when the snapshot had no declared observation.

This decision closes those boundaries without adding a second lease authority,
changing the default gate-only extender, or promoting synthetic runs to
claim-grade evidence.

## Decision

1. **Ordered, fresh terminal evidence (v2).** `TerminalEvidence` gains
   `pod_gone_at_millis` and `device_released_at_millis`. A new terminal
   transition for an active or bound-pending lease requires both fields to be
   nonzero and requires:

   - `pod_gone_at_millis >= max(start_millis, pod_bound_millis, activation_millis)`;
   - `device_released_at_millis >= pod_gone_at_millis`;
   - neither timestamp is later than the transition clock;
   - `transition_now - device_released_at_millis <= evidence_max_age`.

   `observed_at_millis` remains in the wire format and is set to
   `device_released_at_millis` by new writers. Active admission requires a
   positive `-evidence-max-age` (default 30s). New terminal transitions reject
   v1 evidence that lacks the ordered fields. Already-persisted terminal
   journal records remain readable on restore and are never used as evidence
   for a new transition.

2. **Observer recovery from admission state.** The observer role uses its
   existing `evidence_observer` credential only for `/complete` and `/abort`
   and a separate `read_only` credential for `GET /live-leases`. It hydrates
   active and bound-pending work from the admission authority on startup and
   after restart, keyed by lease ID, and treats Pod annotations as consistency
   hints rather than the source of lease identity. A missing annotation does
   not hide a lease; a conflicting annotation blocks evidence. The live lease
   view adds `pod_id`, `pod_bound_millis`, and `claim_uid` so the observer can
   reconstruct the complete lease identity without creating a partial record.
   The observer records Pod-gone per lease and only submits evidence after a
   device-release sample observed at or after that time.

3. **Strict paths are uniform.** When `-require-lease` is enabled, every GPU
   filter and prioritize entry point uses the same live-lease feed, overlay,
   and presence check. GPU preemption under strict mode fails closed with an
   explicit `lease_preempt_unsupported` reason instead of planning against
   raw card capacity. CPU-only and unmanaged DRA Pods keep their existing
   behavior.

4. **Gate controller preconditions.** Pod annotations and scheduling-gate
   removal use atomic JSON Patch `test` operations on `metadata.uid` and
   `metadata.resourceVersion`. Before bind, activation, and gate removal the
   controller verifies that the live lease matches the current Pod request and
   identity (Pod UID, node, card, slices, memory, state). An opt-in
   `-unscheduled-timeout` deletes only Pods that are still unscheduled and
   hold an active lease; the Pod then follows the normal evidence-gated
   release path. The default remains fail-closed without deletion.

5. **Declared provenance in strict mode.** The strict closed loop requires an
   explicit declared-free sample with a declared timestamp and rejects the
   legacy measured-to-declared fallback as `declared_unavailable`. The default
   gate-only extender keeps its existing snapshot compatibility. Snapshots
   used by strict closed-loop manifests carry declared fields explicitly.

6. **Evidence and compatibility boundary.** Evidence v2 and observer recovery
   are functional safety rules, not proof of truthful hardware observations.
   The observer's device-release source remains an injected probe; the native
   Linux single-GPU claim-grade run and a real allocator/device-release probe
   stay owner-gated. The evidence matrix in `docs/scope.md` keeps the claim
   levels separate: deterministic core/model checks, the deterministic synthetic
   active-loop experiment, kind functional wiring (synthetic telemetry and
   device-release snapshots), WSL2 platform-limited checks with
   `claim_grade=false`, and native Linux owner-gated evidence. The native
   closed-loop deployment phase is pre-registered in
   `experiments/single-node/README.md` using the production lease-gate
   controller, observer, lease-aware extender, admission service, and real node
   telemetry/device-release observation; it remains unrun. Future WSL and
   native runners archive sanitized stage transcripts, while the frozen
   `wsl2-20261229` archive keeps its non-auditable status because its raw
   preflight and k3s smoke logs were not kept. The root module adds no
   dependency. Frozen results, platform-limited archives, DRA, MIG, multi-node,
   and HA remain outside this decision.

## Alternatives

- **Keep one timestamp and trust observer ordering.** Rejected because a
  stale release sample can be reused after reallocation and admission cannot
  bound its age.
- **Let the observer keep a local checkpoint only.** Rejected because a
  restarted observer with an empty disk still loses the lease; admission is
  the authority and already exposes a read-only lease view.
- **Make the observer an owner/status client.** Rejected because it would
  collapse the evidence-observer and creator privileges.
- **Keep preemption on the legacy path and document it.** Rejected because a
  misconfigured URL prefix would silently bypass strict lease accounting.
- **Derive declared free from measured free in strict mode.** Rejected because
  the feasibility check would compare the measured snapshot with itself.

## Consequences

- Admission journals persist two new evidence timestamps; legacy terminal
  records stay readable. New active evidence clients must send v2 fields.
- The observer deployment needs a second read-only token and read URL; its
  Helm values and kind manifests need both credentials.
- Strict closed-loop snapshots must carry explicit declared fields and
  timestamps.
- The extender and lease package gain one shared overlay index; the default
  gate-only path and CPU behavior are unchanged.
- The active bounded model gains ordered-evidence, observer-recovery, and
  strict-path rules, with refinement witnesses mapped to the new tests.
- The native closed-loop deployment protocol and its post-run handoff check are
  prepared and owner-gated; no synthetic or kind result changes the claim-grade
  boundary or active paper numbers.
