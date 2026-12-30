#!/usr/bin/env bash
# Validate the digest-pinned image reference file produced by build-images.sh.
# Every image from `hack/build-images.sh --list` must have exactly one row with
# a sha256 digest and a repository@digest reference.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

fail() {
  echo "verify-image-digests: $1" >&2
  exit 1
}

digest_file="${IMAGE_DIGESTS_FILE:-${DIST_DIR:-dist}/image-digests.tsv}"
while (( $# > 0 )); do
  case "$1" in
    --file)
      (( $# >= 2 )) || { echo "verify-image-digests: --file requires a value" >&2; exit 2; }
      digest_file="$2"
      shift 2
      ;;
    --file=*)
      digest_file="${1#*=}"
      shift
      ;;
    -h|--help)
      sed -n '2,5p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "verify-image-digests: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

[[ -s "$digest_file" ]] || fail "missing or empty image digest file: $digest_file"

mapfile -t image_names < <(bash hack/build-images.sh --list)
(( ${#image_names[@]} > 0 )) || fail "hack/build-images.sh --list returned no image names"

in_matrix() {
  local candidate="$1" name
  for name in "${image_names[@]}"; do
    if [[ "$name" == "$candidate" ]]; then
      return 0
    fi
  done
  return 1
}

declare -A seen=()
while IFS=$'\t' read -r component image digest reference || [[ -n "${component:-}" ]]; do
  [[ -z "${component:-}" || "$component" == \#* ]] && continue
  in_matrix "$component" || fail "unknown component in digest file: $component"
  [[ -z "${seen[$component]:-}" ]] || fail "duplicate component in digest file: $component"
  [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]] || fail "invalid digest for $component: $digest"
  [[ -n "$image" && "$image" != *@* ]] || fail "invalid image reference for $component: $image"
  [[ "$reference" == "${image%:*}@${digest}" ]] ||
    fail "reference for $component does not match repository@digest: $reference"
  seen["$component"]=1
done <"$digest_file"

for name in "${image_names[@]}"; do
  [[ -n "${seen[$name]:-}" ]] || fail "digest file is missing component: $name"
done

echo "verify-image-digests: ${#image_names[@]} component digest(s) verified in $digest_file"
