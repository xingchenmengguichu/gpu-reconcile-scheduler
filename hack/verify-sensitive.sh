#!/usr/bin/env bash
# Reject credential-shaped strings and private network addresses.
#
# The scan prints file and line numbers only. It never echoes the matching
# line, so a real secret or a sensitive word is not copied into CI logs.
# A local sensitive word list can be supplied through SENSITIVE_WORDS_FILE;
# its contents are loaded by this script and never printed.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  echo "sensitive guard: not a git worktree" >&2
  exit 2
fi

# Build the patterns from fragments so that the guard does not match itself.
aws_prefix="$(printf 'AK%s' 'IA')"
github_prefix="$(printf 'gh%s' 'p_')"
github_fine_prefix="$(printf 'github_%s' 'pat_')"
slack_prefix="$(printf 'xo%s' 'x[baprs]-')"
google_prefix="$(printf 'AI%s' 'za')"
begin_marker='-----BEGIN '
key_marker='PRIVATE KEY-----'
credential_assignment="(api[_-]?key|secret|token|password)[[:space:]]*[:=][[:space:]]*[\"'][A-Za-z0-9/+_-]{16,}[\"']"

patterns=(
  "${begin_marker}[A-Z ]*${key_marker}"
  "${aws_prefix}[0-9A-Z]{16}"
  "${github_prefix}[A-Za-z0-9]{36}"
  "${github_fine_prefix}[A-Za-z0-9_]{22,}"
  "${slack_prefix}[A-Za-z0-9-]{10,}"
  "${google_prefix}[0-9A-Za-z_-]{35}"
  "${credential_assignment}"
  '\b10\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\b'
  '\b192\.168\.[0-9]{1,3}\.[0-9]{1,3}\b'
  '\b172\.(1[6-9]|2[0-9]|3[01])\.[0-9]{1,3}\.[0-9]{1,3}\b'
)

pattern="$(IFS='|'; printf '%s' "${patterns[*]}")"

words=()
words_file="${SENSITIVE_WORDS_FILE:-}"
if [[ -n "$words_file" ]]; then
  if [[ ! -f "$words_file" ]]; then
    echo "sensitive guard: SENSITIVE_WORDS_FILE does not exist" >&2
    exit 2
  fi
  while IFS= read -r word || [[ -n "$word" ]]; do
    word="${word%$'\r'}"
    case "$word" in
      ''|'#'*) continue ;;
    esac
    words+=("$word")
  done < "$words_file"
fi

word_args=()
for word in "${words[@]}"; do
  word_args+=(-e "$word")
done

hits=0
while IFS= read -r -d '' file; do
  # -I skips binary files.
  while IFS= read -r match; do
    line_number="${match%%:*}"
    printf '%s:%s: credential-shaped string or private address\n' "$file" "$line_number"
    hits=$((hits + 1))
  done < <(grep -InE -- "$pattern" "$file" 2>/dev/null || true)
  if (( ${#word_args[@]} > 0 )); then
    while IFS= read -r match; do
      line_number="${match%%:*}"
      printf '%s:%s: sensitive dictionary match\n' "$file" "$line_number"
      hits=$((hits + 1))
    done < <(grep -InFi "${word_args[@]}" "$file" 2>/dev/null || true)
  fi
done < <(git ls-files -z --cached --others --exclude-standard)

if (( hits > 0 )); then
  echo "sensitive guard: $hits hit(s) found" >&2
  exit 1
fi

echo "sensitive guard: clean"
