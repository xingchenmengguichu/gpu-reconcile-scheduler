# Agent rules

This repository is written for humans first. Agents may contribute, but the output must read like a maintainer wrote it.

## Hard rules

1. Do not introduce legacy round codes, invariant prefixes, mechanism codes, gate codes, corpus codes, or the old ratio headline. Use the names defined in `docs/glossary.md`.
2. Use full English words for interfaces, variables, flags, parameters, and test names. Allowed abbreviations: `ctx`, `id`, `API`, `GPU`, `CPU`.
3. Every behavior change needs a test. Every number in docs must be reproducible by a command in `experiments/` or `make demo`.
4. Do not write secrets, real names, institution names, internal hostnames, or IP addresses. The only place for an author name is `paper/main.tex`.
5. Do not add dependencies without an RFC. The core module stays dependency-free.
6. Do not describe the writing process, model, or tooling in repository files. Write the result, not the meta-commentary.
7. Run `make verify` before opening a pull request. `hack/verify-naming.sh` and `hack/verify-sensitive.sh` are mandatory.

## Style

- Short paragraphs. Concrete nouns. Active voice.
- Prefer a table, diagram, or code block over a long explanation.
- No "four-sentence summary", "this chapter answers", "first/second/third" chains, or per-sentence source tags.
- English code and comments. Chinese docs mirror the English structure, not word for word.

## Review checklist

- Does the change keep the seven interfaces narrow?
- Is the failure mode documented (timeout, stale data, partial bind, lease leak)?
- Are metrics named with a component prefix and a unit suffix, matching the contract?
- Is the change backward compatible, or does it have an RFC and a migration note?
