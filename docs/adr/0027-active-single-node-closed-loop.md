# 0027: Active single-node closed loop

Status: Accepted.

## Context

The active contract defines a binding-time measured gate (C1), immutable
allocation identity (C2), and terminal occupancy with Pod-gone plus
device-release evidence (C3). The production components satisfy those rules
individually: the standard kube-scheduler extender evaluates the gate, the
admission service owns the lease journal and evidence rules, and the journal
preserves identity and terminal state across restart.

The default single-node deployment does not connect those components into one
operational loop. The extender returns node names and scores only and never
creates a lease. The admission service is exercised by the single-node
harness, tests, and manual clients rather than by the scheduler path. The
optional scheduler adapter has a code-level Reserve/PreBind/Bind handoff but is
not a deployed scheduler. The lease controller also has only one credential for
status, heartbeat, and completion; active evidence requires a separate
`evidence_observer`, and active leases without a device field can currently
receive a fabricated `device_released` fact from Pod state alone.

This decision defines an opt-in single-node closed loop that uses the standard
kube-scheduler and the existing admission authority. It does not add a new
lease authority, a custom scheduler binary, DRA, multi-node scheduling, or HA.

## Decision

The closed loop is:

```text
telemetry snapshot
  -> lease-aware standard extender (gate + live-lease overlay)
  -> lease-gate controller (reserve/bind/activate before scheduling)
  -> kube-scheduler binds the Pod
  -> independent observer (Pod-gone + device-release evidence)
  -> admission terminal transition and unique capacity return
```

The following rules apply when the closed-loop flags are enabled.

1. **Admission remains the single lease authority.** The extender and observer
   read or report state through the admission service; neither keeps an
   authoritative occupancy count. Live lease capacity is overlaid with
   `lease.EffectiveCard` and `lease.OverlaysCardSnapshot`, not a second ledger.
2. **Read-only lease reader.** Named admission callers may opt into a
   read-only capability that permits `GET /status` and `GET /live-leases` only.
   Read-only callers cannot create, bind, activate, heartbeat, or complete
   leases. Existing active caller requirements (at least one non-observer
   creator and one evidence observer) are unchanged.
3. **Lease-aware extender.** The active extender accepts a lease admission URL,
   a token environment variable, and a strict lease requirement. In strict
   mode, a GPU Pod is eligible on a node only when a matching live lease exists
   for that Pod and node and the live leases are overlaid before gate and
   feasibility evaluation. An unreachable or invalid lease feed fails closed
   for GPU Pods; CPU-only Pods remain unaffected. The default gate-only
   behavior remains available when strict lease mode is not enabled.
4. **Scheduling gate enrollment.** A GPU Pod enters the loop through the
   scheduling gate `gpu-reconcile/lease-bound`. The `lease-gate-controller`
   watches eligible GPU Pods, resolves the single configured node and card,
   reserves a pending lease at admission, binds the real Pod UID, activates the
   lease, and then removes the scheduling gate. It records the lease identity
   on the Pod for the observer. A mutating admission webhook may inject the gate
   at Pod creation; without the webhook, Pod templates must carry the gate.
   The controller is idempotent, uses bounded retries, never creates a second
   lease for the same Pod, and leaves the gate in place on any failed step.
5. **Independent evidence observer.** Active terminal evidence requires both a
   Pod-gone observation from the Kubernetes API and an independent
   device-release observation from the configured device-release source. Pod
   state alone must not synthesize `device_released`. The observer uses a
   dedicated evidence-observer credential, cannot create or activate leases or
   read mutation-only state, and submits complete terminal evidence with the
   lease, Pod UID, card, node, and device identity fields that apply. Owner and
   observer credentials remain separate. Missing, partial, delayed, mismatched,
   or duplicate evidence leaves capacity committed or is handled idempotently;
   it never returns capacity twice.
6. **Failure and restart semantics.** An unreachable admission service or lease
   feed fails closed in the extender. A controller failure before activation
   keeps the Pod gated and retries with backoff. A bound pending or active lease
   is never timer-reclaimed; if its Pod disappears before scheduling, the
   observer supplies the required evidence before the lease can terminalize.
   A restarted controller or observer reconstructs state from admission and
   Kubernetes objects without inventing a new authority.
7. **Scope and evidence boundary.** This path targets one node, one GPU, and
   non-DRA Pods. DRA claims remain outside the closed loop, and multi-node,
   MIG, HA, and multi-writer admission remain out of scope. Kind or synthetic
   telemetry and device-release runs validate plumbing only; they are marked
   functional evidence and do not establish out-of-memory prevention. The
   native Linux single-GPU claim-grade experiment remains an owner-gated
   environment requirement.

## Alternatives

- **Custom scheduler binary with the framework adapter.** Reuses the existing
  Reserve/PreBind/Bind lifecycle, but adds a scheduler build and runtime outside
  the standard-extender deployment and would make the optional adapter the
  active path. Deferred.
- **Extender bind hook.** A bind hook would have to perform both the API bind
  and lease activation with partial-bind rollback semantics; the standard
  extender contract does not provide an atomic pre-bind lease handoff. Rejected
  for this wave.
- **DRA preallocation as the only loop.** DRA already has synthetic combined
  evidence, but it is outside the active single-node scope and does not solve
  the standard kube-scheduler GPU Pod path. Deferred.
- **Pod-only evidence for every lease.** Rejected because it contradicts C3's
  requirement that Pod-gone and device-release are separate facts.

## Consequences

- New opt-in flags and a read-only caller capability extend existing interfaces
  without changing the default gate-only behavior.
- A controller and an observer can run in the nested scheduler plugin module,
  reusing its existing Kubernetes client libraries; the root module remains
  dependency-free.
- Control-plane manifests, Helm values, and kind tests need separate tokens for
  the creator, observer, and read-only extender caller.
- The active evidence boundary distinguishes deterministic core tests, synthetic
  or kind closed-loop functional tests, and the separately gated native Linux
  claim-grade run. No synthetic result is promoted to claim-grade evidence.
- The bounded active model and conformance tests remain the formal core; new
  closed-loop tests cover the production wiring and failure paths.
