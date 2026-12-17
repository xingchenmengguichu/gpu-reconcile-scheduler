#!/usr/bin/env bash
# Validate every ruleset file, check that main and dev require the approved
# status contexts, verify each context is a job name in its workflow, and check
# the expected rules for main, dev, and tags.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

if [[ -n "${PYTHON:-}" ]]; then
  py="$PYTHON"
elif python3 -c 'import sys' >/dev/null 2>&1; then
  py=python3
elif python -c 'import sys' >/dev/null 2>&1; then
  py=python
else
  echo "verify-ruleset: python3 or python is required" >&2
  exit 2
fi

shopt -s nullglob
files=(.github/rulesets/*.json)
if (( ${#files[@]} == 0 )); then
  echo "verify-ruleset: no ruleset files found in .github/rulesets" >&2
  exit 1
fi

status=0
for required in main dev tags; do
  if [[ ! -f ".github/rulesets/$required.json" ]]; then
    echo "verify-ruleset: .github/rulesets/$required.json is missing" >&2
    status=1
  fi
done
if (( status != 0 )); then
  exit "$status"
fi

contexts="$(mktemp)"
trap 'rm -f "$contexts"' EXIT

status=0
for file in "${files[@]}"; do
  if ! "$py" - "$file" >>"$contexts" <<'PY'
import json
import sys

path = sys.argv[1]
with open(path, encoding="utf-8") as handle:
    data = json.load(handle)

name = data.get("name")
target = data.get("target")
if not name:
    raise SystemExit(f"{path}: missing name")
if target not in ("branch", "tag"):
    raise SystemExit(f"{path}: target must be branch or tag")

rules = data.get("rules", [])
types = {rule.get("type") for rule in rules}

expected = {"deletion", "non_fast_forward"}
if target == "branch":
    expected |= {"pull_request", "required_status_checks"}
if name == "tags":
    if target != "tag":
        raise SystemExit(f"{path}: tags ruleset must target tag")
    expected = {"deletion", "update"}
    include = data.get("conditions", {}).get("ref_name", {}).get("include", [])
    if "refs/tags/v*" not in include:
        raise SystemExit(f"{path}: tags ruleset must include refs/tags/v*")
elif name in ("main", "dev"):
    if target != "branch":
        raise SystemExit(f"{path}: {name} ruleset must target branch")
    include = data.get("conditions", {}).get("ref_name", {}).get("include", [])
    if f"refs/heads/{name}" not in include:
        raise SystemExit(f"{path}: {name} ruleset must include refs/heads/{name}")
    expected = {"deletion", "non_fast_forward", "pull_request", "required_status_checks"}

missing = expected - types
if missing:
    raise SystemExit(f"{path}: missing rule(s): {', '.join(sorted(missing))}")

if target == "branch":
    found_contexts = []
    for rule in rules:
        if rule.get("type") != "required_status_checks":
            continue
        params = rule.get("parameters", {})
        if params.get("strict_required_status_checks_policy") is not True:
            raise SystemExit(f"{path}: strict_required_status_checks_policy must be true")
        for check in params.get("required_status_checks", []):
            context = check.get("context")
            if context:
                found_contexts.append(context)
    expected_contexts = ["ci gate", "dependency review", "codeql gate"]
    if name in ("main", "dev"):
        if len(found_contexts) != len(expected_contexts) or sorted(found_contexts) != sorted(expected_contexts):
            raise SystemExit(
                f"{path}: required status checks must be exactly: {', '.join(expected_contexts)}"
            )
    for context in found_contexts:
        print(context)

    for rule in rules:
        if rule.get("type") == "pull_request":
            params = rule.get("parameters", {})
            if params.get("required_approving_review_count") != 0:
                raise SystemExit(f"{path}: required_approving_review_count must be 0 while solo")
            if params.get("required_review_thread_resolution") is not True:
                raise SystemExit(f"{path}: required_review_thread_resolution must be true")
PY
  then
    echo "verify-ruleset: $file is invalid" >&2
    status=1
  fi
done

checked=0
while IFS= read -r context; do
  context="${context%$'\r'}"
  [[ -z "$context" ]] && continue
  checked=$((checked + 1))
  case "$context" in
    "ci gate") workflow=".github/workflows/ci.yml" ;;
    "dependency review") workflow=".github/workflows/dependency-review.yml" ;;
    "codeql gate") workflow=".github/workflows/codeql.yml" ;;
    *)
      echo "verify-ruleset: required context '$context' has no approved workflow mapping" >&2
      status=1
      continue
      ;;
  esac
  if ! grep -Fxq "    name: $context" "$workflow"; then
    echo "verify-ruleset: required context '$context' is not a job name in $workflow" >&2
    status=1
  fi
done <"$contexts"

if (( checked == 0 )); then
  echo "verify-ruleset: no required status checks found" >&2
  status=1
fi

if (( status != 0 )); then
  exit "$status"
fi

echo "verify-ruleset: $checked required check reference(s) match the CI job names"
