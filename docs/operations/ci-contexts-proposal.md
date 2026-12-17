# CI contexts and ruleset proposal (owner decision packet)

> Status: owner decision packet ｜ last updated: 2026-12-17.
>
> This is a proposal only. The active workflows, required contexts, and GitHub
> rulesets have not been changed. Applying a ruleset or making optional checks
> required needs the owner's approval.

## Current state

`ci gate` is the single required aggregate context for `main` and `dev`. It
aggregates `build and test`, `repository guards`, `plugin module`,
`dra module`, `lint`, `observability assets`, and `dco sign-off`, and it now
fails on any unexpected `skipped` result; only `dco sign-off` may skip, and
only on a non-pull-request event.

`repository guards` includes the main pull request source guard: a pull request
into `main` must come from `dev` or a `hotfix/*` branch. This is a CI-side
backstop; the ruleset JSON files are unchanged and no live ruleset was applied.

Other workflows and current boundaries:

| Workflow | Pull-request trigger | Current status |
|---|---|---|
| `dependency review` | every pull request, no path filter | Runs on every pull request; not required |
| `codeql` | pull requests and pushes to `main`/`dev`, weekly schedule, no path filter | Runs on every pull request; not required |
| `e2e` | path-filtered (`opened`, `synchronize`, `reopened`, `labeled`); no run when paths do not match; steps skip with a notice if Docker/kind is unavailable | Optional; not required |
| `dra-e2e` | path-filtered (`opened`, `synchronize`, `reopened`); no run when paths do not match; steps skip with a notice if Docker/kind is unavailable | Optional; not required |
| `scorecard` | no pull-request trigger (branch-protection rule, weekly schedule, push to `main`) | Optional; cannot be a PR required context without a trigger change |
| `observability-live` | path-filtered; also push and manual dispatch | Optional; not in `ci gate`; G-67 closed by synthetic single-runner run 50001436649 |
| `release-dry-run` | pull requests touching release inputs; manual dispatch | Optional; verifies release preconditions and builds single-platform `linux/amd64` packaging with `contents: read` only; no signing, publish, or registry push |
| `release` | not a pull-request workflow | Owner-gated and paused; splits `verify`/`build`/`sign`/`upload` permissions; `upload` runs only for a published `release` event with the `release` environment |

Workflow actions are pinned to verified full commit SHAs with tag comments
(#202); `hack/verify-action-pins.sh` and its self-test run in `make verify`
and `ci/repository guards`. The rulesets require zero approvals while the
project has one maintainer.
`.github/CODEOWNERS` routes review and path ownership, but
`require_code_owner_review` is false while solo.

## Recommendation (for owner approval, not applied)

1. Keep `ci gate` as the single required aggregate context for the jobs in
   `ci.yml`. Do not add individual `ci` jobs as separate required contexts; add
   new correctness checks to the gate dependency list instead.
2. Recommend adding `dependency review` and CodeQL as always-on required
   contexts. Both already run on every pull request to `main` and `dev` with no
   path filter or documented skip. CodeQL reports three matrix job names
   (`analyze go (root)`, `analyze go (kube-scheduler)`,
   `analyze go (dra-driver)`); require all three, or add one aggregate gate
   job in `codeql.yml` first if a single CodeQL context is preferred.
3. Keep path-filtered `e2e` and `dra-e2e` optional with an explicit accepted
   risk: a pull request that does not match their path filters has no kind e2e
   result at all, and a matching pull request can report green while Docker or
   kind steps skip with a notice. `ci gate` does not cover cluster behavior.
   The owner accepts that residual risk and relies on manual
   `workflow_dispatch` before a release or when changing kind/DRA paths. If a
   reliable always-on runner is available later, move the check into `ci gate`
   rather than requiring a path-filtered workflow.
4. Keep `scorecard` outside the required PR contexts because it does not run
   on pull requests.
5. Keep 0 required approvals while solo and keep CODEOWNERS routing prepared.
   Do not enable `require_code_owner_review` while solo. Revisit approvals
   (1, or 2 for interface, dependency, or security changes), CODEOWNERS
   enforcement, and the required context list when a second maintainer joins.
6. Apply any accepted change as one owner-approved ruleset/CI update; do not
   bundle a release, tag, or registry action with it.

Implementation note for an owner-approved change: `hack/verify-ruleset.sh`
currently asserts that every required context is a job name in `ci.yml` and
that required approvals are 0 while solo. Changing the required contexts or
approval policy requires updating that check (or moving/aggregating the checks
in `ci.yml`) together with `.github/rulesets/main.json`, `.github/rulesets/dev.json`,
the branch-protection page, and the CI map.

## Acceptance criteria for a future owner-approved change

- Every required check runs on every pull request to `main` and `dev`, or the
  rule is documented as an intentional skip with a visible notice.
- `hack/verify-ruleset.sh` passes and the live ruleset matches the repository
  file after the owner applies it.
- The branch-protection page and CI map are updated in the same change.
- No release, tag, or registry change is bundled with a ruleset decision.

## What is not done

No workflow, ruleset, branch hygiene deletion, or approval-policy change is
applied by this page. The ruleset JSON files were not edited. G-11 remains
in progress until the owner approves the specific context/ruleset change.
