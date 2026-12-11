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

while IFS= read -r -d '' file; do
  directory="${file%/*}"
  if [[ "$directory" == "$file" ]]; then
    directory="."
  fi
  while IFS= read -r link; do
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
  done < <(grep -oE '\]\([^)]*\)' "$file" 2>/dev/null || true)
done < <(git ls-files -z --cached --others --exclude-standard -- '*.md' '*.markdown')

if (( missing > 0 )); then
  echo "link check: $missing broken relative link(s) out of $checked checked" >&2
  exit 1
fi

echo "link check: $checked relative link(s) verified"
