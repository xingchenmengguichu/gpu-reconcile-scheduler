# Security policy

## Supported versions

This project is pre-1.0. Security fixes land on the latest patch release of the current line.

| Version | Security support |
|---|---|
| Latest `0.0.x` | Yes |
| Older `0.0.x` | No, upgrade to the latest patch |
| `1.0.0` and later | Latest minor and the previous minor |

After 1.0.0, a security fix is backported to the latest two minor lines when the fix applies cleanly and the risk justifies it. The advisory states which lines received the fix.

## Threat model

The assets, trust boundaries, and residual risks are in [docs/security/threat-model.md](docs/security/threat-model.md). The reference extender supports TLS and an optional bearer token; neither identifies the scheduler, so treat it as an in-cluster component behind network policy or an authenticating proxy.

## Report a vulnerability

Use the [private vulnerability reporting form](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/security/advisories/new) in the repository's Security tab. Do not open a public issue, discussion, or pull request.

Include:

- The affected version from `make version` or the release tag.
- The component: core loop, gate, scorer, lease manager, executor, configuration, extender, plugin, chart, or image.
- A minimal reproduction, including the configuration and the scenario name.
- The impact: wrong admission, stale telemetry accepted, lease leak, capacity loss, crash, or data exposure.
- Any known workaround.
- Whether you want credit in the advisory.

Do not include live credentials, cluster kubeconfigs, customer data, or internal hostnames. Redact logs before attaching them.

## Response targets

| Step | Target |
|---|---|
| Acknowledge the report | 3 business days |
| Initial assessment and severity | 7 business days |
| Fix or mitigation for a critical issue | 7 calendar days |
| Fix or mitigation for a high issue | 30 calendar days |
| Coordinated disclosure | 90 days from acknowledgement |

Targets are goals, not a warranty. A complex issue can take longer; the reporter receives a status update when the timeline changes. The maintainers coordinate the advisory date with the reporter. A reporter who does not respond for an extended period may see the advisory published without credit.

## Scope

In scope:

- Admission decisions that accept a placement the measured state cannot satisfy.
- Stale or forged telemetry accepted by the gate (the gate checks freshness and measured free memory; cross-channel agreement is an opt-in library in `pkg/trust`, not wired into the default gate or extender, and collusion/in-tolerance false reports are out of scope).
- Lease states that keep capacity after a terminal transition, or lose capacity before one.
- Crashes or panics reachable from a pod request, configuration file, or telemetry sample.
- Path traversal, command injection, or unsafe deserialization in shipped tools.
- Release artifacts or registry images whose signature, checksum, declared version, or recorded digest does not match.
- Secrets or private cluster details committed to the repository.

Out of scope:

- Misconfiguration of a user's cluster, kubelet, device plugin, or GPU driver.
- Vulnerabilities in Kubernetes, Volcano, Kueue, KAI, HAMi, or another upstream project. Report those upstream.
- Denial of service that requires cluster-admin or node-root access.
- Social engineering, physical access, or supply-chain attacks outside this repository's artifacts.
- Findings that only restate the research limits in [evidence/boundaries.md](evidence/boundaries.md).

## Secure development

- No credentials, tokens, kubeconfigs, private keys, or internal endpoints in the repository. `.env` files are ignored; do not commit them anyway.
- The sensitive scan and naming guard run in CI. A hit fails the job and blocks the merge.
- Dependencies stay minimal. The core module has no third-party dependency; a new dependency needs an RFC.
- Workflow actions are pinned to full commit SHAs with trailing version comments, verified by `hack/verify-action-pins.sh` and updated through Dependabot; all scanned external image references are digest-pinned and verified by `hack/verify-image-pins.sh`, and the release environment reviewer is configured. Release version surfaces are synchronized by `hack/verify-chart-version.sh`. G-97 is closed; this is not a security certification. Structural OpenSSF Scorecard limits such as repository age, missing external reviewers, and absent external contributors are recorded as limits rather than gamed.
- Images use a minimal base and run as a non-root user. The release image matrix has five images (`extender`, `lease-controller`, `lease-gate-controller`, `collector`, and `dra-driver`); the Helm `activeLoop` deployment uses the first four, and `dra-driver` is a frozen compatibility image outside that claim. The partition planner is planner-only and not a release image. GitHub release packaging, signing, and publication are active owner-gated engineering work per ADR 0030; registry publication is a separate owner-gated workflow, and the chart accepts digest-pinned references (`repository@sha256:...`).
- On the owner-gated GitHub release path, the release workflow packages the binaries, Helm chart, multi-arch and single-platform `linux/amd64` OCI image archives, source and per-image SBOMs, `image-digests.tsv`, release manifest, and complete checksums; it signs every image archive and `checksums.txt` with cosign, verifies the required signatures, and attaches the assets only after `release` environment approval. No release workflow path logs in to or pushes to a registry; `publish-images` is the separate owner-gated registry workflow with its own `release` environment approval. Verify attached checksums and signature bundles before deploying; the bundle is a Sigstore JSON file that `cosign verify-blob` can consume.
- A published registry image requires a recorded digest, signature, SBOM, and provenance. Final provenance, digest, and registry claims are recorded only after the owner-gated workflow runs and the digest is verified; no such claim is made before publication.
- Dependency and vulnerability scans (`govulncheck`, CodeQL, dependency review, Scorecard) run in `.github/workflows/` on the public repository. CodeQL and dependency review run on public pushes and pull requests; Scorecard runs on branch-protection rule changes, the weekly schedule, and pushes to `main`, not pull requests.

## Handling a report

1. A maintainer acknowledges the report in the private advisory.
2. The maintainers reproduce the issue on the latest release and assign a severity.
3. The fix is developed in a private branch or a private fork. Public discussion waits until the advisory is ready.
4. A regression test lands with the fix.
5. The advisory lists affected versions, impact, fix, workaround, and credit.
6. A CVE is requested when the issue affects users beyond this repository's research use.
7. The fix is released, the advisory is published, and the changelog records the release.

## No bug bounty

The project has no bug bounty program. It credits reporters who want credit and follows the disclosure timeline above.

## Contact

Security reports go through the repository's [private vulnerability reporting form](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/security/advisories/new). Conduct reports follow [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md). General questions follow [SUPPORT.md](SUPPORT.md).
