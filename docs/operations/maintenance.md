# Maintenance

## Triage

- Every new issue gets one `kind/*` and one `area/*` label within two business days.
- `priority/critical` means security, data loss, or a release blocker. It gets a response within one business day.
- `good first issue` means the change is self-contained and has a test.
- An issue with no reproduction and no response for 30 days closes with a note.

## Cadence

| Work | Cadence |
|---|---|
| Patch release | When a verified fix is ready |
| Minor release (post-1.0) | No more than once per quarter |
| Security release | Out of band |
| Dependency update | Weekly, through Dependabot |
| Evidence re-run | Every release and every behavior change |
| Stale issue sweep | Monthly |

## Ownership

- CODEOWNERS maps paths to reviewers. A path with no owner falls to the repository-wide maintainer.
- A maintainer who has not reviewed or merged for 90 days moves to emeritus after a check-in.
- The release manager rotates by release.

## Deprecation

- An interface or config key is deprecated for at least two minor releases before removal.
- A deprecation notice names the replacement, the first release that warns, and the removal release.
- A breaking change needs an RFC and a major version.

## Security

- A report follows [SECURITY.md](../../SECURITY.md). Do not discuss it in a public issue.
- A critical fix ships within 7 days of confirmation; a high fix within 30 days.
- The advisory lists affected versions, impact, fix, and workaround.

## Repository hygiene

- `make verify` is the local gate. `ci gate` is the required remote context on `main` and `dev`; see [ci.md](ci.md).
- A red `ci gate` on `main` is a release blocker.
- `make docs-check` keeps README and evidence numbers tied to the simulator.
- The nightly workflow re-runs the demo and the benchmark.
- Do not commit generated binaries, coverage files, or local configuration.
