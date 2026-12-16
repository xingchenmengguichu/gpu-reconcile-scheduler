# Release engineering

`VERSION` is the single source of truth for the release version. Every tag, image, chart, and citation derives from it.

```bash
make version
git tag "v$(cat VERSION)"
```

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

1. Confirm the release branch and a clean working tree.
2. Bump `VERSION` according to the policy. Pre-1.0, increment the patch number.
3. Update `CITATION.cff` and the changelog.
4. Run the full gate:

```bash
make verify
make demo
```

5. Build the image and chart with the same version:

```bash
make images
make helm
```

6. The release workflow generates the SBOMs, checksums, chart archive, and signatures. The job verifies the release commit before building.
7. Verify the chart renders and the image starts with the default configuration.
8. Commit the version bump, tag `v<VERSION>`, and push the tag.
9. Publish the release notes with the demo output, artifact digests, upgrade notes, and rollback steps.
10. Announce the release in the channels listed in [SUPPORT.md](SUPPORT.md).

Do not release from a dirty tree. Do not move or force-push a release tag. If a tag is wrong, publish a new patch version.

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
