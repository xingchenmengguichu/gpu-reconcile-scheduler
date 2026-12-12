#!/usr/bin/env bash
# Check that every non-merge commit in BASE..HEAD carries a DCO sign-off.
#
# CI sets BASE and HEAD to the pull request base and head SHAs. Locally:
#   BASE=origin/dev HEAD=HEAD bash hack/verify-dco.sh
# With no BASE, the script tries origin/main, origin/dev, main, then dev.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  echo "dco: not a git worktree" >&2
  exit 2
fi

base="${BASE:-}"
head="${HEAD:-HEAD}"

if [[ -z "$base" ]]; then
  for candidate in origin/main origin/dev main dev; do
    if ! git rev-parse --verify --quiet "$candidate" >/dev/null; then
      continue
    fi
    base="$(git merge-base "$candidate" "$head" 2>/dev/null || true)"
    if [[ -n "$base" ]]; then
      break
    fi
  done
fi

if [[ -z "$base" ]]; then
  echo "dco: BASE is not set and no base ref was found" >&2
  echo "dco: usage: BASE=<sha-or-ref> HEAD=<sha-or-ref> bash hack/verify-dco.sh" >&2
  exit 2
fi

for ref in "$base" "$head"; do
  if ! git cat-file -e "$ref^{commit}" 2>/dev/null; then
    echo "dco: '$ref' is not a commit in this worktree" >&2
    exit 2
  fi
done

if ! commits="$(git log --no-merges --format=%H "$base..$head")"; then
  echo "dco: could not read commits in $base..$head" >&2
  exit 2
fi

if [[ -z "$commits" ]]; then
  echo "dco: no non-merge commits in $base..$head"
  exit 0
fi

status=0
checked=0
while IFS= read -r sha; do
  [[ -z "$sha" ]] && continue
  checked=$((checked + 1))
  message="$(git log -1 --format=%B "$sha")"
  if ! grep -Eq '^Signed-off-by: .+ <[^<>]+>$' <<< "$message"; then
    subject="$(git log -1 --format=%s "$sha")"
    echo "dco: $sha is missing Signed-off-by: $subject" >&2
    status=1
  fi
done <<< "$commits"

if (( status != 0 )); then
  echo "dco: sign off with 'git commit -s' or amend the commits above" >&2
  exit "$status"
fi

echo "dco: $checked non-merge commit(s) carry a sign-off"
