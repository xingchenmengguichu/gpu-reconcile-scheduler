#!/usr/bin/env bash
# Render digest-pinned activeLoop Helm values for the four active-loop images
# (extender, lease-controller, lease-gate-controller, collector) from
# image-digests.tsv. The fifth dra-driver digest is a frozen compatibility
# image outside the active-loop claim and is retained in metadata only.
#
# Usage:
#   hack/render-active-loop-values.sh [--digests FILE] [--values FILE]
#                                     [--metadata FILE] [--version VERSION]
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

fail() {
  echo "render-active-loop-values: $1" >&2
  exit 1
}

digest_file="${DIST_DIR:-dist}/image-digests.tsv"
values_file="dist/active-loop-values.yaml"
metadata_file="dist/active-loop-metadata.json"
version=""

while (( $# > 0 )); do
  case "$1" in
    --digests)
      (( $# >= 2 )) || { echo "render-active-loop-values: --digests requires a value" >&2; exit 2; }
      digest_file="$2"
      shift 2
      ;;
    --digests=*)
      digest_file="${1#*=}"
      shift
      ;;
    --values)
      (( $# >= 2 )) || { echo "render-active-loop-values: --values requires a value" >&2; exit 2; }
      values_file="$2"
      shift 2
      ;;
    --values=*)
      values_file="${1#*=}"
      shift
      ;;
    --metadata)
      (( $# >= 2 )) || { echo "render-active-loop-values: --metadata requires a value" >&2; exit 2; }
      metadata_file="$2"
      shift 2
      ;;
    --metadata=*)
      metadata_file="${1#*=}"
      shift
      ;;
    --version)
      (( $# >= 2 )) || { echo "render-active-loop-values: --version requires a value" >&2; exit 2; }
      version="$2"
      shift 2
      ;;
    --version=*)
      version="${1#*=}"
      shift
      ;;
    -h|--help)
      sed -n '2,9p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "render-active-loop-values: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

[[ -f VERSION ]] || fail "VERSION is missing"
expected_version="$(tr -d '[:space:]' < VERSION)"
[[ -n "$expected_version" ]] || fail "VERSION is empty"
version="${version:-$expected_version}"
[[ "$version" == "$expected_version" ]] ||
  fail "--version $version does not match VERSION=$expected_version"
[[ "$version" =~ ^[A-Za-z0-9._-]+$ ]] || fail "unsupported version format: $version"
[[ -s "$digest_file" ]] || fail "missing or empty image digest file: $digest_file"

bash hack/verify-image-digests.sh --file "$digest_file" >/dev/null ||
  fail "image digest verification failed for $digest_file"

declare -A component_image=()
declare -A component_digest=()
declare -A component_reference=()
ordered_components=()
while IFS=$'\t' read -r component image digest reference || [[ -n "${component:-}" ]]; do
  [[ -z "${component:-}" || "$component" == \#* ]] && continue
  component_image["$component"]="$image"
  component_digest["$component"]="$digest"
  component_reference["$component"]="$reference"
  ordered_components+=("$component")
done <"$digest_file"

for component in extender lease-controller lease-gate-controller collector dra-driver; do
  [[ -n "${component_digest[$component]:-}" ]] ||
    fail "digest file is missing component: $component"
  image="${component_image[$component]}"
  reference="${component_reference[$component]}"
  [[ "$image" =~ ^[A-Za-z0-9._/:@-]+$ ]] || fail "unsupported image reference for $component: $image"
  [[ "$reference" =~ ^[A-Za-z0-9._/:@-]+$ ]] ||
    fail "unsupported digest reference for $component: $reference"
done

extender_repository="${component_reference[extender]%@*}"
if [[ "$extender_repository" != */* ]]; then
  fail "extender image is missing a registry host: ${component_reference[extender]}"
fi
registry="${extender_repository%%/*}"
lease_controller_repository="${component_reference[lease-controller]%@*}"
lease_gate_controller_repository="${component_reference[lease-gate-controller]%@*}"
collector_repository="${component_reference[collector]%@*}"
for repository in \
  "$extender_repository" \
  "$lease_controller_repository" \
  "$lease_gate_controller_repository" \
  "$collector_repository"; do
  [[ "$repository" == "${registry}/"* ]] ||
    fail "active-loop repository is outside registry ${registry}: $repository"
done

emit_values_block() {
  local key="$1" repository="$2" digest="$3"
  if [[ "$key" == "image" ]]; then
    printf 'image:\n'
    printf '  repository: "%s"\n' "$repository"
    printf '  tag: ""\n'
    printf '  digest: "%s"\n' "$digest"
  else
    printf '%s:\n' "$key"
    printf '  image:\n'
    printf '    repository: "%s"\n' "$repository"
    printf '    tag: ""\n'
    printf '    digest: "%s"\n' "$digest"
  fi
}

mkdir -p "$(dirname "$values_file")" "$(dirname "$metadata_file")"
{
  echo "# Generated from image-digests.tsv by hack/render-active-loop-values.sh."
  echo "# Digest-pinned image values for the four active-loop images. Merge with"
  echo "# deployment values that set activeLoop node, card, credentials, and"
  echo "# webhook TLS. dra-driver is a frozen compatibility image outside the"
  echo "# active-loop claim; its digest is recorded in active-loop-metadata.json."
  printf 'registry: "%s"\n' "$registry"
  echo
  emit_values_block "image" "${extender_repository#"$registry"/}" \
    "${component_digest[extender]}"
  echo
  emit_values_block "leaseController" "${lease_controller_repository#"$registry"/}" \
    "${component_digest[lease-controller]}"
  echo
  emit_values_block "leaseGateController" "${lease_gate_controller_repository#"$registry"/}" \
    "${component_digest[lease-gate-controller]}"
  echo
  emit_values_block "collector" "$collector_repository" \
    "${component_digest[collector]}"
} >"$values_file"

{
  echo "{"
  printf '  "version": "%s",\n' "$version"
  echo '  "active_loop_components": ["extender", "lease-controller", "lease-gate-controller", "collector"],'
  echo '  "images": ['
  total="${#ordered_components[@]}"
  index=0
  for component in "${ordered_components[@]}"; do
    index=$((index + 1))
    if [[ "$component" == "dra-driver" ]]; then
      active="false"
      compatibility="frozen"
    else
      active="true"
      compatibility="active-loop"
    fi
    separator=","
    (( index == total )) && separator=""
    printf '    {"component": "%s", "image": "%s", "digest": "%s", "reference": "%s", "active_loop": %s, "compatibility": "%s"}%s\n' \
      "$component" "${component_image[$component]}" "${component_digest[$component]}" \
      "${component_reference[$component]}" "$active" "$compatibility" "$separator"
  done
  echo "  ]"
  echo "}"
} >"$metadata_file"

[[ -s "$values_file" ]] || fail "active-loop values file is missing or empty: $values_file"
[[ -s "$metadata_file" ]] || fail "active-loop metadata file is missing or empty: $metadata_file"
if grep -Fq "${component_digest[dra-driver]}" "$values_file"; then
  fail "active-loop values unexpectedly include the frozen dra-driver digest"
fi
if ! grep -Fq "${component_digest[dra-driver]}" "$metadata_file"; then
  fail "active-loop metadata is missing the frozen dra-driver digest"
fi

echo "render-active-loop-values: wrote $values_file and $metadata_file for version $version"
