# Branch protection

`main` is the release branch. `dev` is the integration branch. Changes reach
`main` only through a pull request from `dev` (or a hotfix branch), and only
after the required checks pass.

## Rules

| Rule | Value | Why |
|---|---|---|
| Direct pushes | Blocked | Every change gets a review and CI record |
| Required checks | `build and test`, `repository guards` | Tests, docs check, demo, naming, sensitive, links |
| Approvals | 0 while there is one maintainer; 1 when a second joins | A solo owner cannot approve their own pull request |
| Stale approvals | Dismissed on push | The approval applies to the reviewed commit |
| Conversation resolution | Required | A review comment is not optional |
| Force pushes | Blocked | Published commits keep their hashes |
| Branch deletion | Blocked | A release branch is not a scratch branch |

Merge commits are allowed; `git log --first-parent` stays readable. The `main-guard` check accepts a merge commit or a commit associated with a pull request.

The rule set is in [.github/rulesets/main.json](../../.github/rulesets/main.json).

## Current limitation

GitHub does not provide branch protection or rulesets for a private
repository on the free plan. The API returns:

```text
Upgrade to GitHub Pro or make this repository public to enable this feature.
```

Until the repository is public or the account is upgraded, the rules apply by
convention. The `main-guard` workflow fails a push to `main` that is not
associated with a merged pull request targeting `main`, so a direct push is
visible in the Actions tab even though it is not blocked.

Before changing visibility, work through [publication-checklist.md](publication-checklist.md).

## Apply

```bash
bash hack/apply-rulesets.sh
```

Or open **Settings → Rules → Rulesets → New branch ruleset** and import
`.github/rulesets/main.json`. The script exits with a clear message when the
repository plan does not support rulesets.

`bash hack/verify-ruleset.sh` checks that the rule set is well formed and that
every required context matches a job name in the CI workflow. Run it after
editing the rule set or the CI job names.

## Manual review path

While the ruleset cannot be applied:

1. Open a pull request from `dev` to `main`.
2. Wait for `build and test` and `repository guards`.
3. Self-review the diff and record the review in the pull request.
4. Merge with a merge commit, not a direct push.
5. If a direct push happens, the `main-guard` check fails; revert it and redo
   the change through a pull request.

## What this does not cover

- Tag protection. Release tags are immutable by convention; add a tag ruleset
  when the plan supports it.
- Release environment approvals. The release workflow is manual and the owner
  triggers it.
- Secret scanning and push protection. Enable them in repository settings when
  the plan supports it.
