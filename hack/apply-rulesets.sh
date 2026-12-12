#!/usr/bin/env bash
# Apply or update every ruleset in .github/rulesets. The script uses the
# GitHub CLI and an admin token from the local gh session; it never prints a
# token or an API response body.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

if ! command -v gh >/dev/null 2>&1; then
  echo "apply-rulesets: gh CLI is required" >&2
  exit 2
fi

if [[ -n "${PYTHON:-}" ]]; then
  py="$PYTHON"
elif python3 -c 'import sys' >/dev/null 2>&1; then
  py=python3
elif python -c 'import sys' >/dev/null 2>&1; then
  py=python
else
  echo "apply-rulesets: python3 or python is required" >&2
  exit 2
fi

repo="${REPO:-$(gh repo view --json nameWithOwner --jq .nameWithOwner)}"
repo="${repo%$'\r'}"

shopt -s nullglob
files=(.github/rulesets/*.json)
if (( ${#files[@]} == 0 )); then
  echo "apply-rulesets: no ruleset files found in .github/rulesets" >&2
  exit 2
fi

response="$(mktemp)"
trap 'rm -f "$response"' EXIT

if ! gh api "repos/$repo/rulesets" >"$response" 2>&1; then
  if grep -q "Upgrade to GitHub Pro" "$response"; then
    echo "apply-rulesets: rulesets are not available for $repo" >&2
    echo "apply-rulesets: make the repository public or upgrade to GitHub Pro, then rerun" >&2
    exit 2
  fi
  echo "apply-rulesets: could not list rulesets for $repo" >&2
  exit 1
fi

for file in "${files[@]}"; do
  read -r name target < <("$py" -c '
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
print(data["name"], data["target"])
' "$file")
  name="${name%$'\r'}"
  target="${target%$'\r'}"

  existing="$(gh api --paginate "repos/$repo/rulesets" \
    --jq ".[] | select(.name == \"$name\" and .target == \"$target\") | .id" | sed -n '1p')"

  if [[ -n "$existing" ]]; then
    echo "apply-rulesets: updating ruleset '$name' ($existing)"
    gh api -X PUT "repos/$repo/rulesets/$existing" --input "$file" >/dev/null
    echo "apply-rulesets: updated ruleset '$name' for $repo"
  else
    echo "apply-rulesets: creating ruleset '$name'"
    gh api -X POST "repos/$repo/rulesets" --input "$file" >/dev/null
    echo "apply-rulesets: created ruleset '$name' for $repo"
  fi
done
