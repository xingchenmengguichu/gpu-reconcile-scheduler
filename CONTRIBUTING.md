# Contributing

This repository is a research prototype for a reconciliation-first GPU scheduler. Contributions should keep the core small, the evidence traceable, and the claims honest.

Read [AGENTS.md](AGENTS.md) for the hard rules, [docs/style-guide.md](docs/style-guide.md) before writing, and [docs/contributing/review.md](docs/contributing/review.md) before opening a pull request.

## Before you start

- Open an issue for a behavior change, a new public interface, a new dependency, or a new configuration key. Small documentation fixes can go straight to a pull request.
- Keep one concern per pull request. A refactor, a behavior change, and a documentation rewrite are three pull requests.
- Do not include credentials, private cluster details, hostnames, IP addresses, or personal data in code, tests, logs, issues, or commits.

## Branches

| Branch | Purpose | Rules |
|---|---|---|
| `main` | Release history | Pull request only; `ci gate`; no force push or deletion |
| `dev` | Integration | Default target for feature work; `ci gate` |
| `feature/<short-name>` | One change | Branch from `dev`, rebase on `dev`, pull request to `dev` |
| `hotfix/<short-name>` | Release fix | Branch from `main`, pull request to `main`, then merge back to `dev` |

Use lowercase kebab-case names. Keep a branch alive only while its pull request is open. The full rules for `main` are in [docs/operations/branch-protection.md](docs/operations/branch-protection.md).

## Commits

Use Conventional Commits.

```text
type(scope): subject

Body explaining the behavior change and the failure mode.
Refs: #123
Signed-off-by: Name <email>
```

Allowed types: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`, `chore`, `revert`.

- Subject in the imperative mood, at most 72 characters.
- Use `!` after the type or scope for a breaking change, and explain the migration in the footer.
- Reference the issue in the footer.
- Do not mix formatting-only edits with behavior changes.

## Developer Certificate of Origin

Every commit must carry a sign-off:

```bash
git commit -s -m "feat(reconcile): reject stale telemetry before bind"
```

The sign-off certifies the Developer Certificate of Origin 1.1. There is no contributor license agreement. By signing off, you agree that your contribution is licensed under Apache-2.0.

## Pull requests

- Target `dev` unless the change is a release hotfix.
- Keep the hand-written diff at or below 400 lines. Build output, vendored code, and lockfiles do not count. If the change is larger, split it or open an RFC first.
- Link the issue and state the failure mode the change addresses.
- Add or update tests for every behavior change.
- Update documentation and evidence when a number, command, interface, or default changes.
- Run the verification gate locally:

```bash
make verify
```

- Paste the relevant `make demo` output in the pull request when scheduling behavior changes.
- Do not force-push after a review has started unless the reviewer asks for a rebase.

## Tests

| Change | Required test |
|---|---|
| Gate, feasibility, scoring | Table-driven unit test with boundary cases |
| Lease or executor state | Transition test, including double release and unknown ID |
| Configuration parsing | Default values, invalid input, unknown fields |
| Concurrency | `go test -race ./...` |
| Documentation | Link check through `make verify` |
| Evidence page | Reproduce command and exact output |
| HTTP service or CLI wiring | Unit test plus `make smoke-local` for the loopback extender/CLI path |

Tests use deterministic inputs. No wall-clock sleeps, no random seeds without a fixed seed, no network access in unit tests. `make smoke-local` (`test/e2e/local/run.sh`) is the exception: it binds loopback ports, uses temporary files, and cleans up both the child process and the directory on exit. It needs no cluster or Docker.

## RFC and ADR

Open an RFC issue before work that changes any of the following. Use the [design discussion](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/issues/new?template=design.yml) template and read [docs/rfcs/README.md](docs/rfcs/README.md).

- A public interface in `pkg/model/interfaces.go`
- A configuration key, default, or feature-gate default
- A dependency in `go.mod`
- A release artifact, version scheme, or compatibility promise
- A security or trust boundary

An accepted RFC lands as an Architecture Decision Record under [docs/adr/](docs/adr/README.md). The ADR states context, decision, alternatives, and consequences. Supersede an ADR with a new ADR; do not rewrite history.

## Review

The full protocol is in [docs/contributing/review.md](docs/contributing/review.md). Reviewers check the following:

- The change solves the stated problem and does not widen scope.
- The failure mode is documented: stale telemetry, partial bind, lease leak, timeout, or ambiguous state.
- Tests cover the happy path, the boundary, and the failure path.
- The core module stays dependency-free unless an RFC says otherwise.
- Metrics use a component prefix and a unit suffix; the names in `docs/operations/metrics.md` are the contract.
- Public claims match [evidence/README.md](evidence/README.md) and [evidence/boundaries.md](evidence/boundaries.md).
- Documentation uses the rules in [docs/style-guide.md](docs/style-guide.md).
- No secrets, private cluster details, or personal data.

## Documentation and evidence

- Put explanations in `docs/`. Put measured claims in `evidence/`.
- Every evidence page follows the fixed structure: Claim, Setup, Result, Boundary, Reproduce.
- Every number points to a command in `make demo` or `go run ./cmd/gpu-reconcile-scheduler sim -scenario ...`.
- Do not promote a research result to a product claim. State the platform, the controlled conditions, and what was not measured.

## Security

Do not open a public issue for a vulnerability. Follow [SECURITY.md](SECURITY.md).

## License

Contributions are licensed under Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
