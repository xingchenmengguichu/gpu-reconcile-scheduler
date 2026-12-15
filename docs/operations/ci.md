# Continuous integration

`ci gate` is the single required status context for `main` and `dev`. It is a
job in [the CI workflow](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/workflows/ci.yml) that depends
on every other CI job, fails when a dependency reports `failure`, `cancelled`,
or another non-success state, and allows an intentional `skipped` result with a
notice in the log. The branch rulesets require only this context, so adding a
job does not require a ruleset edit as long as the gate depends on it.

The gate does not run a test itself. It reads `needs.<job>.result`; a job that
prints `continue-on-error` green still counts as success at the gate, so the
workflow avoids `continue-on-error` for correctness checks such as staticcheck.

## Workflow and job map

| Workflow | Job | Trigger | Normal skip condition | Intentional | In `ci gate` |
|---|---|---|---|---|---|
| `ci` | `build and test` | push to `main`/`dev`, pull request to `main`/`dev`, dispatch | none | - | yes |
| `ci` | `repository guards` | same as `ci` | none | - | yes |
| `ci` | `layout guard` | inside `ci/repository guards` | none | - | via `repository guards` |
| `ci` | `plugin module` | same as `ci`; no path filter | none; the untagged and `k8s`-tagged module run on every event | - | yes |
| `ci` | `dra module` | same as `ci`; no path filter | none; the nested DRA module runs on every event | - | yes |
| `ci` | `lint` | same as `ci` | none | - | yes |
| `ci` | `observability assets` | same as `ci` | individual steps print a notice when a file or Docker is absent; the job stays green | intentional | yes |
| `ci` | `dco sign-off` | pull request only | push and dispatch; job-level `if` | intentional | yes; skip allowed |
| `ci` | `ci gate` | after every `ci` job; `if: always()` | none | - | it is the context |
| `labels` | `apply labels` | pull request opened, synchronize, reopened, ready for review | fork pull requests; job-level same-repo guard | intentional | no |
| `codeql` | `analyze go` | push and pull request to `main`/`dev`, weekly schedule | none | - | no |
| `dependency review` | `dependency review` | pull request | none | - | no |
| `e2e` | `kind extender smoke` | push to `main` with paths, pull request with paths and `labeled`, dispatch | no workflow run when the path filter does not match; steps skip with a notice when Docker or kind is absent. Runs `run.sh`, `capacity.sh`, and `collector.sh` | intentional | no |
| `dra-e2e` | `kind DRA conformance` / `kind DRA multi-node` | push to `main` with paths, pull request with paths, dispatch | no run when the path filter does not match; steps skip when Docker or kind is absent | intentional | no |
| `main-guard` | `main guard` | push to `main` | no run on any other event | intentional | no |
| `nightly` | `demo and evidence numbers` | schedule, dispatch | no run on pull requests | intentional | no |
| `plugin` | `kube-scheduler plugin module` | push and pull request with the plugin path filter | no run when `plugins/kube-scheduler/**` is unchanged | intentional duplicate, tagged and untagged; `ci/plugin module` is the always-on check | no |
| `release` | `binaries, images, SBOM, signatures` | published release, dispatch | no run on pull requests | intentional | no |
| `scorecard` | `OpenSSF scorecard` | branch protection rule, weekly schedule, push to `main` | no run on pull requests | intentional | no |

## What the gate does not cover

`ci gate` depends on the jobs in this workflow only. `e2e`, `dra-e2e`, CodeQL,
dependency review, and Scorecard are separate workflows and are not required
contexts in the branch rulesets. The kind e2e is path-filtered and exits 0
with a notice when Docker or the expected files are absent. A green `ci gate`
therefore means the unit, guard, lint, plugin (untagged and tagged), nested DRA
module, observability, and DCO checks passed; it is not a cluster test or a
security certification. Making those contexts required is a ruleset change,
and it needs the checks to run on every pull request.

## Skipped versus absent

GitHub renders a job as **Skipped** only when the job evaluates to `if: false`
or a needed job did not run. A workflow-level `paths` or `branches` filter is
evaluated before the run is created, so the workflow is **absent** from the
pull request checks; there is no "Skipped" badge to explain. A step-level `if`
that is false does not skip the job: the job still reports success and the
skipped step is visible only inside the log.

The gate treats both a successful job and an intentionally skipped job as
acceptable. It never treats an absent workflow as either one: if a required
check is missing, the ruleset blocks the merge because the `ci gate` context is
not reported at all.

## Root causes found

- **Labels on push.** The old `pull request labels` job lived in `ci.yml` with a
  pull-request-only `if`. Every push to `main` or `dev` therefore showed a
  Skipped job in the `ci` run. Labels now live in
  [the labels workflow](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/workflows/labels.yml), which is
  triggered only by pull requests.
- **CodeQL only on `main`.** The push and pull-request filters listed only
  `main`, so `dev` had no CodeQL result. Both branches are covered now.
- **Private-repository gates.** `codeql`, `dependency review`, and `scorecard`
  had `if: github.event.repository.private == false`. On a private repository
  they skipped on every run; the repository is public and the gates are
  removed.
- **Plugin and e2e path filters.** Both workflows were path-filtered, so an
  unrelated pull request had no run rather than a Skipped job. The kube-scheduler
  module now also runs unconditionally as `ci/plugin module`. The e2e job
  stays path-filtered because it needs Docker and kind; when it runs, it now
  starts a real kube-scheduler with the extender and asserts an actual bind.
- **Nightly and release on pull requests.** `nightly` is schedule-only and
  `release` is release-only, so neither appears on a pull request. That is
  intentional and unrelated to the gate.
- **Staticcheck soft failure.** `staticcheck` used `continue-on-error: true` in
  the build job, so a static analysis failure could not block a merge. It now
  runs in `ci/lint` without `continue-on-error`; golangci-lint also enables the
  staticcheck linter through [.golangci.yml](../../.golangci.yml).

The `lint` job uses [.markdownlint.json](../../.markdownlint.json). MD029
(ordered-list prefix) is disabled there because several runbooks use numbered
steps split by fenced code blocks; the other enabled rules still apply to every
tracked Markdown file.

## Plugin module reality

`plugins/kube-scheduler` is a nested module. `plugin.go` is guarded by
`//go:build k8s`; the module pins `k8s.io/api` and `k8s.io/kube-scheduler`
v0.35.12. The `ci/plugin module` job runs the untagged checks and `go vet`,
`go build`, and `go test` with `-tags k8s`. The tagged tests exercise conversion,
PreFilter validation/caching, missing/stale static and snapshot card sources,
DRA rejection, the reserve/bind/unreserve lifecycle, pending overlays, rollback,
and bind failure with an injected `CardSource`; real kube-scheduler cluster
conformance remains open. The path-scoped `plugin` workflow repeats the tagged
checks with the race detector.

The pinned v0.35.12 set is the first staged framework module with
`k8s.io/kube-scheduler/framework`; the kind fixtures use Kubernetes 1.32 and
kube-scheduler 1.31.14. Aligning the adapter version with the supported
cluster remains an open integration item, independent of G-01's hook
implementation.

## DCO

`ci/dco sign-off` checks every non-merge commit in the pull request range with
`git log --format=%B` and requires a `Signed-off-by:` trailer. It is skipped on
push events because a push has no pull request base. The same logic is
available locally:

```bash
BASE=origin/dev HEAD=HEAD bash hack/verify-dco.sh
```

## Local parity

```bash
bash hack/verify-ruleset.sh        # ruleset JSON, ci gate, dev/tag rules
bash hack/verify-chart-version.sh  # VERSION == chart version == appVersion
bash hack/verify-dco.sh            # sign-off on BASE..HEAD
make verify                        # formatting, vet, tests, guards, demo
```

`make verify` does not run GitHub Actions. The `ci gate` result remains the
authoritative record for a pull request.
