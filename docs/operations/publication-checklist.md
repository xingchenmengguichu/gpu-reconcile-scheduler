# Publication checklist

Use this before changing the repository visibility to public. The audit behind
this page covered every tracked file, the full git history, and the object
database.

## Privacy

- [ ] Decide on the author line in `paper/main.tex`. It is the only real-name
      occurrence and it is intentionally allowed by `AGENTS.md`. The current
      HEAD uses `shallowdream`; the old string still exists in history. Before
      public, either keep attribution or run the history rewrite:

      ```bash
      OLD_AUTHOR='the old author string' bash hack/rewrite-author-history.sh --yes
      ```

      The script requires a clean tree, creates a bundle outside the repository,
      rewrites every commit and tag, and then prints the force-push steps.
      Recreate the release tags and notes afterwards. Freeze merges during the
      rewrite: every commit SHA, tag, and pull-request commit link changes. If
      preserving the current pull-request history matters more than removing the
      old string, create a fresh public repository from a clean snapshot
      instead.
- [ ] Accept or rewrite the commit author alias `shallowdream` in 14 commit
      headers. It uses the GitHub noreply address and exposes no personal email.
- [ ] Decide whether to keep the hardware detail `RTX 4060 Laptop GPU` and
      `WDDM/WSL2` in `experiments/real-gap-anchor/README.md`. It is needed to
      interpret the anchor and contains no host, user, or path.
- [ ] Re-run `bash hack/verify-sensitive.sh` and the privacy search. Confirm no
      `.env`, kubeconfig, key material, internal IP, institution name, private
      URL, phone number, or student ID.
- [ ] Confirm `CITATION.cff`, `NOTICE`, and `LICENSE` attribution.

The audit found no Chinese real name, no personal email, no institution name,
no internal host or RFC1918 address, no credential format, and no absolute local
path in the tracked files or git objects.

## Repository settings

- [ ] Make the repository public or upgrade to GitHub Pro/Team.
- [ ] Apply the ruleset: `bash hack/apply-rulesets.sh`.
- [ ] Confirm the live rule set with `gh api repos/:owner/:repo/rulesets`.
- [ ] Enable secret scanning and push protection.
- [ ] Enable Dependabot alerts and security updates.
- [ ] Confirm CodeQL, dependency review, and OpenSSF Scorecard run on public.
- [ ] Add a tag ruleset for `refs/tags/v*` if release tags need the same
      deletion and force-update protection.

## CI and release

- [ ] `make verify`, `make demo`, `helm template`, and `kubectl kustomize`.
- [ ] Public-only workflows are green at least once.
- [ ] `hack/verify-ruleset.sh` reports the two required contexts.
- [ ] The latest release has the checksums signature, the source SBOM, and the
      image signature bundle attached.
- [ ] The release notes state the research boundary.

## Documentation

- [ ] README scorecard and evidence lines match `make demo`.
- [ ] `make docs-check`.
- [ ] MkDocs builds with the public navigation.
- [ ] The three Grafana dashboards import and render.
- [ ] `docs/operations/branch-protection.md` matches the live rule set.

## After the switch

- [ ] Run the public-only workflows once and check the SARIF upload.
- [ ] Verify the ruleset blocks a direct push in a throwaway branch test.
- [ ] Record the visibility change in the release notes or a governance issue.

## Post-public record

- 2026-12-12: repository made public.
- 2026-12-12: ruleset `main` applied: pull request required, `build and test` and `repository guards` required, force push and deletion blocked.
- 2026-12-12: secret scanning and push protection enabled; Dependabot security updates enabled.
- Public-only workflows: CodeQL and dependency review run on the first public pull request; Scorecard runs on the next push to `main`.
