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
# grep runs once per batch instead of once per file. A process per file costs
# about a hundred milliseconds on Windows hosts and turns this scan into
# minutes. Batches are bounded in count and length to stay within platform
# command-line limits.
batch=()
batch_length=0

scan_batch() {
  local match output status
  # -I skips binary files; an empty file produces no matches. -H keeps the
  # file:line: prefix even when a batch holds a single file.
  if output="$(grep -IHnE -- "$pattern" "${batch[@]}" 2>/dev/null)"; then
    status=0
  else
    status=$?
  fi
  # Exit 1 means no match; anything above it means grep itself failed and the
  # batch was not scanned.
  if (( status > 1 )); then
    echo "naming guard: grep exited with status $status" >&2
    exit 2
  fi
  if [[ -n "$output" ]]; then
    while IFS= read -r match; do
      printf '%s\n' "$match"
      hits=$((hits + 1))
    done <<< "$output"
  fi
  batch=()
  batch_length=0
}

# self_test runs a copy of this script against a temporary repository that
# holds a clean file, a violating file, and a go.sum that must be skipped.
self_test() {
  local tmp script output status legacy_prefix
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' RETURN
  mkdir -p "$tmp/hack"
  cp "${BASH_SOURCE[0]}" "$tmp/hack/"
  script="$tmp/hack/${BASH_SOURCE[0]##*/}"
  git -C "$tmp" init -q
  printf 'plain text\n' > "$tmp/clean.txt"
  git -C "$tmp" -c core.autocrlf=false add -f -A

  output="$(bash "$script" 2>&1)" && status=0 || status=$?
  if (( status != 0 )) || [[ "$output" != *"naming guard: clean" ]]; then
    echo "naming guard: self-test failed: clean repository was rejected" >&2
    return 1
  fi

  # The token is assembled from fragments so this file never contains it.
  legacy_prefix="$(printf 'IN%s' 'V-')"
  printf 'marker %s0001\n' "$legacy_prefix" > "$tmp/violation.txt"
  printf 'skip %s0002\n' "$legacy_prefix" > "$tmp/go.sum"
  git -C "$tmp" -c core.autocrlf=false add -f -A
  output="$(bash "$script" 2>&1)" && status=0 || status=$?
  if (( status != 1 )) || [[ "$output" != *"violation.txt:1:"* ]] ||
    [[ "$output" == *go.sum* ]] || [[ "$output" != *"1 legacy identifier(s) found"* ]]; then
    echo "naming guard: self-test failed: violation was not reported alone" >&2
    return 1
  fi

  # A grep that fails must stop the guard instead of skipping the batch.
  output="$(grep() { return 2; }; export -f grep; bash "$script" 2>&1)" && status=0 || status=$?
  if (( status != 2 )) || [[ "$output" != *"grep exited with status 2"* ]]; then
    echo "naming guard: self-test failed: grep failure was not surfaced" >&2
    return 1
  fi
  echo "naming guard: self-test passed"
}

case "${1:-}" in
  '')
    ;;
  --self-test)
    self_test
    exit
    ;;
  *)
    echo "usage: ${0##*/} [--self-test]" >&2
    exit 2
    ;;
esac

while IFS= read -r -d '' file; do
  # go.sum lines are content hashes, not identifiers; their base64 noise
  # triggers the fragments without carrying any legacy name.
  case "$file" in
    go.sum|*/go.sum) continue ;;
  esac
  batch+=("$file")
  batch_length=$((batch_length + ${#file} + 4))
  if (( ${#batch[@]} >= 200 || batch_length >= 8000 )); then
    scan_batch
  fi
done < <(git ls-files -z --cached --others --exclude-standard)
if (( ${#batch[@]} > 0 )); then
  scan_batch
fi

if (( hits > 0 )); then
  echo "naming guard: $hits legacy identifier(s) found" >&2
  exit 1
fi

echo "naming guard: clean"
