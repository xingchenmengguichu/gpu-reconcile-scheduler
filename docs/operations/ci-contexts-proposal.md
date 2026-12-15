# CI contexts and ruleset proposal (owner decision packet)

> Status: owner decision packet ｜ last updated: 2026-12-15.
>
> This is a proposal only. The active workflows, required contexts, and GitHub
> rulesets have not been changed. Applying a ruleset or making optional checks
> required needs the owner's approval.

## Current state

`ci gate` is the single required context for `main` and `dev`. It aggregates
`build and test`, `repository guards`, `plugin module`, `dra module`, `lint`,
`observability assets`, and `dco sign-off`. Separate workflows run `e2e`,
`dra-e2e`, `codeql`, `dependency-review`, `scorecard`, and `plugin`; they are
not required contexts. `e2e`/`dra-e2e` are path-filtered and skip cleanly when
Docker/kind are unavailable. The rulesets require zero approvals while the
project has one maintainer.

## Proposal

1. Keep `ci gate` as the only required context.
2. Decide whether to add any of the existing optional workflows to `ci gate`
   (and make them run on every pull request) instead of adding new required
   contexts. Candidate order: `dependency review`, CodeQL, `e2e`/`dra-e2e`
   (only if the runner is reliable), Scorecard.
3. If an optional workflow stays outside `ci gate`, record that as an accepted
   risk and keep its result visible in the pull request checks.
4. Revisit approvals and CODEOWNERS enforcement when a second maintainer joins;
   do not turn on code-owner review while solo.

## Acceptance criteria for a future owner-approved change

- Every required check runs on every pull request to `main` and `dev`, or the
  rule is documented as an intentional skip with a visible notice.
- `hack/verify-ruleset.sh` passes and the live ruleset matches the repository
  file after the owner applies it.
- The branch-protection page and CI map are updated in the same change.
- No release, tag, or registry change is bundled with a ruleset decision.

## What is not done

No workflow, ruleset, branch hygiene deletion, or approval-policy change is
applied by this page. G-11 remains in progress until the owner approves the
specific context/ruleset change.
