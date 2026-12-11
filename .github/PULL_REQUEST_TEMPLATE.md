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
- [ ] New or changed behavior has a test
- [ ] Documentation and evidence numbers updated when behavior changed

## Failure modes

Describe timeouts, stale data, partial binds, and lease leaks affected by this
change, or write "none".

## Checklist

- [ ] No secrets, real names, institution names, internal hosts, or private IPs
- [ ] No legacy identifiers from earlier drafts
- [ ] Conventional commit title and DCO sign-off
- [ ] Deployment changes keep the chart, kustomize overlays, and manifests in sync
