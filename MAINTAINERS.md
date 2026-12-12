# Maintainers

Maintainers review and merge changes, cut releases, handle security reports, and keep the evidence honest.

## Current maintainers

| Role | Scope | Contact |
|---|---|---|
| Maintainer | Repository-wide | Open an issue with the `governance` label |
| Release manager | Releases and artifacts | Rotates by release; see [GOVERNANCE.md](GOVERNANCE.md) |

The public maintainer list uses GitHub handles after the first public release. Before that release, the repository owner holds the repository-wide seat. Maintainer scopes are recorded in CODEOWNERS.

## Responsibilities

- Review within the scope recorded in CODEOWNERS, using the protocol in [docs/contributing/review.md](docs/contributing/review.md).
- Merge only changes that pass `make verify` and the review checklist.
- Follow the triage, cadence, and deprecation rules in [docs/operations/maintenance.md](docs/operations/maintenance.md).
- Keep [evidence/boundaries.md](evidence/boundaries.md) accurate. Reject a claim that outruns its evidence.
- Follow [SECURITY.md](SECURITY.md) for private reports and coordinated disclosure.
- Follow [RELEASE.md](RELEASE.md) for versioning and artifact checks.
- Enforce [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) without using a maintainer seat for retaliation.
- Record ownership changes in CODEOWNERS, not in private messages.

## Branch protection

`main` and `dev` take changes only through pull requests with a green `ci gate`, and no force pushes or deletions. Release tags under `v*` reject deletion and a forced move. The full rule sets are in [docs/operations/branch-protection.md](docs/operations/branch-protection.md) and [the ruleset directory](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/tree/main/.github/rulesets). Apply them with `bash hack/apply-rulesets.sh`.

The `ci gate` check aggregates the build, guards, plugin, lint, observability, and DCO jobs; the workflow map is in [docs/operations/ci.md](docs/operations/ci.md). The `main-guard` workflow remains a visible backstop for a direct push to `main`.

## Becoming a maintainer

The ladder is in [GOVERNANCE.md](GOVERNANCE.md). A nominee needs a public record of:

- Changes that show judgment about failure modes and claim boundaries.
- Reviews that catch real problems, not just style nits.
- Tests and documentation shipped with behavior changes.
- Familiarity with the security and release process.

A maintainer nominates the person in a governance issue. Lazy consensus confirms the move.

## Emeritus maintainers

A maintainer who steps down or becomes inactive moves to emeritus. Emeritus maintainers keep credit, can review on request, and do not vote. The move is recorded in the release notes or a governance issue.

## Removing a maintainer

Removal follows [GOVERNANCE.md](GOVERNANCE.md) and [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md). A security violation follows [SECURITY.md](SECURITY.md). The record states the rule that was broken, not private speculation.

## Contact

Do not send security or conduct reports to a public maintainer channel. Use the private paths in [SECURITY.md](SECURITY.md) and [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).
