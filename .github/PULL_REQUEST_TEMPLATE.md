## Summary

Describe the change and the problem it solves.

## Related issue

Closes #

## Changes

| Area | Change |
|---|---|
|  |  |

## Verification

- [ ] `make verify`
- [ ] `go test -race ./...`
- [ ] `bash hack/verify-naming.sh`
- [ ] `bash hack/verify-sensitive.sh`
- [ ] `bash hack/verify-links.sh`
- [ ] `make docs-check`
- [ ] New or changed behavior has a test
- [ ] Release/packaging changes ran `bash hack/verify-release.sh --dry-run` (or the release-dry-run workflow)
- [ ] `bash test/release/run.sh` when release scripts change
- [ ] Documentation and evidence numbers updated when behavior changed
- [ ] `make demo` output pasted when scheduling behavior changed

## Failure modes

Describe timeouts, stale data, partial binds, and lease leaks affected by this
change, or write "none".

## Checklist

- [ ] Read [docs/contributing/review.md](../docs/contributing/review.md)
- [ ] No secrets, real names, institution names, internal hosts, or private IPs
- [ ] No legacy identifiers from earlier drafts
- [ ] Conventional commit title and DCO sign-off
- [ ] Interface, config, or dependency changes link an accepted RFC/ADR
- [ ] Deployment changes keep the chart, kustomize overlays, and manifests in sync
