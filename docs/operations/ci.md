# Continuous integration

`main` and `dev` require three status contexts: `ci gate`, `dependency review`,
and `codeql gate`. `ci gate` is the aggregate job in
[the CI workflow](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/workflows/ci.yml)
that depends on `build and test`, `modules and provenance`, `repository
guards`, `image matrix build and smoke`, `dco sign-off`, and
`kind active-loop chart`. It fails when a
dependency reports `failure`, `cancelled`, or another non-success state. The
only intentional skip is `dco sign-off` on a non-pull-request event; every
other `skipped` result fails the gate. Adding a required job to `ci.yml` does
not require a ruleset edit as long as the gate depends on it. `dependency
review` and `codeql gate` are always-on separate contexts: dependency review
runs on every pull request, and `codeql gate` is the aggregate gate over the
root, kube-scheduler, DRA, etcd-backend, and etcd-adapter analyses.

The `historical checks` job in `ci.yml` is an optional, non-required suite. It
is not a dependency of `ci gate`, does not block a merge, and can fail while
`ci gate` stays green. It retains the frozen experiment reproduction, full
root vet/race checks, real etcd integration, full observability, Helm,
kustomize, and release-helper checks. The low-cost provenance locks,
nested-module unit checks, and nested-module `golangci-lint` runs are in the
required `modules and provenance` job; root `golangci-lint`, the active fuzz
smoke, and the observability asset and Prometheus rule checks also run in the
required build job. The required `repository guards` job runs the action-pin
guard, the chart version check, the image pin guard, the workflow pip pin
check, the active docs check (including ADR 0028 and active-loop artifacts),
and the strict MkDocs build from the hash-pinned `requirements/ci-requirements.txt`
file. The required `image matrix build and smoke` job
builds every image from `hack/build-images.sh --list` with BuildKit (load only,
no push), checks non-root users and OCI version/revision labels, runs
entrypoint/version/help smoke checks, validates `dist/image-digests.tsv`, runs
the release helper script tests with fake Docker/Go, and uploads digests and
metadata as artifacts.

`hack/verify-active.sh` reads `hack/active-packages.txt` dynamically, and the
contract tests validate that every listed package exists and contains Go files.
Adding an entry automatically extends the required active package check; no
hardcoded package list needs updating in CI or documentation. The contract
tests also require every root module package to be either active or listed in
`hack/active-packages-excluded.txt`, so a new root package cannot skip active
verification silently. `hack/verify-fuzz.sh` reads `hack/fuzz-targets.txt` and
runs every active fuzz target for a bounded time; the required build job uses a
three-second smoke per target, while the scheduled `fuzz-nightly` workflow
overrides `FUZZTIME` for a longer run. The `load-active` Make target runs the
short active loopback load smoke in the required build job, and
`load-active-soak` runs the longer soak in the scheduled `nightly` workflow.
The active load output is timing and loopback evidence only; it has no absolute
latency pass threshold.

The gate does not run a test itself. It reads `needs.<job>.result`; a job that
prints `continue-on-error` green still counts as success at the gate, so the
workflow avoids `continue-on-error` for correctness checks.

## Workflow and job map

| Workflow | Job | Trigger | Normal skip condition | Intentional | In `ci gate` |
|---|---|---|---|---|---|
| `ci` | `build and test` | push to `main`/`dev`, pull request to `main`/`dev`, dispatch | none; runs root `golangci-lint`, `hack/verify-active.sh`, the short active load run through `make load-active`, the active fuzz smoke through `hack/verify-fuzz.sh`, `hack/demo.sh`, the local loopback smoke, the single-node experiment tests and environment runner self-tests, the observability and dashboard static tests, `hack/verify-observability.sh` (including promtool rule unit tests), and the active evidence check | - | yes |
| `ci` | `modules and provenance` | same as `ci` | none; runs `test/provenance`, the kube-scheduler plugin module (untagged and `k8s` tag), DRA driver module, and etcd backend unit checks with the race detector, plus nested-module `golangci-lint` for the kube-scheduler plugin, DRA driver, and etcd backend | - | yes |
| `ci` | `repository guards` | same as `ci` | none; includes the main pull request source guard, naming, sensitive, link, active docs (ADR 0028 and active-loop artifacts), action-pin guard and self-test, chart version check, image pin guard, workflow pip pin check, strict MkDocs build from hash-pinned `requirements/ci-requirements.txt`, LICENSE, and shell syntax checks for every tracked `*.sh` file | - | yes |
| `ci` | `main pull request source guard` | inside `repository guards` when base is `main` | non-`main` base or non-PR events; step-level `if` | intentional step skip | via `repository guards` |
| `ci` | `dco sign-off` | pull request only | push and dispatch; job-level `if` | intentional | yes; skip allowed only on non-PR events |
| `ci` | `historical checks` | same as `ci` | none; optional full history suite: full gofmt, root vet and race tests, version, evidence reproduction, historical docs, layout, action pins, rulesets, chart version, image pins, release helper tests, real etcd integration, golangci-lint (root and nested modules), govulncheck, goreleaser, actionlint, markdownlint, MkDocs, dashboards, observability, Helm, and kustomize checks | - | no |
| `ci` | `image matrix build and smoke` | same as `ci` | none; builds every image from `hack/build-images.sh --list` with BuildKit (load only, no push), checks non-root users and OCI version/revision labels, runs entrypoint smoke checks, validates digests, and runs release helper script tests | - | yes |
| `ci` | `kind active-loop chart` | same as `ci` | none; builds the image matrix and installs the packaged `activeLoop` Helm chart in single-node kind, runs the strict active-loop scenario manifest with synthetic telemetry/device-release fixtures | - | yes |
| `ci` | `ci gate` | after `build and test`, `modules and provenance`, `repository guards`, `image matrix build and smoke`, `dco sign-off`, and `kind active-loop chart`; `if: always()` | none | - | it is the context |
| `labels` | `apply labels` | pull request opened, synchronize, reopened, ready for review | fork pull requests; job-level same-repo guard | intentional | no |
| `codeql` | `codeql gate` (aggregate over `analyze go (root)`, `analyze go (kube-scheduler)`, `analyze go (dra-driver)`, `analyze go (etcd-backend)`, `analyze go (etcd-adapter)`) | push and pull request to `main`/`dev`, weekly schedule | none; `security-events: write` and `packages: read` are scoped to the `analyze` job | - | no; required context |
| `dependency review` | `dependency review` | pull request | none; fails on high severity in runtime and development scopes, applies the license allowlist and OpenSSF Scorecard warning threshold; `pull-requests: write` is scoped to the job | - | no; required context |
| `e2e` | `kind extender smoke` | push to `main` with paths, pull request with paths and `labeled`, weekly schedule, dispatch | no workflow run when the path filter does not match; needs Docker and kind; runs `run.sh`, `capacity.sh`, `collector.sh`, and the synthetic `policy/v1` Eviction smoke `eviction.sh`; path filters include `experiments/eviction-smoke/**` and `backends/etcd/**` | intentional | no |
| `active-loop-e2e` | `kind active single-node closed loop` | weekly schedule, manual dispatch | no pull-request or push trigger; the required `kind active-loop chart` job in `ci.yml` is the PR and push authority for the packaged chart e2e; this workflow runs the same synthetic functional wiring only on schedule or manual dispatch, not claim-grade OOM | intentional manual/scheduled verification | no |
| `dra-e2e` | `kind DRA conformance` / `kind DRA multi-node` / `kind DRA combined admission/controller` | push to `main` with paths, pull request with paths, weekly schedule, dispatch | no run when the path filter does not match; needs Docker and kind; the combined job runs `test/e2e/dra/combined.sh` with synthetic devices and uploads its transcript; path filters include `Dockerfile.extender`, `backends/etcd/**`, `pkg/**`, and nested plugin module files | intentional | no |
| `main-guard` | `main guard` | push to `main` | no run on any other event | intentional | no |
| `nightly` | `demo and evidence numbers` / `active load soak` | schedule, dispatch | no run on pull requests | intentional; the longer `make load-active-soak` run uploads CSV, summary, and log artifacts | no |
| `fuzz-nightly` | `active fuzz targets` | schedule, dispatch | no run on pull requests | intentional; longer `hack/verify-fuzz.sh` run with uploaded log/corpora | no |
| `observability-live` | `observability live smoke` | push to `main`/`dev` with paths, pull request with paths, weekly schedule, dispatch | no run when the path filter does not match | intentional | no |
| `plugin` | `kube-scheduler plugin module` | push and pull request with the plugin path filter | no run when `plugins/kube-scheduler/**` is unchanged | intentional path-filtered duplicate; the required `modules and provenance` job repeats the module checks | no |
| `release` | `verify release commit`, `binaries, images, SBOM, manifest`, `sign artifacts`, `upload release assets` | published release, dispatch with the tag input | no run on pull requests; upload job runs only for a published `release` event | intentional; archives/signs all matrix images and binaries, no registry push | no |
| `release-dry-run` | `verify release preconditions (dry run)`, `build and verify release assets (dry run)` | pull request touching release inputs, dispatch | no run when the path filter does not match | intentional; builds/verifies every matrix image as single-platform archives; no publish, no signing, no push | no |
| `publish-images` | `verify release assets and plan promotion (dry-run)`, `publish image matrix` | manual dispatch only | dry-run choice verifies signed release assets without pushing; publish requires the `publish` choice and `release` environment approval | intentional; owner-gated promotion of signed release image archives with digest verification, signing, and provenance | no |
| `scorecard` | `OpenSSF scorecard` | branch protection rule, weekly schedule, push to `main`, manual dispatch | no run on pull requests | intentional | no |

## What the gate does not cover

`ci gate` depends on `build and test`, `modules and provenance`,
`repository guards`, `image matrix build and smoke`, `dco sign-off`, and
`kind active-loop chart`. `historical checks`, `plugin`, `e2e`,
`active-loop-e2e`, `dra-e2e`, `observability-live`, `release-dry-run`,
`fuzz-nightly`, `publish-images`, and Scorecard are separate or non-required
checks and remain optional contexts; `active-loop-e2e` is scheduled and manual
only, the other kind e2e workflows are path-filtered with a weekly schedule,
and they need Docker and kind. `dependency review` and CodeQL run on every
pull request with no path filter and are required. A green `ci gate` therefore
means the active package verification, root and nested-module lint, active fuzz
smoke, single-node
runner tests, static observability and dashboard tests, observability asset and
Prometheus rule unit tests, provenance locks, nested module unit checks, the
lightweight repository guards including action pins, chart/image/version
pins, workflow pip pins, and strict MkDocs from hash-pinned requirements, the full
active image matrix build with non-root/OCI-label/entrypoint smoke checks and
digest metadata, the DCO check, and the packaged active-loop kind functional
wiring check passed. The active-loop result remains synthetic functional
evidence, not claim-grade out-of-memory or GPU evidence, and neither `ci gate`
nor the required contexts certify security.

## Skipped versus absent

GitHub renders a job as **Skipped** only when the job evaluates to `if: false`
or a needed job did not run. A workflow-level `paths` or `branches` filter is
evaluated before the run is created, so the workflow is **absent** from the
pull request checks; there is no "Skipped" badge to explain. A step-level `if`
that is false does not skip the job: the job still reports success and the
skipped step is visible only inside the log.

The gate accepts a successful job, or `dco sign-off` skipped on a
non-pull-request event. A skipped `build and test` result, a skipped
`modules and provenance` result, a skipped `repository guards` result, or a
skipped `dco sign-off` on a pull request is a gate failure. The gate never
treats an absent workflow as either one: if a required check is missing, the
ruleset blocks the merge because that required context is not reported at all.
`historical checks` is not a gate dependency, so its absence or failure does
not change `ci gate`.

## Historical root causes

This section records earlier CI fixes as history; the job graph above is the
current contract.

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
  unrelated pull request had no run rather than a Skipped job. The nested module
  checks now run in the required `modules and provenance` job; the e2e job
  stays path-filtered with a weekly schedule because it needs Docker and kind.
- **Nightly and release on pull requests.** `nightly` is schedule-only and
  `release` is release-only, so neither appears on a pull request. That is
  intentional and unrelated to the gate.
- **Staticcheck soft failure.** `staticcheck` used `continue-on-error: true` in
  the old build job, so a static analysis failure could not block a merge. Root
  `golangci-lint` now runs in the required build job and in the historical
  checks without `continue-on-error`; it enables the staticcheck linter through
  [`.golangci.yml`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/.golangci.yml).
- **Unexpected gate skips.** The old gate accepted every `skipped` result with
  a notice. The gate now fails any unexpected skip; only the pull-request-only
  `dco sign-off` job may skip on push/dispatch.
- **LICENSE warning.** The guard job printed a warning and exited 0 when
  `LICENSE` was absent. It now fails; `LICENSE` must exist with the Apache-2.0
  text.

## CI hardening record (2026-12-30)

### Pinned tools

| Tool | Pin | Where |
|---|---|---|
| Go | `1.27.5` | every workflow that installs Go |
| GoReleaser | `v2.20.7` | `ci.yml` historical checks |
| Helm | `v3.17.3` | CI-owned workflows that install Helm |
| Docker Buildx | `v0.39.1` | `ci.yml` image matrix job |
| actionlint | commit `03d0035246f3e81f36aed592ffb4bebf33a03106` (`v1.7.7`) | `ci.yml` historical checks |
| Python documentation dependencies | hash-pinned `requirements/ci-requirements.txt` | `ci.yml` guards and historical checks |

`docker/setup-qemu-action` remains in the release and publish workflows. It
exposes `image` and `platforms` inputs rather than a `version` input; pinning
its `image` input belongs to those release-path workflows.

- **Required CI is the pull-request authority.** `active-loop-e2e.yml` no
  longer duplicates the required `kind active-loop chart` job on pull requests
  or pushes. It keeps the weekly schedule and manual `workflow_dispatch` only.
- **Python installs require hashes.** `hack/verify-workflow-pip-pins.sh`
  rejects any workflow `pip install` that does not use
  `--require-hashes -r requirements/ci-requirements.txt`; the required
  `repository guards` job runs it.
- **Required guards include image and version pins.**
  `hack/verify-image-pins.sh` and `hack/verify-chart-version.sh` run in the
  required `repository guards` job (and remain in the optional historical
  suite).
- **CodeQL and Dependabot cover etcd-adapter.** `test/integration/etcd-adapter`
  is a CodeQL Go matrix entry and a Dependabot `gomod` directory. Its grouped
  update ignores `k8s.io/*` major and minor updates, matching the plugin and
  DRA entries, because those modules build against the pinned kube-scheduler
  API line.
- **Token permissions are narrowed.** CodeQL `security-events: write` and
  `packages: read` are set only on the `analyze` job; dependency review
  `pull-requests: write` is set only on its `review` job. Every
  `actions/checkout` step in the repository workflows sets
  `persist-credentials: false`.
- **Dependency review policy.** The action fails high-severity findings in
  `runtime` and `development` scopes, allows only the licenses present in the
  current graph (`Apache-2.0`, `BSD-2-Clause`, `BSD-3-Clause`, `ISC`, `MIT`,
  `MPL-2.0`, and the `LicenseRef-scancode-google-patent-license-golang`
  component of `golang.org/x/time`'s `BSD-3-Clause` expression), and warns
  below OpenSSF Scorecard level `5`. Strong copyleft licenses such as GPL and
  AGPL are outside the allowlist. The action pin is
  `actions/dependency-review-action@bbc44d14a204704ccc493733616cd1e93a0321ec`
  (`v5.0.1`). The OpenSSF Scorecard scores shown by the action belong to the
  upstream dependencies and actions; this repository cannot change them.
- **Workflow path filters cover their inputs.** `e2e.yml` includes
  `experiments/eviction-smoke/**`, `backends/etcd/**`, and the image build
  inputs while dropping the redundant `pkg/extender/**` entry under `pkg/**`;
  `dra-e2e.yml` includes `Dockerfile.extender`, nested plugin Go module files,
  `pkg/**`, and `backends/etcd/**`; `observability-live.yml` includes
  `backends/etcd/**`. `scorecard.yml` adds manual `workflow_dispatch`.

The historical checks job uses [`.markdownlint.json`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/.markdownlint.json). MD029
(ordered-list prefix) is disabled there because several runbooks use numbered
steps split by fenced code blocks; the other enabled rules still apply to every
tracked Markdown file.

## Kubernetes compatibility matrix (historical record)

This matrix records the frozen compatibility work; it is not part of the active
required CI scope.

The repository pins one Kubernetes minor line, 1.35, across every component.
The matrix is checked by `TestKubernetesVersionMatrix` in `test/provenance`
so a version bump is one deliberate change rather than per-file drift:

| Component | Kubernetes/API pin | Where checked |
|---|---|---|
| Helm chart and kustomize manifests | `kubeVersion: ">=1.35.0-0"` | `historical checks`, `TestKubernetesVersionMatrix` |
| Standard extender e2e and capacity e2e | kind v0.33.0, `kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0`, `registry.k8s.io/kube-scheduler:v1.35.8`, kubectl v1.35.8 | `e2e` workflow, `test/e2e/kind/*.sh`, `TestKubernetesVersionMatrix` |
| kube-scheduler adapter module | `k8s.io/api` and `k8s.io/kube-scheduler` v0.35.12, Go 1.26 | `modules and provenance`, `plugin` workflow |
| DRA driver module | `k8s.io/api`, `k8s.io/apimachinery`, `k8s.io/client-go`, `k8s.io/kubelet` v0.35.12, Go 1.26, `resource.k8s.io/v1`, `dra.v1.DRAPlugin` | `modules and provenance`, `dra-e2e` workflow |
| DRA kind fixtures | `kindest/node:v1.35.8` digest above, containerd CDI patch, GA DRA defaults (no feature gate/runtime config); single, multi-node, and combined synthetic-device scripts | `test/e2e/dra/*.sh`, `deploy/dra/kind-config*.yaml`, `TestKubernetesVersionMatrix` |

This is the tested build and fixture matrix, not a claim about live clusters:
kube-scheduler conformance on a real cluster remains a historical G-30 item, and
the DRA devices remain synthetic. `release.yml` runs `hack/verify-release.sh`
(the full local `make verify-all`, including nested module and tagged plugin
checks) before artifacts are built, and CodeQL analyzes the root,
kube-scheduler, DRA, etcd-backend, and etcd-adapter modules in separate matrix
jobs.

## Plugin module reality (historical record)

`plugins/kube-scheduler` is a nested module. `plugin.go` is guarded by
`//go:build k8s`; the module pins `k8s.io/api` and `k8s.io/kube-scheduler`
v0.35.12, matching the DRA module's Kubernetes 1.35 dependency line. The
required `modules and provenance` job runs the untagged checks and `go vet`,
`go build`, and `go test` with `-tags k8s`, both with the race detector. The tagged tests
exercise conversion, PreFilter validation/caching, missing/stale static and
snapshot card sources, DRA-claim pass-through/fractional rejection, the
reserve/bind/unreserve lifecycle, pending overlays, rollback, and bind failure
with an injected `CardSource`; real kube-scheduler cluster conformance remains
open. Both nested modules pin `golang.org/x/net` v0.64.0;
`plugins/kube-scheduler` also pins
`go.opentelemetry.io/otel`/`otel/trace` v1.47.0 and `github.com/google/cel-go`
v0.30.0, while `k8s.io/*` stays at v0.35.12. The historical checks job runs
golangci-lint for the root and both nested modules and govulncheck for the root
module, the kube-scheduler module (untagged and `-tags k8s`), and the DRA
module. On 2026-12-17, govulncheck v1.11.0 (vulnerability DB 2026-12-16) under
Go 1.27.5 reported `No vulnerabilities found.` for the root, kube-scheduler
(untagged and tagged), and DRA modules without suppression. The path-scoped
`plugin` workflow repeats the tagged checks.

## DCO

`dco sign-off` checks every non-merge commit in the pull request range with
`git log --format=%B` and requires a `Signed-off-by:` trailer. It runs only on
pull requests and is skipped on push events because a push has no pull request
base. The same logic is available locally:

```bash
BASE=origin/dev HEAD=HEAD bash hack/verify-dco.sh
```

## Local parity

The local commands cover the required `ci gate` jobs:

```bash
make verify                  # active packages, demo, naming, sensitive, links, active docs, action pins, fuzz smoke, loopback smoke, single-node runner tests, static observability and dashboard tests, active evidence
make lint                    # root golangci-lint, matching the required CI lint step
make fuzz-smoke              # every active fuzz target through hack/verify-fuzz.sh
bash hack/verify-observability.sh  # observability assets and promtool rule unit tests (needs Docker or promtool)
bash hack/verify-chart-version.sh  # required guard: VERSION == chart version == appVersion
bash hack/verify-image-pins.sh     # required guard: external base image digest pins
bash hack/verify-workflow-pip-pins.sh  # required guard: workflow pip installs require hashes
go test -race ./test/provenance    # provenance locks from the required modules job
make verify-plugins          # nested kube-scheduler (untagged and k8s tag), DRA, and etcd module checks
make docs                    # strict MkDocs build (install requirements/ci-requirements.txt first)
make docs-check              # active docs check
bash hack/verify-dco.sh      # sign-off on BASE..HEAD
```

The required `kind active-loop chart` job needs Docker and kind, so it is not
part of `make verify`. Run the same packaged chart check locally with
`bash test/e2e/active-loop/run.sh`, or build the active-loop images through
`bash hack/build-images.sh` and run with `SKIP_IMAGE_BUILD=1` and the built
image references.

The historical suite is local and non-required:

```bash
make verify-historical       # full historical suite plus the nested module target
make verify-all              # verify + verify-historical
bash hack/verify-ruleset.sh        # ruleset JSON, required contexts, dev/tag rules
bash hack/verify-action-pins.sh    # every workflow action pinned to a full commit SHA
bash hack/verify-action-pins.sh --self-test  # guard logic self-test
bash hack/verify-chart-version.sh  # VERSION == chart version == appVersion
bash hack/verify-image-pins.sh     # external base image digest pin guard
bash test/release/run.sh           # release helper script tests
bash hack/verify-release.sh --dry-run  # tag/version preconditions without gates
make verify-plugins                # nested plugin/DRA/etcd modules; requires Go >= 1.26
```

`make verify` runs `shell-check` for every tracked shell script,
`hack/verify-active.sh`, `hack/demo.sh`, the naming, sensitive, link, active
docs, action-pin, and fuzz-smoke checks, the local loopback smoke, the
single-node experiment tests and environment runner self-tests, the
observability and dashboard static tests, and the active evidence check (result
hashes and generated paper numbers).
`make verify-historical` runs
`hack/verify-historical.sh` (full gofmt, root vet/race, provenance, version,
evidence reproduction, historical docs, layout, action pins, rulesets, chart
version, image pins, release helper tests, chart/kustomize/manifest/observability
checks) and the nested module target. The required `modules and provenance` job
runs the cheap provenance and nested-module unit checks on every event; the
historical target remains available for the broader local suite. Neither target
runs GitHub Actions; the `ci gate` result remains the authoritative record for a
pull request.

## Main pull request source guard

The `repository guards` job runs a source guard for pull requests whose base
is `main`: `github.head_ref` must be `dev` or match `hotfix/*`. Other head
branches fail the guard and therefore `ci gate`. This is a CI-side backstop;
the source guard itself does not edit rulesets. Apply ruleset changes only
through the owner path in [branch-protection.md](branch-protection.md).

## Action pinning, Dependabot, and base images (historical record)

This supply-chain record is retained from the frozen release scope; the guard
runs in the required `repository guards` job, `make verify-historical`, and the
non-required `historical checks` job.

All workflow `uses:` references in `.github/workflows/*.yml` are pinned to full
40-character lowercase commit SHAs with an exact trailing version comment, for
example `uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1`.
Each tag was resolved through the GitHub API and peeled to its commit;
`actions/dependency-review-action@bbc44d14a204704ccc493733616cd1e93a0321ec`
is tag `v5.0.1`. Do not invent SHAs: re-resolve pins through the GitHub API
when updating. `hack/verify-action-pins.sh` fails if any external action is not
pinned to a 40-character lowercase hex commit SHA, has a small `--self-test`
mode, and runs in the required `repository guards` job, `make verify-historical`,
and the optional `historical checks` job. Action SHA pinning is part of the
closed historical G-97 set; all base images are digest-pinned and the release
environment approval is recorded, but this makes no broader
secure-supply-chain or certification claim.

Dependabot entries in [`.github/dependabot.yml`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/.github/dependabot.yml)
set `target-branch: dev`, so dependency and action updates land on `dev`.
Dependabot can update the pinned SHAs and their trailing version comments
through the `github-actions` ecosystem; review each update against
`hack/verify-action-pins.sh` and re-run the release dry-run workflow for
release-path changes. Dependabot PR #37 (the grouped GitHub Actions bump) is
not merged as-is; port action updates in small PRs to `dev`, and keep the
guard/lint checks green.

### Base image digest pins (historical G-97 record)

`hack/verify-image-pins.sh` scans `deploy/images/Dockerfile.*`, the
observability compose file, `test/e2e/**`, `deploy/dra/*.yaml`, and
`.github/workflows/*.yml` for external image references. It runs in the required
`repository guards` job, `make verify-historical`, and `historical checks`, and
fails on any new unpinned
or malformed external `FROM`/`image:` reference. Local build tags
(`gpu-reconcile-scheduler:*`, `gpu-reconcile-collector:*`, `dra-driver:*`,
`dra-workload:*`, and `gpu-reconcile-observability-smoke-*`) are allowed.
Already digest-pinned references, including `kindest/node`, are left as-is.

As of 2026-12-17, all external references scanned by the guard are
digest-pinned; `KNOWN_UNRESOLVED` is empty. The earlier `golang:1.27-bookworm`
and `gcr.io/distroless/static-debian12:nonroot` pins came from resolved
multi-platform build logs in release-dry-run run 50004734143. The remaining
nine references were pinned from the manifest-list digests printed by the
GitHub-hosted resolution job in run
[50042273860](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/runs/50042273860);
the temporary pull request branch was closed without merge:

| Image reference | Digest | Locations |
|---|---|---|
| `golang:1.27` | `sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb` | `deploy/images/Dockerfile.collector` |
| `nvidia/cuda:12.4.0-base-ubuntu22.04` | `sha256:80d4d9ac041242f6ae5d05f9be262b3374e0e0b8bb5a49c6c3e94e192cde4a44` | `deploy/images/Dockerfile.collector` |
| `busybox:1.36` | `sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662` | `deploy/images/Dockerfile.dra-workload`, `deploy/observability/docker-compose.yaml` |
| `curlimages/curl:8.11.0` | `sha256:83a505ba2ba62f208ed6e410c268b7b9aa48f0f7b403c8108b9773b44199dbba` | `deploy/observability/docker-compose.yaml` |
| `prom/prometheus:v2.55.1` | `sha256:2659f4c2ebb718e7695cb9b25ffa7d6be64db013daba13e05c875451cf51b0d3` | `deploy/observability/docker-compose.yaml`, `.github/workflows/ci.yml` |
| `prom/alertmanager:v0.27.0` | `sha256:e13b6ed5cb929eeaee733479dce55e10eb3bc2e9c4586c705a4e8da41e5eacf5` | `deploy/observability/docker-compose.yaml` |
| `grafana/grafana:11.4.0` | `sha256:d8ea37798ccc41061a62ab080f2676dda6bf7815558499f901bdb0f533a456fb` | `deploy/observability/docker-compose.yaml` |
| `registry.k8s.io/pause:3.9` | `sha256:7031c1b283388d2c2e09b57badb803c05ebed362dc88d84b480cc47f72a21097` | `test/e2e/kind/run.sh`, `test/e2e/kind/capacity.sh` |
| `registry.k8s.io/kube-scheduler:v1.35.8` | `sha256:f4334826c53876b700f73cd06a69c405c6f882a4116c5813786e046ee6eca1ac` | `test/e2e/kind/run.sh`, `test/e2e/kind/capacity.sh` |

The existing `kindest/node` digest pins are unchanged. Dependabot `docker`
entries for `/deploy/images` target `dev`, and updates are verified by image
builds, the release dry-run, and the kind e2e. No digest was invented or copied
from a non-registry source. The release environment records the owner
(`xingchenmengguichu`) as required reviewer with self-review allowed, wait
timer 0, and admin bypass disabled; see the historical
[gap register](gap-register.md) G-97 row and
[registry-readiness.md](registry-readiness.md).

## Release verification and packaging (historical record)

The release path is active and owner-gated; it is not part of `ci gate`.

`hack/verify-release.sh` is the release gate. `--tag v$(cat VERSION)` requires
the tag to equal `v<VERSION>`, `internal/version/version.go` to match
`VERSION`, the tag to be annotated, the checked-out commit to match the tag,
the tag to be reachable from `origin/main`, and `origin/dev` to be merged into
the tag (unless `--skip-dev` is explicitly approved for a hotfix). It then runs
`make verify-all`. `--dry-run` checks the tag-name/version consistency without
requiring the tag or remote refs and is what `release-dry-run.yml` uses.

`hack/build-images.sh` is the single source of the image list (`extender`,
`lease-controller`, `lease-gate-controller`, `collector`, `dra-driver`);
`--list` prints the components and `--list-tags` prints the shared-repository
tag for each component. The partition planner (`plugins/partition`) is
planner-only and excluded from the image list and release archive/SBOM/signing
path. For `OUTPUT=oci` it builds the multi-arch archive and a single-platform
`linux/amd64` archive per image that syft can scan (`SBOM_ARCHIVES=1`).
Missing Docker CLI or daemon fails closed by default; `ALLOW_MISSING_DOCKER=1`
is the explicit local skip and `REQUIRE_DOCKER=1` fails always. Every build
passes `VERSION` and `REVISION` build args and writes `dist/image-digests.tsv`
with one digest-pinned `repository@sha256:...` reference per component;
`hack/verify-image-digests.sh` validates that contract.
`hack/verify-release-sboms.sh` reads the same image list to generate the source
and per-image SPDX SBOMs. `hack/build-binaries.sh` packages the root CLI and
the nested lease controllers into the 6 platform archives so every archive
contains all three binaries; `.github/goreleaser.yaml` mirrors the same build
set. `hack/verify-release-assets.sh --write-manifest` fails closed on any
missing or zero-byte expected asset, verifies the binary archive contents,
image digest file, and payload provenance, and writes
`dist/release-manifest.txt` plus the complete `dist/checksums.txt`; its default
mode re-verifies both. `--verify-signatures` requires and verifies a sigstore
bundle for every image archive and for `checksums.txt`, plus the payload and
checksums/manifest provenance bundles.

The release workflow splits `verify`, `build`, `sign`, and `upload` jobs:
`build` has `contents: read` only, `sign` has `id-token: write`,
`attestations: write`, and `contents: read` for keyless cosign and GitHub
payload/checksums provenance, and `upload` has `contents: write` only for a
published release event or an explicit dispatch upload with the `release`
environment. Every checkout sets `persist-credentials: false`; there is no
registry login or push. `release-dry-run.yml` exercises verification,
single-platform amd64 image archives for every matrix image, binaries for the
root CLI and nested controllers, SBOMs, digest metadata, and manifest/checksums
with no signing/write/push on pull requests or dispatch; the release workflow
builds the multi-arch archives on the owner-gated release path. Registry
publishing is only in the manual `publish-images` workflow. Its dry-run path
verifies the release tag, commit, `origin/main`, `origin/dev`, signed assets,
and provenance and prints the planned promotion without logging in or pushing.
Its publish path requires the `publish` confirmation input and `release`
environment approval, promotes the exact signed release OCI archives with
pinned crane, checks each registry digest against `image-digests.tsv`, signs
and attests each digest with cosign, verifies the signatures and
attestations, and uploads digest metadata plus digest-pinned active-loop
values. No build, dry-run, or release path pushes.

## Observability live smoke (historical G-67 record)

`observability-live.yml` runs `REQUIRE_DOCKER=1 bash hack/observability-smoke.sh`
on `ubuntu-latest` for push/pull-request changes to the observability stack, for
a weekly schedule, and for manual dispatch, and uploads
`observability-smoke.log` as the `observability-live-logs` artifact. Trigger it
from **Actions → observability-live → Run workflow** (or `gh workflow run
observability-live.yml --ref dev`). It is not part of `ci gate`; the static
observability checks and promtool rule unit tests run in the required `build
and test` job through `hack/verify-observability.sh`, while the live smoke
verifies a stopped extender fires `ExtenderDown` through Alertmanager to
`alert-sink`. The historical G-67 closure records the green `dev` run
50001436649 and the synthetic evidence page
[observability-live.md](../../evidence/observability-live.md); see
[observability.md](observability.md#ci-live-smoke).
