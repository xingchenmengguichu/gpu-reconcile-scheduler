#!/usr/bin/env bash
# Generate the source and per-image SPDX SBOMs for release assets. Requires
# syft and the single-platform archives produced by hack/build-images.sh with
# OUTPUT=oci and SBOM_ARCHIVES=1. The image list comes from `build-images.sh
# --list`, so there is no second hardcoded image list here.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

fail() {
  echo "verify-release-sboms: $1" >&2
  exit 1
}

dist_dir="${DIST_DIR:-dist}"
version="$(tr -d '[:space:]' < VERSION)"
[[ -n "$version" ]] || fail "VERSION is empty"

command -v syft >/dev/null 2>&1 || fail "syft is required to generate release SBOMs"
mapfile -t image_names < <(bash hack/build-images.sh --list)
(( ${#image_names[@]} > 0 )) || fail "hack/build-images.sh --list returned no image names"

mkdir -p "$dist_dir/sbom"
syft dir:. -o spdx-json >"$dist_dir/sbom/source.spdx.json"
[[ -s "$dist_dir/sbom/source.spdx.json" ]] || fail "source SBOM is missing or empty"

for name in "${image_names[@]}"; do
  archive="$dist_dir/images/${name}-${version}-amd64.oci.tar"
  [[ -s "$archive" ]] ||
    fail "missing single-platform archive $archive (run build-images.sh with OUTPUT=oci and SBOM_ARCHIVES=1)"
  output="$dist_dir/sbom/${name}-${version}-amd64.spdx.json"
  if ! syft "oci-archive:$archive" -o spdx-json >"$output"; then
    rm -f "$output"
    fail "SBOM generation failed for $archive"
  fi
  [[ -s "$output" ]] || fail "SBOM is missing or empty: $output"
done

echo "verify-release-sboms: generated source and ${#image_names[@]} image SBOM(s)"
