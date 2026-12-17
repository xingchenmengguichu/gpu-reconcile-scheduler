#!/usr/bin/env bash
# Verify release preconditions and run the full local gate.
#
# Release mode requires --tag v<VERSION> (or RELEASE_TAG), checks that the tag
# is annotated, matches internal/version/version.go and HEAD, and is reachable
# from origin/main with origin/dev merged into the release commit. It then runs
# `make verify-all` (the full local verification/gates).
#
# Dry-run mode checks the tag-name and version-file consistency without
# requiring the tag object or remote refs; release-dry-run.yml uses it on pull
# requests and manual dispatch. `--skip-gates` is for script tests.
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
      sed -n '2,12p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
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
  echo "verify-release: dry-run: tag name $tag and internal/version match VERSION=$version (tag/remote checks skipped)"
else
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

  if (( ! skip_dev )); then
    if ! git rev-parse --verify --quiet refs/remotes/origin/dev >/dev/null; then
      if git remote get-url origin >/dev/null 2>&1; then
        git fetch --no-tags origin "+refs/heads/dev:refs/remotes/origin/dev" >/dev/null 2>&1 || true
      fi
    fi
    if git rev-parse --verify --quiet refs/remotes/origin/dev >/dev/null; then
      if ! git merge-base --is-ancestor refs/remotes/origin/dev "$tag_commit"; then
        fail "origin/dev is not merged into tag $tag; merge dev into main first (or pass --skip-dev for an explicitly approved hotfix release)"
      fi
    else
      echo "verify-release: notice: origin/dev is unavailable; dev-merge check skipped"
    fi
  fi
  echo "verify-release: tag $tag is annotated, matches VERSION=$version, and is reachable from origin/main"
fi

if (( skip_gates )); then
  echo "verify-release: local gates skipped (--skip-gates)"
  exit 0
fi

make_bin="${MAKE:-make}"
command -v "$make_bin" >/dev/null 2>&1 || fail "make is required to run the local gates"
"$make_bin" verify-all
echo "verify-release: full local verification passed"
