#!/usr/bin/env bash
# Check that the main ruleset is well formed and that every required status
# context exists as a job name in the CI workflow.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

rules=".github/rulesets/main.json"
ci=".github/workflows/ci.yml"

contexts="$(python -c '
import json
import sys

data = json.load(sys.stdin)
if data.get("target") != "branch":
    raise SystemExit("ruleset target must be branch")
rules = {rule.get("type") for rule in data.get("rules", [])}
required = {"deletion", "non_fast_forward", "pull_request", "required_status_checks"}
missing = required - rules
if missing:
    raise SystemExit("ruleset is missing: " + ", ".join(sorted(missing)))
for rule in data.get("rules", []):
    if rule.get("type") == "required_status_checks":
        for check in rule.get("parameters", {}).get("required_status_checks", []):
            print(check["context"])
' < "$rules")"

if [[ -z "$contexts" ]]; then
  echo "verify-ruleset: no required status checks found" >&2
  exit 1
fi

status=0
while IFS= read -r context; do
  context="${context%$'\r'}"
  if ! grep -Fxq "    name: $context" "$ci"; then
    echo "verify-ruleset: required context '$context' is not a job name in $ci" >&2
    status=1
  fi
done <<< "$contexts"

if (( status != 0 )); then
  exit "$status"
fi

echo "verify-ruleset: $(printf '%s\n' "$contexts" | wc -l | tr -d ' ') required check(s) match the CI job names"
