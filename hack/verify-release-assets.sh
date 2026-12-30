#!/usr/bin/env bash
# Verify complete release assets and optionally generate the release manifest.
#
# Usage:
#   hack/verify-release-assets.sh [--dist DIR] [--version VERSION]
#                                 [--write-manifest] [--verify-signatures]
#                                 [--allow-missing-provenance]
#
# Expected assets:
#   - 6 binary archives (linux/darwin/windows x amd64/arm64), each containing
#     gpu-reconcile-scheduler, lease-controller, and lease-gate-controller
#   - Helm chart archive dist/gpu-reconcile-scheduler-<version>.tgz
#   - for each image from `hack/build-images.sh --list`:
#       dist/images/<name>-<version>.oci.tar
#       dist/images/<name>-<version>-amd64.oci.tar
#       dist/sbom/<name>-<version>-amd64.spdx.json
#   - dist/sbom/source.spdx.json
#   - dist/image-digests.tsv with one digest/reference row per matrix image
#   - dist/release-provenance.sigstore.json attesting the payload assets above
#
# --write-manifest validates the assets, then rewrites dist/release-manifest.txt
# and the complete dist/checksums.txt (replacing GoReleaser's partial checksums)
# after chart, image, SBOM, and provenance generation. The manifest and checksums
# include release-provenance.sigstore.json. The detached
# checksums-provenance.sigstore.json bundle attests checksums.txt and the
# manifest; it is verified with --verify-signatures and is not listed inside the
# checksums file it attests. --verify-signatures requires a sigstore bundle for
# every image archive, checksums.txt, release-provenance.sigstore.json, and
# checksums-provenance.sigstore.json, and verifies each with cosign.
# --allow-missing-provenance is only for unsigned build/dry-run packaging
# before the sign job creates the provenance bundles. Missing or zero-byte
# expected assets always fail.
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
allow_missing_provenance=0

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
    --allow-missing-provenance)
      allow_missing_provenance=1
      shift
      ;;
    -h|--help)
      sed -n '2,29p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "verify-release-assets: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

if (( verify_signatures && allow_missing_provenance )); then
  fail "--verify-signatures cannot be combined with --allow-missing-provenance"
fi

[[ -f VERSION ]] || fail "VERSION is missing"
expected_version="$(tr -d '[:space:]' < VERSION)"
[[ -n "$expected_version" ]] || fail "VERSION is empty"
version="${version:-$expected_version}"
if [[ "$version" != "$expected_version" ]]; then
  fail "--version $version does not match VERSION=$expected_version"
fi

mapfile -t image_names < <(bash hack/build-images.sh --list)
(( ${#image_names[@]} > 0 )) || fail "hack/build-images.sh --list returned no image names"

provenance_primary="release-provenance.sigstore.json"
provenance_checksums="checksums-provenance.sigstore.json"

payload_assets=()
image_archives=()
for name in "${image_names[@]}"; do
  multi="images/${name}-${version}.oci.tar"
  single="images/${name}-${version}-amd64.oci.tar"
  payload_assets+=("$multi" "$single" "sbom/${name}-${version}-amd64.spdx.json")
  image_archives+=("$multi" "$single")
done
payload_assets+=("sbom/source.spdx.json" "image-digests.tsv")
binary_archives=()
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    if [[ "$os" == "windows" ]]; then
      ext="zip"
    else
      ext="tar.gz"
    fi
    archive="gpu-reconcile-scheduler_${version}_${os}_${arch}.${ext}"
    payload_assets+=("$archive")
    binary_archives+=("$archive")
  done
done
payload_assets+=("gpu-reconcile-scheduler-${version}.tgz")

assets=("${payload_assets[@]}")
if (( ! allow_missing_provenance )); then
  assets+=("$provenance_primary")
fi

mapfile -t sorted_assets < <(printf '%s\n' "${assets[@]}" | LC_ALL=C sort)
for rel in "${sorted_assets[@]}"; do
  if [[ ! -s "$dist_dir/$rel" ]]; then
    fail "missing or empty release asset: $dist_dir/$rel"
  fi
done

bash hack/verify-image-digests.sh --file "$dist_dir/image-digests.tsv" >/dev/null ||
  fail "image digest verification failed for $dist_dir/image-digests.tsv"

python_bin="${PYTHON:-}"
if [[ -z "$python_bin" ]]; then
  for candidate in python3 python; do
    if command -v "$candidate" >/dev/null 2>&1 && "$candidate" -c 'import sys' >/dev/null 2>&1; then
      python_bin="$candidate"
      break
    fi
  done
fi
if [[ -z "$python_bin" ]]; then
  fail "working python is required to inspect binary archives"
fi
if ! "$python_bin" -c 'import sys' >/dev/null 2>&1; then
  fail "working python is required to inspect binary archives"
fi
if ! "$python_bin" - "$dist_dir" "${binary_archives[@]}" <<'PY'
import pathlib
import sys
import tarfile
import zipfile

dist = pathlib.Path(sys.argv[1])
expected_unix = {"gpu-reconcile-scheduler", "lease-controller", "lease-gate-controller"}
for rel in sys.argv[2:]:
    path = dist / rel
    if rel.endswith(".zip"):
        with zipfile.ZipFile(path) as bundle:
            names = {pathlib.PurePosixPath(name).name for name in bundle.namelist() if not name.endswith("/")}
        expected = {name + ".exe" for name in expected_unix}
    else:
        with tarfile.open(path, "r:gz") as bundle:
            names = {pathlib.PurePosixPath(member.name).name for member in bundle.getmembers() if member.isfile()}
        expected = expected_unix
    missing = sorted(expected - names)
    if missing:
        raise SystemExit(f"binary archive {rel} is missing {', '.join(missing)}")
PY
then
  fail "binary archive content verification failed"
fi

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
  [[ -s "$dist_dir/$provenance_primary" ]] || fail "missing payload provenance bundle: $dist_dir/$provenance_primary"
  [[ -s "$dist_dir/$provenance_checksums" ]] || fail "missing checksums provenance bundle: $dist_dir/$provenance_checksums"

  cosign_bin="${COSIGN:-cosign}"
  if ! command -v "$cosign_bin" >/dev/null 2>&1 && [[ ! -x "$cosign_bin" ]]; then
    fail "--verify-signatures requires cosign"
  fi
  identity="${COSIGN_CERTIFICATE_IDENTITY_REGEXP:-}"
  if [[ -z "$identity" ]]; then
    [[ -n "${GITHUB_REPOSITORY:-}" ]] ||
      fail "set GITHUB_REPOSITORY or COSIGN_CERTIFICATE_IDENTITY_REGEXP to verify signatures"
    identity='^https://github\.com/'"${GITHUB_REPOSITORY}"'/\.github/workflows/release\.yml@.*$'
  fi
  issuer="${COSIGN_OIDC_ISSUER:-https://token.actions.githubusercontent.com}"

  for rel in "${image_archives[@]}" "checksums.txt"; do
    bundle="$dist_dir/${rel}.sigstore.json"
    if ! "$cosign_bin" verify-blob \
      --bundle "$bundle" \
      --certificate-identity-regexp "$identity" \
      --certificate-oidc-issuer "$issuer" \
      "$dist_dir/$rel" >/dev/null; then
      fail "signature verification failed for $rel"
    fi
  done
  echo "verify-release-assets: verified ${#image_archives[@]} image signature(s) and the checksums signature"

  for rel in "${payload_assets[@]}"; do
    if ! "$cosign_bin" verify-blob-attestation \
      --bundle "$dist_dir/$provenance_primary" \
      --type slsaprovenance1 \
      --check-claims=true \
      --certificate-identity-regexp "$identity" \
      --certificate-oidc-issuer "$issuer" \
      "$dist_dir/$rel" >/dev/null; then
      fail "payload provenance verification failed for $rel"
    fi
  done
  for rel in checksums.txt release-manifest.txt; do
    if ! "$cosign_bin" verify-blob-attestation \
      --bundle "$dist_dir/$provenance_checksums" \
      --type slsaprovenance1 \
      --check-claims=true \
      --certificate-identity-regexp "$identity" \
      --certificate-oidc-issuer "$issuer" \
      "$dist_dir/$rel" >/dev/null; then
      fail "checksums provenance verification failed for $rel"
    fi
  done
  echo "verify-release-assets: verified payload provenance for ${#payload_assets[@]} asset(s) and checksums provenance"
fi

echo "verify-release-assets: ${#sorted_assets[@]} asset(s) verified for version $version"
