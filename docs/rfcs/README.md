# Requests for comments

An RFC is a design issue that changes an interface, a config key, a dependency, or a release artifact. Use the [design discussion](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/issues/new?template=design.yml) template.

## Lifecycle

1. Draft: open the issue with the template.
2. Discussion: at least five business days; lazy consensus applies.
3. Accepted: the decision lands as an ADR in [docs/adr](../adr/README.md).
4. Rejected: the issue records the reason and closes.

An unresolved objection blocks acceptance. A security fix can bypass the comment period and ship through [SECURITY.md](../../SECURITY.md), with a retrospective note.

Do not open an RFC for a bug fix, a documentation correction, or a change that fits in one reviewable pull request.

## Drafts in this repository

| RFC | Title | Status |
|---|---|---|
| [0001](0001-leader-election-fencing.md) | Leader election and distributed fencing for the lease journal | Draft for discussion; G-26 remains open |
| [0002](0002-admission-service-integration.md) | Admission service integration, caller identity, and idempotency | Implementation record for G-43; no HA or device-enforcement claim |
