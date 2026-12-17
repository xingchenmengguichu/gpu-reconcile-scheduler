# Release engineering

`VERSION` is the single source of truth for the release version. Every tag, image, chart, and citation derives from it.

> Releases are currently paused and owner-gated. Do not bump `VERSION`, create a tag, publish a release, or push an image without the owner's explicit approval for that release. See [registry-readiness.md](docs/operations/registry-readiness.md).

## Release sequence (dev -> main -> tag)

1. Land changes on `dev` through pull requests with a green `ci gate`.
2. Bump `VERSION` and synchronize the version artifacts in a pull request to `dev`; merge it after checks pass.
3. Open the release pull request from `dev` to `main` (or `hotfix/*` for an owner-approved hotfix). The CI main PR source guard rejects other head branches. Wait for `ci gate`, self-review, and merge with a merge commit.
4. From the updated `main`, create an annotated tag and push it:

   ```bash
   git switch main
   git pull --ff-only
   make version
   git tag -a "v$(cat VERSION)" -m "Release v$(cat VERSION)"
   git push origin "v$(cat VERSION)"
   ```

   Release tags are annotated and never moved. `hack/verify-release.sh --tag "v$(cat VERSION)"` checks the tag, `internal/version/version.go`, `origin/main` reachability, and that `origin/dev` is merged into the release commit before running `make verify-all`.
5. Publish the GitHub release for the tag (or dispatch the release workflow with the `tag` input). The workflow verifies preconditions and runs the full gate before building; the `release` environment approval gates the upload job. No tag is created by the workflow and no image is pushed to a registry.

The dry-run path is `bash hack/verify-release.sh --dry-run` locally or the `release-dry-run` workflow (pull request touching release inputs or manual dispatch). It builds and verifies the release assets without signing or publishing.

## Version policy

| Stage | Version form | Rule |
|---|---|---|
| Research prototype | `0.0.1` | Start here |
| Public patch | `0.0.2`, `0.0.3`, ... | Patch increments only; no minor or major bump |
| Stable launch | `1.0.0` | First public stable release |
| After launch | `X.Y.Z` | Semantic versioning |

Pre-1.0, a behavioral or interface change still ships as a patch increment. The version number communicates maturity, not the size of the diff. Do not jump to `0.1.0` before the stable launch.

## Pre-release suffixes

| Suffix | Use | Example |
|---|---|---|
| `-dev.YYYYMMDD` | Development build or nightly | `0.0.3-dev.20261211` |
| `-test.N` | Integration or acceptance build | `0.0.3-test.2` |
| `-fix.N` | Hotfix candidate on a maintenance line | `0.0.3-fix.1` |
| `-rc.N` | Release candidate | `0.0.3-rc.1` |

Promotion path: development build, test build, release candidate, final. A hotfix candidate can skip the test build when the fix is small and covered by a regression test; the release notes state why. Do not treat the suffixes as interchangeable; a test build is not a release candidate.

## Branch rules

`main` is the release branch; `dev` is the integration branch. Changes reach `dev` through a pull request and move to `main` in a release merge. Both branches require a green `ci gate`, one approval when a second maintainer exists, and no force pushes or deletions. Release tags are annotated and never moved; the tag ruleset blocks deletion and a forced move. The full rule set and the apply command are in [docs/operations/branch-protection.md](docs/operations/branch-protection.md).

## Artifact synchronization

One version string appears in several places. They move together in the same release commit:

| Artifact | Value |
|---|---|
| `VERSION` | `0.0.6` |
| Git tag | `v0.0.6` |
| Container image tag | `0.0.6` |
| Helm chart `version` | `0.0.6` |
| Helm chart `appVersion` | `0.0.6` |
| `CITATION.cff` `version` | `0.0.6` |
| Kustomize base image tag | `0.0.6` |

Compare the values before tagging. `bash hack/verify-chart-version.sh` checks
`VERSION`, the chart, `values.yaml`, `CITATION.cff`, and the Kustomize base. A
mismatch blocks the release. The chart defaults to the GHCR image name, but the
release workflow archives images rather than pushing them; a deployment must
set `image.repository`/`image.tag` to a registry it can pull.

## Release checklist

Owner approval is required before any step that bumps `VERSION`, creates a tag, publishes a release, or pushes an image.

1. Confirm the release branch and a clean working tree.
2. Bump `VERSION` according to the policy. Pre-1.0, increment the patch number.
3. Update `CITATION.cff` and the changelog.
4. Run the full gate and dry-run preconditions:

```bash
make verify-all
bash hack/verify-release.sh --dry-run
bash test/release/run.sh
```

5. Build the image and chart with the same version if needed:

```bash
make images
make helm
```

6. The release workflow (`hack/verify-release.sh` then build) checks tag == `v$(cat VERSION)`, `internal/version/version.go`, tag reachability from `origin/main`, and that `origin/dev` is merged, then runs the full gate. It builds binaries with GoReleaser, packages the Helm chart, builds multi-arch and single-platform amd64 image archives via `hack/build-images.sh`, generates source and per-image SBOMs with `hack/verify-release-sboms.sh`, writes `release-manifest.txt` and complete `checksums.txt` with `hack/verify-release-assets.sh --write-manifest`, signs every image archive and `checksums.txt` (keyless cosign), verifies all required signatures, and uploads the assets only for a published `release` event after the `release` environment approval.
7. Verify the chart renders and the image starts with the default configuration.
8. Commit the version bump, create the annotated tag on `main` (`git tag -a "v$(cat VERSION)" -m "Release v$(cat VERSION)"`), and push the tag.
9. Publish the release or dispatch the release workflow with the tag input, then publish release notes with the demo output, artifact digests, upgrade notes, and rollback steps.
10. Announce the release in the channels listed in [SUPPORT.md](SUPPORT.md).

Do not release from a dirty tree. Do not move or force-push a release tag. If a tag is wrong, publish a new patch version.

## Packaging and boundaries

- `hack/build-images.sh` is the single image-list source: `extender`, `partition`, and `dra-driver`. With `OUTPUT=oci`, it builds multi-arch OCI archives and single-platform `linux/amd64` archives that syft can scan. `REQUIRE_DOCKER=1` fails instead of skipping; missing or empty archives fail closed. Images are archived only; there is no registry login or push.
- `hack/verify-release-assets.sh` requires the 6 GoReleaser binary archives, the Helm chart archive, every image archive and SBOM, and both checksum/manifest files. It fails on any missing or zero-byte asset. Each binary archive includes `LICENSE`, `NOTICE`, and `README.md` via `.github/goreleaser.yaml`.
- The collector image is not in the release path and remains G-07 owner-gated. `deploy/images/Dockerfile.collector` is local-only; the chart fails fast when `collector.enabled=true` without an explicit `collector.image.repository` and `collector.image.tag`.
- The DRA driver archive uses synthetic devices for kind conformance; real GPU/MIG support remains G-05/G-30 owner-gated, not a live-cluster claim. `partition` is a placement-plan CLI with no persistent state or controller.
- Base images are tag-based, not digest-pinned; no digests are invented. Dependabot's docker ecosystem targets `dev` for `deploy/images` updates. Full commit-SHA pinning of workflow actions is a documented remaining gap in [docs/operations/ci.md](docs/operations/ci.md) until verified SHAs are applied in a follow-up dev PR.

## Release notes

A release note answers four questions:

- What changed?
- Which evidence page or issue supports the change?
- How does a user upgrade or roll back?
- What is still not claimed?

Include breaking changes, configuration changes, and security fixes. Link the compare view between tags. Do not paste a raw commit list as the release note.

## Backports

Pre-1.0, fixes land on the latest patch. After 1.0.0, security fixes backport to the latest two minor lines when the fix applies cleanly. A backport is a cherry-pick with the original commit reference in the message and a test run on the maintenance branch.

## Rollback

- Redeploy the previous image tag and chart version together. Do not mix versions.
- Configuration is backward compatible within a patch line. A removed key is a breaking change and needs an RFC.
- The reference core simulator keeps leases in memory, but the single-writer admission service stores leases in its journal and survives process restart. For a journal-backed admission deployment, stop the writer before rollback or redeploy; use `backup create`/`verify` before changing state and `backup restore` if a verified restore is required, then check `/status` and `/readyz`. A plain extender or reference-core deployment without a journal still loses in-memory state on restart; drain admissions before rolling back those deployments. Do not run two writers against one journal during rollback.
- Record the rollback in the release issue with the failing version, the restored version, and the observed symptom.

## 1.0.0 gate

The stable launch requires:

- The seven interfaces frozen for the major version.
- The reference demo deterministic on a clean checkout.
- The evidence pages complete for every public claim.
- The security process exercised at least once.
- The release artifacts signed and verifiable.
- The boundaries page reviewed against the feature set.

Until then, the project stays on patch increments and states that it is a research prototype.
