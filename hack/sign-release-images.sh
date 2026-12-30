#!/usr/bin/env bash
# Plan or perform keyless cosign signing and attestation for the digest-pinned
# images promoted from a verified release. Each image digest receives an image
# signature, an SPDX SBOM attestation, and a SLSA provenance attestation; every
# signature and attestation is verified against the publish workflow identity.
#
# Planning is the default and never invokes cosign. --publish requires
# CONFIRM_REGISTRY_PUSH=1.
#
# Usage: hack/sign-release-images.sh [--dist DIR] [--tag TAG]
#                                    [--dry-run|--publish]
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

fail() {
  echo "sign-release-images: $1" >&2
  exit 1
}

dist_dir="dist"
tag="${RELEASE_TAG:-}"
publish=0
dry_run_argument=0

while (( $# > 0 )); do
  case "$1" in
    --dist)
      (( $# >= 2 )) || { echo "sign-release-images: --dist requires a value" >&2; exit 2; }
      dist_dir="$2"
      shift 2
      ;;
    --dist=*)
      dist_dir="${1#*=}"
      shift
      ;;
    --tag)
      (( $# >= 2 )) || { echo "sign-release-images: --tag requires a value" >&2; exit 2; }
      tag="$2"
      shift 2
      ;;
    --tag=*)
      tag="${1#*=}"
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
      sed -n '2,13p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "sign-release-images: unknown argument: $1" >&2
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
if [[ -z "$tag" ]]; then
  tag="v${version}"
fi
[[ "$tag" == "v${version}" ]] ||
  fail "tag '$tag' does not match v<VERSION> ('v${version}')"
[[ -d "$dist_dir" ]] || fail "dist directory does not exist: $dist_dir"
digest_file="$dist_dir/image-digests.tsv"
[[ -s "$digest_file" ]] || fail "missing or empty image digest file: $digest_file"

bash hack/verify-image-digests.sh --file "$digest_file" >/dev/null ||
  fail "image digest verification failed for $digest_file"

repository="${GITHUB_REPOSITORY:-}"
commit="$(git rev-parse HEAD 2>/dev/null || true)"
if [[ -z "$commit" ]]; then
  commit="${GITHUB_SHA:-}"
fi
if [[ -z "$repository" ]]; then
  fail "GITHUB_REPOSITORY is required"
fi
[[ "$repository" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] ||
  fail "GITHUB_REPOSITORY has an unsupported format: $repository"
[[ "$commit" =~ ^[0-9a-f]{40}$ ]] ||
  fail "commit must be a 40-character lowercase SHA, got: $commit"

identity="${COSIGN_CERTIFICATE_IDENTITY_REGEXP:-^https://github\\.com/${repository}/\\.github/workflows/publish-images\\.yml@.*$}"
issuer="${COSIGN_OIDC_ISSUER:-https://token.actions.githubusercontent.com}"
invocation_id="local"
if [[ -n "${GITHUB_RUN_ID:-}" ]]; then
  invocation_id="run-${GITHUB_RUN_ID}-${GITHUB_RUN_ATTEMPT:-1}"
fi
[[ "$invocation_id" =~ ^[A-Za-z0-9._-]+$ ]] ||
  fail "invocation id has unsupported characters: $invocation_id"

cosign_bin="${COSIGN:-cosign}"
provenance_dir="$dist_dir/image-provenance"

rows=()
while IFS=$'\t' read -r component image digest reference || [[ -n "${component:-}" ]]; do
  [[ -z "${component:-}" || "$component" == \#* ]] && continue
  rows+=("${component}"$'\t'"${image}"$'\t'"${digest}"$'\t'"${reference}")
done <"$digest_file"
(( ${#rows[@]} > 0 )) || fail "image digest file has no rows"

for row in "${rows[@]}"; do
  IFS=$'\t' read -r component image digest reference <<<"$row"
  sbom="$dist_dir/sbom/${component}-${version}-amd64.spdx.json"
  [[ -s "$sbom" ]] || fail "missing or empty SBOM for $component: $sbom"
  [[ "$reference" =~ ^[^@]+@sha256:[0-9a-f]{64}$ ]] ||
    fail "invalid digest reference for $component: $reference"
done

if (( ! publish )); then
  for row in "${rows[@]}"; do
    IFS=$'\t' read -r component image digest reference <<<"$row"
    printf 'sign-release-images: plan: sign %s, attest SPDX SBOM and SLSA provenance, verify signature and attestations\n' "$reference"
  done
  echo "sign-release-images: dry-run planned signing and attestation for ${#rows[@]} digest(s); no registry write performed"
  exit 0
fi

[[ "${CONFIRM_REGISTRY_PUSH:-0}" == "1" ]] ||
  fail "signing requires explicit CONFIRM_REGISTRY_PUSH=1"
if ! command -v "$cosign_bin" >/dev/null 2>&1 && [[ ! -x "$cosign_bin" ]]; then
  fail "cosign is required for publishing (missing: $cosign_bin)"
fi

run_cosign() {
  local operation="$1"
  shift
  local output_file
  output_file="$(mktemp)"
  if ! timeout --kill-after=10 180s "$cosign_bin" "$@" >"$output_file" 2>&1; then
    echo "sign-release-images: cosign $operation failed for ${reference:-unknown}" >&2
    tail -c 4000 "$output_file" >&2 || true
    rm -f "$output_file"
    return 1
  fi
  rm -f "$output_file"
}

mkdir -p "$provenance_dir"
for row in "${rows[@]}"; do
  IFS=$'\t' read -r component image digest reference <<<"$row"
  sbom="$dist_dir/sbom/${component}-${version}-amd64.spdx.json"
  predicate="$provenance_dir/${component}.json"
  {
    echo "{"
    echo '  "buildDefinition": {'
    printf '    "buildType": "https://github.com/%s/.github/workflows/release.yml",\n' "$repository"
    echo '    "externalParameters": {'
    printf '      "tag": "%s",\n' "$tag"
    printf '      "commit": "%s",\n' "$commit"
    echo '      "publisherWorkflow": "publish-images.yml",'
    echo '      "source": "release-assets"'
    echo '    },'
    echo '    "resolvedDependencies": ['
    echo '      {'
    printf '        "uri": "git+https://github.com/%s@%s",\n' "$repository" "$commit"
    echo '        "digest": {'
    printf '          "gitCommit": "%s"\n' "$commit"
    echo '        }'
    echo '      }'
    echo '    ]'
    echo '  },'
    echo '  "runDetails": {'
    printf '    "builder": {"id": "https://github.com/%s/.github/workflows/publish-images.yml"},\n' "$repository"
    echo '    "metadata": {'
    printf '      "invocationId": "%s"\n' "$invocation_id"
    echo '    }'
    echo '  }'
    echo "}"
  } >"$predicate"
  [[ -s "$predicate" ]] || fail "failed to write provenance predicate: $predicate"

  printf 'sign-release-images: signing and verifying %s (%s)\n' "$component" "$reference"
  run_cosign sign sign --yes "$reference"
  run_cosign "attest SPDX SBOM" attest --yes --predicate "$sbom" --type spdxjson "$reference"
  run_cosign "attest SLSA provenance" attest --yes --predicate "$predicate" --type slsaprovenance1 "$reference"
  run_cosign verify verify \
    --certificate-identity-regexp "$identity" \
    --certificate-oidc-issuer "$issuer" \
    "$reference"
  run_cosign "verify SPDX attestation" verify-attestation \
    --type spdxjson \
    --certificate-identity-regexp "$identity" \
    --certificate-oidc-issuer "$issuer" \
    "$reference"
  run_cosign "verify SLSA attestation" verify-attestation \
    --type slsaprovenance1 \
    --certificate-identity-regexp "$identity" \
    --certificate-oidc-issuer "$issuer" \
    "$reference"
  printf 'sign-release-images: signed and verified %s (%s)\n' "$component" "$reference"
done

echo "sign-release-images: signed, attested, and verified ${#rows[@]} image digest(s)"
