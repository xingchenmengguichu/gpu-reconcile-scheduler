#!/usr/bin/env bash
# Plan or perform registry promotion of the signed multi-platform OCI archives
# attached to a release. The archives are pushed unchanged with crane so the
# registry digest must match image-digests.tsv; nothing is rebuilt.
#
# Dry-run is the default and never invokes crane, logs in, or pushes. Publish
# requires --publish plus CONFIRM_REGISTRY_PUSH=1. When OUTPUT is set it must be
# registry.
#
# Usage: hack/promote-release-images.sh [--dist DIR] [--dry-run|--publish]
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

fail() {
  echo "promote-release-images: $1" >&2
  exit 1
}

dist_dir="dist"
publish=0
dry_run_argument=0

while (( $# > 0 )); do
  case "$1" in
    --dist)
      (( $# >= 2 )) || { echo "promote-release-images: --dist requires a value" >&2; exit 2; }
      dist_dir="$2"
      shift 2
      ;;
    --dist=*)
      dist_dir="${1#*=}"
      shift
      ;;
    --publish)
      publish=1
      shift
      ;;
    --dry-run)
      dry_run_argument=1
      shift
      ;;
    -h|--help)
      sed -n '2,12p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "promote-release-images: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

if (( publish && dry_run_argument )); then
  fail "--publish and --dry-run are mutually exclusive"
fi
[[ -f VERSION ]] || fail "VERSION is missing"
version="$(tr -d '[:space:]' < VERSION)"
[[ -n "$version" ]] || fail "VERSION is empty"
[[ -d "$dist_dir" ]] || fail "dist directory does not exist: $dist_dir"
digest_file="$dist_dir/image-digests.tsv"
[[ -s "$digest_file" ]] || fail "missing or empty image digest file: $digest_file"

bash hack/verify-image-digests.sh --file "$digest_file" >/dev/null ||
  fail "image digest verification failed for $digest_file"

if (( publish )); then
  [[ "${CONFIRM_REGISTRY_PUSH:-0}" == "1" ]] ||
    fail "publishing requires explicit CONFIRM_REGISTRY_PUSH=1"
  if [[ -n "${OUTPUT:-}" && "${OUTPUT}" != "registry" ]]; then
    fail "OUTPUT must be registry for publishing, got: ${OUTPUT}"
  fi
fi

crane_bin="${CRANE:-crane}"
if (( publish )); then
  if ! command -v "$crane_bin" >/dev/null 2>&1 && [[ ! -x "$crane_bin" ]]; then
    fail "crane is required for publishing (missing: $crane_bin)"
  fi
fi

tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT

rows=()
while IFS=$'\t' read -r component image digest reference || [[ -n "${component:-}" ]]; do
  [[ -z "${component:-}" || "$component" == \#* ]] && continue
  rows+=("${component}"$'\t'"${image}"$'\t'"${digest}"$'\t'"${reference}")
done <"$digest_file"
(( ${#rows[@]} > 0 )) || fail "image digest file has no rows"

for row in "${rows[@]}"; do
  IFS=$'\t' read -r component image digest reference <<<"$row"
  archive="$dist_dir/images/${component}-${version}.oci.tar"
  [[ -s "$archive" ]] || fail "missing or empty multi-platform archive: $archive"
  repository="${reference%@*}"
  [[ "${image%:*}" == "$repository" ]] ||
    fail "image tag and digest reference disagree for $component: $image vs $reference"
done

if (( ! publish )); then
  for row in "${rows[@]}"; do
    IFS=$'\t' read -r component image digest reference <<<"$row"
    archive="$dist_dir/images/${component}-${version}.oci.tar"
    printf 'promote-release-images: plan: %s <- %s -> %s (expected digest %s)\n' \
      "$component" "$archive" "$image" "$digest"
  done
  echo "promote-release-images: dry-run planned ${#rows[@]} push(es); no registry login or push performed"
  exit 0
fi

published_file="$dist_dir/published-digests.tsv"
{
  echo "# component	image	digest	reference	status"
} >"$published_file"

for row in "${rows[@]}"; do
  IFS=$'\t' read -r component image digest reference <<<"$row"
  archive="$dist_dir/images/${component}-${version}.oci.tar"
  layout_dir="$tmpdir/${component}-layout"
  refs_file="$tmpdir/${component}.refs"
  push_output="$tmpdir/${component}.push"
  push_error="$tmpdir/${component}.push.err"
  mkdir -p "$layout_dir"
  tar -xf "$archive" -C "$layout_dir"
  [[ -s "$layout_dir/index.json" ]] ||
    fail "archive does not contain an OCI layout index.json: $archive"

  if ! "$crane_bin" push "$layout_dir" "$image" --image-refs "$refs_file" \
    >"$push_output" 2>"$push_error"; then
    sed 's/^/promote-release-images: crane push stderr: /' "$push_error" >&2 || true
    fail "crane push failed for $component ($image)"
  fi
  if ! grep -Fq "$digest" "$push_output"; then
    fail "crane push output for $component does not contain expected digest $digest"
  fi

  actual_digest="$("$crane_bin" digest "$image")" ||
    fail "crane digest failed for $component ($image)"
  actual_digest="$(printf '%s' "$actual_digest" | tr -d '[:space:]')"
  [[ "$actual_digest" == "$digest" ]] ||
    fail "pushed digest mismatch for $component at $image: expected $digest, got $actual_digest"

  printf '%s\t%s\t%s\t%s\tpushed\n' "$component" "$image" "$digest" "$reference" >>"$published_file"
  printf 'promote-release-images: pushed %s to %s (%s)\n' "$component" "$image" "$digest"
done

echo "promote-release-images: published and verified ${#rows[@]} image(s); wrote $published_file"
