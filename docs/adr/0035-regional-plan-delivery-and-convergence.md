# 0035: Regional plan delivery, fencing, and convergence model

- Status: Accepted
- Date: 2026-12-31

## Context

The capacity/quota ledger in ADR 0033 accounts for reservations and
settlements but does not model the interaction with a region-local lease
authority: plan delivery during a partition, duplicate delivery, a lost result
after local application, a stale epoch after local recovery, or reconciliation
when the ledger and local report diverge.

## Decision

Add `pkg/regionalplan`, a deterministic composition of the capacity ledger and
region-local lease authorities:

- a `LocalAuthority` owns local lease state and fixed regional capacity; it is
  the only component that creates or terminates local leases;
- plans carry region, reservation, epoch, monotonic plan version, and resource
  amounts; a local authority accepts a plan only at its current epoch and a
  newer plan version, applies it all-or-none, and returns the same result for
  an identical replay;
- a `Controller` reserves ledger capacity/quota with `Prepare`, delivers a
  plan with `Deliver`, compensates ledger reservations on known local rejection
  (stale epoch, stale plan, insufficient local capacity), and settles the
  ledger after local acceptance;
- a lost result or duplicate delivery converges by replaying the same plan at
  the local authority and retrying settlement at the ledger;
- a local release requires Pod-gone and device-release evidence; the
  controller records it in the ledger with `Terminate`; a partitioned release
  is visible as a reconciliation difference and converges on retry;
- `SyncEpoch` raises the ledger fenced epoch to match a recovered local epoch;
  older epochs fail closed; `Reconcile` exposes deterministic differences.

## Scope boundaries

This is an in-memory deterministic model. It adds no controller binary,
network transport, remote storage, lease-authority replication, CRD, or
multi-cluster deployment. It does not change C1-C3 or grant the global planner
authority to create or terminate local leases.

## Consequences

- Multi-region failure modes (partitioned delivery, lost results, stale epoch,
  duplicate plan/result, compensation, reconciliation convergence) are testable
  without a cluster.
- A production global controller and durable storage remain a separate
  owner-gated decision.
