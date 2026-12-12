---
name: supply-chain
description: Add a dependency, CI action, image, or release artifact without weakening the supply chain. Use when editing go.mod, workflows, images, or release checks.
---

# Supply chain

## When to use

- Adding or upgrading a Go dependency.
- Adding a GitHub Action, a build tool, or a base image.
- Building an image, a chart, or a release bundle.
- Reviewing a change that downloads code at build time.

## Procedure

1. Check whether the core needs the dependency. The core module stays dependency-free; a new dependency needs an RFC.
2. Pin the version. Go modules use `go.mod` and `go.sum`; CI actions use a commit SHA, not a tag.
3. Run the module checks:

```bash
go mod verify
go vet ./...
go test ./...
govulncheck ./...
```

4. Build from a minimal base image. Do not run as root when the process does not need it.
5. Generate a source SBOM and a single-platform image SBOM. A multi-platform OCI archive holds an image index that the scanner may not read, so scan one platform archive; the source SBOM remains the guaranteed artifact.
6. Sign the checksums file and the image archives with cosign. Attach the SBOM and signature bundles to the release.
7. Scan the dependency graph and the single-platform image archive before publishing.
8. Record the tool versions in the release notes.

## Pitfalls

- A floating action tag that changes under the same name.
- A base image with `latest` and no digest.
- Build arguments that carry secrets into a layer.
- A dependency added for one helper when the standard library is enough.
- An unsigned artifact or a checksum published after the tag.
- Leaving the SBOM or signature bundle only in a workflow artifact that expires instead of attaching it to the release.
- A `curl | bash` install step in CI.
- Trusting a fork or a mirror without checking the sum.

## Code pointers

- `go.mod`
- `Makefile`
- `SECURITY.md`
- `RELEASE.md`
- `.github/workflows/`

## Evidence

- `SECURITY.md`
- `RELEASE.md`
- `evidence/boundaries.md`
