# Governance

This project is pre-1.0 and maintainer-led. The rules below keep decisions predictable while the public interface is still small.

## Principles

- Decisions happen in public issues and pull requests.
- Consensus is the default. A vote is the exception.
- The project stays vendor-neutral. No contributor gets priority review for commercial reasons.
- Claims follow evidence. Governance does not override [evidence/boundaries.md](evidence/boundaries.md).
- The code stays reviewable. A change that cannot be reviewed in one sitting should be split.

## Roles

| Role | Responsibilities | How to enter |
|---|---|---|
| Contributor | Issues, pull requests, reviews, documentation | Open a pull request |
| Reviewer | Review in an owned path, triage issues | Invited by a maintainer after sustained, careful reviews |
| Maintainer | Merge, release, security response, conduct, roadmap | Nominated by a maintainer, confirmed by lazy consensus |
| Emeritus | Historical knowledge, optional review | A maintainer who steps down or becomes inactive |

A reviewer can approve but not merge. A maintainer can merge and release. While the project has one maintainer, the repository owner holds the repository-wide seat; the current list is in [MAINTAINERS.md](MAINTAINERS.md).

## Maintainer ladder

1. A contributor lands several changes that show judgment about failure modes, tests, and claim boundaries.
2. A maintainer nominates the contributor as a reviewer in a governance issue.
3. The nomination stays open for a public comment period. Unresolved objections block the move.
4. After the comment period, lazy consensus confirms the reviewer.
5. The same process applies from reviewer to maintainer, with a review record and a scope statement.

Maintainer scope is a set of paths, not a rank. CODEOWNERS records the mapping.

## Lazy consensus

Use lazy consensus for routine decisions: merging a reviewed change, accepting a small RFC, adding a reviewer, or updating a label.

- State the proposal, the deadline for objections, and the path affected.
- Silence means consent after the comment period.
- An objection must name the problem and propose an alternative. "I prefer another option" without a reason does not block.
- A maintainer who objects continues the discussion in the same thread.
- If the thread does not converge, any maintainer can call a vote.

Votes are open for a fixed comment period. Each active maintainer has one vote. A simple majority decides. A tie keeps the status quo. Security fixes may bypass the vote and ship through the process in [SECURITY.md](SECURITY.md), with a retrospective note.

## CODEOWNERS

CODEOWNERS maps paths to reviewers.

- Every top-level module has an owner.
- A pull request that touches an owned path needs approval from that owner, following [docs/contributing/review.md](docs/contributing/review.md).
- An ownership change is a pull request that updates CODEOWNERS and names the new owner's scope.
- A path with no owner falls to the repository-wide maintainer.

## Decisions and records

| Decision | Record |
|---|---|
| Routine change | Pull request and review |
| Interface, dependency, config, or compatibility change | RFC issue, then ADR in [docs/adr/](docs/adr/README.md) |
| Release | Git tag, changelog, signed artifacts |
| Security response | Private advisory, then public advisory |
| Governance change | Pull request to this file |

An RFC states the problem, constraints, alternatives, and the effect on the core loop. An ADR is short: context, decision, consequences. Supersede an ADR with a new one.

## Releases

The release manager rotates by release. The role is operational, not a rank.

- Patch releases ship when a fix is ready and verified.
- Pre-1.0 releases follow the version policy in [RELEASE.md](RELEASE.md).
- After 1.0.0, minor releases ship on a predictable cadence, no more than one per quarter, and patch releases ship as needed.
- Security releases ship out of band.
- No release ships without a green `make verify`, a demo run, and the artifact checks in [RELEASE.md](RELEASE.md).

## Conflicts of interest

A maintainer discloses a commercial interest in a decision and does not vote on it. A maintainer who works for a vendor does not block a neutral decision without a technical reason. Review assignments rotate when a path has more than one owner.

## Inactivity and removal

- A maintainer who has not reviewed or merged in a long period moves to emeritus after a private check-in.
- A maintainer can step down at any time.
- A maintainer who violates the code of conduct or the security rules is removed through [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) or [SECURITY.md](SECURITY.md), with a public note when privacy allows.
- Removal is not retaliation. The record states the rule that was broken.

## Changing this document

Open a pull request. Apply lazy consensus. A change to the role ladder, voting, or removal process also needs approval from two-thirds of active maintainers. The change takes effect after merge and is recorded in the changelog.
