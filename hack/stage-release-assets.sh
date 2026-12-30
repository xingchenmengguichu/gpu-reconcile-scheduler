#!/usr/bin/env bash
# Reconstruct the expected release dist layout after downloading GitHub Release
# assets. GitHub Release assets are downloaded as flat file names, while
# hack/verify-release-assets.sh expects images/*, sbom/*, and root files.
#
# Usage: hack/stage-release-assets.sh --dir DIR
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

fail() {
  echo "stage-release-assets: $1" >&2
  exit 1
}

dist_dir=""
while (( $# > 0 )); do
  case "$1" in
    --dir)
      (( $# >= 2 )) || { echo "stage-release-assets: --dir requires a value" >&2; exit 2; }
      dist_dir="$2"
      shift 2
      ;;
    --dir=*)
      dist_dir="${1#*=}"
      shift
      ;;
    -h|--help)
      sed -n '2,8p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "stage-release-assets: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

[[ -n "$dist_dir" ]] || fail "--dir is required"
[[ -d "$dist_dir" ]] || fail "directory does not exist: $dist_dir"
[[ -s "$dist_dir/release-manifest.txt" ]] ||
  fail "missing or empty release manifest: $dist_dir/release-manifest.txt"

move_flat_file() {
  local rel="$1"
  local flat="$dist_dir/${rel##*/}"
  if [[ -s "$dist_dir/$rel" ]]; then
    return 0
  fi
  if [[ -s "$flat" ]]; then
    mkdir -p "$(dirname "$dist_dir/$rel")"
    mv "$flat" "$dist_dir/$rel"
  fi
}

while read -r _ _ rel; do
  [[ -n "$rel" ]] || continue
  move_flat_file "$rel"
done < <(awk '!/^#/ && NF >= 3 {print $1, $2, $3}' "$dist_dir/release-manifest.txt")

shopt -s nullglob
for file in "$dist_dir"/*.oci.tar "$dist_dir"/*.oci.tar.sigstore.json; do
  name="${file##*/}"
  if [[ -s "$dist_dir/images/$name" ]]; then
    fail "both flat and staged image asset exist: $name"
  fi
  mkdir -p "$dist_dir/images"
  mv "$file" "$dist_dir/images/$name"
done
for file in "$dist_dir"/*.spdx.json; do
  name="${file##*/}"
  if [[ -s "$dist_dir/sbom/$name" ]]; then
    fail "both flat and staged SBOM asset exist: $name"
  fi
  mkdir -p "$dist_dir/sbom"
  mv "$file" "$dist_dir/sbom/$name"
done
shopt -u nullglob

for required in \
  release-manifest.txt \
  checksums.txt \
  checksums.txt.sigstore.json \
  release-provenance.sigstore.json \
  checksums-provenance.sigstore.json \
  image-digests.tsv; do
  [[ -s "$dist_dir/$required" ]] || fail "missing or empty staged asset: $dist_dir/$required"
done

echo "stage-release-assets: staged release assets in $dist_dir"
