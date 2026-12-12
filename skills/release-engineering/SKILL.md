---
name: release-engineering
description: Cut a release, bump VERSION, or synchronize image and chart versions. Use when tagging, publishing artifacts, or changing the version policy.
---

# Release engineering

## When to use

- Cutting a release or a release candidate.
- Bumping `VERSION`, the image tag, or the Helm chart version.
- Updating `CITATION.cff` or the release notes.
- Rolling back a release.

## Procedure

1. Read `RELEASE.md`. `VERSION` is the single source of truth.
2. Pre-1.0, increment the patch number only: `0.0.2`, `0.0.3`, and so on. Do not jump to a minor version before the stable launch.
3. Use a suffix when the build is not final: `-dev.YYYYMMDD`, `-test.N`, `-fix.N`, or `-rc.N`.
4. Synchronize every artifact in the same commit: `VERSION`, tag, image tag, chart `version` and `appVersion`, and `CITATION.cff`.
5. Run the gate and the demo:

```bash
make verify
make demo
```

6. Build the image and chart with the release version:

```bash
make images
make helm
```

7. Generate the source SBOM, checksums, and signatures. The release workflow signs the checksums file and the image archives and attaches the SBOM and signature bundles to the release.
8. Commit the version bump, tag `v<VERSION>`, and push the tag.
9. Publish release notes with the demo output, upgrade notes, and rollback steps. Verify the release assets include the checksums signature and the source SBOM.
10. Verify the published artifact starts and the chart renders.

## Pitfalls

- Tagging without bumping `VERSION`.
- An image tag or chart version that differs from `VERSION`.
- Releasing from `dev` by accident.
- Moving or force-pushing a release tag.
- Skipping the demo because tests passed.
- Forgetting `CITATION.cff` or the NOTICE year.
- Publishing an unsigned image or checksum.
- Forgetting that the image SBOM is best-effort for a multi-arch archive; the source SBOM is the guaranteed artifact.
- Writing release notes as a raw commit list.

## Code pointers

- `VERSION`
- `Makefile`
- `RELEASE.md`
- `CITATION.cff`
- `NOTICE`

## Evidence

- `RELEASE.md`
- `SECURITY.md`
- `skills/supply-chain/SKILL.md`
