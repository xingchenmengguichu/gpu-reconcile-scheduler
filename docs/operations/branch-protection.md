# Branch protection

`main` is the release branch. `dev` is the integration branch. Changes reach
`main` only through a pull request from `dev` (or a hotfix branch), and only
after the required check passes. Release tags are protected separately.
GitHub release packaging, signing, and publication are active owner-gated
engineering work; registry publication is a separate owner-gated workflow.
See [RELEASE.md](../../RELEASE.md) and
[registry-readiness.md](registry-readiness.md).

The repository is public, so GitHub rulesets are available and are the
enforced control. [main-guard](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/workflows/main-guard.yml) remains
a visible backstop for a direct push. The CI `main pull request source guard`
inside `repository guards` also rejects pull requests into `main` whose head
is not `dev` or `hotfix/*`. That guard is a CI check only; the ruleset JSON
files and live rulesets were not changed by it.

## Rulesets

| File | Target | Rules |
|---|---|---|
| [main.json](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/rulesets/main.json) | branch `refs/heads/main` | deletion blocked, non-fast-forward blocked, pull request required, required status checks `ci gate`, `dependency review`, `codeql gate` |
| [dev.json](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/rulesets/dev.json) | branch `refs/heads/dev` | deletion blocked, non-fast-forward blocked, pull request required, required status checks `ci gate`, `dependency review`, `codeql gate` |
| [tags.json](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/rulesets/tags.json) | tag `refs/tags/v*` | deletion and update blocked |

For `main` and `dev`, the pull-request rule requires 0 approvals while the
project has one maintainer, dismisses stale approvals on push, and requires
every review thread to be resolved. The required status check is strict: the
branch must be up to date with its base before the gate result counts.

Approvals move to 1 when a second maintainer joins, and to 2 for an interface,
dependency, or security change where the review guide asks for it. Until then
the owner records a self-review in the pull request. The ruleset does not
require a code-owner review while the project is solo.

## Required checks

`main` and `dev` require three contexts. `ci gate` is the aggregate job in
[the CI workflow](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/workflows/ci.yml) that waits for
`build and test`, `modules and provenance`, `repository guards`, `image matrix
build and smoke`, `dco sign-off`, and `kind active-loop chart`. A failure in any
of them fails the gate. Only `dco sign-off` may skip, and only on a
non-pull-request event; any other skipped result fails the gate.

The `historical checks` job runs on the same workflow triggers but is not
required and is not a dependency of `ci gate`. Its govulncheck and other full
history checks never block merge.

`dependency review` runs on every pull request. `codeql gate` is the aggregate
job over the root, kube-scheduler, DRA, etcd-backend, and etcd-adapter analyses
in the CodeQL workflow. Required `repository guards` include the ruleset, layout,
Actionlint, markdownlint, and documentation-style checks. The job-level and
workflow-level skip rules are documented in [ci.md](ci.md).

Keeping one aggregate CI context means a new `ci` job does not require a
ruleset edit as long as the gate depends on it. Do not add individual `ci`
jobs as required contexts. `dependency review` and `codeql gate` are required
because they run on every pull request with no path filter; path-filtered
`e2e`/`dra-e2e` remain optional, and `scorecard` stays outside PR contexts.

## Apply

```bash
bash hack/apply-rulesets.sh
```

The script loops over every file in `.github/rulesets/`, creates a ruleset that
does not exist, and updates one with the same name and target. It uses the
admin session from `gh auth`; it does not print a token or an API response
body. A plan that does not support rulesets exits with a clear message.

`bash hack/verify-ruleset.sh` validates every ruleset file, checks that
`main` and `dev` require exactly `ci gate`, `dependency review`, and `codeql gate`,
verifies each context is a job name in its workflow, and checks the expected
rules for `main`, `dev`, and `tags`. Run it after editing a ruleset or a CI
job name.

To apply a rule set by hand, open **Settings → Rules → Rulesets → New branch
ruleset** (or **New tag ruleset**) and import the JSON file.

## Manual review path

1. Open a pull request from `dev` (or `hotfix/*`) to `main`. Other head
   branches fail the CI main PR source guard.
2. Wait for `ci gate`, `dependency review`, and `codeql gate`. Do not merge on a
   partially reported run.
3. Self-review the diff and record the review in the pull request.
4. Merge with a merge commit, not a direct push.
5. If a direct push happens, the `main-guard` check fails; revert it and redo
   the change through a pull request.

## Release sequence (owner-gated)

Release packaging, signing, and publication are active owner-gated engineering
work governed by [RELEASE.md](../../RELEASE.md); registry publication is a
separate owner-gated workflow. The sequence is:

1. Merge the version bump and release notes into `dev` through a pull request.
2. Open a pull request from `dev` to `main`; wait for `ci gate`,
   `dependency review`, and `codeql gate`, self-review, and merge with a merge
   commit.
3. Run `bash hack/verify-release.sh --dry-run` on the release inputs if needed;
   the `release-dry-run` workflow also exercises the packaging path without
   publishing.
4. From updated `main`, create an annotated tag and push it:
   `git tag -a "v$(cat VERSION)" -m "Release v$(cat VERSION)"` then
   `git push origin "v$(cat VERSION)"`.
5. Publish the GitHub release (or dispatch the release workflow with the tag
   input). The release workflow verifies the tag/version/main/dev conditions
   before building; the owner approves the `release` environment before assets
   are attached.
6. Publish registry images only through the separate `publish-images` workflow
   with the `publish` confirmation input and its own `release` environment
   approval; record the verified digests after publication.

The tag ruleset blocks deleting or moving `v*` tags, not creating a new tag at
a new commit; the release checklist in [RELEASE.md](../../RELEASE.md) governs
tag creation. Live ruleset state is recorded in the gap register and
[publication checklist](publication-checklist.md).

## What this does not cover

- **Release environment approvals.** The release workflow targets the `release`
  environment, but required reviewers and wait timers are configured in
  repository settings, not in a ruleset file.
- **Signed commits.** The rulesets do not require commit or tag signatures.
  The release workflow signs release image archives and checksums after the
  `release` environment gate; registry publication is separate.
- **CODEOWNERS enforcement.** `require_code_owner_review` is false while the
  project has one maintainer. CODEOWNERS still routes review and ownership.
- **Tag creation.** The tag ruleset blocks deletion and a forced move of
  `v*` tags; it does not block creating a new tag at a new commit. The release
  checklist governs that.
- **Secret scanning and push protection.** These are repository security
  settings, not ruleset rules. They are enabled separately.
- **Administrator bypass.** An administrator can bypass a ruleset; the bypass
  is visible in the repository audit log and is not part of the normal review
  path.
