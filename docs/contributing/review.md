# Review guide

Review is how the repository keeps the core small and the claims honest. This page is the reviewer's checklist and the author's contract. It applies to every pull request, including the owner's.

## Required checks

A pull request merges only when:

- `ci gate` passes. It aggregates `build and test` (root `golangci-lint`, active package format/vet/build/race checks through `hack/verify-active.sh`, fuzz smoke, `make demo`, local loopback smoke, single-node experiment tests and environment runner self-tests, observability and dashboard static tests, observability asset checks and Prometheus rule unit tests through `hack/verify-observability.sh`, and the active evidence check for result hashes and generated paper numbers), `modules and provenance` (`test/provenance` and the kube-scheduler plugin untagged and `k8s`-tagged checks, DRA driver module, and etcd backend unit checks), `repository guards` (main pull request source guard, naming, sensitive, link, active docs, license, and shell syntax checks for every tracked `*.sh` file), and `dco sign-off` (pull requests only). The non-required `historical checks` job runs the frozen experiment, real etcd integration, nested-module lint, full observability, Helm, and kustomize checks; it does not block merge.
- While the project has one maintainer, the ruleset requires 0 approvals and the owner records a self-review. When a second maintainer joins, one code-owner approval is required; an interface, dependency, or security change needs two.
- The hand-written diff stays at or below 400 lines, or the pull request explains why it cannot be split.
- The author signs off (DCO) and the title follows Conventional Commits.

The rulesets on `main` and `dev` require `ci gate`, `dependency review`, and the aggregate `codeql gate` contexts. The workflow map and the skip rules are in [docs/operations/ci.md](../operations/ci.md); the rule sets are in [docs/operations/branch-protection.md](../operations/branch-protection.md).

## Author checklist

- One concern per pull request. A refactor, a behavior change, and a documentation rewrite are three pull requests.
- The description names the failure mode: stale telemetry, partial bind, lease leak, timeout, or ambiguous state.
- A behavior change has a test that fails before and passes after.
- A number in documentation or evidence comes from `make demo` or an evidence command. Run `make docs-check`.
- A change to an interface, config key, dependency, or release artifact links an accepted RFC or ADR.
- No secrets, real names, institutions, internal hosts, or private IPs.
- No legacy identifiers, private shorthand, or opaque codes.

## Reviewer checklist

1. **Scope.** Does the change solve the stated problem without widening it? Ask for a split if it does not.
2. **Failure model.** Is the failure named and handled? Stale data, partial bind, double release, clock skew, and timeout are the usual suspects.
3. **Tests.** Do they cover the happy path, the boundary, and the failure path? Is the test deterministic?
4. **Contracts.** Does the change alter an interface, config key, default, or compatibility promise? If yes, is there an RFC or ADR?
5. **Evidence.** Does every new number have a command and a boundary? Does `make docs-check` pass?
6. **Security.** Any credential, private endpoint, or new dependency? Is the dependency justified in an RFC?
7. **Style.** Does the change follow [style-guide.md](../style-guide.md)? Are names full words rather than codes?

## Review states

| Label | Meaning | Who sets it |
|---|---|---|
| `review/needed` | Ready for a reviewer | Author |
| `review/in-progress` | A reviewer is assigned | Reviewer |
| `review/changes` | Changes requested; the author resolves them | Reviewer |
| `review/approved` | Approved; ready to merge | Reviewer |
| `review/blocked` | Waiting on an RFC, a dependency, or an external decision | Maintainer |

## Response times

- First response within three business days.
- A review that needs more time says so and names the next check.
- A pull request with no response for 30 days gets a ping. After another 14 days it closes with a note; the branch can be reopened.

## Merge rules

- Squash and merge commits are allowed; `main` blocks force pushes and direct pushes.
- The author merges after approval and green checks. A reviewer does not merge on the author's behalf unless asked.
- Do not force-push after a review starts unless the reviewer asks for a rebase.
- A release merge is a separate pull request from `dev` to `main`, with the checklist in [RELEASE.md](../../RELEASE.md).

## Exceptions

A security fix may merge with one maintainer approval and a retrospective note. A documentation-only fix may merge with one approval and no test. The exception is recorded in the pull request, not in a private message.
