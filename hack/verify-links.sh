#!/usr/bin/env bash
# Check relative Markdown links. External links, mail links, and anchors are
# skipped; every local target must exist on disk.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  echo "link check: not a git worktree" >&2
  exit 2
fi

missing=0
checked=0

# grep runs once per batch instead of once per file. A process per file costs
# about a hundred milliseconds on Windows hosts and turns this scan into
# minutes. Batches are bounded in count and length to stay within platform
# command-line limits.
batch=()
batch_length=0

scan_batch() {
  local entry file link target output status directory
  # -H keeps the file: prefix even when a batch holds a single file. The first
  # colon separates the path from the match because no Markdown path here
  # contains a colon.
  if output="$(grep -HoE '\]\([^)]*\)' "${batch[@]}" 2>/dev/null)"; then
    status=0
  else
    status=$?
  fi
  # Exit 1 means no match; anything above it means grep itself failed and the
  # batch was not scanned.
  if (( status > 1 )); then
    echo "link check: grep exited with status $status" >&2
    exit 2
  fi
  if [[ -n "$output" ]]; then
    while IFS= read -r entry; do
      file="${entry%%:*}"
      link="${entry#*:}"
      directory="${file%/*}"
      if [[ "$directory" == "$file" ]]; then
        directory="."
      fi
      # Strip the leading "](" and the trailing ")".
      target="${link:2:${#link}-3}"
      # Drop an optional Markdown title: ](path "title").
      target="${target%% *}"
      # Unwrap ](<path>).
      target="${target#<}"
      target="${target%>}"
      case "$target" in
        ''|'#'*|'http://'*|'https://'*|'mailto:'*|'tel:'*|'ftp://'*|'/'*|'data:'*)
          continue
          ;;
      esac
      case "$target" in
        *'{{'*|*'$'*|*'{'*|*'}'*)
          continue
          ;;
      esac
      # Strip anchors and query strings.
      target="${target%%#*}"
      target="${target%%\?*}"
      if [[ -z "$target" ]]; then
        continue
      fi
      target="${target//%20/ }"
      checked=$((checked + 1))
      if [[ ! -e "$directory/$target" ]]; then
        printf 'missing link: %s -> %s\n' "$file" "$target" >&2
        missing=$((missing + 1))
      fi
    done <<< "$output"
  fi
  batch=()
  batch_length=0
}

# self_test runs a copy of this script against a temporary repository that
# holds one resolvable link and then one broken link.
self_test() {
  local tmp script output status
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' RETURN
  mkdir -p "$tmp/hack" "$tmp/docs"
  cp "${BASH_SOURCE[0]}" "$tmp/hack/"
  script="$tmp/hack/${BASH_SOURCE[0]##*/}"
  git -C "$tmp" init -q
  printf '[ok](docs/target.md)\n' > "$tmp/clean.md"
  printf '# target\n' > "$tmp/docs/target.md"
  git -C "$tmp" -c core.autocrlf=false add -f -A

  output="$(bash "$script" 2>&1)" && status=0 || status=$?
  if (( status != 0 )) || [[ "$output" != *"link check: 1 relative link(s) verified" ]]; then
    echo "link check: self-test failed: resolvable link was rejected" >&2
    return 1
  fi

  printf '[broken](missing-target.md)\n' > "$tmp/violation.md"
  git -C "$tmp" -c core.autocrlf=false add -f -A
  output="$(bash "$script" 2>&1)" && status=0 || status=$?
  if (( status != 1 )) ||
    [[ "$output" != *"missing link: violation.md -> missing-target.md"* ]] ||
    [[ "$output" != *"1 broken relative link(s) out of 2 checked"* ]]; then
    echo "link check: self-test failed: broken link was not reported" >&2
    return 1
  fi

  # A grep that fails must stop the check instead of skipping the batch.
  output="$(grep() { return 2; }; export -f grep; bash "$script" 2>&1)" && status=0 || status=$?
  if (( status != 2 )) || [[ "$output" != *"grep exited with status 2"* ]]; then
    echo "link check: self-test failed: grep failure was not surfaced" >&2
    return 1
  fi
  echo "link check: self-test passed"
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
done < <(git ls-files -z --cached --others --exclude-standard -- '*.md' '*.markdown')
if (( ${#batch[@]} > 0 )); then
  scan_batch
fi

if (( missing > 0 )); then
  echo "link check: $missing broken relative link(s) out of $checked checked" >&2
  exit 1
fi

echo "link check: $checked relative link(s) verified"
