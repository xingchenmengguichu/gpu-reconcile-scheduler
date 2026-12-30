# Publication checklist

> **Historical record (2026-12-28):** the repository is already public. This
> checklist retains the earlier publication audit and switch record as history;
> current scope is in [Project scope](../scope.md). Current release policy
> (ADR 0030): GitHub release packaging, signing, and publication are active
> owner-gated engineering work; registry publication is a separate owner-gated
> workflow. No release artifact, tag, or registry digest is claimed before the
> owner-gated workflow runs and verifies it. Structural OpenSSF Scorecard limits
> are recorded as limits, not gamed.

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
- [ ] Apply the rulesets: `bash hack/apply-rulesets.sh`.
- [ ] Confirm the live rule set with `gh api repos/:owner/:repo/rulesets`.
- [ ] Enable secret scanning and push protection.
- [ ] Enable Dependabot alerts and security updates.
- [ ] Confirm CodeQL, dependency review, and OpenSSF Scorecard run on public.
- [ ] Confirm the tag ruleset protects `refs/tags/v*` against deletion and a
      forced move.

## CI and release

- [ ] `make verify`, `make demo`, `helm template`, and `kubectl kustomize`.
- [ ] `bash test/release/run.sh` and `bash hack/verify-release.sh --dry-run` pass.
- [ ] Public-only workflows are green at least once; the `release-dry-run`
      workflow is green for release inputs.
- [ ] `hack/verify-ruleset.sh` reports the required `ci gate`, `dependency review`, and `codeql gate` contexts for `main` and `dev`.
- [ ] The latest release has the checksums signature, the source SBOM, and the
      image signature bundle attached. GitHub release packaging, signing, and
      publication are active owner-gated work; registry publication is a
      separate owner-gated workflow.
- [ ] The release record under `docs/operations/releases/` records the tag,
      commit, workflow run IDs, asset verification, and image digests after
      publication; fields remain `pending actual publication` until then.
- [ ] The release notes state the research boundary.

## Documentation

- [ ] README scorecard and evidence lines match `make demo`.
- [ ] `make docs-check`.
- [ ] MkDocs builds with the public navigation.
- [ ] The four Grafana dashboards import and render.
- [ ] `docs/operations/branch-protection.md` matches the live rule set.

## After the switch

- [ ] Run the public-only workflows once and check the SARIF upload.
- [ ] Verify the ruleset blocks a direct push in a throwaway branch test.
- [ ] Record the visibility change in the release notes or a governance issue.

## Post-public record

- 2026-12-12: repository made public.
- 2026-12-12: ruleset `main` applied and updated to require the single `ci gate` context; `dev` and `tags` rulesets applied. Pull requests are required, force updates and deletions are blocked, and tag `v*` updates are blocked.
- 2026-12-17: G-11 closed; live `main` and `dev` rulesets updated to require `ci gate`, `dependency review`, and `codeql gate` with 0 approvals and no bypass actors (owner-approved; workflow/ruleset files and `hack/verify-ruleset.sh` merged via PR #208).
- 2026-12-12: secret scanning and push protection enabled; Dependabot security updates enabled.
- 2026-12-12: v0.0.4, v0.0.5, and v0.0.6 released; the v0.0.6 assets include the multi-arch and single-platform amd64 image archives, source and per-image SBOMs, cosign bundles, and the Helm chart archive.
- 2026-12-17: v0.0.7 released from main commit `658851c` with annotated tag `v0.0.7`; release workflow run 50057284912 builds and signs the binaries, Helm chart, multi-arch and single-platform amd64 OCI image archives, source and per-image SBOMs, release manifest, complete checksums, and sigstore bundles. No image is pushed to a registry; G-11/G-33/G-97 are closed and G-26 remains in progress.
- 2026-12-30: v0.0.8 released from main commit `f6a6d57` with annotated tag `v0.0.8` (release workflow run `52701988779`) and signed/provenance-attested assets; the separate owner-gated `publish-images` run `52720575620` promoted and verified all five matrix digests at `ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler`. The release record is [releases/v0.0.8.md](releases/v0.0.8.md).
- Public-only workflows: CodeQL and dependency review run on public pushes and pull requests; Scorecard runs on branch-protection rule changes, the weekly schedule, pushes to `main`, and manual dispatch, not pull requests; its structural limits (repository age, missing external reviewers, absent external contributors) are recorded rather than gamed; the first public pull requests were green under the rulesets.
