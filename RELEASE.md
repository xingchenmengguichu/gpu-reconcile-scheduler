# Release engineering

`VERSION` is the single source of truth for the release version. Every tag, image, chart, and citation derives from it.

> Releases and registry publication are owner-gated active engineering work. Any tag, GitHub Release, or image push requires explicit owner approval for that release. GitHub Release packaging, signing, and asset attachment are separate from registry publication. The v0.0.8 release and its five images were published with owner approval; later releases require the same approval gate. See [registry-readiness.md](docs/operations/registry-readiness.md).

## Release sequence (dev -> main -> tag)

1. Land changes on `dev` through pull requests with green required checks (`ci gate`, `dependency review`, and `codeql gate`).
2. Bump `VERSION` and synchronize the version artifacts in a pull request to `dev`; merge it after checks pass.
3. Open the release pull request from `dev` to `main` (or `hotfix/*` for an owner-approved hotfix). The CI main PR source guard rejects other head branches. Wait for the required checks, self-review, and merge with a merge commit.
4. From the updated `main`, create an annotated tag and push it:

   ```bash
   git switch main
   git pull --ff-only
   make version
   git tag -a "v$(cat VERSION)" -m "Release v$(cat VERSION)"
   git push origin "v$(cat VERSION)"
   ```

   Release tags are annotated and never moved. `hack/verify-release.sh --tag "v$(cat VERSION)"` checks the tag name, `internal/version/version.go`, the annotated tag, the checked-out commit, `origin/main` reachability, and that `origin/dev` is merged into the release commit before running `make verify-all`. A missing or unmerged `origin/dev` fails closed; `--skip-dev` is only for an explicitly approved hotfix release. `--skip-gates` skips only the local gate for workflow preflight and script tests; it never skips tag or ref checks.
5. Publish the GitHub release for the tag. The workflow verifies preconditions and runs the full gate before building, then signs the archives and checksums, generates SLSA provenance bundles, and attaches the signed assets. Manual dispatch with the `tag` input is verification/build/sign only by default; set `upload_to_release=yes` to deliberately attach the signed assets to an existing release for that tag. The `release` environment approval gates the upload job. No tag is created by the workflow and no image is pushed to a registry. Registry publication is a separate owner-gated workflow, `publish-images`, described below.
6. Post-release, download the attached assets into the expected `dist/` layout (binary archives, chart, `images/*.oci.tar`, `sbom/*.json`, `image-digests.tsv`, `release-manifest.txt`, `checksums.txt`, `release-provenance.sigstore.json`, `checksums-provenance.sigstore.json`, and sigstore bundles) and run `bash hack/verify-release-assets.sh --dist <dir>`. Add `--verify-signatures` with cosign and `GITHUB_REPOSITORY` (or `COSIGN_CERTIFICATE_IDENTITY_REGEXP`) to verify every image archive and `checksums.txt` signature, the payload provenance bundle for every payload asset, and the checksums/manifest provenance bundle. Record the result; this verifies release assets, not a registry deployment. `hack/stage-release-assets.sh --dir <dir>` reconstructs the expected layout from flat release downloads.

The dry-run path is `bash hack/verify-release.sh --dry-run` locally (tag-name/version consistency without requiring the tag object or remote refs) or the `release-dry-run` workflow (pull request touching release inputs or manual dispatch). The workflow builds and verifies all release binaries (root CLI, lease-controller, and lease-gate-controller), the chart, single-platform `linux/amd64` image archives for every matrix image, SBOMs, image digests, manifest, and checksums with `contents: read` only; it does not sign, attest provenance, publish, or push to a registry. Run 50004734143 on pull request #201 (`2c134bb`) is dry-run packaging evidence only: it is not multi-arch build, signed-release, or registry evidence. The release workflow builds multi-arch plus single-platform `linux/amd64` archives and signs and attests them on the owner-gated release path.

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

`main` is the release branch; `dev` is the integration branch. Changes reach `dev` through a pull request and move to `main` in a release merge. Both branches require green `ci gate`, `dependency review`, and `codeql gate` checks, one approval when a second maintainer exists, and no force pushes or deletions. Release tags are annotated and never moved; the tag ruleset blocks deletion and a forced move. The full rule set and the apply command are in [docs/operations/branch-protection.md](docs/operations/branch-protection.md).

## Artifact synchronization

One version string appears in several places. They move together in the same release commit:

| Artifact | Value |
|---|---|
| `VERSION` | `0.0.9` |
| Git tag | `v0.0.9` (candidate; not created until owner approval) |
| Container image tag | `0.0.9` (candidate; not published until owner approval) |
| Helm chart `version` | `0.0.9` |
| Helm chart `appVersion` | `0.0.9` |
| `CITATION.cff` `version` | `0.0.9` |
| Kustomize base image tag | `0.0.9` |
| Kustomize admission image tag | `0.0.9` |

`0.0.9` is the prepared unpublished candidate. Publication requires separate
owner approval; the v0.0.8 release record, tag, and digests remain the latest
published artifacts. Compare the values before tagging. `bash hack/verify-chart-version.sh` checks `VERSION`, the chart, `values.yaml`, `CITATION.cff`, and the Kustomize base. A mismatch blocks the release. The chart already accepts digest-pinned image references (`image.digest` and the component `image.digest` fields); `activeLoop` requires every component image to be digest-pinned. The chart defaults remain tag-based; the verified v0.0.8 digests for the four active-loop images are recorded in [the v0.0.8 active-loop values](docs/operations/releases/v0.0.8-active-loop-values.yaml). A deployment must set the image fields for a registry it can pull.

## Release checklist

Owner approval is required before any step that bumps `VERSION`, creates a tag, publishes a release, or pushes an image.

1. Confirm the release branch and a clean working tree, and confirm owner approval for the release (version, unpause, and scope).
2. Bump `VERSION` according to the policy. Pre-1.0, increment the patch number. Update the synchronized version artifacts (`internal/version/version.go`, chart version/appVersion, `values.yaml`, `CITATION.cff`, Kustomize base) and the changelog, and land them through a `dev` pull request with green required checks.
3. Run the full gate and dry-run preconditions:

```bash
make verify-all
bash hack/verify-release.sh --dry-run
bash test/release/run.sh
```

   The `release-dry-run` workflow exercises single-platform `linux/amd64` packaging for every matrix image on release-input pull requests; it is packaging evidence only, not a signed release.
4. Open the release pull request from `dev` to `main` (or `hotfix/*`). The CI main pull request source guard rejects other head branches. Wait for the required checks, self-review, and merge with a merge commit.
5. From the updated `main`, create the annotated tag and push it:

   ```bash
   git switch main
   git pull --ff-only
   make version
   git tag -a "v$(cat VERSION)" -m "Release v$(cat VERSION)"
   git push origin "v$(cat VERSION)"
   ```

6. Publish the GitHub release for the tag, or dispatch the release workflow with the `tag` input. The workflow (`hack/verify-release.sh` then build) checks tag == `v$(cat VERSION)`, `internal/version/version.go`, tag reachability from `origin/main`, and that `origin/dev` is merged, then runs the full gate. It packages binaries for the root CLI and nested lease controllers with `hack/build-binaries.sh`, packages the Helm chart, builds multi-arch and single-platform amd64 image archives for every matrix image with `hack/build-images.sh`, generates source and per-image SBOMs with `hack/verify-release-sboms.sh`, writes `image-digests.tsv`, `release-manifest.txt`, and complete `checksums.txt` with `hack/verify-release-assets.sh --write-manifest`, generates SLSA provenance bundles for the payload and for checksums plus manifest with pinned `actions/attest-build-provenance`, signs every image archive and `checksums.txt` (keyless cosign), rewrites the manifest/checksums to include the payload provenance bundle, verifies all required signatures and provenance, and attaches the assets only after the `release` environment approval. Manual dispatch is verification/build/sign only unless `upload_to_release=yes` is selected. The workflow does not create a tag or push to a registry. Registry publication requires the separate manual `publish-images` workflow with the `publish` confirmation input and the `release` environment approval.
7. Post-release, place the downloaded assets in the expected `dist/` layout (or run `bash hack/stage-release-assets.sh --dir <dir>` after a flat download) and verify them:

   ```bash
   bash hack/verify-release-assets.sh --dist <dir>
   # with cosign and GITHUB_REPOSITORY or COSIGN_CERTIFICATE_IDENTITY_REGEXP:
   bash hack/verify-release-assets.sh --dist <dir> --verify-signatures
   ```

   Record the verification output. This checks release assets, provenance, and signatures, not a registry deployment.
8. If the owner approves registry publication, dispatch `publish-images` with the tag and `confirm_publish=dry-run` first. The dry-run verifies tag/commit/`origin/main`/`origin/dev`, downloads and verifies the signed release assets, prints the planned pushes, and generates digest-pinned activeLoop values plus metadata without logging in or pushing. After reviewing it, dispatch with `confirm_publish=publish` and complete the `release` environment approval. The publish job builds nothing: it promotes the exact signed multi-platform OCI archives with pinned crane so registry digests match `image-digests.tsv`, verifies every pushed digest, then signs each digest and attaches SPDX SBOM and SLSA provenance attestations with keyless cosign and verifies them. It uploads the digest matrix, published digests, activeLoop values, and metadata. The v0.0.8 run `52720575620` promoted and verified all five matrix images; later releases require the same explicit approval.
9. Publish release notes with the demo output, artifact digests, provenance and signature verification results, upgrade notes, and rollback steps.
10. Announce the release in the channels listed in [SUPPORT.md](SUPPORT.md).

Do not release from a dirty tree. Do not move or force-push a release tag. If a tag is wrong, publish a new patch version.

## Packaging and boundaries

- `hack/build-images.sh` is the single image-list source: `extender` (admission `serve` plus extender), `lease-controller`, `lease-gate-controller`, `collector`, and `dra-driver`. `--list` prints the component names; `--list-tags` prints `<name><TAB><image>:<tag>`. Extender uses `:<version>`; every other component uses `:<name>-<version>` in the shared repository. With `OUTPUT=oci`, it builds multi-arch OCI archives and single-platform `linux/amd64` archives that syft can scan. Missing Docker CLI or daemon fails closed by default; `ALLOW_MISSING_DOCKER=1` is the explicit local skip and `REQUIRE_DOCKER=1` fails always. Every build passes `VERSION` and `REVISION` build args, and `dist/image-digests.tsv` records `<component><TAB><image><TAB><digest><TAB><reference>` for digest-pinned deployment. Images are archived only; there is no registry login or push from the build helper. Registry publication is the separate owner-gated promotion workflow.
- `dra-driver` is a frozen compatibility image that remains built, tested, packaged, and released for repository continuity but is outside the active-loop claim. The four active-loop images are `extender`, `lease-controller`, `lease-gate-controller`, and `collector`; their digest-pinned values are rendered by `hack/render-active-loop-values.sh`, while the fifth `dra-driver` digest is retained in `active-loop-metadata.json` with frozen compatibility metadata.
- `hack/build-binaries.sh` packages the root CLI, `lease-controller`, and `lease-gate-controller` into the 6 platform archives. Each archive contains all three binaries plus `LICENSE`, `NOTICE`, and `README.md`; `.github/goreleaser.yaml` keeps the same build set for local GoReleaser use.
- `hack/verify-release-assets.sh` requires the 6 binary archives (including all three binaries), the Helm chart archive, every image archive and SBOM, `image-digests.tsv`, `release-provenance.sigstore.json`, and both checksum/manifest files. It fails on any missing or zero-byte asset or missing matrix component. The manifest and checksums include the payload provenance bundle. `--allow-missing-provenance` is only for the unsigned build and dry-run stages before signing. `--verify-signatures` also requires and verifies every image and checksums signature bundle and the detached `checksums-provenance.sigstore.json` bundle that attests `checksums.txt` and `release-manifest.txt`. Each binary archive includes `LICENSE`, `NOTICE`, and `README.md`.
- The collector image is part of the active release image matrix and digest/SBOM/signature path; the owner-gated publish workflow covers all five matrix images. `deploy/images/Dockerfile.collector` builds it locally; the chart fails fast when `collector.enabled=true` without an explicit collector image reference.
- The DRA driver archive uses synthetic devices for kind conformance; real GPU/MIG support remains G-05/G-30 owner-gated, not a live-cluster claim. The partition planner (`plugins/partition`) is planner-only and excluded from the release image list, archive, SBOM, and signing path; run it from source with `go run ./plugins/partition`.
- Base images and workflow actions are digest/SHA pinned; no digests or SHAs are invented. All scanned external image references are pinned, and `hack/verify-image-pins.sh` reports zero known-unresolved occurrences. Dependabot's docker ecosystem targets `dev` for `deploy/images` updates.
- `release-dry-run` builds single-platform `linux/amd64` image archives for every matrix image and has `contents: read` only; it does not sign, attest provenance, publish, or push. Multi-arch archives, keyless signing, and provenance bundles remain on the owner-gated release workflow path. `publish-images` is manual-only, defaults to a non-pushing dry-run, requires the `publish` confirmation input and the `release` environment approval, promotes the signed multi-platform OCI archives with pinned crane, verifies pushed digests against `image-digests.tsv`, signs and attests each pushed digest, and uploads the digest matrix, activeLoop values, and metadata; no default path pushes.
- GoReleaser is pinned to `v2.20.7`, Helm to `v3.17.3`, crane to `v0.22.1` with a verified archive checksum, and cosign to `v3.1.7`. Python tooling comes from the hash-pinned `requirements/ci-requirements.txt`; every checkout in the release workflows sets `persist-credentials: false`.

## Supply-chain status (G-97)

G-97 is addressed as of 2026-12-17; no broader secure-supply-chain certification is claimed:

- **Image digests.** All scanned external images are multi-platform manifest-list digest pinned from actual registry/build logs (runs 50004734143 and 50042273860). The chart already accepts digest-pinned references, and `activeLoop` requires digest-pinned component images. The build emits `dist/image-digests.tsv` with `repository@sha256:...` references for every matrix component. The v0.0.8 images were published on `ghcr.io` by the owner-gated `publish-images` workflow and verified against `image-digests.tsv`; later releases remain owner-gated through the same workflow.
- **Provenance and signatures.** Release archives, binaries, SBOMs, and checksums carry keyless cosign signatures and SLSA provenance bundles verified by `hack/verify-release-assets.sh --verify-signatures`. Registry publication adds keyless image signatures plus SPDX SBOM and SLSA provenance attestations for every pushed digest, verified against the publish workflow identity.
- **Action pins.** All external workflow `uses:` references are pinned to verified full commit SHAs and guarded by `hack/verify-action-pins.sh`.
- **Nested advisories.** Both nested modules pin `golang.org/x/net` v0.64.0; the kube-scheduler module also pins otel v1.47.0 and cel-go v0.30.0. On 2026-12-17, govulncheck v1.11.0 (DB 2026-12-16) under Go 1.27.5 reported no vulnerabilities for root, kube-scheduler (untagged/tagged), and DRA modules; nested scans are enabled without suppression.
- **Release environment approvals.** The `release` environment has the owner as required reviewer, self-review allowed, wait timer 0, and admin bypass disabled; the approval gates the release upload job and the registry publish job. See [docs/operations/ci.md](docs/operations/ci.md) and [docs/operations/registry-readiness.md](docs/operations/registry-readiness.md).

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
