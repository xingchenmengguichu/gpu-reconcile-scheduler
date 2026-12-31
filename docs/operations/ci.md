# Continuous integration

`main` and `dev` require three status contexts: `ci gate`, `dependency review`,
and `codeql gate`. `ci gate` is the aggregate job in
[the CI workflow](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/workflows/ci.yml)
that depends on `build and test`, `modules and provenance`,
`repository guards`, `image matrix build and smoke`, `dco sign-off`, and
`kind active-loop chart`. It fails when a dependency reports `failure`,
`cancelled`, or another non-success state. The only intentional skip is
`dco sign-off` on a non-pull-request event; every other `skipped` result fails
the gate. Adding a required job to `ci.yml` does not require a ruleset edit as
long as the gate depends on it. `dependency review` runs on every pull request,
and `codeql gate` is the aggregate gate over the root, kube-scheduler, DRA,
etcd-backend, and etcd-adapter analyses.

## Required jobs

| Job | Required work |
|---|---|
| `build and test` | Root `golangci-lint`, `hack/verify-active.sh` over `hack/active-packages.txt`, `make load-active`, `hack/verify-fuzz.sh`, `hack/demo.sh`, local loopback smoke, single-node experiment tests and environment runner self-tests, observability and dashboard static tests, `hack/verify-observability.sh`, and `hack/verify-active-evidence.sh` |
| `modules and provenance` | `test/provenance` with the race detector; kube-scheduler plugin, DRA driver, and etcd backend unit checks with the race detector (plugin runs untagged and with `-tags k8s`); nested-module `golangci-lint` for all three modules |
| `repository guards` | Main pull request source guard; naming, sensitive, link, active docs, ruleset, layout, action-pin (with self-test), chart version, image pin, workflow pip pin, shell syntax, and license checks; Actionlint with pinned Go and a shellcheck presence check; markdownlint; strict MkDocs build from hash-pinned `requirements/ci-requirements.txt`; `python hack/verify-doc-style.py`; Helm render fixtures through `hack/verify-chart.sh` |
| `image matrix build and smoke` | Pinned Docker Buildx `v0.39.1`; builds every image from `hack/build-images.sh --list` with BuildKit (load only, no push); non-root user and OCI version/label checks; entrypoint/version/help smoke checks; digest reference validation; release helper script tests; retained digest and metadata artifacts |
| `dco sign-off` | Pull-request-only `Signed-off-by:` check; skipped on push and dispatch is allowed |
| `kind active-loop chart` | Pinned Docker Buildx `v0.39.1`; builds the image matrix through `hack/build-images.sh`; runs the packaged Helm `activeLoop` chart e2e in single-node kind; strict scenario manifest with synthetic telemetry and device-release fixtures; retained artifacts |

The `repository guards` job times out after 15 minutes. Its Actionlint step
installs commit `03d0035246f3e81f36aed592ffb4bebf33a03106` (tag `v1.7.7`) with
Go `1.27.5`; the markdownlint step uses the pinned
`DavidAnson/markdownlint-cli2-action` commit. The documentation style check
runs `python hack/verify-doc-style.py` in required `repository guards`.

`hack/verify-active.sh` reads `hack/active-packages.txt` dynamically, and the
contract tests validate that every listed package exists and contains Go files.
Adding an entry automatically extends the required active package check; no
hardcoded package list needs updating in CI or documentation. The contract
tests also require every root module package to be either active or listed in
`hack/active-packages-excluded.txt`, so a new root package cannot skip active
verification silently.

`hack/verify-fuzz.sh` reads `hack/fuzz-targets.txt` and runs every active fuzz
target for a bounded time. The required build job uses a three-second smoke per
target, while the scheduled `fuzz-nightly` workflow overrides `FUZZTIME`.

The `load-active` Make target runs the short active loopback load smoke in the
required build job. `load-active-soak` runs the longer soak in the scheduled
`nightly` workflow. The active load output is timing and loopback evidence only;
it has no absolute latency pass threshold.

The `kind active-loop chart` job is the pull-request and push authority for the
packaged `activeLoop` chart e2e. `active-loop-e2e.yml` keeps the same packaged
chart check as a weekly schedule and manual dispatch only; it does not
duplicate required PR/push authority, and its result remains synthetic
functional evidence, not claim-grade out-of-memory or GPU evidence.

The gate does not run a test itself. It reads `needs.<job>.result`; a job that
prints `continue-on-error` green still counts as success at the gate, so the
workflow avoids `continue-on-error` for correctness checks.

## Optional and historical checks

The `historical checks` job in `ci.yml` is optional and is not a dependency of
`ci gate`. It can fail while `ci gate` stays green, so its checks never block a
merge.

It retains full gofmt, root vet and race tests, version and evidence
reproduction, historical docs, layout, action-pin, ruleset, chart-version and
image-pin checks, release helper tests, real etcd backend and adapter
integration, root and nested-module golangci-lint, govulncheck, goreleaser,
and Helm, kustomize, manifest, observability, and MkDocs checks.
`govulncheck` stays in the historical job with the pinned x/vuln commit
`039e9e7ff8de846d324f0c5d818718b35cb10194`. It covers the root module, the
kube-scheduler plugin (untagged and `-tags k8s`), the DRA driver, and the etcd
backend.

Markdownlint and Actionlint moved from historical checks to required
`repository guards`, so they no longer run twice. The markdownlint step uses
[`.markdownlint.json`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/.markdownlint.json).
MD029 (ordered-list prefix) is disabled because several runbooks split numbered
steps with fenced code blocks; the other enabled rules apply to every tracked
Markdown file.

## Workflow and job map

| Workflow | Job | Trigger | Normal skip condition | Intentional | In `ci gate` |
|---|---|---|---|---|---|
| `ci` | `build and test` | push to `main`/`dev`, pull request to `main`/`dev`, dispatch | none; runs root lint, active package, load, fuzz, demo, loopback, single-node, observability, and evidence checks | - | yes |
| `ci` | `modules and provenance` | same as `ci` | none; runs provenance locks and nested module unit, build, vet, race, and lint checks | - | yes |
| `ci` | `repository guards` | same as `ci` | none; runs the main source guard, ruleset/layout/action pins, Actionlint, markdownlint, documentation style, strict MkDocs, Helm fixtures, license, and shell syntax checks | - | yes |
| `ci` | `main pull request source guard` | step inside `repository guards` when base is `main` | non-`main` base or non-PR events; step-level `if` | intentional step skip | via `repository guards` |
| `ci` | `dco sign-off` | pull request only | non-pull-request events | intentional | yes; skip allowed only on non-PR events |
| `ci` | `historical checks` | same as `ci` | none; optional full history suite including govulncheck, real etcd, release helpers, Helm, and kustomize | - | no |
| `ci` | `image matrix build and smoke` | same as `ci` | none; pinned Buildx builds and smokes every matrix image without pushing | - | yes |
| `ci` | `kind active-loop chart` | same as `ci` | none; pinned Buildx builds the image matrix and installs the packaged `activeLoop` chart in single-node kind | - | yes |
| `ci` | `ci gate` | after `build and test`, `modules and provenance`, `repository guards`, `image matrix build and smoke`, `dco sign-off`, and `kind active-loop chart`; `if: always()` | none | - | it is the context |
| `labels` | `apply labels` | pull request opened, synchronize, reopened, ready for review | fork pull requests; job-level same-repo guard | intentional | no |
| `codeql` | `codeql gate` (aggregate over root, kube-scheduler, DRA, etcd-backend, and etcd-adapter analyses) | push and pull request to `main`/`dev`, weekly schedule | none; `security-events: write` and `packages: read` are scoped to `analyze` | - | no; required context |
| `dependency review` | `dependency review` | pull request | none; fails high severity in runtime and development scopes with license allowlist and Scorecard warning threshold; `pull-requests: write` is scoped to the job | - | no; required context |
| `e2e` | `kind extender smoke` | push to `main` with paths, pull request with paths (`opened`, `synchronize`, `reopened`), weekly schedule, dispatch | no workflow run when the path filter does not match; no label trigger; needs Docker and kind | intentional | no |
| `active-loop-e2e` | `kind active single-node closed loop` | weekly schedule, manual dispatch | no pull-request or push trigger; scheduled/manual revalidation only; required `kind active-loop chart` is the authority | intentional | no |
| `dra-e2e` | `kind DRA conformance` / `kind DRA multi-node` / `kind DRA combined admission/controller` | push and pull request with paths, weekly schedule, dispatch | no run when the path filter does not match; needs Docker and kind | intentional | no |
| `main-guard` | `main guard` | push to `main` | no run on any other event | intentional | no |
| `nightly` | `demo and evidence numbers` / `active load soak` | schedule, dispatch | no run on pull requests | intentional; longer soak uploads artifacts | no |
| `fuzz-nightly` | `active fuzz targets` | schedule, dispatch | no run on pull requests | intentional; longer `hack/verify-fuzz.sh` with uploaded logs and corpora | no |
| `observability-live` | `observability live smoke` | push to `main`/`dev` with paths, pull request with paths, weekly schedule, dispatch | no run when the path filter does not match | intentional | no |
| `plugin` | `kube-scheduler plugin module` | push and pull request with the plugin path filter, dispatch | no run when `plugins/kube-scheduler/**` does not match; path-filtered duplicate of required `modules and provenance` | intentional | no |
| `release` | `verify release commit`, `binaries, images, SBOM, manifest`, `sign artifacts`, `upload release assets` | published release, dispatch with tag input | no run on pull requests; upload runs only for a published release event | intentional; archives and signs matrix images/binaries, no registry push | no |
| `release-dry-run` | `verify release preconditions (dry run)`, `verify release assets (dry run)` | pull request touching release inputs, dependency/source paths, or dispatch | no run when the path filter does not match; paths include root and nested `go.mod`/`go.sum`, source trees, release scripts, Makefile, and charts | intentional; single-platform archives, no publish/signing/push | no |
| `publish-images` | `verify release assets and plan promotion (dry-run)`, `publish image matrix` | manual dispatch only | dry-run verifies assets without pushing; publish needs `publish` choice and `release` environment approval | intentional owner-gated promotion | no |
| `scorecard` | `OpenSSF scorecard` | branch protection rule, weekly schedule, push to `main`, manual dispatch | no run on pull requests | intentional | no |

## What the gate does not cover

`ci gate` depends on `build and test`, `modules and provenance`,
`repository guards`, `image matrix build and smoke`, `dco sign-off`, and
`kind active-loop chart`. `historical checks`, `plugin`, `e2e`,
`active-loop-e2e`, `dra-e2e`, `observability-live`, `release-dry-run`,
`fuzz-nightly`, `publish-images`, and Scorecard are separate or non-required
checks and remain optional contexts. `active-loop-e2e` is scheduled and manual
only; the other kind e2e workflows are path-filtered with a weekly schedule and
need Docker and kind. `dependency review` and CodeQL run on every pull request
with no path filter and are required.

A green `ci gate` means active package verification, root and nested-module
lint, active fuzz smoke, single-node runner tests, static observability and
dashboard tests, observability asset and Prometheus rule unit tests, provenance
locks, nested module unit checks, and the repository guards passed. The guards
cover the ruleset, layout, Actionlint, markdownlint, documentation style, action
pins, chart, image, version, and workflow pip pins, plus strict MkDocs from
hash-pinned requirements. The gate also includes the full active image matrix
with smoke checks and digest metadata, the DCO check, and the packaged
active-loop kind functional wiring check. The active-loop result is synthetic
functional evidence, not claim-grade out-of-memory or GPU evidence. Neither
`ci gate` nor the required contexts certify security.

## Skipped versus absent

GitHub renders a job as **Skipped** only when the job evaluates to `if: false`
or a needed job did not run. A workflow-level `paths` or `branches` filter is
evaluated before the run is created, so the workflow is **absent** from the
pull request checks; there is no Skipped badge. A step-level `if` that is false
does not skip the job: the job still reports success and the skipped step is
visible only in the log.

The gate accepts a successful job, or `dco sign-off` skipped on a
non-pull-request event. A skipped `build and test`, `modules and provenance`,
`repository guards`, or `dco sign-off` on a pull request fails the gate. The
gate never treats an absent workflow as success: when a required check is
missing, the ruleset blocks the merge because that context is not reported.
`historical checks` is not a gate dependency, so its absence or failure does
not change `ci gate`.

## Tool pins

| Tool | Pin | Where |
|---|---|---|
| Go | `1.27.5` | every workflow that installs Go |
| Helm | `v3.17.3` | CI-owned workflows that install Helm |
| Docker Buildx | `v0.39.1` | `ci.yml` image matrix and `kind active-loop chart`, `active-loop-e2e.yml`, release paths |
| GoReleaser | `v2.20.7` | `ci.yml` historical checks, `release.yml`, `release-dry-run.yml` |
| Actionlint | commit `03d0035246f3e81f36aed592ffb4bebf33a03106` (`v1.7.7`) | `ci.yml` required `repository guards` |
| govulncheck | x/vuln commit `039e9e7ff8de846d324f0c5d818718b35cb10194` | `ci.yml` historical checks; non-blocking |
| Python docs | hash-pinned `requirements/ci-requirements.txt` | `ci.yml` guards and historical checks |
| Workflow actions | 40-character commit SHA plus `# vX.Y.Z` comment | every external `uses:` reference, enforced by `hack/verify-action-pins.sh` |

`docker/setup-qemu-action` remains in the release and publish workflows. It
exposes `image` and `platforms` inputs rather than a `version` input; its
current pin is recorded in those workflows.

## Historical CI records

- **Required CI is the pull-request authority.** `active-loop-e2e.yml` keeps the
  weekly schedule and manual dispatch as scheduled revalidation of the same
  packaged chart check that required `kind active-loop chart` owns on pull
  requests and pushes.
- **Python installs require hashes.** `hack/verify-workflow-pip-pins.sh` rejects
  workflow `pip install` commands that do not use
  `--require-hashes -r requirements/ci-requirements.txt`; required
  `repository guards` runs it.
- **Low-cost guards run before merge.** `hack/verify-ruleset.sh`,
  `hack/verify-layout.sh`, markdownlint, Actionlint, and the documentation
  style step run in required `repository guards`. Actionlint needs pinned Go
  and a shellcheck presence check; missing tools fail instead of reporting a
  skip. `historical checks` keeps govulncheck available but never blocks merge.
- **CodeQL and Dependabot cover etcd-adapter.**
  `test/integration/etcd-adapter` is a CodeQL Go matrix entry and a Dependabot
  `gomod` directory. Its grouped update ignores `k8s.io/*` major and minor
  updates, matching the plugin and DRA entries because those modules build
  against the pinned kube-scheduler API line.
- **Token permissions are narrowed.** CodeQL `security-events: write` and
  `packages: read` are set only on its `analyze` job; dependency review
  `pull-requests: write` is set only on its `review` job. Every
  `actions/checkout` step in repository workflows sets
  `persist-credentials: false`.
- **Dependency review policy.** The action uses
  `actions/dependency-review-action@bbc44d14a204704ccc493733616cd1e93a0321ec`
  (`v5.0.1`), fails high-severity findings in runtime and development scopes,
  allows only licenses in the current graph (`Apache-2.0`, `BSD-2-Clause`,
  `BSD-3-Clause`, `ISC`, `MIT`, `MPL-2.0`, and the
  `LicenseRef-scancode-google-patent-license-golang` component of
  `golang.org/x/time`'s BSD-3-Clause expression), and warns below OpenSSF
  Scorecard level 5. Strong copyleft licenses stay outside the allowlist.
- **Path filters cover inputs.** `e2e.yml` includes
  `experiments/eviction-smoke/**`, `backends/etcd/**`, and image build inputs;
  `dra-e2e.yml` includes `Dockerfile.extender`, nested plugin module files,
  `pkg/**`, and `backends/etcd/**`; `observability-live.yml` includes
  `backends/etcd/**`; `release-dry-run.yml` includes Go module dependency and
  source inputs.
- **Dead skip branches and label triggers removed.** The `e2e` pull request
  trigger no longer lists `labeled`, which duplicated the kind smoke without a
  label condition. `plugin.yml` no longer has a dead `hashFiles` condition or
  skip-notice branch; its path filter and required module job remain.
- **Earlier fixes kept as history.** Labels moved to `labels.yml` because a
  pull-request-only job skipped on pushes; CodeQL covers `dev`; private
  repository gates were removed; `nightly` and `release` stay off pull
  requests; root `golangci-lint` runs without `continue-on-error`; unexpected
  gate skips fail; and missing `LICENSE` fails. The historical `dev` run
  50001436649 and [observability-live.md](../../evidence/observability-live.md)
  remain linked from [observability.md](observability.md#ci-live-smoke).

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
bash hack/verify-ruleset.sh        # ruleset files, required contexts, dev/tag rules
bash hack/verify-layout.sh         # repository layout
bash hack/verify-chart-version.sh  # required guard: VERSION == chart version == appVersion
bash hack/verify-image-pins.sh     # required guard: external base image digest pins
bash hack/verify-workflow-pip-pins.sh  # required guard: workflow pip installs require hashes
go test -race ./test/provenance    # provenance locks from the required modules job
make verify-plugins          # nested kube-scheduler (untagged and -tags k8s), DRA, and etcd module checks
make docs                    # strict MkDocs build (install ci-requirements.txt first)
make docs-check              # active docs check
bash hack/verify-dco.sh      # sign-off on BASE..HEAD
```

The required `kind active-loop chart` job needs Docker and kind, so it is not
part of `make verify`. Run the same packaged chart check locally with
`bash test/e2e/active-loop/run.sh`, or build the active-loop images through
`bash hack/build-images.sh` and run with `SKIP_IMAGE_BUILD=1` and the built
image references. `python hack/verify-doc-style.py` runs the documentation style
check in required guards.

The historical suite is local and non-required:

```bash
make verify-historical       # full historical suite plus the nested module suite
make verify-all              # verify + verify-historical
bash hack/verify-action-pins.sh --self-test  # guard logic self-test
bash hack/verify-action-pins.sh              # action pins and version comments
bash test/release/run.sh                     # release helper script tests
bash hack/verify-release.sh --dry-run        # tag/version preconditions without gates
```

## Main pull request source guard

The `repository guards` job runs a source guard for pull requests whose base is
`main`: `github.head_ref` must be `dev` or match `hotfix/*`. Other head branches
fail the guard and therefore `ci gate`. The source guard is a CI backstop only;
ruleset changes use the owner path in
[branch-protection.md](branch-protection.md).

## Action pinning and base image pins

Every external workflow `uses:` reference in `.github/workflows/*.yml` is pinned
to a full 40-character lowercase commit SHA with an exact trailing `# vX.Y.Z`
version comment, for example
`uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1`.
`hack/verify-action-pins.sh` rejects tag references, short or uppercase SHAs,
missing comments, and malformed comments; its self-test covers those cases, and
required `repository guards` runs both the self-test and the check. Resolve
updated pins through the GitHub API and peel tags to commits; do not invent
SHAs. Action pinning is part of the closed historical G-97 set and is no
broader supply-chain certification claim.

`hack/verify-image-pins.sh` scans `deploy/images/Dockerfile.*`, the
observability compose file, `test/e2e/**`, `deploy/dra/*.yaml`, and
`.github/workflows/*.yml` for external image references. It runs in required
`repository guards` and fails on unpinned or malformed external image
references; local build tags and already digest-pinned references are allowed.
The historical G-97 record and resolved digests are in
[registry-readiness.md](registry-readiness.md) and the release records.

## Release and observability history

Release packaging, signing, and publication are owner-gated and outside
`ci gate`. `release-dry-run.yml` verifies preconditions and packages
single-platform archives, binaries, SBOMs, and manifest checksums for release
input pull requests without publishing. `release.yml` runs the owner-gated
multi-architecture release path, and `publish-images.yml` is the only workflow
that pushes registry images after explicit confirmation and environment
approval. See [RELEASE.md](../../RELEASE.md) and
[registry-readiness.md](registry-readiness.md).

`observability-live.yml` runs the live Docker compose smoke on changes to the
observability stack, weekly schedule, and manual dispatch; it is not part of
`ci gate`. The required build job covers static observability checks and
promtool rule unit tests, while the live smoke verifies a stopped extender
delivers `ExtenderDown` through Alertmanager. The historical G-67 record links
run 50001436649 and [observability-live.md](../../evidence/observability-live.md);
see [observability.md](observability.md#ci-live-smoke).

The tested build and fixture matrix pins Kubernetes 1.35 across the chart,
kustomize manifests, kind fixtures (`kindest/node:v1.35.8` digest), and the
kube-scheduler, DRA, and etcd nested modules. `TestKubernetesVersionMatrix` in
`test/provenance` checks that matrix. Real kube-scheduler conformance on a
cluster remains a historical G-30 item; DRA devices remain synthetic.
