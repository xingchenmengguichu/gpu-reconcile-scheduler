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
| Historical status page review | Retired on 2026-12-28; the assessment and gap register are historical records and current scope is in `docs/scope.md` |

## Ownership

- CODEOWNERS maps paths to reviewers. A path with no owner falls to the repository-wide maintainer.
- A maintainer who has not reviewed or merged for 90 days moves to emeritus after a check-in.
- The release manager rotates by release.

## Deprecation

- Before 1.0, a deprecation is announced in the release notes and kept for at least one patch release; the "two minor releases" window starts at 1.0. Release numbers follow [RELEASE.md](../../RELEASE.md).
- A deprecation notice names the replacement, the first release that warns, and the removal release.
- A breaking change before 1.0 needs an RFC and a patch increment; after 1.0 it needs a major version.

## Security

- A report follows [SECURITY.md](../../SECURITY.md). Do not discuss it in a public issue.
- A critical fix ships within 7 days of confirmation; a high fix within 30 days.
- The advisory lists affected versions, impact, fix, and workaround.

## Repository hygiene

- `make verify` is the active local gate. `ci gate` is the required remote context on `main` and `dev`; see [ci.md](ci.md).
- A red `ci gate` on `main` is a release blocker.
- `make docs-check` runs the active docs guard; historical simulator line matching runs through `make verify-historical`.
- The nightly workflow re-runs the demo and the benchmark as historical evidence checks.
- Do not commit generated binaries, coverage files, or local configuration.
