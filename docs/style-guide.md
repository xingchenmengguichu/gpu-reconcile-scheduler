# Style guide

Write for an engineer who wants the mechanism, the number, and the failure mode. Prefer a table, a command, or a diagram over a paragraph.

## Rules

1. Lead with the concrete subject. Name the component, the card, the lease, or the command.
2. Keep paragraphs to one idea and a few sentences. Split long paragraphs.
3. Use active voice. "The gate rejects stale telemetry" beats "stale telemetry is rejected by the gate."
4. Use present tense for behavior that the code has now. Use past tense only for a completed experiment.
5. Define a term at first use. Link to [glossary.md](glossary.md) instead of redefining it.
6. Prefer a table for comparisons, a code block for commands, and a diagram for a loop.
7. State the unit on every number: MiB, pp, milliseconds, a ratio, or a count.
8. Tie every number to a command or an evidence page. If no command exists, write a qualitative statement.
9. Name the boundary next to the claim. A result from one card is not a cluster result.
10. Remove filler: "very", "really", "quite", "dramatically", "seamlessly", "revolutionary", "cutting-edge".
11. Remove generic transitions: "moreover", "furthermore", "in addition", "it is worth noting". Start with the fact.
12. Do not narrate the document or announce what a section will cover. Start with the content.
13. Do not use a numbered chain for ideas that fit in a table.
14. Do not personify the scheduler. It does not "want", "believe", or "decide to try". It computes a decision.
15. Do not use internal planning labels, historical identifiers, or private shorthand in a public file. Use the term from the glossary.
16. Use American English spelling in code-adjacent text: `behavior`, `serialize`, `canceled`.
17. Use sentence case for headings.
18. End a page with the next action or the reproduce command, not a restatement.
19. Keep a normal paragraph to 120 words or fewer. Split longer paragraphs or move the content into a table. Historical pages and evidence pages are exempt.
20. Write current status as present-day fact. Do not present a frozen snapshot, such as a 2026-12-17 version or build statement, as the current state. Label historical facts as history and link the archive.

## Checks

`python hack/verify-doc-style.py` checks the active documentation manifest in `hack/doc-style-files.txt` for paragraph length, stale current claims, and README `VERSION` consistency. Run `python hack/verify-doc-style.py --self-test` after changing the checker. Historical pages, evidence pages, and archive files are exempt.

## Before and after

### 1. Marketing claim to mechanism

Before:

> This revolutionary scheduler unlocks unprecedented GPU efficiency with a seamless reconciliation layer.

After:

> The scheduler compares declared and measured GPU state before bind. A placement that fails the measurement check is rejected.

### 2. Passive nominalization to active behavior

Before:

> It should be noted that a reconciliation operation is performed by the scheduler prior to the binding of pods.

After:

> The scheduler reconciles before it binds a pod. The gate reads the measured free memory and rejects the pod when the request plus margin does not fit.

### 3. Abstract chain to a table

Before:

> Observation of the cluster occurs, followed by reconciliation of the state, verification of feasibility, and execution of the placement.

After:

| Stage | Action | Failure response |
|---|---|---|
| Observe | Take a directory snapshot | Reject if the snapshot is stale |
| Reconcile | Compare declared and measured memory | Reject the card |
| Feasibility | Check slices, declared memory, and freshness; the form is not checked | Skip the card |
| Execute | Bind and open a lease | The caller rolls back on a failed bind |

## Claims and evidence

- Use "the reference demo shows" for a value printed by `make demo`.
- Do not cite a historical controlled number as a result of this repository; it is not reproduced here.
- Use "public materials describe" for an upstream mechanism. Do not write "they lack" without a source.
- Use "we do not claim" for a boundary. Put it on [evidence/boundaries.md](../evidence/boundaries.md) when it applies to the whole project.
- Do not convert a count into a rate without the denominator.
- Do not round a result up. Report the value the command prints.

## Code and commands

- Put commands in a `bash` block and show the working directory when it matters.
- Use `go run ./cmd/gpu-reconcile-scheduler sim -scenario name` in prose and a full block for a copyable sequence.
- Show expected output in a separate `text` block.
- Use inline code for identifiers, paths, flags, and field names.
- Do not use screenshots for terminal output.

## Links

- Link to a file with a relative path from the current file.
- Link to an upstream project with its official URL.
- Do not link to a private archive, a personal drive, or an internal dashboard.
- Run the link check in `make verify` before opening a pull request.

## Review

A reviewer checks three things first: the claim is concrete, the number has a source, and the boundary is visible. Style comes after that. Run `python hack/verify-doc-style.py` and `bash hack/verify-links.sh` with the other repository checks.
