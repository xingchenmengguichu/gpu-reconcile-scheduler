# Registry and release readiness checklist (owner-gated)

> **Historical record (2026-12-28):** release operations are frozen historical
> records under [Project scope](../scope.md). This checklist retains the earlier
> owner-gated release preparation as history; it is not a current requirement.
>
> Status: v0.0.7 published without registry push ｜ last updated: 2026-12-18.
>
> This page prepared G-07. The owner approved and the repository published
> v0.0.7 as a GitHub Release without a registry push on 2026-12-17. Do not push
> an image or publish to a registry without separate item-by-item approval and
> a target digest.

## Current boundary

`VERSION` 0.0.7 and the chart/values agree. v0.0.7 was published on
2026-12-17 from main merge `658851c` with annotated tag `v0.0.7` (release
workflow run 50057284912). v0.0.6 remains the previously published release
with binaries, checksums with a sigstore bundle, source and per-image SBOMs,
signed OCI archives, and the Helm chart. There is no published registry image
and no digest-pinned chart default; the chart's `image.tag` is a tag, not a
digest, and supporting digest values is a separate owner-approved chart
change.

The collector image is part of the active release image matrix and digest/SBOM/
signature path, but no registry image is published without the owner-gated
`publish-images` workflow. The release workflow packages the root CLI and
nested lease controllers with `hack/build-binaries.sh`, builds every matrix
image (`extender`, `lease-controller`, `lease-gate-controller`, `collector`,
`dra-driver`) via `hack/build-images.sh` (the single image-list source) as
multi-arch OCI archives plus single-platform `linux/amd64` archives for
per-image SBOMs, writes `image-digests.tsv` with digest-pinned references,
generates source and per-image SPDX SBOMs, writes a complete release manifest
and checksums, and signs all image archives plus `checksums.txt`. The partition
planner is planner-only and excluded from this image, SBOM, and signing path.
The chart fails fast if `collector.enabled=true` without an explicit
`collector.image.repository` and `collector.image.tag`.

Packaging boundaries:

- `partition` is a planner-only placement-plan CLI that emits plans to stdout
  and owns no persistent state; it is excluded from the release image list,
  archive, SBOM, and signing path and is not a deployable runtime, controller,
  or operator. Run it from source (`go run ./plugins/partition`).
- `dra-driver` uses synthetic devices for kind conformance; it is not a real
  GPU/MIG device plugin or a live-cluster claim (G-05/G-30).
- The collector image is not pushed by this repository; build
  `deploy/images/Dockerfile.collector` or use an owner-approved publish run and
  set both collector image fields for a registry you control.
- Release verification is local/dry-run: `hack/verify-release.sh`,
  `hack/verify-release-assets.sh`, and the `release-dry-run` workflow exercise
  the release path without publishing; `publish-images` is the only manual,
  environment-gated registry push path.

## Release sequence (owner-gated)

Once the owner approves a release (version, unpause, and scope), the sequence
is:

1. Bump `VERSION` and the synchronized version artifacts (`internal/version/version.go`,
   chart version/appVersion, `values.yaml`, `CITATION.cff`, Kustomize base) in a
   pull request to `dev`; merge after required checks pass.
2. Open the release pull request from `dev` to `main` (or `hotfix/*`); the CI
   main pull request source guard rejects other head branches. Wait for
   required checks, self-review, and merge with a merge commit.
3. From the updated `main`, create an annotated tag `v$(cat VERSION)` and push
   it. Release tags are annotated and never moved. `hack/verify-release.sh
   --tag "v$(cat VERSION)"` requires the annotated tag, matching
   `internal/version/version.go`, reachability from `origin/main`, and
   `origin/dev` merged into the release commit before running `make verify-all`.
4. Publish the GitHub release for the tag, or dispatch the release workflow
   with the `tag` input. The workflow verifies preconditions and runs the full
   gate, then packages binaries for the root CLI and nested controllers, chart,
   multi-arch plus single-platform `linux/amd64` image archives for every
   matrix image, SBOMs, `image-digests.tsv`, manifest, and checksums; signs
   every image archive and `checksums.txt` (keyless cosign, `id-token: write`
   only in the `sign` job); and uploads assets only for a published `release`
   event after the `release` environment approval. `verify` and `build` use
   `contents: read`; `upload` uses `contents: write`; there is no registry login
   or push, and the workflow does not create a tag. Registry publication
   requires the separate manual `publish-images` workflow with the `publish`
   confirmation input and the `release` environment approval.
5. Post-release, verify the attached assets with
   `bash hack/verify-release-assets.sh --dist <dir>` after placing the
   downloaded files in the expected `dist/` layout (binary archives, chart,
   `images/*.oci.tar`, `sbom/*.json`, `image-digests.tsv`,
   `release-manifest.txt`, `checksums.txt`, and sigstore bundles). Add
   `--verify-signatures` with cosign and `GITHUB_REPOSITORY` (or
   `COSIGN_CERTIFICATE_IDENTITY_REGEXP`) to verify each image archive and
   `checksums.txt` signature bundle. Record the result; this verifies release
   assets, not a registry deployment.

## Dry-run evidence

`release-dry-run` run
[50004734143](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/runs/50004734143)
on pull request #201 (`2c134bb`) passed both jobs on 2026-12-17: `verify
release preconditions (dry run)` and `build and verify release assets (dry
run)`. It built binaries, the chart, single-platform `linux/amd64` image
archives, source and per-image SBOMs, and verified manifest/checksums. The
workflow has `contents: read` only, no `id-token`, no cosign signing, no GitHub
release upload, and no registry push. This is evidence for the single-platform
packaging wiring only: it is not multi-arch build evidence, not a signed-release
run, and not a registry or deployment verification. The release workflow still
builds multi-arch (`linux/amd64,linux/arm64`) plus single-platform `linux/amd64`
archives on the owner-gated release path.

## Supply-chain follow-ups (G-97)

G-97 is addressed as of 2026-12-17; this is not a broader secure-supply-chain
certification:

- **Image digests (done).** `hack/verify-image-pins.sh` prevents new unpinned
  references and now reports zero known-unresolved occurrences. The earlier
  `golang:1.27-bookworm` and `gcr.io/distroless/static-debian12:nonroot` pins
  came from resolved multi-platform build logs of run 50004734143; the
  remaining nine references were pinned from manifest-list digests resolved by
  GitHub-hosted run 50042273860. A digest-pinned registry image in the chart
  remains a separate G-07 chart change.
- **Action pins (done, #202).** All external workflow `uses:` references are
  pinned to verified full commit SHAs with tag comments;
  `hack/verify-action-pins.sh` self-test and guard run in the non-required historical checks job.
- **Nested advisories (done).** Both nested modules pin `golang.org/x/net`
  v0.64.0; `plugins/kube-scheduler` also pins otel/otel-trace v1.47.0 and
  cel-go v0.30.0. On 2026-12-17, govulncheck v1.11.0 (DB 2026-12-16) under Go
  1.27.5 reported no vulnerabilities for the root, kube-scheduler (untagged and
  tagged), and DRA modules without suppression; nested scans run in the
  historical checks job.
- **Release environment approvals (done).** The `release` environment has the
  owner (`xingchenmengguichu`) as required reviewer, `prevent_self_review=false`,
  wait timer 0, and admin bypass disabled. The approval gate applies to the
  `upload` job only; `verify`, `build`, and `sign` run before it.
- **Dry-run scope.** The dry-run remains single-platform `linux/amd64` for
  every matrix image; adding a scheduled multi-arch job is optional future CI
  work and not a registry or HA claim. The required `ci` image matrix job
  builds all matrix images with BuildKit (no push) and retains digest metadata.

## Owner decision checklist

- [ ] Approve registry, repository/namespaces, visibility, and retention.
- [ ] Approve the exact release version and whether a release is unpaused.
- [ ] Approve the release sequence (version bump on `dev` -> `dev` to `main`
      merge -> annotated tag on `main` -> release publish -> post-release
      `hack/verify-release-assets.sh`) and each owner-gated step.
- [ ] Approve image build inputs (commit, Dockerfile, BuildKit flags) and the
      collector image scope; the release image list is `extender`,
      `lease-controller`, `lease-gate-controller`, `collector`, and
      `dra-driver` (the partition planner is excluded as planner-only).
- [ ] Approve pushing signed images and attaching SBOM/provenance attestations.
- [ ] Approve a chart change to accept a digest-pinned image value if required.
- [ ] Approve the deployment verification target; no production writes without
      separate approval.
- [ ] Approve any release publication; the release workflow requires the
      `release` environment approval and never pushes to a registry. Separate
      confirmation is required for the manual `publish-images` workflow and its
      `release` environment approval.

## Verification before claiming a registry deployment

1. Record image digest(s), signature/attestation verification output, SBOM, and
   chart version in the release bundle.
2. Verify a digest-pinned pull/install in an approved test environment and
   record the pod image ID/digest and chart values.
3. Verify the chart template and `helm lint` plus the read-only deployment check;
   do not claim verification from a local tag pull.
4. Record rollback steps and the previous digest/chart version.
5. Keep release notes explicit about the research boundary and devices.

## Stop conditions

Stop if an action would push an unpinned image, create/move a tag without
approval, modify `VERSION`/chart release metadata, or deploy into a production
cluster. Do not paste registry credentials or tokens into logs, evidence, or
chat.

## Acceptance and boundary

This checklist prepares G-07; it does not publish anything. G-07 remains
`blocked (owner)` and closes only after the owner approves and a registry
image plus digest-pinned deployment are verified with recorded artifacts.
