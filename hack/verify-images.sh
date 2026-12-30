#!/usr/bin/env bash
# Verify every image in the build-images matrix: non-root user, OCI version and
# revision labels, expected entrypoint, and entrypoint/version/help smoke runs.
# The image list and tag mapping come from `hack/build-images.sh`.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

version="$(tr -d '[:space:]' < VERSION)"
revision="${REVISION:-$(git rev-parse HEAD 2>/dev/null || echo unknown)}"
docker_bin="${DOCKER:-docker}"
if ! command -v "$docker_bin" >/dev/null 2>&1; then
  echo "verify-images: docker command not found: $docker_bin" >&2
  exit 1
fi

fail() {
  echo "verify-images: $1" >&2
  exit 1
}

mapfile -t tag_lines < <(bash hack/build-images.sh --list-tags)
(( ${#tag_lines[@]} > 0 )) || fail "hack/build-images.sh --list-tags returned no images"

for line in "${tag_lines[@]}"; do
  IFS=$'\t' read -r name ref <<<"$line"
  [[ -n "$name" && -n "$ref" ]] || fail "malformed image tag line: $line"

  case "$name" in
    extender)
      expected_title="gpu-reconcile-scheduler extender"
      expected_entrypoint='["/usr/local/bin/gpu-reconcile-scheduler","extender"]'
      ;;
    lease-controller)
      expected_title="lease-controller"
      expected_entrypoint='["/usr/local/bin/lease-controller"]'
      ;;
    lease-gate-controller)
      expected_title="lease-gate-controller"
      expected_entrypoint='["/usr/local/bin/lease-gate-controller"]'
      ;;
    collector)
      expected_title="gpu-reconcile-scheduler collector"
      expected_entrypoint='["/usr/local/bin/gpu-reconcile-scheduler"]'
      ;;
    dra-driver)
      expected_title="dra-driver"
      expected_entrypoint='["/usr/local/bin/dra-driver"]'
      ;;
    *)
      fail "no smoke contract defined for image: $name"
      ;;
  esac

  if ! "$docker_bin" image inspect "$ref" >/dev/null 2>&1; then
    fail "image is not present locally: $ref"
  fi
  user="$("$docker_bin" image inspect --format '{{.Config.User}}' "$ref")"
  case "$user" in
    ""|root|root:*|0|0:*)
      fail "$name image runs as root user '$user'"
      ;;
  esac
  entrypoint="$("$docker_bin" image inspect --format '{{json .Config.Entrypoint}}' "$ref" | tr -d '[:space:]')"
  [[ "$entrypoint" == "$expected_entrypoint" ]] ||
    fail "$name entrypoint is $entrypoint, want $expected_entrypoint"
  title="$("$docker_bin" image inspect --format '{{index .Config.Labels "org.opencontainers.image.title"}}' "$ref")"
  image_version="$("$docker_bin" image inspect --format '{{index .Config.Labels "org.opencontainers.image.version"}}' "$ref")"
  image_revision="$("$docker_bin" image inspect --format '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$ref")"
  source="$("$docker_bin" image inspect --format '{{index .Config.Labels "org.opencontainers.image.source"}}' "$ref")"
  licenses="$("$docker_bin" image inspect --format '{{index .Config.Labels "org.opencontainers.image.licenses"}}' "$ref")"
  [[ "$title" == "$expected_title" ]] || fail "$name title label is '$title', want '$expected_title'"
  [[ "$image_version" == "$version" ]] || fail "$name version label is '$image_version', want '$version'"
  [[ "$image_revision" == "$revision" ]] || fail "$name revision label is '$image_revision', want '$revision'"
  [[ -n "$source" && "$source" != "<no value>" ]] || fail "$name is missing org.opencontainers.image.source"
  [[ -n "$licenses" && "$licenses" != "<no value>" ]] || fail "$name is missing org.opencontainers.image.licenses"

  case "$name" in
    extender)
      output="$("$docker_bin" run --rm "$ref" -h 2>&1)"
      [[ "$output" == *"-margin-mib"* ]] || fail "extender entrypoint help output is missing flags"
      output="$("$docker_bin" run --rm --entrypoint /usr/local/bin/gpu-reconcile-scheduler "$ref" version 2>&1)"
      [[ "$output" == *"$version"* ]] || fail "extender root CLI version output is missing $version"
      output="$("$docker_bin" run --rm --entrypoint /usr/local/bin/gpu-reconcile-scheduler "$ref" help 2>&1)"
      [[ "$output" == *"Commands:"* ]] || fail "extender root CLI help output is missing"
      ;;
    lease-controller|lease-gate-controller)
      output="$("$docker_bin" run --rm "$ref" -version 2>&1)"
      [[ "$output" == *"$version"* ]] || fail "$name version output is missing $version"
      output="$("$docker_bin" run --rm "$ref" -h 2>&1)"
      [[ "$output" == *"Usage of ${name}:"* ]] || fail "$name help output is missing usage"
      ;;
    collector)
      output="$("$docker_bin" run --rm "$ref" version 2>&1)"
      [[ "$output" == *"$version"* ]] || fail "collector version output is missing $version"
      output="$("$docker_bin" run --rm "$ref" help 2>&1)"
      [[ "$output" == *"Commands:"* ]] || fail "collector help output is missing"
      ;;
    dra-driver)
      output="$("$docker_bin" run --rm "$ref" -h 2>&1)"
      [[ "$output" == *"-driver-name"* ]] || fail "dra-driver help output is missing flags"
      ;;
  esac
  echo "verify-images: $name ok ($ref)"
done

echo "verify-images: ${#tag_lines[@]} image(s) verified"
