# Branch protection

`main` is the release branch. `dev` is the integration branch. Changes reach
`main` only through a pull request from `dev` (or a hotfix branch), and only
after the required check passes. Release tags are protected separately.

The repository is public, so GitHub rulesets are available and are the
enforced control. [main-guard](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/workflows/main-guard.yml) remains
a visible backstop for a direct push.

## Rulesets

| File | Target | Rules |
|---|---|---|
| [main.json](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/rulesets/main.json) | branch `refs/heads/main` | deletion blocked, non-fast-forward blocked, pull request required, required status check `ci gate` |
| [dev.json](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/rulesets/dev.json) | branch `refs/heads/dev` | deletion blocked, non-fast-forward blocked, pull request required, required status check `ci gate` |
| [tags.json](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/rulesets/tags.json) | tag `refs/tags/v*` | deletion and update blocked |

For `main` and `dev`, the pull-request rule requires 0 approvals while the
project has one maintainer, dismisses stale approvals on push, and requires
every review thread to be resolved. The required status check is strict: the
branch must be up to date with its base before the gate result counts.

Approvals move to 1 when a second maintainer joins, and to 2 for an interface,
dependency, or security change where the review guide asks for it. Until then
the owner records a self-review in the pull request. The ruleset does not
require a code-owner review while the project is solo.

## Required check

`ci gate` is the only required context. It is a job in
[the CI workflow](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/workflows/ci.yml) that waits for
`build and test`, `repository guards`, `plugin module`, `dra module`, `lint`,
`observability assets`, and `dco sign-off`. A failure in any of them fails the
gate; an intentional skip is allowed with a notice. The job-level and
workflow-level skip rules are documented in [ci.md](ci.md). Optional contexts
and ruleset changes are listed in
[the CI contexts proposal](ci-contexts-proposal.md).

Keeping one context means a new CI job does not require a ruleset edit as long
as the gate depends on it. Do not add individual CI jobs as required contexts.

## Apply

```bash
bash hack/apply-rulesets.sh
```

The script loops over every file in `.github/rulesets/`, creates a ruleset that
does not exist, and updates one with the same name and target. It uses the
admin session from `gh auth`; it does not print a token or an API response
body. A plan that does not support rulesets exits with a clear message.

`bash hack/verify-ruleset.sh` validates every ruleset file, checks that each
required context is a job name in `ci.yml`, and checks the expected rules for
`main`, `dev`, and `tags`. Run it after editing a ruleset or a CI job name.

To apply a rule set by hand, open **Settings → Rules → Rulesets → New branch
ruleset** (or **New tag ruleset**) and import the JSON file.

## Manual review path

1. Open a pull request from `dev` to `main`.
2. Wait for `ci gate`. Do not merge on a partially reported run.
3. Self-review the diff and record the review in the pull request.
4. Merge with a merge commit, not a direct push.
5. If a direct push happens, the `main-guard` check fails; revert it and redo
   the change through a pull request.

## What this does not cover

- **Release environment approvals.** The release workflow targets the `release`
  environment, but required reviewers and wait timers are configured in
  repository settings, not in a ruleset file.
- **Signed commits.** The rulesets do not require commit or tag signatures.
  Release artifacts are signed by the release workflow.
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
