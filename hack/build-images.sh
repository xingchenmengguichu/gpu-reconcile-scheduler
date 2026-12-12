#!/usr/bin/env bash
# Build container images locally. This script never pushes: registry login and
# push are owner-approved steps and are intentionally absent.
#
# Single platform uses the local Docker image store (--load). Multi-arch builds
# require buildx and are written as OCI archives because a multi-platform image
# cannot be loaded into the local store:
#
#   PLATFORMS=linux/amd64,linux/arm64 OUTPUT=oci hack/build-images.sh
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

version="$(tr -d '[:space:]' < VERSION)"
registry="${REGISTRY:-ghcr.io}"
repository="${REPOSITORY:-xingchenmengguichu/gpu-reconcile-scheduler}"
platforms="${PLATFORMS:-linux/amd64}"
output_format="${OUTPUT:-load}"
image="${registry}/${repository}"

if ! command -v docker >/dev/null 2>&1; then
  echo "build-images: docker is not installed; skipping" >&2
  exit 0
fi

if ! docker info >/dev/null 2>&1; then
  echo "build-images: docker daemon is not reachable; skipping" >&2
  exit 0
fi

if [[ "$output_format" == "load" && "$platforms" == *,* ]]; then
  echo "build-images: OUTPUT=load supports one platform; use OUTPUT=oci for multi-arch" >&2
  exit 2
fi

build_one() {
  local name="$1" dockerfile="$2" context="$3" required="$4" tag="$5"
  if [[ ! -e "$required" ]]; then
    echo "build-images: skip $name ($required is not present)"
    return 0
  fi
  local args=(
    buildx build
    --file "$dockerfile"
    --platform "$platforms"
    --build-arg "VERSION=$version"
    --tag "${image}:${tag}"
  )
  case "$output_format" in
    load)
      args+=(--load)
      ;;
    oci)
      mkdir -p dist/images
      args+=(--output "type=oci,dest=dist/images/${name}-${version}.oci.tar")
      ;;
    *)
      echo "build-images: unknown OUTPUT=$output_format" >&2
      exit 2
      ;;
  esac
  echo "build-images: $name -> ${image}:${tag} ($platforms, $output_format)"
  docker "${args[@]}" "$context"
}

build_one extender deploy/images/Dockerfile.extender . cmd/gpu-reconcile-scheduler/main.go "$version"
# The kube-scheduler adapter is a scaffold: there is no cmd/scheduler yet and
# the module has no Kubernetes dependencies. Do not pretend to build it.
echo "build-images: skip plugin (framework adapter is a scaffold)"
build_one partition deploy/images/Dockerfile.partition . plugins/partition/main.go "partition-${version}"

echo "build-images: done; no images were pushed"
