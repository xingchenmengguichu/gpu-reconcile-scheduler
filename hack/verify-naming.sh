#!/usr/bin/env bash
# Reject identifiers that belong to earlier drafts.
#
# The forbidden tokens are assembled at runtime from fragments so that this
# script never contains a token it is supposed to reject.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  echo "naming guard: not a git worktree" >&2
  exit 2
fi

tokens=(
  "$(printf 'E%s' '0')"
  "$(printf 'IN%s' 'V-')"
  "$(printf 'M%s' '-')"
  "$(printf 'W%s' '-')"
  "$(printf 'GA%s' 'TE-')"
  "$(printf 'CA%s' 'N-')"
  # Legacy experiment IDs used a numeric suffix; plain HTTP header names such
  # as X-Operator or X-Content-Type-Options are not legacy identifiers.
  "$(printf 'X%s[0-9]' '-')"
  "$(printf '0/%s' '146')"
  # Internal planning lane and phase labels are not part of the public record.
  "$(printf '%s[1-9][a-z]?' 'W')"
  "$(printf '%s[ -][0-9]' 'Batch')"
  "$(printf 'P0 %s' 'batch')"
)

# Round codes are two digits after a capital R; use a regex because the
# literal form would be a token the guard is supposed to reject.
round_pattern="$(printf '%s[0-9][0-9]' 'R')"

pattern="$(IFS='|'; printf '%s|%s' "${tokens[*]}" "$round_pattern")"

hits=0
while IFS= read -r -d '' file; do
  # go.sum lines are content hashes, not identifiers; their base64 noise
  # triggers the fragments without carrying any legacy name.
  case "$file" in
    go.sum|*/go.sum) continue ;;
  esac
  # -I skips binary files; an empty file produces no matches.
  while IFS= read -r match; do
    printf '%s\n' "$file: $match"
    hits=$((hits + 1))
  done < <(grep -IEn -- "$pattern" "$file" 2>/dev/null || true)
done < <(git ls-files -z --cached --others --exclude-standard)

if (( hits > 0 )); then
  echo "naming guard: $hits legacy identifier(s) found" >&2
  exit 1
fi

echo "naming guard: clean"
