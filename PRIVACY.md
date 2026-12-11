# Privacy

This project is local-first. The reference core runs in your process, reads the configuration you give it, and writes results to standard output. It has no account system, no telemetry endpoint, and no analytics.

## Data the software handles

| Data | Where it stays | Note |
|---|---|---|
| Card and pod records | Process memory | Lost on restart |
| Lease records | Process memory | Lost on restart |
| Audit events | Process memory | Export is the operator's choice |
| Configuration | Your filesystem | Do not commit secrets |
| Simulation output | Your terminal | Paste only after redaction |

The core does not send this data anywhere. A deployment that adds an extender, plugin, or metrics exporter introduces its own data flow; the operator documents it.

## GitHub

Issues, pull requests, discussions, reviews, and release notes are hosted by GitHub under GitHub's terms and privacy statement. Do not paste credentials, kubeconfigs, customer identifiers, internal hostnames, or IP addresses. Redact logs before posting.

A security report stays in the private advisory until coordinated disclosure. Conduct reports stay private.

## Documentation site

The documentation is static. The project does not add cookies, analytics, tracking pixels, or third-party fonts. A hosting provider may keep access logs under its own policy; the project does not control those logs.

## Release artifacts

Container images and charts contain the software and its declared dependencies. They do not contain user data. An SBOM lists the packages in each artifact.

## Children

The project is developer tooling and is not directed at children. It does not knowingly collect personal data from anyone.

## Your choices

- Run the demo offline. It needs no network access.
- Keep configuration and telemetry local.
- Redact logs before sharing them.
- Request removal of a public post that contains your personal data through the hosting platform or a maintainer.

## Changes

Open a pull request to change this policy. A change that adds telemetry, analytics, or a new data recipient needs an RFC and an opt-in default.

## Contact

Privacy questions use GitHub Discussions. Security reports follow [SECURITY.md](SECURITY.md). Conduct reports follow [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).
