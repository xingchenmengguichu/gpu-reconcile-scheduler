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
# grep runs once per batch instead of once per file. A process per file costs
# about a hundred milliseconds on Windows hosts and turns this scan into
# minutes. Batches are bounded in count and length to stay within platform
# command-line limits.
batch=()
batch_length=0

# count_matches runs grep once over the batch with the given options and
# records only the file and line number. The multi-file output is
# file:line:text; the text after the second colon is never printed.
count_matches() {
  local label="$1"
  shift
  local match output status line_number
  # -H keeps the file: prefix even when a batch holds a single file.
  if output="$(grep -IHn "$@" "${batch[@]}" 2>/dev/null)"; then
    status=0
  else
    status=$?
  fi
  # Exit 1 means no match; anything above it means grep itself failed and the
  # batch was not scanned.
  if (( status > 1 )); then
    echo "sensitive guard: grep exited with status $status" >&2
    exit 2
  fi
  if [[ -n "$output" ]]; then
    while IFS= read -r match; do
      line_number="${match#*:}"
      line_number="${line_number%%:*}"
      printf '%s:%s: %s\n' "${match%%:*}" "$line_number" "$label"
      hits=$((hits + 1))
    done <<< "$output"
  fi
}

scan_batch() {
  count_matches 'credential-shaped string or private address' -E -- "$pattern"
  if (( ${#word_args[@]} > 0 )); then
    count_matches 'sensitive dictionary match' -Fi "${word_args[@]}"
  fi
  batch=()
  batch_length=0
}

# self_test runs a copy of this script against a temporary repository. The
# violating address and the dictionary word are assembled from fragments so
# neither this file nor its copy contains them, and the matching text must
# never appear in the output.
self_test() {
  local tmp words script output status private_address dictionary_word
  tmp="$(mktemp -d)"
  words="$(mktemp)"
  trap 'rm -rf "$tmp" "$words"' RETURN
  mkdir -p "$tmp/hack"
  cp "${BASH_SOURCE[0]}" "$tmp/hack/"
  script="$tmp/hack/${BASH_SOURCE[0]##*/}"
  git -C "$tmp" init -q
  printf 'plain text\n' > "$tmp/clean.txt"
  git -C "$tmp" -c core.autocrlf=false add -f -A

  output="$(bash "$script" 2>&1)" && status=0 || status=$?
  if (( status != 0 )) || [[ "$output" != *"sensitive guard: clean" ]]; then
    echo "sensitive guard: self-test failed: clean repository was rejected" >&2
    return 1
  fi

  private_address="$(printf '10%s' '.1.1.1')"
  dictionary_word="$(printf 'ze%s' 'bra')"
  printf 'address %s here\n' "$private_address" > "$tmp/violation.txt"
  printf '%s\n' "$dictionary_word" > "$words"
  printf 'a %s stripe\n' "$dictionary_word" > "$tmp/dictionary.txt"
  git -C "$tmp" -c core.autocrlf=false add -f -A
  output="$(SENSITIVE_WORDS_FILE="$words" bash "$script" 2>&1)" && status=0 || status=$?
  if (( status != 1 )) ||
    [[ "$output" != *"violation.txt:1: credential-shaped string or private address"* ]] ||
    [[ "$output" != *"dictionary.txt:1: sensitive dictionary match"* ]] ||
    [[ "$output" == *"$private_address"* ]] || [[ "$output" == *"$dictionary_word"* ]] ||
    [[ "$output" != *"2 hit(s) found"* ]]; then
    echo "sensitive guard: self-test failed: hits were not reported without the matching text" >&2
    return 1
  fi

  # A grep that fails must stop the guard instead of skipping the batch.
  output="$(grep() { return 2; }; export -f grep; bash "$script" 2>&1)" && status=0 || status=$?
  if (( status != 2 )) || [[ "$output" != *"grep exited with status 2"* ]]; then
    echo "sensitive guard: self-test failed: grep failure was not surfaced" >&2
    return 1
  fi
  echo "sensitive guard: self-test passed"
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
  echo "sensitive guard: $hits hit(s) found" >&2
  exit 1
fi

echo "sensitive guard: clean"
