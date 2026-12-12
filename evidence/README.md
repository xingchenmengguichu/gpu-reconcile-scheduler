# Evidence

Every public claim in this repository has a page. A page separates what was measured, how it was set up, what it does not prove, and how to reproduce it.

## Pages

| Page | Mechanism | Reference result | Reproduce |
|---|---|---|---|
| [reconcile-gate.md](reconcile-gate.md) | Pre-bind reconciliation | Demo 4/8 → 8/8 placed; controlled average startup failures per run 8.7 → 0 | `go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile` |
| [real-gap-anchor.md](real-gap-anchor.md) | Dual-track directory | Gap `1088 + H` MiB; Spearman 1.0 | `go run ./cmd/gpu-reconcile-scheduler sim -scenario real-gap` |
| [interference-placement.md](interference-placement.md) | Interference-aware score | Demo 0/8 → 8/8 sensitive; controlled 8/16 → 16/16 | `go run ./cmd/gpu-reconcile-scheduler sim -scenario interference` |
| [idle-reclaim.md](idle-reclaim.md) | Five-state lease and reclaim | Demo 1 → 0 leases, free 6144 → 8192 MiB; controlled 26.9% → 0 | `go run ./cmd/gpu-reconcile-scheduler sim -scenario reclaim` |
| [governance-ledger.md](governance-ledger.md) | Cumulative fairness ledger | Demo 8.33 → 1.67 pp; controlled 9.51 → 1.19 pp | `go run ./cmd/gpu-reconcile-scheduler sim -scenario ledger` |
| [trust-check.md](trust-check.md) | Cross-channel trust | **Not implemented**; historical note only | — |
| [boundaries.md](boundaries.md) | Claim limits | None | `make demo` |

Every scenario line in the table is listed in `hack/expected-demo.txt` and checked by `make docs-check` against the simulator, both README files, and the page above.

## Page structure

Each page has the same sections:

| Section | Content |
|---|---|
| Claim | One sentence with the result and the direction |
| Setup | The controlled inputs, the baseline, and the tested path |
| Result | A table or a line with the reference result and the demo result |
| Boundary | What the setup does not cover |
| Reproduce | The exact command and the expected output |

A page that cannot fill Reproduce is not evidence. Move the claim to [boundaries.md](boundaries.md) or remove it.

## Reference demo and research matrix

Two sources appear on a page:

- The reference demo runs in this repository. It is deterministic, small, and printed by `make demo` or a named scenario. It shows the mechanism, not the full experiment.
- The research matrix holds the controlled experiments behind the headline numbers. It stays outside the public repository. The page records the result and the conditions; the demo shows the same mechanism on a smaller input.

Do not present a demo value as a research value. State both when they differ. Do not average them, and do not round one to match the other.

## Adding a page

1. Pick one claim. If the sentence has two independent results, write two pages.
2. Run the scenario and copy the exact output.
3. Describe the baseline and the tested path without private infrastructure details.
4. State the platform and the conditions. If the result comes from one card, say so.
5. Write the boundary before the result feels persuasive.
6. Add the page to the table above and link it from the relevant document.
7. Run `make demo` from a clean checkout and confirm the output matches.
8. Run `make verify` before opening the pull request.

## Rules

- Every number has a unit and a source.
- A result from a controlled scenario is not a production result.
- A result from one card is not a fleet result.
- A mechanism difference is not a win over another scheduler.
- A missing measurement is stated, not filled with an estimate.
- A stale page is a defect. Re-run the command when the code changes.

## Boundaries

Read [boundaries.md](boundaries.md) before repeating a claim outside this repository. The page lists the claims this project does not make: raw throughput, production readiness, real-cluster validation, real OOM measurement on the single-card platform, and a same-workload win over Volcano, Kueue, KAI, or HAMi.
