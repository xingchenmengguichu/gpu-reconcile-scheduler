# Threat model

This page names the assets, the actors, the trust boundaries, and the threats the reference core does and does not handle. It is not a certification.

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
| kube-scheduler and extender caller | Trusted in-cluster; the reference extender has no request authentication |
| Contributor | Untrusted until review |

## Trust boundaries

1. Pod spec to scheduler: request, tenant, and sensitive flag are untrusted values.
2. Telemetry adapter to directory: measured values can be stale, delayed, or wrong.
3. Extender HTTP: TLS is available and an optional bearer token gates the API paths. Neither identifies the scheduler; it assumes a trusted network or an authenticating proxy.
4. Lease store: in memory; a restart loses every lease.

## Threats and mitigations

| Threat | Impact | Mitigation | Residual risk |
|---|---|---|---|
| Forged declared request | Overcommit | Feasibility check and measured gate | A tenant can still request more than it uses |
| Forged measured value | Unsafe bind or false reject | Cross-channel check and stale rejection | A privileged node root can forge both channels |
| Stale replay | Unsafe bind | `Card.Stale` and the telemetry max-age policy | The adapter must set the flag correctly |
| Lease leak | Stranded capacity | Terminal states and `Executor.Reclaim` | A restart loses leases |
| Extender spoofing | Wrong admission decisions | TLS, optional bearer token, and in-cluster network policy | A shared token does not identify the scheduler |
| Request flood | CPU or memory denial of service | None in the reference | Needs rate limits and request bounds |
| Malicious image | Supply-chain compromise | Distroless base, SBOM, cosign signatures | Images are not published yet |
| Privileged forgery | Both channels are untrusted | None | Out of scope |

## Out of scope

- Kernel-level forgery, compromised signing keys, and physical access.
- Tenant authentication and authorization.
- Network policy and admission control.
- A production audit or penetration test.

## Reporting

Follow [SECURITY.md](../../SECURITY.md). Do not open a public issue for a vulnerability.
