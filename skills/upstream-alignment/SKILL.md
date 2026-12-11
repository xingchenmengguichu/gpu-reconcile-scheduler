---
name: upstream-alignment
description: Compare this scheduler with Volcano, Kueue, KAI, or HAMi without overclaiming. Use when editing docs/comparisons/upstream.md or answering "why not X".
---

# Upstream alignment

## When to use

- Editing `docs/comparisons/upstream.md` or a "why not X" section.
- Adding a benchmark, a table, or a public statement about another scheduler.
- Reviewing a claim that this project is faster, simpler, or more correct.

## Procedure

1. Read the upstream project's public documentation and repository. Note the version or the page date in the pull request.
2. Classify the mechanism: queueing, quota, sharing, consolidation, reconciliation, or trust.
3. Write three short blocks for the project: what it does, what this repository adds, what this repository does not say.
4. Keep the comparison at the mechanism level. A feature list is not a benchmark.
5. Use "public materials describe" for the upstream behavior. Do not write "they lack" without a source.
6. If a head-to-head result exists, state the workload, the hardware, the configuration, and the metric. If it does not exist, say so.
7. Update the table row and the project section together. A stale row is a defect.
8. Run the link check and `make verify`.

## Pitfalls

- Comparing different workloads and calling it a win.
- Treating a missing feature in public docs as proof that the feature is absent internally.
- Mixing versions of an upstream project in one table.
- Using "better", "superior", or "faster" without a measurement.
- Claiming compatibility without an integration test.
- Letting a comparison sentence drift into a product claim.

## Code pointers

- `docs/comparisons/upstream.md`
- `README.md`
- `evidence/boundaries.md`

## Evidence

- `docs/comparisons/upstream.md`
- `evidence/boundaries.md`
- `skills/evidence-discipline/SKILL.md`
