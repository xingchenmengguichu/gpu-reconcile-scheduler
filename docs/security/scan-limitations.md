# Security scan limitations

> Status: owner-accepted limitation record ｜ last updated: 2027-01-02.
>
> This page records why the active repository cannot claim a complete external
> security scan. On 2026-12-17 the owner accepted this documented limitation
> and authorized local reproducible scans in place of a complete external scan.
> The v0.0.8 image publication on 2026-12-30 adds release and registry artifacts
> but does not change this limitation. The v0.0.9 candidate is unpublished and
> adds no scanned-image claim. This is not a security certification, a
> penetration test, or a clean bill of health.

## What is known

- The local sensitive-pattern guard (`hack/verify-sensitive.sh`) reports clean
  on the tracked tree.
- Required CI runs the sensitive guard; CodeQL (aggregate context
  `codeql gate`) and dependency review are required branch contexts after the
  owner-approved G-11 change, and there is no gitleaks workflow in this
  repository. The `ci gate` job aggregates the build, guard, plugin, DRA, lint,
  observability, and DCO checks.
- Local scans run on 2026-12-17 with Go 1.27.5 and govulncheck v1.11.0
  (vulnerability DB 2026-12-16): the root module, `plugins/kube-scheduler`
  (untagged and `-tags k8s`), and `plugins/dra-driver` all returned
  `No vulnerabilities found.` without suppression; `hack/verify-sensitive.sh`
  reported clean. These are dependency/vulnerability and sensitive-pattern
  scans, not a full external security audit.
- The threat model names the trust boundaries, the shared-token limitation,
  plain-HTTP admin/collector defaults, and the synthetic DRA fixture's
  root/hostPath boundary. See [threat-model.md](threat-model.md).
- v0.0.8 published five images on `ghcr.io` on 2026-12-30: the four active-loop
  images (`extender`, `lease-controller`, `lease-gate-controller`, `collector`)
  and frozen compatibility `dra-driver`. Their digests, signatures, SBOMs, and
  provenance are recorded in the [v0.0.8 release record](../operations/releases/v0.0.8.md).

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
- Published v0.0.8 images and digest-pinned deployments have no independent
  external scan or security certification. The recorded digests, signatures,
  SBOMs, and provenance are release evidence, not a security audit.

## Re-run conditions

Re-run the external scan only after the scanner is healthy and the owner
approves the scope. Record the scanner version, date, target commit, report
location, and whether any finding is accepted or deferred. Do not copy
credentials, internal hostnames, or sensitive-pattern contents into the record.

## Acceptance and boundary

This explicit limitation page satisfies the documentation half of G-10: no
claim of a complete scan or security certification is made. G-33 is closed by
explicit owner sign-off on 2026-12-17 accepting the Mimosa `scanner_enobufs`
limitation together with the local govulncheck/sensitive-guard results above;
the limitation remains recorded and must be revisited if a healthy external
scanner becomes available. The v0.0.8 image publication adds supply-chain
artifacts but does not complete an external scan or security certification. A
green `ci gate` is not a security verdict.
