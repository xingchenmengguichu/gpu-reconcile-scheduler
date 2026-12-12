#!/usr/bin/env bash
# Check that VERSION, the Helm chart version, and the chart appVersion agree.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

version_file="VERSION"
chart="deploy/helm/gpu-reconcile-scheduler/Chart.yaml"

for file in "$version_file" "$chart"; do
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

if [[ -z "$version" || -z "$chart_version" || -z "$app_version" ]]; then
  echo "verify-chart-version: could not read one of VERSION, Chart.yaml version, or appVersion" >&2
  exit 1
fi

status=0
if [[ "$version" != "$chart_version" ]]; then
  echo "verify-chart-version: VERSION=$version but Chart.yaml version=$chart_version" >&2
  status=1
fi
if [[ "$version" != "$app_version" ]]; then
  echo "verify-chart-version: VERSION=$version but Chart.yaml appVersion=$app_version" >&2
  status=1
fi

if (( status != 0 )); then
  exit "$status"
fi

echo "verify-chart-version: VERSION, chart version, and appVersion are all $version"
