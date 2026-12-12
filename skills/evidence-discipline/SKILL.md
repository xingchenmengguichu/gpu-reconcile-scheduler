---
name: evidence-discipline
description: Write or update an evidence page, a public result, or a boundary. Use when a number, a command, or a claim enters the repository.
---

# Evidence discipline

## When to use

- Adding or editing a page under `evidence/`.
- Putting a number in a README, a design page, or a release note.
- Changing a demo scenario or a printed result.
- Answering "does this prove the scheduler is better?"

## Procedure

1. Start from a command, not a sentence. Run `make demo` or the named `go run ./cmd/gpu-reconcile-scheduler sim -scenario ...`.
2. Copy the exact output. Record the version (`make version`) and the command.
3. Decide the source: a shipped scenario command or a historical note. Label it. Do not present a historical number as a result of this repository.
4. Fill the five sections: Claim, Setup, Result, Boundary, Reproduce.
5. State the unit on every number. Convert a count to a rate only when the denominator is known.
6. Write the boundary before the result feels persuasive. Name the platform, the controlled inputs, and what was not measured.
7. Add the page to `evidence/README.md`, add its scenario line to `hack/expected-demo.txt` when it has one, and link it from the claim site.
8. Run `make docs-check`. It compares the simulator, both README files, and the evidence page.
9. Run `make verify` and the repository naming and sensitive scans.

## Pitfalls

- Rounding a result up or copying a value from an older run.
- Presenting a demo value as a research value, or the reverse.
- Dropping the denominator from a ratio.
- Claiming production behavior from a deterministic simulator.
- Claiming a win over another scheduler without a same-workload benchmark.
- Leaving a boundary page unchanged after adding a new claim.
- Using private planning labels or historical identifiers in a public file.
- Replacing a command with a screenshot.
- Forgetting to add a new scenario line to `hack/expected-demo.txt`, so the docs check cannot guard it.

## Code pointers

- `evidence/README.md`
- `evidence/boundaries.md`
- `pkg/scenarios/scenarios.go`
- `Makefile`

## Evidence

- `evidence/reconcile-gate.md`
- `evidence/real-gap-anchor.md`
- `evidence/boundaries.md`
