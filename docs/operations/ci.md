# Continuous integration

`main` and `dev` require three status contexts: `ci gate`, `dependency review`,
and `codeql gate`. `ci gate` is the aggregate job in
[the CI workflow](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/.github/workflows/ci.yml) that depends
on every other CI job and fails when a dependency reports `failure`,
`cancelled`, or another non-success state. The only intentional skip is
`dco sign-off` on a non-pull-request event; every other `skipped` result fails
the gate. Adding a job to `ci.yml` does not require a ruleset edit as long as
the gate depends on it. `dependency review` and `codeql gate` are always-on
separate contexts: dependency review runs on every pull request, and `codeql gate`
is the aggregate gate over the root, kube-scheduler, DRA, and etcd-backend analyses.

The gate does not run a test itself. It reads `needs.<job>.result`; a job that
prints `continue-on-error` green still counts as success at the gate, so the
workflow avoids `continue-on-error` for correctness checks such as staticcheck.

## Workflow and job map

| Workflow | Job | Trigger | Normal skip condition | Intentional | In `ci gate` |
|---|---|---|---|---|---|
| `ci` | `build and test` | push to `main`/`dev`, pull request to `main`/`dev`, dispatch | none | - | yes |
| `ci` | `repository guards` | same as `ci` | none; includes the main PR source guard, guards (naming, layout, action pins, image pins, sensitive, links, rulesets, chart version), LICENSE check, shell syntax check, and release helper tests | - | yes |
| `ci` | `main pull request source guard` | inside `ci/repository guards` when base is `main` | non-`main` base or non-PR events; step-level `if` | intentional step skip | via `repository guards` |
| `ci` | `layout guard` | inside `ci/repository guards` | none | - | via `repository guards` |
| `ci` | `plugin module` | same as `ci`; no path filter | none; untagged and `k8s`-tagged vet/build/test run with the race detector on every event | - | yes |
| `ci` | `dra module` | same as `ci`; no path filter | none; nested DRA vet/test run with the race detector on every event | - | yes |
| `ci` | `etcd backend` | same as `ci`; no path filter | none; nested etcd backend vet/build/race tests; real-etcd integration test skips without `ETCD_ENDPOINT` | - | yes |
| `ci` | `lint` | same as `ci` | none; root/nested govulncheck, root and nested golangci-lint, plus `goreleaser check` and actionlint | - | yes |
| `ci` | `observability assets` | same as `ci` | individual steps print a notice when a file or Docker is absent; the job stays green | intentional | yes |
| `ci` | `dco sign-off` | pull request only | push and dispatch; job-level `if` | intentional | yes; skip allowed only on non-PR events |
| `ci` | `ci gate` | after every `ci` job; `if: always()` | none | - | it is the context |
| `labels` | `apply labels` | pull request opened, synchronize, reopened, ready for review | fork pull requests; job-level same-repo guard | intentional | no |
| `codeql` | `codeql gate` (aggregate over `analyze go (root)`, `analyze go (kube-scheduler)`, `analyze go (dra-driver)`, `analyze go (etcd-backend)`) | push and pull request to `main`/`dev`, weekly schedule | none | - | no; required context |
| `dependency review` | `dependency review` | pull request | none | - | no; required context |
| `e2e` | `kind extender smoke` | push to `main` with paths, pull request with paths and `labeled`, dispatch | no workflow run when the path filter does not match; steps skip with a notice when Docker or kind is absent. Runs `run.sh`, `capacity.sh`, and `collector.sh` | intentional | no |
| `dra-e2e` | `kind DRA conformance` / `kind DRA multi-node` | push to `main` with paths, pull request with paths, dispatch | no run when the path filter does not match; steps skip when Docker or kind is absent | intentional | no |
| `main-guard` | `main guard` | push to `main` | no run on any other event | intentional | no |
| `nightly` | `demo and evidence numbers` | schedule, dispatch | no run on pull requests | intentional | no |
| `observability-live` | `observability live smoke` | push to `main`/`dev` with paths, pull request with paths, dispatch | no run when the path filter does not match | intentional | no |
| `plugin` | `kube-scheduler plugin module` | push and pull request with the plugin path filter | no run when `plugins/kube-scheduler/**` is unchanged | intentional duplicate, tagged and untagged; `ci/plugin module` is the always-on check | no |
| `release` | `verify release commit`, `binaries, images, SBOM, manifest`, `sign artifacts`, `upload release assets` | published release, dispatch with the tag input | no run on pull requests; upload job runs only for a published `release` event | intentional | no |
| `release-dry-run` | `verify release preconditions (dry run)`, `build and verify release assets (dry run)` | pull request touching release inputs, dispatch | no run when the path filter does not match | intentional; no publish, no signing | no |
| `scorecard` | `OpenSSF scorecard` | branch protection rule, weekly schedule, push to `main` | no run on pull requests | intentional | no |

## What the gate does not cover

`ci gate` depends on the jobs in this workflow only. `e2e`, `dra-e2e`,
`observability-live`, `release-dry-run`, and Scorecard are separate workflows
and remain optional contexts; the kind e2e is path-filtered and exits 0 with a
notice when Docker or the expected files are absent. `dependency review` and
CodeQL run on every pull request with no path filter and are required. A green
`ci gate` therefore means the unit, guard, lint, plugin (untagged and tagged),
nested DRA module, observability, and DCO checks passed; it is not a cluster
test or a security certification. The required contexts together still do not
run a cluster workload or certify security.

## Skipped versus absent

GitHub renders a job as **Skipped** only when the job evaluates to `if: false`
or a needed job did not run. A workflow-level `paths` or `branches` filter is
evaluated before the run is created, so the workflow is **absent** from the
pull request checks; there is no "Skipped" badge to explain. A step-level `if`
that is false does not skip the job: the job still reports success and the
skipped step is visible only inside the log.

The gate accepts a successful job, or `dco sign-off` skipped on a
non-pull-request event. A skipped `build and test`, `repository guards`,
`plugin module`, `dra module`, `etcd backend`, `lint`, or `observability assets` result, or a
skipped `dco sign-off` on a pull request, is a gate failure. The gate never
treats an absent workflow as either one: if a required check is missing, the
ruleset blocks the merge because that required context is not reported at all.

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
  staticcheck linter through [`.golangci.yml`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/.golangci.yml).
- **Unexpected gate skips.** The old gate accepted every `skipped` result with
  a notice. The gate now fails any unexpected skip; only the pull-request-only
  `dco sign-off` job may skip on push/dispatch.
- **LICENSE warning.** The guard job printed a warning and exited 0 when
  `LICENSE` was absent. It now fails; `LICENSE` must exist with the Apache-2.0
  text.

The `lint` job uses [`.markdownlint.json`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/.markdownlint.json). MD029
(ordered-list prefix) is disabled there because several runbooks use numbered
steps split by fenced code blocks; the other enabled rules still apply to every
tracked Markdown file.

## Kubernetes compatibility matrix

The repository pins one Kubernetes minor line, 1.35, across every component.
The matrix is checked by `TestKubernetesVersionMatrix` in `test/provenance`
so a version bump is one deliberate change rather than per-file drift:

| Component | Kubernetes/API pin | Where checked |
|---|---|---|
| Helm chart and kustomize manifests | `kubeVersion: ">=1.35.0-0"` | `chart`/`ci/observability assets`, `TestKubernetesVersionMatrix` |
| Standard extender e2e and capacity e2e | kind v0.33.0, `kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0`, `registry.k8s.io/kube-scheduler:v1.35.8`, kubectl v1.35.8 | `e2e` workflow, `test/e2e/kind/*.sh`, `TestKubernetesVersionMatrix` |
| kube-scheduler adapter module | `k8s.io/api` and `k8s.io/kube-scheduler` v0.35.12, Go 1.26 | `ci/plugin module`, `plugin` workflow |
| DRA driver module | `k8s.io/api`, `k8s.io/apimachinery`, `k8s.io/client-go`, `k8s.io/kubelet` v0.35.12, Go 1.26, `resource.k8s.io/v1`, `dra.v1.DRAPlugin` | `ci/dra module`, `dra-e2e` workflow |
| DRA kind fixtures | `kindest/node:v1.35.8` digest above, containerd CDI patch, GA DRA defaults (no feature gate/runtime config) | `test/e2e/dra/*.sh`, `deploy/dra/kind-config*.yaml`, `TestKubernetesVersionMatrix` |

This is the tested build and fixture matrix, not a claim about live clusters:
kube-scheduler conformance on a real cluster remains G-30, and the DRA devices
remain synthetic. `release.yml` runs `hack/verify-release.sh` (the full local
`make verify-all`, including nested module and tagged plugin checks) before
artifacts are built, and CodeQL analyzes the root, kube-scheduler, DRA, and
etcd-backend modules in separate matrix jobs.

## Plugin module reality

`plugins/kube-scheduler` is a nested module. `plugin.go` is guarded by
`//go:build k8s`; the module pins `k8s.io/api` and `k8s.io/kube-scheduler`
v0.35.12, matching the DRA module's Kubernetes 1.35 dependency line. The
`ci/plugin module` job runs the untagged checks and `go vet`, `go build`, and
`go test` with `-tags k8s`, both with the race detector. The tagged tests
exercise conversion, PreFilter validation/caching, missing/stale static and
snapshot card sources, DRA rejection, the reserve/bind/unreserve lifecycle,
pending overlays, rollback, and bind failure with an injected `CardSource`;
real kube-scheduler cluster conformance remains open. The module now declares
Go 1.26 and requires `golang.org/x/net` v0.60.0 (upgraded from v0.56.0); the
DRA module remains on `golang.org/x/net` v0.60.0. The `ci/lint` job runs
golangci-lint for the root and both nested modules and govulncheck for the root
module only. The nested-module govulncheck scans are not enabled because they
still fail without suppression (local scan: govulncheck v1.11.0, vulnerability
DB 2026-12-16, Go 1.26.11). The v0.60.0 bump clears the earlier
GO-2026-6603/6611/6612/6617 advisories, but both nested modules still report
`golang.org/x/net` GO-2026-7051 and GO-2026-7052 (fixed in v0.64.0; the
kube-scheduler scan reaches GO-2026-7052 and the DRA scan reaches both) and
module-level GO-2026-6866/6860 (fixed in v0.62.0). Both scans also report Go
standard-library advisories GO-2026-7049/7039/7037 fixed in Go 1.26.12, because
the local toolchain is Go 1.26.11. The kube-scheduler scan additionally reports
package-level GO-2026-6974 (`go.opentelemetry.io/otel/trace` v1.41.0, fixed in
v1.47.0) and GO-2026-6094 (`github.com/google/cel-go` v0.26.0, fixed in
v0.30.0), plus module-level GO-2026-6975/5158 (`go.opentelemetry.io/otel`
v1.41.0). Enabling the nested scans requires moving both modules to a compatible
`golang.org/x/net` >= v0.64.0 (and a patched Go toolchain) first; findings are
recorded rather than suppressed. The path-scoped `plugin` workflow repeats the
tagged checks with the race detector.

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
bash hack/verify-ruleset.sh        # ruleset JSON, required contexts, dev/tag rules
bash hack/verify-action-pins.sh    # every workflow action pinned to a full commit SHA
bash hack/verify-action-pins.sh --self-test  # guard logic self-test
bash hack/verify-chart-version.sh  # VERSION == chart version == appVersion
bash hack/verify-image-pins.sh     # external base image digest pin guard
bash hack/verify-dco.sh            # sign-off on BASE..HEAD
bash test/release/run.sh           # release helper script tests
bash hack/verify-release.sh --dry-run  # tag/version preconditions without gates
make verify                        # formatting, vet, tests, guards, assets, demo, shell syntax
make verify-plugins                # nested plugin/DRA/etcd modules; requires Go >= 1.26
make verify-all                    # verify + verify-plugins
```

`make verify` includes `verify-assets` (`test/dashboards`, `test/observability`,
`test/provenance`, chart/kustomize/manifest/observability static checks,
`verify-chart-version.sh`, and `test/release/run.sh`), `shell-check` (`bash -n`
on every `hack/` and `test/` script), and skips tool-dependent checks with a
notice when a binary is absent. `verify-plugins` runs the nested module checks
that `ci/plugin module`, `ci/dra module`, and `ci/etcd backend` run. Neither target runs GitHub
Actions; the `ci gate` result remains the authoritative record for a pull
request.

## Main pull request source guard

The `ci/repository guards` job runs a source guard for pull requests whose base
is `main`: `github.head_ref` must be `dev` or match `hotfix/*`. Other head
branches fail the guard and therefore `ci gate`. This is a CI-side backstop;
the source guard itself does not edit rulesets. Apply ruleset changes only
through the owner path in [branch-protection.md](branch-protection.md).

## Action pinning, Dependabot, and base images

All workflow `uses:` references in `.github/workflows/*.yml` are pinned to full
40-character lowercase commit SHAs with a trailing version comment, for example
`uses: actions/checkout@11d5960a326750d5838078e36cf38b85af677262 # v4`. Each
tag or branch ref was resolved through the GitHub API and peeled to its commit;
`actions/dependency-review-action@v4` resolves from the `v4` branch to its
commit because no `v4` tag exists. Do not invent SHAs: re-resolve pins through
the GitHub API when updating. `hack/verify-action-pins.sh` fails if any
external action is not pinned to a 40-character lowercase hex commit SHA, runs
in `make verify` and the `ci/repository guards` job, and has a small
`--self-test` mode. The action-SHA portion of G-97 is addressed by this pin
set; base-image digests and release-environment approvals remain open G-97
items, and this change makes no broader secure-supply-chain claim.

Dependabot entries in [`.github/dependabot.yml`](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/.github/dependabot.yml)
set `target-branch: dev`, so dependency and action updates land on `dev`.
Dependabot can update the pinned SHAs and their trailing version comments
through the `github-actions` ecosystem; review each update against
`hack/verify-action-pins.sh` and re-run the release dry-run workflow for
release-path changes. Dependabot PR #37 (the grouped GitHub Actions bump) is
not merged as-is; port action updates in small PRs to `dev`, and keep the
guard/lint checks green.

### Base image digest pins (G-97)

`hack/verify-image-pins.sh` scans `deploy/images/Dockerfile.*`, the
observability compose file, `test/e2e/**`, `deploy/dra/*.yaml`, and
`.github/workflows/*.yml` for external image references. It runs in
`make verify` and `ci/repository guards` and fails on any new unpinned or
malformed external `FROM`/`image:` reference. Local build tags
(`gpu-reconcile-scheduler:*`, `gpu-reconcile-collector:*`, `dra-driver:*`,
`dra-workload:*`, and `gpu-reconcile-observability-smoke-*`) are allowed.
Already digest-pinned references, including `kindest/node`, are left as-is.

As of 2026-12-17, two base images are pinned from actual resolved multi-platform
build logs in successful release-dry-run run 50004734143:
`golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f`
and
`gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab`.
The remaining references could not be resolved from the working environment
(`auth.docker.io`, `registry-1.docker.io`, `gcr.io`, `*-docker.pkg.dev`, and
`registry.k8s.io` redirects timed out); no digest was invented or copied from a
non-registry source. They remain tag-pinned and explicitly allowlisted in the
guard as known G-97 blockers; pin each as
`image:tag@sha256:<verified-manifest-list-digest>` once reachable, then remove
its allowlist entry:

| Image reference | Locations | Status |
|---|---|---|
| `golang:1.27` | `deploy/images/Dockerfile.collector` | unpinned (Docker Hub unreachable) |
| `nvidia/cuda:12.4.0-base-ubuntu22.04` | `deploy/images/Dockerfile.collector` | unpinned (Docker Hub unreachable) |
| `busybox:1.36` | `deploy/images/Dockerfile.dra-workload`, `deploy/observability/docker-compose.yaml` | unpinned (Docker Hub unreachable) |
| `curlimages/curl:8.11.0` | `deploy/observability/docker-compose.yaml` | unpinned (Docker Hub unreachable) |
| `prom/prometheus:v2.55.1` | `deploy/observability/docker-compose.yaml`, `.github/workflows/ci.yml` | unpinned (Docker Hub unreachable) |
| `prom/alertmanager:v0.27.0` | `deploy/observability/docker-compose.yaml` | unpinned (Docker Hub unreachable) |
| `grafana/grafana:11.4.0` | `deploy/observability/docker-compose.yaml` | unpinned (Docker Hub unreachable) |
| `registry.k8s.io/pause:3.9` | `test/e2e/kind/run.sh`, `test/e2e/kind/capacity.sh` | unpinned (registry redirect unreachable) |
| `registry.k8s.io/kube-scheduler:v1.35.8` | `test/e2e/kind/run.sh`, `test/e2e/kind/capacity.sh` | unpinned (registry redirect unreachable) |

The existing `kindest/node` digest pins are unchanged. Dependabot `docker`
entries for `/deploy/images` target `dev`, and updates are verified by image
builds, the release dry-run, and the kind e2e. G-97 remains open for these
unresolved base-image digests together with the other items in the
[gap register](gap-register.md). Release-environment approvals also remain an
open G-97 item in GitHub settings.

## Release verification and packaging

`hack/verify-release.sh` is the release gate. `--tag v$(cat VERSION)` requires
the tag to equal `v<VERSION>`, `internal/version/version.go` to match
`VERSION`, the tag to be annotated, the checked-out commit to match the tag,
the tag to be reachable from `origin/main`, and `origin/dev` to be merged into
the tag (unless `--skip-dev` is explicitly approved for a hotfix). It then runs
`make verify-all`. `--dry-run` checks the tag-name/version consistency without
requiring the tag or remote refs and is what `release-dry-run.yml` uses.

`hack/build-images.sh` is the single source of the image list (`extender`,
`partition`, `dra-driver`); `--list` prints it. For `OUTPUT=oci` it builds the
multi-arch archive and a single-platform `linux/amd64` archive per image that
syft can scan (`SBOM_ARCHIVES=1`). `REQUIRE_DOCKER=1` makes missing Docker or
missing image inputs fail instead of skipping. `hack/verify-release-sboms.sh`
reads the same image list to generate the source and per-image SPDX SBOMs.
`hack/verify-release-assets.sh --write-manifest` fails closed on any missing or
zero-byte expected asset and writes `dist/release-manifest.txt` plus the
complete `dist/checksums.txt`; its default mode re-verifies both, and
`--verify-signatures` requires and verifies a sigstore bundle for every image
archive and for `checksums.txt`.

The release workflow splits `verify`, `build`, `sign`, and `upload` jobs:
`build` has `contents: read` only, `sign` has `id-token: write` for keyless
cosign and `contents: read`, and `upload` has `contents: write` only for a
published release event with the `release` environment. Every checkout sets
`persist-credentials: false`; there is no registry login or `docker push`.
`release-dry-run.yml` exercises verification, single-platform amd64 image
archives, SBOMs, manifest/checksums, and no signing/write/publish on pull
requests/dispatch; the release workflow builds the multi-arch archives on the
owner-gated release path.

## Observability live smoke (G-67)

`observability-live.yml` runs `REQUIRE_DOCKER=1 bash hack/observability-smoke.sh`
on `ubuntu-latest` for push/pull-request changes to the observability stack and
for manual dispatch, and uploads `observability-smoke.log` as the
`observability-live-logs` artifact. Trigger it from **Actions → observability-live
→ Run workflow** (or `gh workflow run observability-live.yml --ref dev`). It is
not part of `ci gate`. G-67 is closed by the green `dev` run 50001436649 and the
synthetic evidence page [observability-live.md](../../evidence/observability-live.md);
see [observability.md](observability.md#ci-live-smoke).
