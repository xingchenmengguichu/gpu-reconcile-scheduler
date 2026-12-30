#!/usr/bin/env bash
# Verify release preconditions and run the full local gate.
#
# Full release mode (--tag v<VERSION> or RELEASE_TAG) checks that VERSION
# matches internal/version/version.go and the tag name, the tag exists and is
# annotated, the checked-out commit matches the tag commit, the tag commit is
# reachable from origin/main, and origin/dev is merged into the tag commit.
# Missing or unmerged origin/dev fails closed unless --skip-dev is supplied for
# an explicitly approved hotfix release. It then runs `make verify-all`.
#
# Dry-run mode (--dry-run) checks only the tag name and version-file
# consistency. It does not inspect the tag object, HEAD, or remote refs; it is
# used by release-dry-run on pull requests and must not gate a publication.
#
# --skip-gates skips only the local `make verify-all` invocation. It is for
# release helper script tests and for workflow preflight after a green gate;
# tag, commit, origin/main, and origin/dev checks always run. --skip-dev skips
# only the origin/dev merge check for an explicitly approved hotfix release.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

fail() {
  echo "verify-release: $1" >&2
  exit 1
}

tag="${RELEASE_TAG:-}"
dry_run=0
skip_gates=0
skip_dev=0

while (( $# > 0 )); do
  case "$1" in
    --tag)
      (( $# >= 2 )) || { echo "verify-release: --tag requires a value" >&2; exit 2; }
      tag="$2"
      shift 2
      ;;
    --tag=*)
      tag="${1#*=}"
      shift
      ;;
    --dry-run)
      dry_run=1
      shift
      ;;
    --skip-gates)
      skip_gates=1
      shift
      ;;
    --skip-dev)
      skip_dev=1
      shift
      ;;
    -h|--help)
      sed -n '2,19p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "verify-release: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

[[ -f VERSION ]] || fail "VERSION is missing"
[[ -f internal/version/version.go ]] || fail "internal/version/version.go is missing"
version="$(tr -d '[:space:]' < VERSION)"
[[ -n "$version" ]] || fail "VERSION is empty"
expected_tag="v${version}"

if (( dry_run )); then
  tag="${tag:-$expected_tag}"
fi
if [[ -z "$tag" ]]; then
  fail "release tag is required: --tag v${version}"
fi
if [[ "$tag" != "$expected_tag" ]]; then
  fail "tag '$tag' does not match v<VERSION> ('$expected_tag')"
fi

version_const="$(sed -n 's/^const Version = "\(.*\)"$/\1/p' internal/version/version.go | head -n 1)"
if [[ "$version_const" != "$version" ]]; then
  fail "internal/version/version.go Version='$version_const' does not match VERSION='$version'"
fi

if (( dry_run )); then
  if (( skip_dev )); then
    fail "--skip-dev is only valid with full tag/ref verification, not --dry-run"
  fi
  echo "verify-release: dry-run: tag name $tag and internal/version match VERSION=$version (tag object, HEAD, origin/main, origin/dev, and gates not checked)"
  exit 0
fi

tag_ref="refs/tags/${tag}"
git rev-parse --verify --quiet "$tag_ref" >/dev/null || fail "tag $tag does not exist"
tag_type="$(git cat-file -t "$tag_ref")"
if [[ "$tag_type" != "tag" ]]; then
  fail "tag $tag must be annotated (create it with: git tag -a \"$tag\" -m \"Release $tag\")"
fi
tag_commit="$(git rev-list -n 1 "$tag_ref")"
head_commit="$(git rev-parse HEAD)"
if [[ "$head_commit" != "$tag_commit" ]]; then
  fail "checked-out commit $head_commit does not match tag $tag ($tag_commit)"
fi

if ! git rev-parse --verify --quiet refs/remotes/origin/main >/dev/null; then
  if git remote get-url origin >/dev/null 2>&1; then
    git fetch --no-tags origin "+refs/heads/main:refs/remotes/origin/main" >/dev/null 2>&1 || true
  fi
fi
git rev-parse --verify --quiet refs/remotes/origin/main >/dev/null ||
  fail "origin/main ref is unavailable; fetch full history before verifying a release"
if ! git merge-base --is-ancestor "$tag_commit" refs/remotes/origin/main; then
  fail "tag $tag ($tag_commit) is not reachable from origin/main"
fi

if (( skip_dev )); then
  echo "verify-release: notice: origin/dev merge check skipped (--skip-dev) for an explicitly approved hotfix release"
else
  if ! git rev-parse --verify --quiet refs/remotes/origin/dev >/dev/null; then
    if git remote get-url origin >/dev/null 2>&1; then
      git fetch --no-tags origin "+refs/heads/dev:refs/remotes/origin/dev" >/dev/null 2>&1 || true
    fi
  fi
  git rev-parse --verify --quiet refs/remotes/origin/dev >/dev/null ||
    fail "origin/dev ref is unavailable; fetch dev or pass --skip-dev for an explicitly approved hotfix release"
  if ! git merge-base --is-ancestor refs/remotes/origin/dev "$tag_commit"; then
    fail "origin/dev is not merged into tag $tag; merge dev into main first (or pass --skip-dev for an explicitly approved hotfix release)"
  fi
fi

if (( skip_dev )); then
  echo "verify-release: tag $tag is annotated, matches VERSION=$version, and is reachable from origin/main; origin/dev check skipped (--skip-dev)"
else
  echo "verify-release: tag $tag is annotated, matches VERSION=$version, and is reachable from origin/main with origin/dev merged"
fi
if (( skip_gates )); then
  echo "verify-release: local gates skipped (--skip-gates); tag, commit, origin/main, and origin/dev checks passed"
  exit 0
fi

make_bin="${MAKE:-make}"
command -v "$make_bin" >/dev/null 2>&1 || fail "make is required to run the local gates"
"$make_bin" verify-all
echo "verify-release: full local verification passed"
