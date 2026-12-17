#!/usr/bin/env bash
# Build container images locally. This script never pushes: registry login and
# push are owner-approved steps and are intentionally absent.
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
# Set REQUIRE_DOCKER=1 (or STRICT=1) for release builds: Docker unavailability
# and missing image inputs fail instead of skipping. `--list` prints the image
# names without requiring Docker; release verification reads this list so the
# image set has one source of truth.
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
strict="${STRICT:-0}"
if [[ "$require_docker" == "1" ]]; then
  strict=1
fi
image="${registry}/${repository}"

# name|dockerfile|required input|tag suffix
image_specs=(
  "extender|deploy/images/Dockerfile.extender|cmd/gpu-reconcile-scheduler/main.go|${version}"
  "partition|deploy/images/Dockerfile.partition|plugins/partition/main.go|partition-${version}"
  "dra-driver|deploy/images/Dockerfile.dra-driver|plugins/dra-driver/go.mod|dra-driver-${version}"
)

if [[ "${1:-}" == "--list" ]]; then
  for spec in "${image_specs[@]}"; do
    IFS='|' read -r name _ _ _ <<<"$spec"
    printf '%s\n' "$name"
  done
  exit 0
fi
if (( $# > 0 )); then
  echo "build-images: usage: build-images.sh [--list]" >&2
  exit 2
fi

if ! command -v docker >/dev/null 2>&1; then
  if [[ "$require_docker" == "1" ]]; then
    echo "build-images: docker is not installed (REQUIRE_DOCKER=1)" >&2
    exit 1
  fi
  echo "build-images: docker is not installed; skipping" >&2
  exit 0
fi

if ! docker info >/dev/null 2>&1; then
  if [[ "$require_docker" == "1" ]]; then
    echo "build-images: docker daemon is not reachable (REQUIRE_DOCKER=1)" >&2
    exit 1
  fi
  echo "build-images: docker daemon is not reachable; skipping" >&2
  exit 0
fi

if [[ "$output_format" == "load" && "$platforms" == *,* ]]; then
  echo "build-images: OUTPUT=load supports one platform; use OUTPUT=oci for multi-arch" >&2
  exit 2
fi
if [[ "$output_format" != "load" && "$output_format" != "oci" ]]; then
  echo "build-images: unknown OUTPUT=$output_format" >&2
  exit 2
fi
if [[ "$output_format" == "oci" && "$sbom_archives" == "1" && "$sbom_platform" != */* ]]; then
  echo "build-images: SBOM_PLATFORM must be OS/ARCH, got '$sbom_platform'" >&2
  exit 2
fi

build_one() {
  local name="$1" dockerfile="$2" context="$3" required="$4" tag="$5"
  local platform="$6" dest="$7"
  if [[ ! -e "$required" ]]; then
    if [[ "$strict" == "1" ]]; then
      echo "build-images: required input $required is missing for $name" >&2
      exit 1
    fi
    echo "build-images: skip $name ($required is not present)"
    return 0
  fi
  local args=(
    buildx build
    --file "$dockerfile"
    --platform "$platform"
    --build-arg "VERSION=$version"
    --tag "${image}:${tag}"
  )
  if [[ "$output_format" == "load" ]]; then
    args+=(--load)
  else
    mkdir -p "$(dirname "$dest")"
    args+=(--output "type=oci,dest=${dest}")
  fi
  echo "build-images: $name -> ${image}:${tag} ($platform, $output_format${dest:+, $dest})"
  docker "${args[@]}" "$context"
  if [[ "$output_format" == "oci" ]]; then
    if [[ ! -s "$dest" ]]; then
      echo "build-images: expected archive is missing or empty: $dest" >&2
      exit 1
    fi
  fi
}

for spec in "${image_specs[@]}"; do
  IFS='|' read -r name dockerfile required tag <<<"$spec"
  if [[ "$output_format" == "load" ]]; then
    build_one "$name" "$dockerfile" . "$required" "$tag" "$platforms" ""
  else
    build_one "$name" "$dockerfile" . "$required" "$tag" "$platforms" "dist/images/${name}-${version}.oci.tar"
    if [[ "$sbom_archives" == "1" ]]; then
      arch="${sbom_platform#*/}"
      build_one "$name" "$dockerfile" . "$required" "${tag}-sbom" "$sbom_platform" "dist/images/${name}-${version}-${arch}.oci.tar"
    fi
  fi
done

echo "build-images: done; no images were pushed"
