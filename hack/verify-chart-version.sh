#!/usr/bin/env bash
# Check that VERSION, the Helm chart version, and the chart appVersion agree.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

version_file="VERSION"
chart="deploy/helm/gpu-reconcile-scheduler/Chart.yaml"
values="deploy/helm/gpu-reconcile-scheduler/values.yaml"
citation="CITATION.cff"
kustomize="deploy/kustomize/base/deployment.yaml"
kustomize_admission="deploy/kustomize/admission/deployment.yaml"

for file in "$version_file" "$chart" "$values" "$citation" "$kustomize" "$kustomize_admission"; do
  if [[ ! -f "$file" ]]; then
    echo "verify-chart-version: $file is missing" >&2
    exit 2
  fi
done

clean() {
  tr -d ' "' | sed 's/[[:space:]]*$//'
}

version="$(clean < "$version_file")"
chart_version="$(sed -n 's/^version:[[:space:]]*//p' "$chart" | head -n 1 | clean)"
app_version="$(sed -n 's/^appVersion:[[:space:]]*//p' "$chart" | head -n 1 | clean)"
values_version="$(sed -n 's/^[[:space:]]*tag:[[:space:]]*//p' "$values" | head -n 1 | clean)"
citation_version="$(sed -n 's/^version:[[:space:]]*//p' "$citation" | head -n 1 | clean)"
image_version="$(sed -n 's/.*image:[[:space:]]*.*:\([0-9][0-9.]*\)$/\1/p' "$kustomize" | head -n 1 | clean)"
image_admission_version="$(sed -n 's/.*image:[[:space:]]*.*:\([0-9][0-9.]*\)$/\1/p' "$kustomize_admission" | head -n 1 | clean)"

if [[ -z "$version" || -z "$chart_version" || -z "$app_version" || -z "$values_version" || -z "$citation_version" || -z "$image_version" || -z "$image_admission_version" ]]; then
  echo "verify-chart-version: could not read one of the version fields" >&2
  exit 1
fi

status=0
for pair in \
  "Chart.yaml version:$chart_version" \
  "Chart.yaml appVersion:$app_version" \
  "values.yaml image tag:$values_version" \
  "CITATION.cff version:$citation_version" \
  "kustomize base image tag:$image_version" \
  "kustomize admission image tag:$image_admission_version"; do
  label="${pair%%:*}"
  value="${pair#*:}"
  if [[ "$version" != "$value" ]]; then
    echo "verify-chart-version: VERSION=$version but $label=$value" >&2
    status=1
  fi
done

if (( status != 0 )); then
  exit "$status"
fi

echo "verify-chart-version: VERSION, chart, values, citation, and kustomize base/admission are all $version"
