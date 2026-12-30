#!/usr/bin/env bash
# Build every active-loop release image from one matrix. This script never
# pushes by default: registry login and push belong to the owner-approved
# publish workflow. `OUTPUT=registry` additionally refuses to run without
# CONFIRM_REGISTRY_PUSH=1 so a build or dry run cannot accidentally publish.
#
# Single platform uses the local Docker image store (--load). Multi-arch builds
# require buildx and are written as OCI archives because a multi-platform image
# cannot be loaded into the local store:
#
#   PLATFORMS=linux/amd64,linux/arm64 OUTPUT=oci hack/build-images.sh
#
# For OUTPUT=oci the script also builds one single-platform linux/amd64 archive
# per image (SBOM_ARCHIVES=1 by default, SBOM_PLATFORM=linux/amd64). syft can
# scan those single-manifest archives but not a multi-platform OCI index.
#
# `--list` prints the image names without requiring Docker; release assets,
# SBOM/signature checks, CI, and chart defaults read this list as the single
# source of truth. `--list-tags` prints `<name><TAB><image>:<tag>` for the same
# matrix. Component tag convention: extender uses <version>; every other
# component uses <name>-<version> in the shared repository.
#
# Every primary build writes a BuildKit metadata file and records
# `<component><TAB><image><TAB><digest><TAB><reference>` in
# dist/image-digests.tsv (override with IMAGE_DIGESTS_FILE). The reference is
# `<repository>@<digest>` for digest-pinned deployment.
#
# Docker availability is fail-closed by default. Set ALLOW_MISSING_DOCKER=1
# only for an explicit local skip. REQUIRE_DOCKER=1 keeps the always-fail
# behavior used by release workflows.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

version="$(tr -d '[:space:]' < VERSION)"
registry="${REGISTRY:-ghcr.io}"
repository="${REPOSITORY:-xingchenmengguichu/gpu-reconcile-scheduler}"
platforms="${PLATFORMS:-linux/amd64}"
output_format="${OUTPUT:-load}"
sbom_archives="${SBOM_ARCHIVES:-1}"
sbom_platform="${SBOM_PLATFORM:-linux/amd64}"
require_docker="${REQUIRE_DOCKER:-0}"
allow_missing_docker="${ALLOW_MISSING_DOCKER:-0}"
strict="${STRICT:-0}"
dist_dir="${DIST_DIR:-dist}"
metadata_dir="${METADATA_DIR:-${dist_dir}/image-metadata}"
digest_file="${IMAGE_DIGESTS_FILE:-${dist_dir}/image-digests.tsv}"
docker_bin="${DOCKER:-docker}"
revision="${REVISION:-$(git rev-parse HEAD 2>/dev/null || echo unknown)}"
if [[ "$require_docker" == "1" ]]; then
  strict=1
fi
image="${registry}/${repository}"

# name|dockerfile|required input|tag suffix
image_specs=(
  "extender|deploy/images/Dockerfile.extender|cmd/gpu-reconcile-scheduler/main.go|${version}"
  "lease-controller|deploy/images/Dockerfile.lease-controller|plugins/kube-scheduler/cmd/lease-controller/main.go|lease-controller-${version}"
  "lease-gate-controller|deploy/images/Dockerfile.lease-gate-controller|plugins/kube-scheduler/cmd/lease-gate-controller/main.go|lease-gate-controller-${version}"
  "collector|deploy/images/Dockerfile.collector|cmd/gpu-reconcile-scheduler/main.go|collector-${version}"
  "dra-driver|deploy/images/Dockerfile.dra-driver|plugins/dra-driver/go.mod|dra-driver-${version}"
)

case "${1:-}" in
  --list)
    for spec in "${image_specs[@]}"; do
      IFS='|' read -r name _ _ _ <<<"$spec"
      printf '%s\n' "$name"
    done
    exit 0
    ;;
  --list-tags)
    for spec in "${image_specs[@]}"; do
      IFS='|' read -r name _ _ tag <<<"$spec"
      printf '%s\t%s:%s\n' "$name" "$image" "$tag"
    done
    exit 0
    ;;
  "")
    ;;
  *)
    echo "build-images: usage: build-images.sh [--list|--list-tags]" >&2
    exit 2
    ;;
esac
if (( $# > 0 )); then
  echo "build-images: usage: build-images.sh [--list|--list-tags]" >&2
  exit 2
fi

if [[ "$output_format" != "load" && "$output_format" != "oci" && "$output_format" != "registry" ]]; then
  echo "build-images: unknown OUTPUT=$output_format" >&2
  exit 2
fi
if [[ "$output_format" == "registry" && "${CONFIRM_REGISTRY_PUSH:-0}" != "1" ]]; then
  echo "build-images: OUTPUT=registry requires explicit CONFIRM_REGISTRY_PUSH=1; refusing to push" >&2
  exit 2
fi
if [[ "$output_format" == "load" && "$platforms" == *,* ]]; then
  echo "build-images: OUTPUT=load supports one platform; use OUTPUT=oci for multi-arch" >&2
  exit 2
fi
if [[ "$output_format" == "oci" && "$sbom_archives" == "1" && "$sbom_platform" != */* ]]; then
  echo "build-images: SBOM_PLATFORM must be OS/ARCH, got '$sbom_platform'" >&2
  exit 2
fi

if ! command -v "$docker_bin" >/dev/null 2>&1; then
  if [[ "$require_docker" != "1" && "$allow_missing_docker" == "1" ]]; then
    echo "build-images: docker is not installed; skipping because ALLOW_MISSING_DOCKER=1" >&2
    exit 0
  fi
  echo "build-images: docker is not installed (set ALLOW_MISSING_DOCKER=1 to skip explicitly)" >&2
  exit 1
fi

if ! "$docker_bin" info >/dev/null 2>&1; then
  if [[ "$require_docker" != "1" && "$allow_missing_docker" == "1" ]]; then
    echo "build-images: docker daemon is not reachable; skipping because ALLOW_MISSING_DOCKER=1" >&2
    exit 0
  fi
  echo "build-images: docker daemon is not reachable (set ALLOW_MISSING_DOCKER=1 to skip explicitly)" >&2
  exit 1
fi

mkdir -p "$metadata_dir"
rm -f "$digest_file"

extract_digest() {
  local metadata_file="$1"
  tr ',' '\n' <"$metadata_file" |
    sed -n 's/.*"containerimage\.digest"[[:space:]]*:[[:space:]]*"\(sha256:[0-9a-f]\{64\}\)".*/\1/p' |
    head -n 1
}

build_one() {
  local name="$1" dockerfile="$2" context="$3" required="$4" tag="$5"
  local platform="$6" dest="$7" metadata_file="$8"
  if [[ ! -e "$required" ]]; then
    if [[ "$strict" == "1" ]]; then
      echo "build-images: required input $required is missing for $name" >&2
      exit 1
    fi
    echo "build-images: skip $name ($required is not present)"
    return 0
  fi
  mkdir -p "$(dirname "$metadata_file")"
  rm -f "$metadata_file"
  local args=(
    buildx build
    --file "$dockerfile"
    --platform "$platform"
    --build-arg "VERSION=$version"
    --build-arg "REVISION=$revision"
    --metadata-file "$metadata_file"
    --tag "${image}:${tag}"
  )
  if [[ "$output_format" == "load" ]]; then
    args+=(--load)
  elif [[ "$output_format" == "oci" ]]; then
    mkdir -p "$(dirname "$dest")"
    args+=(--output "type=oci,dest=${dest}")
  else
    args+=(--push)
  fi
  echo "build-images: $name -> ${image}:${tag} ($platform, $output_format${dest:+, $dest})"
  "$docker_bin" "${args[@]}" "$context"
  if [[ -z "$metadata_file" || ! -s "$metadata_file" ]]; then
    echo "build-images: expected metadata file is missing or empty: $metadata_file" >&2
    exit 1
  fi
  if [[ "$output_format" == "oci" ]]; then
    if [[ ! -s "$dest" ]]; then
      echo "build-images: expected archive is missing or empty: $dest" >&2
      exit 1
    fi
  fi
}

digest_rows=()
for spec in "${image_specs[@]}"; do
  IFS='|' read -r name dockerfile required tag <<<"$spec"
  if [[ "$output_format" == "load" ]]; then
    metadata_file="${metadata_dir}/${name}.metadata.json"
    build_one "$name" "$dockerfile" . "$required" "$tag" "$platforms" "" "$metadata_file"
  else
    metadata_file="${metadata_dir}/${name}-${version}.metadata.json"
    build_one "$name" "$dockerfile" . "$required" "$tag" "$platforms" "${dist_dir}/images/${name}-${version}.oci.tar" "$metadata_file"
    if [[ "$output_format" == "oci" && "$sbom_archives" == "1" ]]; then
      arch="${sbom_platform#*/}"
      build_one "$name" "$dockerfile" . "$required" "${tag}-sbom" "$sbom_platform" "${dist_dir}/images/${name}-${version}-${arch}.oci.tar" "${metadata_dir}/${name}-${version}-${arch}.metadata.json"
    fi
  fi
  digest="$(extract_digest "$metadata_file")"
  if [[ ! "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
    echo "build-images: build metadata for $name has no containerimage.digest: $metadata_file" >&2
    exit 1
  fi
  digest_rows+=("${name}"$'\t'"${image}:${tag}"$'\t'"${digest}"$'\t'"${image}@${digest}")
done

mkdir -p "$(dirname "$digest_file")"
{
  echo "# component	image	digest	reference"
  if (( ${#digest_rows[@]} > 0 )); then
    printf '%s\n' "${digest_rows[@]}"
  fi
} >"$digest_file"

echo "build-images: wrote $(wc -l <"$digest_file" | tr -d '[:space:]') line(s) to $digest_file"
if [[ "$output_format" == "registry" ]]; then
  echo "build-images: done; pushed $((${#digest_rows[@]})) image(s) after explicit confirmation"
else
  echo "build-images: done; no images were pushed"
fi
