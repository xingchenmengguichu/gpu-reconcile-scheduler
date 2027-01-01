# Registry and release readiness checklist (owner-gated)

> Status: v0.0.9 is an unpublished release candidate with synchronized version
> surfaces and draft record; v0.0.8 remains the latest published GitHub Release
> and registry image set (published 2026-12-30); last updated: 2027-01-02.
>
> GitHub Release packaging, signing, and publication are active owner-gated
> engineering work governed by [RELEASE.md](../../RELEASE.md). Registry
> publication remains a separate owner-gated workflow (`publish-images`). The
> verified assets, digests, and boundaries are recorded in the
> [v0.0.8 release record](releases/v0.0.8.md); the candidate preparation is in
> [the v0.0.9 draft record](releases/v0.0.9.md).

## Current boundary

`VERSION` 0.0.9 and the chart/values agree as an unpublished release candidate;
no `v0.0.9` tag, GitHub Release, or registry image exists yet. v0.0.8 was published as a GitHub
Release from main commit `f6a6d57` with annotated tag `v0.0.8` (release workflow
run `52701988779`) and its five matrix images were promoted to
`ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler` by the separate owner-gated
`publish-images` run `52720575620`. The verified archive/registry digests are in
the [v0.0.8 release record](releases/v0.0.8.md). A digest-pinned deployment
verification in a target cluster remains owner-gated; publication alone does not
close that step.

The chart already accepts digest-pinned references: top-level `image.digest`
and the component `image.digest` fields render
`<registry>/<repository>@<digest>` and `activeLoop` requires every active-loop
image to be digest-pinned. The chart defaults remain tag-based; the verified
digest values for the four active-loop images are recorded with the release
artifact and the [v0.0.8 release record](releases/v0.0.8.md).

The release image matrix has five images: `extender`, `lease-controller`,
`lease-gate-controller`, `collector`, and `dra-driver`. The four active-loop
images are `extender`, `lease-controller`, `lease-gate-controller`, and
`collector`. `dra-driver` is a frozen compatibility image that remains built,
tested, packaged, and released for repository continuity but is outside the
active-loop claim; its digest stays in metadata only, not in the active-loop
values file. The partition planner is planner-only and excluded from the image,
SBOM, and signing path.

The release workflow packages the root CLI and nested lease controllers with
`hack/build-binaries.sh`, builds every matrix image via `hack/build-images.sh`
(the single image-list source) as multi-arch OCI archives plus single-platform
`linux/amd64` archives for per-image SBOMs, writes `image-digests.tsv` with
digest-pinned references, generates source and per-image SPDX SBOMs, writes a
complete release manifest and checksums, generates payload and checksums SLSA
provenance bundles, signs all image archives plus `checksums.txt`, verifies all
required signatures and provenance, and attaches the assets only behind the
`release` environment approval. The collector image is part of this matrix and
the separate publish path; the chart fails fast if `collector.enabled=true`
without an explicit collector image reference.

Registry publication is the separate manual `publish-images` workflow:

- Default and `confirm_publish=dry-run` dispatch verify the tag, commit,
  `origin/main`, and `origin/dev` with the full `hack/verify-release.sh --tag`
  checks (not dry-run tag-name bypass), download and verify the signed release
  assets and provenance, generate digest-pinned activeLoop values for the four
  active-loop images plus metadata containing the frozen `dra-driver` digest,
  and print the planned pushes. They never log in to or push to a registry.
- `confirm_publish=publish` additionally requires the `release` environment
  approval and a clean `packages: write` plus `id-token: write` publish job. It
  promotes the exact signed multi-platform OCI archives from the GitHub Release
  with pinned crane so registry digests match `image-digests.tsv`, verifies
  every pushed digest, then signs each digest and attaches SPDX SBOM and SLSA
  provenance attestations with keyless cosign and verifies them. The workflow
  uploads `image-digests.tsv`, `published-digests.tsv`, the active-loop values
  and metadata, and the generated provenance predicates. The v0.0.8 run
  published all five images and verified their digests, signatures, and
  attestations.

Packaging boundaries:

- `dra-driver` uses synthetic devices for kind conformance; it is not a real
  GPU/MIG device plugin or a live-cluster claim (G-05/G-30). It remains a
  frozen compatibility image in the release matrix and is not an active-loop
  image.
- The partition planner is a planner-only placement-plan CLI that emits plans
  to stdout and owns no persistent state. Run it from source with
  `go run ./plugins/partition`.
- The collector image is built, scanned, and signed like the other matrix
  images. In v0.0.8 it is published as `collector-0.0.8` by the owner-gated
  `publish-images` workflow; later releases require the same explicit approval.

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
   `internal/version/version.go`, the checked-out commit, reachability from
   `origin/main`, and `origin/dev` merged into the release commit before running
   `make verify-all`. A missing or unmerged `origin/dev` fails closed unless
   `--skip-dev` is supplied for an explicitly approved hotfix release.
4. Publish the GitHub release for the tag, or dispatch the release workflow
   with the `tag` input. Manual dispatch is verification/build/sign only unless
   `upload_to_release=yes` is selected. The workflow verifies preconditions and
   runs the full gate, packages binaries for the root CLI and nested
   controllers, chart, multi-arch plus single-platform `linux/amd64` image
   archives for every matrix image, SBOMs, `image-digests.tsv`, manifest, and
   checksums; generates payload and checksums provenance bundles; signs every
   image archive and `checksums.txt` (keyless cosign, `id-token: write` and
   `attestations: write` only in the `sign` job); and uploads assets only after
   the `release` environment approval. `verify` and `build` use
   `contents: read`; `upload` uses `contents: write`. There is no registry login
   or push, and the workflow does not create a tag.
5. Post-release, verify the attached assets with
   `bash hack/verify-release-assets.sh --dist <dir>` after placing the
   downloaded files in the expected `dist/` layout (or run
   `bash hack/stage-release-assets.sh --dir <dir>` on a flat download). Add
   `--verify-signatures` with cosign and `GITHUB_REPOSITORY` (or
   `COSIGN_CERTIFICATE_IDENTITY_REGEXP`) to verify every image archive and
   `checksums.txt` signature, the payload provenance bundle for every payload
   asset, and the checksums/manifest provenance bundle. Record the result; this
   verifies release assets, not a registry deployment.
6. If the owner approves registry publication, dispatch `publish-images` with
   `confirm_publish=dry-run` first and review the printed plan and generated
   values/metadata. Then dispatch `confirm_publish=publish` and complete the
   `release` environment approval. Record the pushed digests, signature and
   attestation verification output, and uploaded metadata.

## Dry-run evidence

`release-dry-run` run
[50004734143](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/runs/50004734143)
on pull request #201 (`2c134bb`) passed both jobs on 2026-12-17: `verify
release preconditions (dry run)` and `build and verify release assets (dry
run)`. It built binaries, the chart, single-platform `linux/amd64` image
archives, source and per-image SBOMs, and verified manifest/checksums. The
workflow has `contents: read` only, no `id-token`, no cosign signing, no
provenance attestation, no GitHub release upload, and no registry push. This is
evidence for the single-platform packaging wiring only: it is not multi-arch
build evidence, not a signed-release run, and not a registry or deployment
verification. The release workflow builds multi-arch (`linux/amd64,linux/arm64`)
plus single-platform `linux/amd64` archives and signs plus attests them on the
owner-gated release path.

## Supply-chain follow-ups (G-97)

G-97 is addressed as of 2026-12-17; this is not a broader secure-supply-chain
certification:

- **Image digests (done).** `hack/verify-image-pins.sh` prevents new unpinned
  references and reports zero known-unresolved occurrences. The chart already
  accepts digest-pinned image references, and activeLoop requires them; the
  release emits `image-digests.tsv` for every matrix image. The v0.0.8 release
  published all five matrix images on `ghcr.io` and verified their registry
  digests against `image-digests.tsv`; later releases remain owner-gated.
- **Action and tool pins (done).** External workflow `uses:` references are
  pinned to verified full commit SHAs with tag comments and guarded by
  `hack/verify-action-pins.sh`; GoReleaser is pinned to `v2.20.7`, Helm to
  `v3.17.3`, crane to `v0.22.1` with a verified archive checksum, cosign to
  `v3.1.7`, and Python packages come from the hash-pinned
  `requirements/ci-requirements.txt`. Every release workflow checkout sets
  `persist-credentials: false`.
- **Provenance and signatures (done).** Release archives, binaries, SBOMs, and
  checksums carry keyless cosign signatures and SLSA provenance bundles.
  `hack/verify-release-assets.sh --verify-signatures` verifies image and
  checksums signatures, payload provenance for every payload asset, and
  checksums/manifest provenance. The publish path adds and verifies keyless
  image signatures plus SPDX SBOM and SLSA provenance attestations for each
  pushed digest.
- **Nested advisories (done).** Both nested modules pin `golang.org/x/net`
  v0.64.0; `plugins/kube-scheduler` also pins otel/otel-trace v1.47.0 and
  cel-go v0.30.0. On 2026-12-17, govulncheck v1.11.0 (DB 2026-12-16) under Go
  1.27.5 reported no vulnerabilities for the root, kube-scheduler (untagged and
  tagged), and DRA modules without suppression.
- **Release environment approvals (done).** The `release` environment has the
  owner (`xingchenmengguichu`) as required reviewer, `prevent_self_review=false`,
  wait timer 0, and admin bypass disabled. The approval gate applies to the
  release `upload` job and the `publish-images` publish job; verify and build
  jobs run before it.

## Owner decision checklist

### Completed for v0.0.8 (2026-12-30)

These decisions and runs are recorded in the
[v0.0.8 release record](releases/v0.0.8.md). Later releases repeat the same
owner gates.

- [x] Approve registry, repository/namespaces, visibility, and retention.
      v0.0.8 images were published under
      `ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler`.
- [x] Approve the exact release version and scope (`0.0.8`).
- [x] Approve the release sequence (version bump on `dev` -> `dev` to `main`
      merge -> annotated tag on `main` -> release publish -> post-release
      `hack/verify-release-assets.sh`) and each owner-gated step. The release
      workflow run was `52701988779` and the publish run was `52720575620`.
- [x] Approve image build inputs (commit, Dockerfile, BuildKit flags) and the
      collector image scope. The release image list is `extender`,
      `lease-controller`, `lease-gate-controller`, `collector`, and
      `dra-driver`; `dra-driver` is a frozen compatibility image outside the
      active-loop claim and the partition planner is excluded as planner-only.
- [x] Review the digest-pinned activeLoop values (four active-loop images) and
      metadata (including the frozen `dra-driver` digest). The verified values
      are recorded in
      [v0.0.8-active-loop-values.yaml](releases/v0.0.8-active-loop-values.yaml)
      and the [v0.0.8 release record](releases/v0.0.8.md).
- [x] Approve pushing signed images and attaching SBOM/provenance attestations;
      the publish job verified every pushed digest and attestation.
- [x] Approve v0.0.8 release publication and registry push. The release
      workflow required the `release` environment approval and did not push to
      a registry; the manual `publish-images` workflow used
      `confirm_publish=publish` plus its `release` environment approval.

### Open for future releases and target-cluster deployment

- [ ] Approve each future release version, scope, image build inputs, and
      owner-gated release sequence; each release repeats the same owner gates
      as v0.0.8.
- [ ] Approve the deployment verification target; no production writes without
      separate approval. Verify a digest-pinned pull/install in an approved
      test environment, record the pod image ID/digest and chart values, and
      close G-07 only after that deployment is verified with recorded
      artifacts.
- [ ] Approve any future release publication or registry push; the release
      workflow requires the `release` environment approval and never pushes to
      a registry, and the manual `publish-images` workflow requires
      `confirm_publish=publish` plus its `release` environment approval.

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

This checklist prepares G-07 and the release publication path. The v0.0.8
owner-gated run published the release assets and all five registry images with
recorded digests, signatures, and attestations. G-07 remains `blocked (owner)`
only for the unverified digest-pinned deployment in a target cluster; it closes
after that deployment is verified with recorded artifacts.
