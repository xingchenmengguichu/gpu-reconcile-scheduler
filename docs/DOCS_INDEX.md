# Documentation index

> Status: maintained index; last updated 2026-12-31.
>
> Active documents are listed in [docs/scope.md](scope.md); other pages are historical records.
>
> This index lists every Markdown document under `docs/`, `evidence/`, and `experiments/` with a relative link for published docs and evidence pages. Experiment READMEs are listed by repository path (experiments are excluded from the MkDocs site). Use [README.md](../README.md) for the project overview and [getting started](getting-started/quickstart.md) for the first run.

## Docs

### docs (top level)

- [`docs/artifact-evaluation.md`](artifact-evaluation.md)
- [`docs/faq.md`](faq.md)
- [`docs/glossary.md`](glossary.md)
- [`docs/scope.md`](scope.md)
- [`docs/style-guide.md`](style-guide.md)

### docs/adr

- [`docs/adr/0001-reconcile-before-bind.md`](adr/0001-reconcile-before-bind.md)
- [`docs/adr/0002-seven-narrow-interfaces.md`](adr/0002-seven-narrow-interfaces.md)
- [`docs/adr/0003-lease-terminal-state.md`](adr/0003-lease-terminal-state.md)
- [`docs/adr/0004-etcd-authority-audit-backup-boundaries.md`](adr/0004-etcd-authority-audit-backup-boundaries.md)
- [`docs/adr/0005-local-gap-scope.md`](adr/0005-local-gap-scope.md)
- [`docs/adr/0006-local-identity-policy-and-archive-boundaries.md`](adr/0006-local-identity-policy-and-archive-boundaries.md)
- [`docs/adr/0007-live-lease-form-and-dra-identity.md`](adr/0007-live-lease-form-and-dra-identity.md)
- [`docs/adr/0008-console-roles-ownership-rate-limit-and-evidence.md`](adr/0008-console-roles-ownership-rate-limit-and-evidence.md)
- [`docs/adr/0009-local-evidence-eviction-config-etcd.md`](adr/0009-local-evidence-eviction-config-etcd.md)
- [`docs/adr/0010-local-correctness-and-integration-hardening.md`](adr/0010-local-correctness-and-integration-hardening.md)
- [`docs/adr/0011-pre-live-correctness-and-single-node-validation.md`](adr/0011-pre-live-correctness-and-single-node-validation.md)
- [`docs/adr/0012-end-to-end-closure.md`](adr/0012-end-to-end-closure.md)
- [`docs/adr/0013-device-authority-ownership-and-dra-lease-contract.md`](adr/0013-device-authority-ownership-and-dra-lease-contract.md)
- [`docs/adr/0014-shared-placement-window-and-reservation-semantics.md`](adr/0014-shared-placement-window-and-reservation-semantics.md)
- [`docs/adr/0015-reservation-controller-notification-hardening-and-panel.md`](adr/0015-reservation-controller-notification-hardening-and-panel.md)
- [`docs/adr/0016-dra-exact-selector-preallocation-and-flow-v2.md`](adr/0016-dra-exact-selector-preallocation-and-flow-v2.md)
- [`docs/adr/0017-allocation-identity-runtime-controller-and-occupancy.md`](adr/0017-allocation-identity-runtime-controller-and-occupancy.md)
- [`docs/adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md`](adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md)
- [`docs/adr/0019-formal-contract-positioning-and-evidence-scope.md`](adr/0019-formal-contract-positioning-and-evidence-scope.md)
- [`docs/adr/0020-contract-enforcement-refinements-and-model-v2.md`](adr/0020-contract-enforcement-refinements-and-model-v2.md)
- [`docs/adr/0021-strict-enforcement-production-integration.md`](adr/0021-strict-enforcement-production-integration.md)
- [`docs/adr/0022-local-ha-provider-profile-and-experiment-closure.md`](adr/0022-local-ha-provider-profile-and-experiment-closure.md)
- [`docs/adr/0023-contract-refinement-and-atomic-enforcement.md`](adr/0023-contract-refinement-and-atomic-enforcement.md)
- [`docs/adr/0024-contract-closure-v5-and-full-chain-evidence.md`](adr/0024-contract-closure-v5-and-full-chain-evidence.md)
- [`docs/adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md`](adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md)
- [`docs/adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md`](adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md)
- [`docs/adr/0027-active-single-node-closed-loop.md`](adr/0027-active-single-node-closed-loop.md)
- [`docs/adr/0028-closed-loop-evidence-and-recovery.md`](adr/0028-closed-loop-evidence-and-recovery.md)
- [`docs/adr/0029-deployable-active-loop.md`](adr/0029-deployable-active-loop.md)
- [`docs/adr/0030-release-assurance-and-active-loop-hardening.md`](adr/0030-release-assurance-and-active-loop-hardening.md)
- [`docs/adr/0031-multicard-dra-claim-and-lease.md`](adr/0031-multicard-dra-claim-and-lease.md)
- [`docs/adr/0032-multinode-multizone-active-loop.md`](adr/0032-multinode-multizone-active-loop.md)
- [`docs/adr/0033-capacity-quota-ledger-and-regional-reconciliation.md`](adr/0033-capacity-quota-ledger-and-regional-reconciliation.md)
- [`docs/adr/0034-role-group-placement-and-lifecycle.md`](adr/0034-role-group-placement-and-lifecycle.md)
- [`docs/adr/0035-regional-plan-delivery-and-convergence.md`](adr/0035-regional-plan-delivery-and-convergence.md)
- [`docs/adr/0036-virtual-catalog-reconciliation.md`](adr/0036-virtual-catalog-reconciliation.md)
- [`docs/adr/0037-read-only-catalog-projection.md`](adr/0037-read-only-catalog-projection.md)
- [`docs/adr/0038-capacity-ledger-storage-and-controller-contract.md`](adr/0038-capacity-ledger-storage-and-controller-contract.md)
- [`docs/adr/0039-read-only-operations-console-and-local-rbac.md`](adr/0039-read-only-operations-console-and-local-rbac.md)
- [`docs/adr/0040-alert-templates-outbox-and-qr-confirmation.md`](adr/0040-alert-templates-outbox-and-qr-confirmation.md)
- [`docs/adr/0041-panel-alert-confirmation-endpoint.md`](adr/0041-panel-alert-confirmation-endpoint.md)
- [`docs/adr/0042-feishu-rate-limits-alert-cooldown-and-panel-access-audit.md`](adr/0042-feishu-rate-limits-alert-cooldown-and-panel-access-audit.md)
- [`docs/adr/0043-local-qr-cli-panel-integration-and-state-locks.md`](adr/0043-local-qr-cli-panel-integration-and-state-locks.md)
- [`docs/adr/0044-panel-sessions-and-qr-webhook-binding.md`](adr/0044-panel-sessions-and-qr-webhook-binding.md)
- [`docs/adr/README.md`](adr/README.md)
- [`docs/adr/template.md`](adr/template.md)

### docs/architecture

- [`docs/architecture/assessment-2026-12.md`](architecture/assessment-2026-12.md)
- [`docs/architecture/capacity-ledger.md`](architecture/capacity-ledger.md)
- [`docs/architecture/catalog-reconciliation.md`](architecture/catalog-reconciliation.md)
- [`docs/architecture/closed-loop-trace.md`](architecture/closed-loop-trace.md)
- [`docs/architecture/contribution-and-closure.md`](architecture/contribution-and-closure.md)
- [`docs/architecture/contributions-and-evidence.md`](architecture/contributions-and-evidence.md)
- [`docs/architecture/design-implementation-and-evidence.md`](architecture/design-implementation-and-evidence.md)
- [`docs/architecture/design-interrogation-2026-12.md`](architecture/design-interrogation-2026-12.md)
- [`docs/architecture/design-review.md`](architecture/design-review.md)
- [`docs/architecture/device-enforcement.md`](architecture/device-enforcement.md)
- [`docs/architecture/dra-core.md`](architecture/dra-core.md)
- [`docs/architecture/end-to-end-flow.md`](architecture/end-to-end-flow.md)
- [`docs/architecture/experiment-methodology.md`](architecture/experiment-methodology.md)
- [`docs/architecture/first-principles.md`](architecture/first-principles.md)
- [`docs/architecture/innovation-and-algorithms.md`](architecture/innovation-and-algorithms.md)
- [`docs/architecture/formal-contract.md`](architecture/formal-contract.md)
- [`docs/architecture/formal-contract-frozen.md`](architecture/formal-contract-frozen.md)
- [`docs/architecture/lease-state-machine.md`](architecture/lease-state-machine.md)
- [`docs/architecture/math-model.md`](architecture/math-model.md)
- [`docs/architecture/math-model-frozen.md`](architecture/math-model-frozen.md)
- [`docs/architecture/multicard-flow.md`](architecture/multicard-flow.md)
- [`docs/architecture/multinode-flow.md`](architecture/multinode-flow.md)
- [`docs/architecture/negative-results.md`](architecture/negative-results.md)
- [`docs/architecture/open-boundaries.md`](architecture/open-boundaries.md)
- [`docs/architecture/overview.md`](architecture/overview.md)
- [`docs/architecture/persistence-ha.md`](architecture/persistence-ha.md)
- [`docs/architecture/prefilter-boundary.md`](architecture/prefilter-boundary.md)
- [`docs/architecture/proof-obligations.md`](architecture/proof-obligations.md)
- [`docs/architecture/quota-boundary.md`](architecture/quota-boundary.md)
- [`docs/architecture/repository-layout.md`](architecture/repository-layout.md)
- [`docs/architecture/requirements-traceability.md`](architecture/requirements-traceability.md)
- [`docs/architecture/requirements-traceability-archive.md`](architecture/requirements-traceability-archive.md)
- [`docs/architecture/role-placement.md`](architecture/role-placement.md)
- [`docs/architecture/regional-planning.md`](architecture/regional-planning.md)
- [`docs/architecture/thesis-alignment-2026-12.md`](architecture/thesis-alignment-2026-12.md)
- [`docs/architecture/thesis-completeness-and-interrogation-2026-12.md`](architecture/thesis-completeness-and-interrogation-2026-12.md)

### docs/comparisons

- [`docs/comparisons/capability-matrix.md`](comparisons/capability-matrix.md)
- [`docs/comparisons/related-work.md`](comparisons/related-work.md)
- [`docs/comparisons/upstream.md`](comparisons/upstream.md)

### docs/contributing

- [`docs/contributing/review.md`](contributing/review.md)

### docs/getting-started

- [`docs/getting-started/install.md`](getting-started/install.md)
- [`docs/getting-started/quickstart.md`](getting-started/quickstart.md)

### docs/integrations

- [`docs/integrations/cli.md`](integrations/cli.md)
- [`docs/integrations/kube-scheduler-extender.md`](integrations/kube-scheduler-extender.md)
- [`docs/integrations/mcp.md`](integrations/mcp.md)

### docs/interfaces

- [`docs/interfaces/README.md`](interfaces/README.md)

### docs/operations

- [`docs/operations/alert-confirmation-integration.md`](operations/alert-confirmation-integration.md)
- [`docs/operations/alerting.md`](operations/alerting.md)
- [`docs/operations/alerts.md`](operations/alerts.md)
- [`docs/operations/cluster-readiness.md`](operations/cluster-readiness.md)
- [`docs/operations/api-stability.md`](operations/api-stability.md)
- [`docs/operations/audit-log.md`](operations/audit-log.md)
- [`docs/operations/branch-protection.md`](operations/branch-protection.md)
- [`docs/operations/ci-contexts-proposal.md`](operations/ci-contexts-proposal.md)
- [`docs/operations/ci.md`](operations/ci.md)
- [`docs/operations/collector.md`](operations/collector.md)
- [`docs/operations/completion-roadmap.md`](operations/completion-roadmap.md)
- [`docs/operations/control-panel.md`](operations/control-panel.md)
- [`docs/operations/gap-register.md`](operations/gap-register.md)
- [`docs/operations/local-gpu-and-feishu-validation.md`](operations/local-gpu-and-feishu-validation.md)
- [`docs/operations/local-testing.md`](operations/local-testing.md)
- [`docs/operations/maintenance.md`](operations/maintenance.md)
- [`docs/operations/metrics.md`](operations/metrics.md)
- [`docs/operations/observability.md`](operations/observability.md)
- [`docs/operations/panel.md`](operations/panel.md)
- [`docs/operations/publication-checklist.md`](operations/publication-checklist.md)
- [`docs/operations/read-only-cluster-validation.md`](operations/read-only-cluster-validation.md)
- [`docs/operations/README.md`](operations/README.md)
- [`docs/operations/real-gpu-dra-mig.md`](operations/real-gpu-dra-mig.md)
- [`docs/operations/registry-readiness.md`](operations/registry-readiness.md)
- [`docs/operations/releases/v0.0.8.md`](operations/releases/v0.0.8.md)
- [`docs/operations/releases/v0.0.9.md`](operations/releases/v0.0.9.md)
- [`docs/operations/runbook.md`](operations/runbook.md)
- [`docs/operations/single-node-live-validation.md`](operations/single-node-live-validation.md)
- [`docs/operations/wsl2-gpu-validation.md`](operations/wsl2-gpu-validation.md)
- [`docs/operations/telemetry-adapter-plan.md`](operations/telemetry-adapter-plan.md)

### docs/research

- [`docs/research/algorithm-catalog.md`](research/algorithm-catalog.md)
- [`docs/research/README.md`](research/README.md)

### docs/rfcs

- [`docs/rfcs/0001-leader-election-fencing.md`](rfcs/0001-leader-election-fencing.md)
- [`docs/rfcs/0002-admission-service-integration.md`](rfcs/0002-admission-service-integration.md)
- [`docs/rfcs/0003-etcd-audit-and-snapshot-boundary.md`](rfcs/0003-etcd-audit-and-snapshot-boundary.md)
- [`docs/rfcs/README.md`](rfcs/README.md)

### docs/security

- [`docs/security/scan-limitations.md`](security/scan-limitations.md)
- [`docs/security/threat-model.md`](security/threat-model.md)

## Evidence

- [`evidence/admission-load.md`](../evidence/admission-load.md)
- [`evidence/admission-restart.md`](../evidence/admission-restart.md)
- [`evidence/boundaries.md`](../evidence/boundaries.md)
- [`evidence/binding-freshness.md`](../evidence/binding-freshness.md)
- [`evidence/collector-push.md`](../evidence/collector-push.md)
- [`evidence/comparison-matrix.md`](../evidence/comparison-matrix.md)
- [`evidence/contract-closure-matrix.md`](../evidence/contract-closure-matrix.md)
- [`evidence/contract-model.md`](../evidence/contract-model.md)
- [`evidence/contract-model-v2.md`](../evidence/contract-model-v2.md)
- [`evidence/contract-model-v3.md`](../evidence/contract-model-v3.md)
- [`evidence/contract-model-v4.md`](../evidence/contract-model-v4.md)
- [`evidence/contract-model-v5.md`](../evidence/contract-model-v5.md)
- [`evidence/contract-model-v6.md`](../evidence/contract-model-v6.md)
- [`evidence/contract-model-v7.md`](../evidence/contract-model-v7.md)
- [`evidence/contract-refinement.md`](../evidence/contract-refinement.md)
- [`evidence/contract-refinement-v2.md`](../evidence/contract-refinement-v2.md)
- [`evidence/contract-refinement-v3.md`](../evidence/contract-refinement-v3.md)
- [`evidence/contract-refinement-v4.md`](../evidence/contract-refinement-v4.md)
- [`evidence/controller-admission-restart.md`](../evidence/controller-admission-restart.md)
- [`evidence/controller-admission-restart-v2.md`](../evidence/controller-admission-restart-v2.md)
- [`evidence/controller-loop.md`](../evidence/controller-loop.md)
- [`evidence/controller-progress.md`](../evidence/controller-progress.md)
- [`evidence/controller-reset-faults.md`](../evidence/controller-reset-faults.md)
- [`evidence/deadline-queue.md`](../evidence/deadline-queue.md)
- [`evidence/dense-capacity.md`](../evidence/dense-capacity.md)
- [`evidence/dense-packing.md`](../evidence/dense-packing.md)
- [`evidence/dense-sensitivity.md`](../evidence/dense-sensitivity.md)
- [`evidence/dra-conformance.md`](../evidence/dra-conformance.md)
- [`evidence/dra-preallocation-local.md`](../evidence/dra-preallocation-local.md)
- [`evidence/etcd-ha.md`](../evidence/etcd-ha.md)
- [`evidence/eviction-kind.md`](../evidence/eviction-kind.md)
- [`evidence/full-flow-local.md`](../evidence/full-flow-local.md)
- [`evidence/gap-sweep.md`](../evidence/gap-sweep.md)
- [`evidence/gate-sensitivity.md`](../evidence/gate-sensitivity.md)
- [`evidence/hold-safe.md`](../evidence/hold-safe.md)
- [`evidence/integrated-stress.md`](../evidence/integrated-stress.md)
- [`evidence/lifecycle-evidence.md`](../evidence/lifecycle-evidence.md)
- [`evidence/duration-fairness.md`](../evidence/duration-fairness.md)
- [`evidence/telemetry-queue.md`](../evidence/telemetry-queue.md)
- [`evidence/reservation-ablation.md`](../evidence/reservation-ablation.md)
- [`evidence/reservation-controller-local.md`](../evidence/reservation-controller-local.md)
- [`evidence/reservation-runtime-local.md`](../evidence/reservation-runtime-local.md)
- [`evidence/governance-ledger.md`](../evidence/governance-ledger.md)
- [`evidence/idle-reclaim.md`](../evidence/idle-reclaim.md)
- [`evidence/interference-placement.md`](../evidence/interference-placement.md)
- [`evidence/k3s-gpu-smoke.md`](../evidence/k3s-gpu-smoke.md)
- [`evidence/lease-identity.md`](../evidence/lease-identity.md)
- [`evidence/ledger-wiring.md`](../evidence/ledger-wiring.md)
- [`evidence/multicard-dra-spike.md`](../evidence/multicard-dra-spike.md)
- [`evidence/observability-live.md`](../evidence/observability-live.md)
- [`evidence/README.md`](../evidence/README.md)
- [`evidence/provider-profile-cdi.md`](../evidence/provider-profile-cdi.md)
- [`evidence/real-gap-anchor.md`](../evidence/real-gap-anchor.md)
- [`evidence/real-gap-remeasurement.md`](../evidence/real-gap-remeasurement.md)
- [`evidence/reconcile-gate.md`](../evidence/reconcile-gate.md)
- [`evidence/recovery-comparison.md`](../evidence/recovery-comparison.md)
- [`evidence/scale-10k.md`](../evidence/scale-10k.md)
- [`evidence/slice-accounting.md`](../evidence/slice-accounting.md)
- [`evidence/slice-accounting-e2e.md`](../evidence/slice-accounting-e2e.md)
- [`evidence/small-pod-anchor.md`](../evidence/small-pod-anchor.md)
- [`evidence/strict-hard-end.md`](../evidence/strict-hard-end.md)
- [`evidence/telemetry-noise.md`](../evidence/telemetry-noise.md)
- [`evidence/trace-replay.md`](../evidence/trace-replay.md)
- [`evidence/two-phase-local-flow.md`](../evidence/two-phase-local-flow.md)
- [`evidence/trust-check.md`](../evidence/trust-check.md)

## Experiments

- `experiments/README.md`
- `experiments/active-catalog/README.md`
- `experiments/active-capacity-ledger/README.md`
- `experiments/active-contract-model/README.md`
- `experiments/active-faults/README.md`
- `experiments/active-lifecycle/README.md`
- `experiments/active-load/README.md`
- `experiments/active-loop/README.md`
- `experiments/active-multicard/README.md`
- `experiments/active-optimization/README.md`
- `experiments/active-regional-plan/README.md`
- `experiments/active-role-placement/README.md`
- `experiments/admission-load/README.md`
- `experiments/admission-restart/README.md`
- `experiments/binding-freshness/README.md`
- `experiments/comparison-matrix/README.md`
- `experiments/contract-closure-matrix/README.md`
- `experiments/contract-model/README.md`
- `experiments/contract-model-v2/README.md`
- `experiments/contract-model-v3/README.md`
- `experiments/contract-model-v4/README.md`
- `experiments/contract-model-v5/README.md`
- `experiments/contract-model-v6/README.md`
- `experiments/contract-model-v7/README.md`
- `experiments/contract-refinement/README.md`
- `experiments/contract-refinement-v2/README.md`
- `experiments/contract-refinement-v3/README.md`
- `experiments/contract-refinement-v4/README.md`
- `experiments/controller-admission-restart/README.md`
- `experiments/controller-admission-restart-v2/README.md`
- `experiments/controller-loop/README.md`
- `experiments/controller-progress/README.md`
- `experiments/controller-reset-faults/README.md`
- `experiments/deadline-queue/README.md`
- `experiments/dense-capacity/README.md`
- `experiments/dense-sensitivity/README.md`
- `experiments/duration-fairness/README.md`
- `experiments/eviction-smoke/README.md`
- `experiments/gap-sweep/README.md`
- `experiments/gate-sensitivity/README.md`
- `experiments/governance-ledger/README.md`
- `experiments/hold-safe/README.md`
- `experiments/integrated-stress/README.md`
- `experiments/interference-placement/README.md`
- `experiments/k3s-gpu-smoke/README.md`
- `experiments/lease-identity/README.md`
- `experiments/lease-reclaim/README.md`
- `experiments/ledger-wiring/README.md`
- `experiments/lifecycle-evidence/README.md`
- `experiments/provider-profile-cdi/README.md`
- `experiments/real-gap-anchor/README.md`
- `experiments/reconcile-gate/README.md`
- `experiments/recovery-comparison/README.md`
- `experiments/reservation-ablation/README.md`
- `experiments/scale-10k/README.md`
- `experiments/shadow-policy/README.md`
- `experiments/single-node/README.md`
- `experiments/single-node/RESULTS.md`
- `experiments/single-node/env/README.md`
- `experiments/single-node/platform-limited/README.md`
- `experiments/slice-accounting/README.md`
- `experiments/slice-accounting-e2e/README.md`
- `experiments/small-pod-anchor/README.md`
- `experiments/strict-hard-end/README.md`
- `experiments/telemetry-noise/README.md`
- `experiments/telemetry-queue/README.md`
- `experiments/upstream-comparison/README.md`
- `experiments/upstream-comparison/runbook.md`
- `experiments/wsl2-gpu-2027-01-02/README.md`
