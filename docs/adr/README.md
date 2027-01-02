# Architecture decisions

An Architecture Decision Record (ADR) records a decision that changes an interface, a dependency, a configuration default, or a compatibility promise. A design issue (RFC) proposes the change; an accepted RFC lands as an ADR here.

## Index

| ADR | Title | Status |
|---|---|---|
| [0001](0001-reconcile-before-bind.md) | Reconcile measured state before bind | Accepted |
| [0002](0002-seven-narrow-interfaces.md) | Seven narrow interfaces | Accepted |
| [0003](0003-lease-terminal-state.md) | Lease as an occupancy contract | Accepted |
| [0004](0004-etcd-authority-audit-backup-boundaries.md) | Etcd authority, audit, and backup boundaries | Accepted |
| [0005](0005-local-gap-scope.md) | Local gap scope: opt-in mechanisms, partition, adapter/eviction, and evidence upkeep | Accepted |
| [0006](0006-local-identity-policy-and-archive-boundaries.md) | Local identity, opt-in topology/fragmentation policy, console concurrency, and archive boundaries | Accepted |
| [0007](0007-live-lease-form-and-dra-identity.md) | Opt-in card form policy, live lease visibility, and DRA card identity | Accepted |
| [0008](0008-console-roles-ownership-rate-limit-and-evidence.md) | Console hardening, named admin roles, bilateral ownership enforcement, rate limiting, and local evidence upkeep | Accepted |
| [0009](0009-local-evidence-eviction-config-etcd.md) | Local score-uplift evidence, Eviction smoke, durable runtime config, and etcd fault boundaries | Accepted |
| [0010](0010-local-correctness-and-integration-hardening.md) | Local correctness and integration hardening | Accepted |
| [0011](0011-pre-live-correctness-and-single-node-validation.md) | Pre-live correctness closure and Tier A single-node validation preparation | Accepted |
| [0012](0012-end-to-end-closure.md) | End-to-end closure: DRA-first binding, lease authority, and reservation holds | Accepted |
| [0013](0013-device-authority-ownership-and-dra-lease-contract.md) | Device authority, ownership capability, partition identity, and DRA lease contracts | Accepted |
| [0014](0014-shared-placement-window-and-reservation-semantics.md) | Shared placement window kernel and reservation time semantics | Accepted |
| [0015](0015-reservation-controller-notification-hardening-and-panel.md) | Reservation controller, notification hardening, and read-only flow panel | Accepted |
| [0016](0016-dra-exact-selector-preallocation-and-flow-v2.md) | DRA exact-selector preallocation, driver adoption, and Flow v2 | Accepted |
| [0017](0017-allocation-identity-runtime-controller-and-occupancy.md) | Allocation identity, reconciling runtime controller, and conservative occupancy | Accepted |
| [0018](0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md) | Lifecycle recovery, deployment hardening, and device-provider preparation | Accepted |
| [0019](0019-formal-contract-positioning-and-evidence-scope.md) | Formal-contract positioning, verified related work, and offline evidence scope | Accepted |
| [0020](0020-contract-enforcement-refinements-and-model-v2.md) | Opt-in enforcement refinements: terminal evidence, binding-time validity, hold-safe planning, and contract model v2 | Accepted |
| [0021](0021-strict-enforcement-production-integration.md) | Strict-enforcement production integration, durable policy, measured slice accounting, and deployment/provenance closure | Accepted |
| [0022](0022-local-ha-provider-profile-and-experiment-closure.md) | Local etcd HA rendering and drills, provider-profile/CDI fixtures, and experiment provenance closure | Accepted |
| [0023](0023-contract-refinement-and-atomic-enforcement.md) | Contract refinement, atomic activation, and concrete-model closure | Accepted |
| [0024](0024-contract-closure-v5-and-full-chain-evidence.md) | Contract closure v5, full-chain evidence, and strict-evidence guards | Accepted |
| [0025](0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md) | Closure alignment: approved topic correction, commit-time activation clock, reset identity safety, restart-v2 observation, and two-phase local flow | Accepted |
| [0026](0026-delete-uid-preconditions-and-reset-fault-matrix.md) | Delete UID preconditions and reset fault matrix | Accepted |
| [0027](0027-active-single-node-closed-loop.md) | Active single-node closed loop | Accepted |
| [0028](0028-closed-loop-evidence-and-recovery.md) | Closed-loop evidence ordering, observer recovery, and strict scheduler paths | Accepted |
| [0029](0029-deployable-active-loop.md) | Deployable active single-node closed loop | Accepted |
| [0030](0030-release-assurance-and-active-loop-hardening.md) | Release assurance and active-loop hardening | Accepted |
| [0031](0031-multicard-dra-claim-and-lease.md) | Multi-card DRA exact claim binding and per-card leases | Accepted |
| [0032](0032-multinode-multizone-active-loop.md) | Multi-node and multi-zone active loop within one cluster | Accepted |
| [0033](0033-capacity-quota-ledger-and-regional-reconciliation.md) | Capacity and quota ledger with regional fencing and reconciliation | Accepted |
| [0034](0034-role-group-placement-and-lifecycle.md) | Prefill/decode role-group placement and lifecycle model | Accepted |
| [0035](0035-regional-plan-delivery-and-convergence.md) | Regional plan delivery, fencing, and convergence model | Accepted |
| [0036](0036-virtual-catalog-reconciliation.md) | Virtual GPU catalog reconciliation | Accepted |
| [0037](0037-read-only-catalog-projection.md) | Read-only catalog projection | Accepted |
| [0038](0038-capacity-ledger-storage-and-controller-contract.md) | Capacity ledger storage and regional controller contract | Proposed |
| [0039](0039-read-only-operations-console-and-local-rbac.md) | Read-only operations console and local role visibility | Accepted |
| [0040](0040-alert-templates-outbox-and-qr-confirmation.md) | Alert templates, outbox, and QR confirmation contract | Accepted |
| [0041](0041-panel-alert-confirmation-endpoint.md) | Narrow panel alert-confirmation endpoint | Accepted |
| [0042](0042-feishu-rate-limits-alert-cooldown-and-panel-access-audit.md) | Feishu rate limits, alert cooldown, and panel access audit | Accepted |
| [0043](0043-local-qr-cli-panel-integration-and-state-locks.md) | Local QR, CLI, and panel integration with cross-process state locks | Accepted |
| [0044](0044-panel-sessions-and-qr-webhook-binding.md) | Panel sessions and QR binding of the Feishu webhook | Accepted |

## Format

Use [template.md](template.md). An ADR is short: context, decision, alternatives, consequences. Supersede an ADR with a new one; do not rewrite history.
