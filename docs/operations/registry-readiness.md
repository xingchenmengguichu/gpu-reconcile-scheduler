# Registry and release readiness checklist (owner-gated)

> Status: preparation only ｜ last updated: 2026-12-17.
>
> This page prepares G-07. Releases are paused: do not bump `VERSION`, create a
> tag, push an image, publish a release, or modify the chart release. Any
> registry action needs the owner's explicit approval for that item and the
> target digest.

## Current boundary

`VERSION` 0.0.6 and the chart/values agree. v0.0.6 is published with binaries,
checksums with a sigstore bundle, source and per-image SBOMs, signed OCI
archives, and the Helm chart. There is no published registry image and no
digest-pinned chart default; the chart's `image.tag` is a tag, not a digest,
and supporting digest values is a separate owner-approved chart change.

The collector image is not in the release path (G-07 owner-gated). The release
workflow builds the extender, partition, and DRA-driver images via
`hack/build-images.sh` (the single image-list source) as multi-arch OCI
archives plus single-platform `linux/amd64` SBOM archives, generates source and
per-image SPDX SBOMs, writes a complete release manifest and checksums, and
signs all image archives plus `checksums.txt`; no new release has been cut with
these packaging changes. The chart fails fast if `collector.enabled=true`
without an explicit `collector.image.repository` and `collector.image.tag`.

Packaging boundaries:

- `partition` is a placement-plan CLI that emits plans to stdout and owns no
  persistent state; it is not a controller or operator.
- `dra-driver` uses synthetic devices for kind conformance; it is not a real
  GPU/MIG device plugin or a live-cluster claim (G-05/G-30).
- The collector image is not published; build `deploy/images/Dockerfile.collector`
  and set both collector image fields for a registry you control.
- Release verification is local/dry-run: `hack/verify-release.sh`,
  `hack/verify-release-assets.sh`, and the `release-dry-run` workflow exercise
  the release path without publishing.

## Owner decision checklist

- [ ] Approve registry, repository/namespaces, visibility, and retention.
- [ ] Approve the exact release version and whether a release is unpaused.
- [ ] Approve image build inputs (commit, Dockerfile, BuildKit flags) and the
      collector image scope; the DRA-driver archive is already in the release workflow build/SBOM/signature path.
- [ ] Approve pushing signed images and attaching SBOM/provenance attestations.
- [ ] Approve a chart change to accept a digest-pinned image value if required.
- [ ] Approve the deployment verification target; no production writes without
      separate approval.
- [ ] Approve any release publication; the release workflow requires the
      `release` environment approval and never pushes to a registry.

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
