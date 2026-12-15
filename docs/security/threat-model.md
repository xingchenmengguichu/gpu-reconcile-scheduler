# Threat model

This page names the assets, the actors, the trust boundaries, and the threats the reference core does and does not handle. It is not a certification; the incomplete external scan is recorded in [scan-limitations.md](scan-limitations.md).

## Assets

- GPU capacity and the lease ledger.
- The measured telemetry channel.
- Tenant fairness history.
- The extender's admission decisions.

## Actors

| Actor | Trust |
|---|---|
| Tenant (pod spec) | Untrusted input |
| Node root | Trusted for the node; can forge both channels |
| Device plugin and telemetry adapter | Trusted to report; may be stale or buggy |
| kube-scheduler and extender caller | Trusted in-cluster; the extender supports TLS and an optional shared bearer token, but does not identify the caller |
| Contributor | Untrusted until review |

## Trust boundaries

1. Pod spec to scheduler: request, tenant, and sensitive flag are untrusted values.
2. Telemetry adapter to directory: measured values can be stale, delayed, or wrong.
3. Extender HTTP: TLS is available and an optional bearer token gates the API paths. Neither identifies the scheduler; it assumes a trusted network or an authenticating proxy.
4. Lease store: in memory by default. The optional journal is a single-writer file with mode `0600`; it stores pod, tenant, and placement identifiers, not credentials.

## Threats and mitigations

| Threat | Impact | Mitigation | Residual risk |
|---|---|---|---|
| Forged declared request | Overcommit | Feasibility check and measured gate | A tenant can still request more than it uses |
| Forged measured value | Unsafe bind or false reject | Stale rejection and the margin gate; opt-in `pkg/trust` cross-channel check exists but is not wired into the default gate or extender | A privileged node root can forge both channels; collusion and in-tolerance false reports are not detected |
| Stale replay | Unsafe bind | `Card.Stale` and the telemetry max-age policy | The adapter must set the flag correctly |
| Lease leak | Stranded capacity | Terminal states, `Executor.Reclaim`, and `RestoreFromJournal` reclaim-before-serving (G-13) | Unsaved leases are lost on a crash before save; no multi-host leader election or distributed fencing (G-02/G-26 boundary), while same-host writers share an advisory lock and revision guard (G-35) |
| Extender spoofing | Wrong admission decisions | TLS, optional bearer token, and in-cluster network policy | A shared token does not identify the scheduler |
| Request flood | CPU or memory denial of service | 1 MiB body limit and server timeouts; no per-client rate limit | A trusted network is assumed |
| Malicious image | Supply-chain compromise | Distroless base, SBOM, cosign signatures | Image archives are signed release artifacts but are not pushed to a registry |
| Privileged forgery | Both channels are untrusted | None | Out of scope |

## Out of scope

- Kernel-level forgery, compromised signing keys, and physical access.
- Tenant authentication and authorization.
- Network policy and admission control.
- A production audit or penetration test.

## Reporting

Follow [SECURITY.md](../../SECURITY.md). Do not open a public issue for a vulnerability.
