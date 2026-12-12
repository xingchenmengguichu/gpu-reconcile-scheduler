#!/usr/bin/env bash
# Apply the main-branch ruleset. GitHub rulesets are unavailable on a private
# repository on the free plan; the script reports that case and exits non-zero.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

repo="${REPO:-$(gh repo view --json nameWithOwner --jq .nameWithOwner)}"
name="main"

if ! gh api "repos/$repo/rulesets" >/dev/null 2>&1; then
  echo "apply-rulesets: rulesets are not available for $repo" >&2
  echo "apply-rulesets: make the repository public or upgrade to GitHub Pro, then rerun" >&2
  exit 2
fi

if gh api "repos/$repo/rulesets" --jq '.[].name' | grep -qx "$name"; then
  echo "apply-rulesets: ruleset '$name' already exists; update it in the repository settings"
  exit 0
fi

gh api -X POST "repos/$repo/rulesets" --input .github/rulesets/main.json >/dev/null
echo "apply-rulesets: created ruleset '$name' for $repo"
