#!/usr/bin/env bash
# Verify that every external GitHub Actions `uses:` reference in the workflow
# files is pinned to a full 40-character lowercase commit SHA with an exact
# trailing `# vX.Y.Z` version comment. Local `./` references are ignored.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# trim_whitespace strips surrounding whitespace in the calling shell. A sed
# pipeline per entry costs about a quarter of a second on Windows hosts.
trim_whitespace() {
  local -n target="$1"
  local value="$2"
  target="${value#"${value%%[![:space:]]*}"}"
  target="${target%"${target##*[![:space:]]}"}"
}

check_workflow_dir() {
  local dir="$1"
  local status=0 checked=0 local_count=0
  local -a files=()
  shopt -s nullglob
  files=("$dir"/*.yml "$dir"/*.yaml)
  shopt -u nullglob
  if (( ${#files[@]} == 0 )); then
    echo "verify-action-pins: no workflow files found in $dir" >&2
    return 2
  fi

  local file entry lineno body ref comment action sha
  for file in "${files[@]}"; do
    while IFS= read -r entry; do
      lineno="${entry%%:*}"
      body="${entry#*:}"
      ref="${body#*uses:}"
      comment=""
      if [[ "$ref" == *"#"* ]]; then
        comment="${ref#*#}"
        ref="${ref%%#*}"
      fi
      trim_whitespace ref "$ref"
      if [[ -z "$ref" ]]; then
        continue
      fi
      if [[ "$ref" == ./* ]]; then
        local_count=$((local_count + 1))
        continue
      fi
      trim_whitespace comment "$comment"
      if [[ "$ref" != *@* ]]; then
        echo "verify-action-pins: ${file}:${lineno}: $ref is not pinned to a 40-character lowercase commit SHA with a # vX.Y.Z version comment" >&2
        status=1
        continue
      fi
      action="${ref%@*}"
      sha="${ref##*@}"
      if [[ -z "$action" || "$action" == *[[:space:]]* || ! "$sha" =~ ^[0-9a-f]{40}$ ]]; then
        echo "verify-action-pins: ${file}:${lineno}: $ref is not pinned to a 40-character lowercase commit SHA" >&2
        status=1
        continue
      fi
      if [[ ! "$comment" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
        if [[ -z "$comment" ]]; then
          echo "verify-action-pins: ${file}:${lineno}: $ref is missing a trailing # vX.Y.Z version comment" >&2
        else
          echo "verify-action-pins: ${file}:${lineno}: $ref has invalid version comment '# $comment'; expected '# vX.Y.Z'" >&2
        fi
        status=1
        continue
      fi
      checked=$((checked + 1))
    done < <(grep -nE '^[[:space:]]*(-[[:space:]]+)?uses:' "$file" || true)
  done

  if (( status != 0 )); then
    return "$status"
  fi
  echo "verify-action-pins: $checked external action reference(s) pinned and version-commented; $local_count local reference(s) ignored"
}

self_test() {
  local tmp
  tmp="$(mktemp -d)"
  mkdir -p "$tmp/workflows"

  cat >"$tmp/workflows/good.yml" <<'YAML'
jobs:
  test:
    steps:
      - uses: actions/checkout@0123456789abcdef0123456789abcdef01234567 # v4.0.0
      - uses: ./local-action
YAML
  if ! check_workflow_dir "$tmp/workflows" >/dev/null; then
    echo "verify-action-pins: self-test failed: pinned workflow was rejected" >&2
    rm -rf "$tmp"
    return 1
  fi

  cat >"$tmp/workflows/bad-tag.yml" <<'YAML'
jobs:
  test:
    steps:
      - uses: actions/checkout@v4 # v4.0.0
YAML
  if check_workflow_dir "$tmp/workflows" >/dev/null 2>&1; then
    echo "verify-action-pins: self-test failed: tag-pinned action was accepted" >&2
    rm -rf "$tmp"
    return 1
  fi
  rm -f "$tmp/workflows/bad-tag.yml"

  cat >"$tmp/workflows/bad-short.yml" <<'YAML'
jobs:
  test:
    steps:
      - uses: actions/checkout@0123456789abcdef0123456789abcdef0123456 # v4.0.0
YAML
  if check_workflow_dir "$tmp/workflows" >/dev/null 2>&1; then
    echo "verify-action-pins: self-test failed: short SHA was accepted" >&2
    rm -rf "$tmp"
    return 1
  fi
  rm -f "$tmp/workflows/bad-short.yml"

  cat >"$tmp/workflows/bad-upper.yml" <<'YAML'
jobs:
  test:
    steps:
      - uses: actions/checkout@0123456789ABCDEF0123456789ABCDEF01234567 # v4.0.0
YAML
  if check_workflow_dir "$tmp/workflows" >/dev/null 2>&1; then
    echo "verify-action-pins: self-test failed: uppercase SHA was accepted" >&2
    rm -rf "$tmp"
    return 1
  fi
  rm -f "$tmp/workflows/bad-upper.yml"

  cat >"$tmp/workflows/bad-no-comment.yml" <<'YAML'
jobs:
  test:
    steps:
      - uses: actions/checkout@0123456789abcdef0123456789abcdef01234567
YAML
  if check_workflow_dir "$tmp/workflows" >/dev/null 2>&1; then
    echo "verify-action-pins: self-test failed: missing version comment was accepted" >&2
    rm -rf "$tmp"
    return 1
  fi
  rm -f "$tmp/workflows/bad-no-comment.yml"

  cat >"$tmp/workflows/bad-comment.yml" <<'YAML'
jobs:
  test:
    steps:
      - uses: actions/checkout@0123456789abcdef0123456789abcdef01234567 # main
YAML
  if check_workflow_dir "$tmp/workflows" >/dev/null 2>&1; then
    echo "verify-action-pins: self-test failed: malformed version comment was accepted" >&2
    rm -rf "$tmp"
    return 1
  fi
  rm -f "$tmp/workflows/bad-comment.yml"

  cat >"$tmp/workflows/bad-short-comment.yml" <<'YAML'
jobs:
  test:
    steps:
      - uses: actions/checkout@0123456789abcdef0123456789abcdef01234567 # v4
YAML
  if check_workflow_dir "$tmp/workflows" >/dev/null 2>&1; then
    echo "verify-action-pins: self-test failed: shortened version comment was accepted" >&2
    rm -rf "$tmp"
    return 1
  fi
  rm -f "$tmp/workflows/bad-short-comment.yml"

  cat >"$tmp/workflows/bad-comment-suffix.yml" <<'YAML'
jobs:
  test:
    steps:
      - uses: actions/checkout@0123456789abcdef0123456789abcdef01234567 # v4.0.0 extra
YAML
  if check_workflow_dir "$tmp/workflows" >/dev/null 2>&1; then
    echo "verify-action-pins: self-test failed: version comment with trailing text was accepted" >&2
    rm -rf "$tmp"
    return 1
  fi

  rm -rf "$tmp"
  echo "verify-action-pins: self-test passed"
}

case "${1:-}" in
  "")
    check_workflow_dir "$root/.github/workflows"
    ;;
  --self-test)
    self_test
    ;;
  *)
    echo "usage: ${0##*/} [--self-test]" >&2
    exit 2
    ;;
esac
