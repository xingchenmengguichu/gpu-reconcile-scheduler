# Support

## Where to ask

| Question | Channel |
|---|---|
| How do I run the demo or read a result? | GitHub Discussions, `usage` category |
| I found a bug in the reference core | GitHub Issues, `bug` template |
| I want a new feature or a new scenario | GitHub Issues, `feature` template |
| I want to compare mechanisms with another scheduler | GitHub Discussions, `design` category |
| I found a vulnerability | Private reporting form, see [SECURITY.md](SECURITY.md) |
| I want to report conduct | Private maintainer contact, see [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) |

Do not use a public issue for a security report or for customer data.

## What this project supports

Supported on a best-effort basis:

- Building the Go module.
- Running `make demo` and the individual simulator scenarios.
- The seven interfaces in `pkg/model/interfaces.go` and their documented contracts.
- The configuration surface in `pkg/config/config.go`.
- The evidence pages and the reproduce commands they name.

Not supported:

- Production clusters, upgrades, capacity planning, or 24x7 operations.
- A multi-node real-GPU deployment. The project has a single-card anchor, not a validated cluster deployment.
- Compatibility with Volcano, Kueue, KAI, or HAMi. See [docs/comparisons/upstream.md](docs/comparisons/upstream.md).
- Commercial terms, indemnity, or a response-time guarantee. Security reports follow the targets in [SECURITY.md](SECURITY.md).

## Before you open an issue

1. Read [docs/getting-started/quickstart.md](docs/getting-started/quickstart.md) and [docs/faq.md](docs/faq.md).
2. Run the smallest scenario that shows the problem:

```bash
make demo
go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile
```

3. Search open and closed issues for the same behavior.
4. Remove secrets, kubeconfigs, hostnames, IP addresses, and personal data from logs.

## What to include

- Version: `make version` and the commit hash.
- Platform: operating system, Go version, and whether a GPU is present.
- Command and full output, not a screenshot.
- Configuration, with secrets removed.
- Expected behavior and actual behavior.
- Whether the issue reproduces with the default configuration.
- For a scheduling issue: the scenario name, the card shape, the pod request, and the telemetry age.

## What to expect

Maintainers triage issues when they can. A clear reproduction with a scenario name gets attention faster than a long description. A feature request without a failure mode or an RFC is likely to be closed with a request for more detail.

This is a research prototype. Support requests that assume production guarantees will be redirected to [evidence/boundaries.md](evidence/boundaries.md).

## Contributing a fix

Read [CONTRIBUTING.md](CONTRIBUTING.md). A pull request that includes a test and a reproduce command is the fastest path to a merge.
