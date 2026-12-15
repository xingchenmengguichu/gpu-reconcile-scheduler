# Queue and quota boundary

> Status: design record ｜ last updated: 2026-12-15.
>
> This page answers G-08: where a queue/quota layer ends and the device-level
> reconciliation gate begins. It does not implement a queue, CRDs, a webhook, or
> a Kueue client. It records the boundary and one contract test.

## Question

When a scheduler sits under a quota or queue layer, which layer may reject a
workload, and which layer may reject a card or node? Mixing those decisions
would let a quota denial be misreported as a GPU failure or a GPU rejection be
charged against quota.

## Boundary

| Layer | Owns | Inputs | Outputs | Must not do |
|---|---|---|---|---|
| Queue/quota (for example Kueue) | Whether a workload may enter scheduling at all | Workload, quota/cohort, priority, borrowing policy | `admit` or `deny` with a quota reason; later quota release | Read or mutate card telemetry; create leases; choose a card or device |
| Device layer (`pkg/reconcile`, `pkg/feasibility`, `pkg/plugin`, `pkg/extender`) | Whether a particular card/node can host an already-admitted pod | `model.Pod`, card declared/measured views, gate margin/age, scoring weights | Passing cards/nodes, rejection reason, pending/active lease, bind callback | Charge, refund, or inspect quota; retry a denied workload; mutate queue policy |

The flow is strictly one-way:

```text
quota layer --(admitted, quota reserved)--> device gate --> card/node decision
     ^                                                                 |
     +---------------- quota release on terminal lease ----------------+
```

A quota-denied workload never reaches the gate, feasibility checker, scorer, or
lease manager. A device-layer rejection never changes quota and must be
reported as a device reason (`stale_telemetry`, `measured_shortfall`, `slices`,
`declared_memory`, or a score decision), not as a quota failure.

## Contract test

`test/contract/quota_boundary_test.go` pins the two halves of the contract
without requiring a Kubernetes dependency:

1. a quota denial returns `quota_denied` and invokes the device gate zero times;
2. a quota allowance invokes the shared `pkg/plugin` Filter once and preserves
   the device rejection reason (`stale_telemetry`) or admissions result.

The test is a boundary contract, not a scheduler integration: a real adapter
still needs a queue controller and a quota-release hook on terminal leases.

## Failure modes and decisions

- **Quota denial must not fall through to the gate.** Otherwise a workload
  blocked by tenant policy could be reported as an unschedulable GPU and retried
  in a tight loop.
- **Device rejection must not release quota.** An admitted workload whose card
  fails the gate remains the quota layer's responsibility until it is
  rescheduled or cancelled.
- **Pending leases count against the device but not against a second quota
  admission.** The caller reserves quota once before entering the device layer
  and releases it only after a terminal lease transition.
- **Kueue/queue composition is an integration, not a new policy.** The active
  repository keeps its scheduling stage narrow; the queue layer can sit above
  the HTTP extender or the tagged kube-scheduler framework adapter.

## Open implementation work

A real composition needs an integration test against a pinned queue controller,
a quota-release hook wired to terminal lease events, and failure injection for
quota-release failures. Those require an owner-approved environment and are not
claimed by this page. The active test proves only the ordering and the
non-leakage boundary above.
