# CI contexts and ruleset decision record

> Status: historical decision record; required contexts unchanged ｜ last updated: 2026-12-30.
>
> The owner approved the three required contexts on 2026-12-17:
> `ci gate`, `dependency review`, and `codeql gate`. The live rulesets still
> require exactly those three contexts. The current CI job graph is in
> [ci.md](ci.md); this page retains the 2026-12-17 decision record.

## Current state

`main` and `dev` require `ci gate`, `dependency review`, and `codeql gate`.
As of 2026-12-30, `ci gate` aggregates `build and test`, `modules and
provenance`, `repository guards`, `image matrix build and smoke`, `dco
sign-off`, and `kind active-loop chart`, and fails on any unexpected `skipped`
result; only `dco sign-off` may skip, and only on a non-pull-request event. The
optional `historical checks` job runs on the same workflow triggers but is not
a dependency of `ci gate` and is not required. `dependency review` runs on
every pull request with runtime/development scope, severity, license, and
Scorecard warning policy. `codeql gate` is the aggregate job over the root,
kube-scheduler, DRA, etcd-backend, and etcd-adapter analyses in `codeql.yml`;
it succeeds only when every matrix analysis succeeds.

`repository guards` includes the main pull request source guard: a pull request
into `main` must come from `dev` or a `hotfix/*` branch. This is a CI-side
backstop; the ruleset source guard is not changed by it. It also runs the
chart version, image pin, workflow pip pin, and action pin checks, plus active
docs and the strict MkDocs build from hash-pinned requirements.

Other workflows and current boundaries:

| Workflow | Pull-request trigger | Current status |
|---|---|---|
| `dependency review` | every pull request, no path filter | Runs on every pull request; required; job-scoped `pull-requests: write` |
| `codeql` | pull requests and pushes to `main`/`dev`, weekly schedule, no path filter | `codeql gate` aggregate gate runs on every pull request; required; job-scoped `security-events: write` |
| `e2e` | path-filtered (`opened`, `synchronize`, `reopened`, `labeled`); no run when paths do not match; steps skip with a notice if Docker/kind is unavailable | Optional; not required; path filters cover `experiments/eviction-smoke/**` and `backends/etcd/**` |
| `dra-e2e` | path-filtered (`opened`, `synchronize`, `reopened`); no run when paths do not match; steps skip with a notice if Docker/kind is unavailable | Optional; not required; path filters cover `Dockerfile.extender`, nested plugin module files, `pkg/**`, and `backends/etcd/**` |
| `active-loop-e2e` | no pull-request trigger; weekly schedule and manual dispatch | Optional; required `kind active-loop chart` job is the PR authority |
| `scorecard` | no pull-request trigger (branch-protection rule, weekly schedule, push to `main`, manual dispatch) | Optional; cannot be a PR required context without a trigger change |
| `observability-live` | path-filtered; also push and manual dispatch | Optional; not in `ci gate`; historical G-67 closure recorded by synthetic single-runner run 50001436649 |
| `release-dry-run` | pull requests touching release inputs; manual dispatch | Optional; verifies release preconditions and builds single-platform `linux/amd64` packaging with `contents: read` only; no signing, publish, or registry push |
| `release` | not a pull-request workflow | Owner-gated and paused; splits `verify`/`build`/`sign`/`upload` permissions; `upload` runs only for a published `release` event with the `release` environment |

Workflow actions are pinned to verified full commit SHAs with exact version
comments (#202); `hack/verify-action-pins.sh` and its self-test run in the
required `repository guards` job, `make verify-historical`, and the
non-required `historical checks` job. Every checkout sets
`persist-credentials: false`. CI workflows pin Go `1.27.5`, GoReleaser
`v2.20.7`, Helm `v3.17.3`, and Buildx `v0.39.1`, and install actionlint by
commit SHA; Python documentation dependencies are hash-pinned in
`requirements/ci-requirements.txt`. The rulesets require zero approvals while
the project has one maintainer. `.github/CODEOWNERS` routes review and path
ownership, but `require_code_owner_review` is false while solo.

## Owner decision (approved 2026-12-17)

1. Keep `ci gate` as the required aggregate context for the jobs in `ci.yml`.
   Do not add individual `ci` jobs as separate required contexts; add new
   correctness checks to the gate dependency list instead.
2. Require `dependency review` and `codeql gate` as always-on contexts alongside
   `ci gate`. Both run on every pull request to `main` and `dev` with no path
   filter or documented skip. `codeql gate` is one aggregate job in `codeql.yml`
   that fails unless every root, kube-scheduler, DRA, etcd-backend, and
   etcd-adapter matrix analysis succeeds, rather than requiring separate matrix
   job names.
3. Keep path-filtered `e2e` and `dra-e2e` optional with an explicit accepted
   risk: a pull request that does not match their path filters has no kind e2e
   result at all, and a matching pull request can report green while Docker or
   kind steps skip with a notice. The required contexts do not cover cluster
   behavior. The owner accepts that residual risk and relies on manual
   `workflow_dispatch` before a release or when changing kind/DRA paths. If a
   reliable always-on runner is available later, move the check into `ci gate`
   rather than requiring a path-filtered workflow.
4. Keep `scorecard` outside the required PR contexts because it does not run
   on pull requests.
5. Keep 0 required approvals while solo and keep CODEOWNERS routing prepared.
   Do not enable `require_code_owner_review` while solo. Revisit approvals
   (1, or 2 for interface, dependency, or security changes), CODEOWNERS
   enforcement, and the required context list when a second maintainer joins.
6. Apply the ruleset change separately from any release, tag, or registry
   action. The owner-approved workflow/rule files must be merged to `dev`
   before the live rulesets are applied; `hack/verify-ruleset.sh` asserts the
   exact three-context set and maps each context to its workflow file.

## Hardening update (2026-12-30)

The required context set did not change. CI hardening removed the duplicate
`active-loop-e2e` PR/push triggers, pinned tools and Python dependencies,
promoted the image/version guards and pip pin check into required
`repository guards`, added etcd-adapter to CodeQL and Dependabot, narrowed
CodeQL and dependency review permissions to their jobs, added
`persist-credentials: false` to every checkout, tightened dependency review
scope/license/Scorecard policy, added `workflow_dispatch` to Scorecard, and
fixed workflow path filters. The dependency review action's upstream OpenSSF
Scorecard scores are external and cannot be changed by this repository.

## Historical acceptance criteria (recorded 2026-12-17)

- Every required check runs on every pull request to `main` and `dev`, with no
  path filter or intentional skip. The non-required `historical checks` job is
  outside this required set.
- `hack/verify-ruleset.sh` passes and the live ruleset matches the repository
  file after the owner applies it.
- The branch-protection page and CI map are updated in the same change.
- No release, tag, or registry change is bundled with the ruleset decision.

## What is not done

Branch hygiene deletions and approval-policy changes are separate owner
decisions; 0 approvals and CODEOWNERS routing remain in force. G-11 is closed:
the live `main` and `dev` rulesets were verified on 2026-12-17 to require
`ci gate`, `dependency review`, and `codeql gate`, with 0 approvals and no
bypass actors.
