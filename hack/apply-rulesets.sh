#!/usr/bin/env bash
# Apply or update the main-branch ruleset. GitHub rulesets are unavailable on
# a private repository on the free plan; the script reports that case and
# exits non-zero.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

repo="${REPO:-$(gh repo view --json nameWithOwner --jq .nameWithOwner)}"
file=".github/rulesets/main.json"

if ! response="$(gh api "repos/$repo/rulesets" 2>&1)"; then
  if grep -q "Upgrade to GitHub Pro" <<< "$response"; then
    echo "apply-rulesets: rulesets are not available for $repo" >&2
    echo "apply-rulesets: make the repository public or upgrade to GitHub Pro, then rerun" >&2
    exit 2
  fi
  echo "apply-rulesets: could not list rulesets for $repo" >&2
  echo "$response" >&2
  exit 1
fi

existing="$(gh api --paginate "repos/$repo/rulesets" \
  --jq '.[] | select(.name == "main" and .target == "branch") | .id' | head -1)"

if [[ -n "$existing" ]]; then
  echo "apply-rulesets: updating existing ruleset $existing"
  gh api -X PUT "repos/$repo/rulesets/$existing" --input "$file" >/dev/null
  echo "apply-rulesets: updated ruleset 'main' for $repo"
  exit 0
fi

gh api -X POST "repos/$repo/rulesets" --input "$file" >/dev/null
echo "apply-rulesets: created ruleset 'main' for $repo"
