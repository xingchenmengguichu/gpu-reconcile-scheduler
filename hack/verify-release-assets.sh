#!/usr/bin/env bash
# Verify complete release assets and optionally generate the release manifest.
#
# Usage:
#   hack/verify-release-assets.sh [--dist DIR] [--version VERSION]
#                                 [--write-manifest] [--verify-signatures]
#
# Expected assets:
#   - 6 GoReleaser binary archives (linux/darwin/windows x amd64/arm64)
#   - Helm chart archive dist/gpu-reconcile-scheduler-<version>.tgz
#   - for each image from `hack/build-images.sh --list`:
#       dist/images/<name>-<version>.oci.tar
#       dist/images/<name>-<version>-amd64.oci.tar
#       dist/sbom/<name>-<version>-amd64.spdx.json
#   - dist/sbom/source.spdx.json
#
# --write-manifest validates the assets, then rewrites dist/release-manifest.txt
# and the complete dist/checksums.txt (replacing GoReleaser's partial checksums)
# after chart, image, and SBOM generation. --verify-signatures additionally
# requires a sigstore bundle for every image archive and for checksums.txt and
# verifies each with cosign. Missing or zero-byte expected assets always fail.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

fail() {
  echo "verify-release-assets: $1" >&2
  exit 1
}

dist_dir="dist"
version=""
write_manifest=0
verify_signatures=0

while (( $# > 0 )); do
  case "$1" in
    --dist)
      (( $# >= 2 )) || { echo "verify-release-assets: --dist requires a value" >&2; exit 2; }
      dist_dir="$2"
      shift 2
      ;;
    --dist=*)
      dist_dir="${1#*=}"
      shift
      ;;
    --version)
      (( $# >= 2 )) || { echo "verify-release-assets: --version requires a value" >&2; exit 2; }
      version="$2"
      shift 2
      ;;
    --version=*)
      version="${1#*=}"
      shift
      ;;
    --write-manifest)
      write_manifest=1
      shift
      ;;
    --verify-signatures)
      verify_signatures=1
      shift
      ;;
    -h|--help)
      sed -n '2,23p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "verify-release-assets: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

[[ -f VERSION ]] || fail "VERSION is missing"
expected_version="$(tr -d '[:space:]' < VERSION)"
[[ -n "$expected_version" ]] || fail "VERSION is empty"
version="${version:-$expected_version}"
if [[ "$version" != "$expected_version" ]]; then
  fail "--version $version does not match VERSION=$expected_version"
fi

mapfile -t image_names < <(bash hack/build-images.sh --list)
(( ${#image_names[@]} > 0 )) || fail "hack/build-images.sh --list returned no image names"

assets=()
image_archives=()
for name in "${image_names[@]}"; do
  multi="images/${name}-${version}.oci.tar"
  single="images/${name}-${version}-amd64.oci.tar"
  assets+=("$multi" "$single" "sbom/${name}-${version}-amd64.spdx.json")
  image_archives+=("$multi" "$single")
done
assets+=("sbom/source.spdx.json")
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    if [[ "$os" == "windows" ]]; then
      ext="zip"
    else
      ext="tar.gz"
    fi
    assets+=("gpu-reconcile-scheduler_${version}_${os}_${arch}.${ext}")
  done
done
assets+=("gpu-reconcile-scheduler-${version}.tgz")

mapfile -t sorted_assets < <(printf '%s\n' "${assets[@]}" | LC_ALL=C sort)
for rel in "${sorted_assets[@]}"; do
  if [[ ! -s "$dist_dir/$rel" ]]; then
    fail "missing or empty release asset: $dist_dir/$rel"
  fi
done

tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT

if (( write_manifest )); then
  manifest="$dist_dir/release-manifest.txt"
  checksums="$dist_dir/checksums.txt"
  {
    echo "# gpu-reconcile-scheduler release manifest"
    echo "version=${version}"
    commit="$(git rev-parse HEAD 2>/dev/null || true)"
    if [[ -n "$commit" ]]; then
      echo "commit=${commit}"
    fi
    if [[ -n "${RELEASE_TAG:-}" ]]; then
      echo "tag=${RELEASE_TAG}"
    fi
    for rel in "${sorted_assets[@]}"; do
      hash="$(sha256sum "$dist_dir/$rel" | awk '{print $1}')"
      size="$(wc -c < "$dist_dir/$rel" | tr -d '[:space:]')"
      printf '%s  %s  %s\n' "$hash" "$size" "$rel"
    done
  } >"$manifest"
  (
    cd "$dist_dir"
    for rel in "${sorted_assets[@]}"; do
      sha256sum "$rel"
    done
    sha256sum "release-manifest.txt"
  ) | LC_ALL=C sort -k2 >"$checksums"
fi

manifest="$dist_dir/release-manifest.txt"
checksums="$dist_dir/checksums.txt"
[[ -s "$manifest" ]] || fail "missing or empty release manifest: $manifest (run with --write-manifest)"
[[ -s "$checksums" ]] || fail "missing or empty checksums file: $checksums (run with --write-manifest)"
grep -Fxq "version=${version}" "$manifest" || fail "release manifest version does not match ${version}"

printf '%s\n' "${sorted_assets[@]}" >"$tmpdir/expected-assets"
awk '!/^#/ && NF >= 3 {print $3}' "$manifest" | LC_ALL=C sort >"$tmpdir/manifest-assets"
cmp -s "$tmpdir/expected-assets" "$tmpdir/manifest-assets" ||
  fail "release manifest asset list does not match the expected assets"

while read -r hash size rel; do
  [[ -n "$hash" && -n "$size" && -n "$rel" ]] || fail "malformed release manifest line"
  actual_hash="$(sha256sum "$dist_dir/$rel" | awk '{print $1}')"
  actual_size="$(wc -c < "$dist_dir/$rel" | tr -d '[:space:]')"
  [[ "$hash" == "$actual_hash" ]] || fail "manifest hash mismatch: $rel"
  [[ "$size" == "$actual_size" ]] || fail "manifest size mismatch: $rel"
done < <(awk '!/^#/ && NF >= 3 {print $1, $2, $3}' "$manifest")

(cd "$dist_dir" && sha256sum -c checksums.txt >/dev/null) ||
  fail "checksums.txt verification failed"

awk '{name=$2; sub(/^\*/, "", name); print name}' "$checksums" | LC_ALL=C sort >"$tmpdir/checksum-assets"
{
  printf '%s\n' "${sorted_assets[@]}"
  echo "release-manifest.txt"
} | LC_ALL=C sort >"$tmpdir/expected-checksum-assets"
cmp -s "$tmpdir/checksum-assets" "$tmpdir/expected-checksum-assets" ||
  fail "checksums.txt file list does not match the expected release assets"

if (( verify_signatures )); then
  for rel in "${image_archives[@]}"; do
    [[ -s "$dist_dir/${rel}.sigstore.json" ]] || fail "missing signature bundle: $dist_dir/${rel}.sigstore.json"
  done
  [[ -s "$dist_dir/checksums.txt.sigstore.json" ]] || fail "missing checksums signature bundle: $dist_dir/checksums.txt.sigstore.json"
  command -v cosign >/dev/null 2>&1 || fail "--verify-signatures requires cosign"
  identity="${COSIGN_CERTIFICATE_IDENTITY_REGEXP:-}"
  if [[ -z "$identity" ]]; then
    [[ -n "${GITHUB_REPOSITORY:-}" ]] ||
      fail "set GITHUB_REPOSITORY or COSIGN_CERTIFICATE_IDENTITY_REGEXP to verify signatures"
    identity='^https://github\.com/'"${GITHUB_REPOSITORY}"'/\.github/workflows/release\.yml@.*$'
  fi
  issuer="${COSIGN_OIDC_ISSUER:-https://token.actions.githubusercontent.com}"
  for rel in "${image_archives[@]}" "checksums.txt"; do
    bundle="$dist_dir/${rel}.sigstore.json"
    if ! cosign verify-blob \
      --bundle "$bundle" \
      --certificate-identity-regexp "$identity" \
      --certificate-oidc-issuer "$issuer" \
      "$dist_dir/$rel" >/dev/null; then
      fail "signature verification failed for $rel"
    fi
  done
  echo "verify-release-assets: verified ${#image_archives[@]} image signature(s) and the checksums signature"
fi

echo "verify-release-assets: ${#sorted_assets[@]} asset(s) verified for version $version"
