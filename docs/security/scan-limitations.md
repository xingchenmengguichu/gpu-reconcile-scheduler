# Security scan limitations

> Status: limitation record ｜ last updated: 2026-12-15.
>
> This page records why the active repository cannot claim a complete external
> security scan. It is not a security certification, a penetration test, or a
> clean bill of health.

## What is known

- The local sensitive-pattern guard (`hack/verify-sensitive.sh`) reports clean
  on the tracked tree.
- Required CI runs the sensitive guard; CodeQL analysis and dependency review
  run as separate workflows (not required branch contexts yet), and there is no
  gitleaks workflow in this repository. The `ci gate` job aggregates the build,
  guard, plugin, DRA, lint, observability, and DCO checks; CodeQL, dependency
  review, and Scorecard are not required branch contexts yet (see the [CI
  proposal](../operations/ci-contexts-proposal.md)).
- The threat model names the trust boundaries, the shared-token limitation,
  plain-HTTP admin/collector defaults, and the synthetic DRA fixture's
  root/hostPath boundary. See [threat-model.md](threat-model.md).

## What is not known

- The external scanner (Mimosa) has not completed in this environment: it
  reports `scanner_enobufs`. No complete external scan report exists.
- No independent penetration test, red-team review, or production audit has
  been performed.
- A node root can forge both the declared and measured channels; a shared
  bearer token identifies a caller only weakly and is not per-tenant identity.
- The DRA driver and collector manifests are fixtures, not hardened production
  workloads; the admin and collector defaults are plain HTTP unless the owner
  supplies TLS.
- Release artifacts are signed/archived, but there is no published registry
  image or digest-pinned deployment to audit.

## Re-run conditions

Re-run the external scan only after the scanner is healthy and the owner
approves the scope. Record the scanner version, date, target commit, report
location, and whether any finding is accepted or deferred. Do not copy
credentials, internal hostnames, or sensitive-pattern contents into the record.

## Acceptance and boundary

This explicit limitation page satisfies the documentation half of G-10: no
claim of a complete scan or security certification is made. Closing the
limitation itself requires a completed scan report in a healthy environment.
Until then, the repository states the gap plainly rather than treating a green
`ci gate` as a security verdict.
