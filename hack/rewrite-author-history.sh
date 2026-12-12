#!/usr/bin/env bash
# Rewrite the old author string across every commit, then print the force-push
# steps. This is destructive: it changes every commit hash and every tag.
#
#   OLD_AUTHOR='the old name' bash hack/rewrite-author-history.sh --yes
#
# Run this only before making the repository public. Keep the bundle it creates
# outside the repository.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

if [[ "${1:-}" != "--yes" ]]; then
  echo "rewrite-author-history: refusing without --yes" >&2
  exit 2
fi
if ! command -v git-filter-repo >/dev/null 2>&1; then
  echo "rewrite-author-history: git-filter-repo is not installed" >&2
  exit 2
fi
if [[ -n "$(git status --porcelain)" ]]; then
  echo "rewrite-author-history: working tree is not clean" >&2
  exit 2
fi
if [[ -z "${OLD_AUTHOR:-}" ]]; then
  echo "rewrite-author-history: set OLD_AUTHOR to the string to replace" >&2
  exit 2
fi

backup="../gpu-reconcile-scheduler-before-rewrite-$(date +%Y%m%d%H%M%S).bundle"
git bundle create "$backup" --all
echo "rewrite-author-history: backup written to $backup"

replace_file="$(mktemp)"
trap 'rm -f "$replace_file"' EXIT
printf '%s==>shallowdream\n' "$OLD_AUTHOR" > "$replace_file"

git filter-repo --replace-text "$replace_file" --force

cat <<'EOF'
rewrite-author-history: history rewritten.
Next:
  1. Re-add the remote if git-filter-repo removed it:
       git remote add origin git@github.com:OWNER/REPO.git
  2. Force-push the branches and tags:
       git push --force origin main dev
       git push --force --tags origin
  3. Re-check every release tag and release note.
  4. Run the privacy audit again before changing visibility.
EOF
