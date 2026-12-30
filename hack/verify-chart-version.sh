#!/usr/bin/env bash
# Check that every release version surface agrees: VERSION,
# internal/version/version.go, Helm chart version/appVersion, the root values
# image tag, CITATION.cff version and date-released format, and both Kustomize
# image tags.
#
# Usage: hack/verify-chart-version.sh [--root DIR] [--self-test]
set -euo pipefail

script_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
root="$script_root"
run_self_test=0

while (( $# > 0 )); do
  case "$1" in
    --root)
      (( $# >= 2 )) || { echo "verify-chart-version: --root requires a value" >&2; exit 2; }
      root="$2"
      shift 2
      ;;
    --root=*)
      root="${1#*=}"
      shift
      ;;
    --self-test)
      run_self_test=1
      shift
      ;;
    -h|--help)
      sed -n '2,7p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "verify-chart-version: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

strip_value() {
  local value="$1"
  value="${value%$'\r'}"
  value="$(printf '%s' "$value" | sed -E 's/^[[:space:]]+//; s/[[:space:]]+$//')"
  value="${value#\"}"
  value="${value%\"}"
  value="${value#\'}"
  value="${value%\'}"
  printf '%s' "$value"
}

top_level_field() {
  local key="$1" file="$2" value
  value="$(awk -v key="$key" '
    index($0, key ":") == 1 {
      print substr($0, length(key) + 2)
      exit
    }
  ' "$file")"
  strip_value "$value"
}

read_go_version() {
  local value
  value="$(awk '
    /^const Version = ".*"$/ {
      line = $0
      sub(/^const Version = "/, "", line)
      sub(/"$/, "", line)
      print line
      exit
    }
  ' "$1")"
  strip_value "$value"
}

root_image_tag() {
  local value
  value="$(awk '
    /^image:[[:space:]]*$/ { in_image = 1; next }
    in_image && /^[^[:space:]#]/ { in_image = 0 }
    in_image && /^[[:space:]]+tag:[[:space:]]*/ {
      line = $0
      sub(/^[[:space:]]+tag:[[:space:]]*/, "", line)
      print line
      exit
    }
  ' "$1")"
  strip_value "$value"
}

kustomize_image_tag() {
  local file="$1" reference
  reference="$(awk '
    /^[[:space:]]*image:[[:space:]]*/ {
      line = $0
      sub(/^[[:space:]]*image:[[:space:]]*/, "", line)
      print line
      exit
    }
  ' "$file")"
  reference="$(strip_value "$reference")"
  reference="${reference%%[[:space:]]*}"
  if [[ -z "$reference" || "$reference" == *@* || "$reference" != *:* ]]; then
    printf ''
    return
  fi
  printf '%s' "${reference##*:}"
}

valid_release_date() {
  local value="$1" year month day max_day
  [[ "$value" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || return 1
  year=$((10#${value:0:4}))
  month=$((10#${value:5:2}))
  day=$((10#${value:8:2}))
  (( year >= 1 && month >= 1 && month <= 12 && day >= 1 )) || return 1
  max_day=31
  case "$month" in
    4|6|9|11) max_day=30 ;;
    2)
      if (( (year % 4 == 0 && year % 100 != 0) || year % 400 == 0 )); then
        max_day=29
      else
        max_day=28
      fi
      ;;
  esac
  (( day <= max_day ))
}

check_root() {
  local target="$1"
  local files=(
    "VERSION"
    "internal/version/version.go"
    "deploy/helm/gpu-reconcile-scheduler/Chart.yaml"
    "deploy/helm/gpu-reconcile-scheduler/values.yaml"
    "CITATION.cff"
    "deploy/kustomize/base/deployment.yaml"
    "deploy/kustomize/admission/deployment.yaml"
  )
  local file
  for file in "${files[@]}"; do
    if [[ ! -f "$target/$file" ]]; then
      echo "verify-chart-version: $file is missing" >&2
      return 2
    fi
  done

  local version go_version chart_version app_version values_version
  local citation_version citation_date image_version image_admission_version
  version="$(strip_value "$(<"$target/VERSION")")"
  go_version="$(read_go_version "$target/internal/version/version.go")"
  chart_version="$(top_level_field version "$target/deploy/helm/gpu-reconcile-scheduler/Chart.yaml")"
  app_version="$(top_level_field appVersion "$target/deploy/helm/gpu-reconcile-scheduler/Chart.yaml")"
  values_version="$(root_image_tag "$target/deploy/helm/gpu-reconcile-scheduler/values.yaml")"
  citation_version="$(top_level_field version "$target/CITATION.cff")"
  citation_date="$(top_level_field date-released "$target/CITATION.cff")"
  image_version="$(kustomize_image_tag "$target/deploy/kustomize/base/deployment.yaml")"
  image_admission_version="$(kustomize_image_tag "$target/deploy/kustomize/admission/deployment.yaml")"

  if [[ -z "$version" || -z "$go_version" || -z "$chart_version" || -z "$app_version" || -z "$values_version" || -z "$citation_version" || -z "$citation_date" || -z "$image_version" || -z "$image_admission_version" ]]; then
    echo "verify-chart-version: could not read one of the version fields" >&2
    return 1
  fi

  local status=0 pair label value
  for pair in \
    "internal/version/version.go Version:$go_version" \
    "Chart.yaml version:$chart_version" \
    "Chart.yaml appVersion:$app_version" \
    "values.yaml root image tag:$values_version" \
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

  if ! valid_release_date "$citation_date"; then
    echo "verify-chart-version: CITATION.cff date-released '$citation_date' is not a valid year-month-day date" >&2
    status=1
  fi

  if (( status == 0 )); then
    echo "verify-chart-version: VERSION, internal/version, chart, values root tag, CITATION.cff version/date, and kustomize base/admission are all $version"
  fi
  return "$status"
}

self_test() {
  local fixtures="$script_root/test/release/fixtures/verify-chart-version/valid"
  if [[ ! -d "$fixtures" ]]; then
    echo "verify-chart-version: self-test fixture directory is missing: $fixtures" >&2
    return 1
  fi
  local tmp
  tmp="$(mktemp -d)"

  if ! check_root "$fixtures" >/dev/null; then
    echo "verify-chart-version: self-test failed: valid fixture was rejected" >&2
    rm -rf "$tmp"
    return 1
  fi

  expect_rejected() {
    local name="$1" relative="$2" expression="$3"
    local case_dir="$tmp/$name"
    cp -R "$fixtures" "$case_dir"
    local file="$case_dir/$relative"
    sed -E "$expression" "$file" >"$file.updated"
    mv "$file.updated" "$file"
    if check_root "$case_dir" >/dev/null 2>&1; then
      echo "verify-chart-version: self-test failed: $name was accepted" >&2
      rm -rf "$tmp"
      exit 1
    fi
  }

  expect_rejected go-version-mismatch "internal/version/version.go" 's/9\.9\.9/9.9.8/'
  expect_rejected chart-version-mismatch "deploy/helm/gpu-reconcile-scheduler/Chart.yaml" 's/^version: .*/version: 9.9.8/'
  expect_rejected chart-app-version-mismatch "deploy/helm/gpu-reconcile-scheduler/Chart.yaml" 's/^appVersion: .*/appVersion: "9.9.8"/'
  expect_rejected values-root-tag-mismatch "deploy/helm/gpu-reconcile-scheduler/values.yaml" 's/^  tag: 9\.9\.9$/  tag: 9.9.8/'
  expect_rejected citation-version-mismatch "CITATION.cff" 's/^version: .*/version: 9.9.8/'
  expect_rejected citation-date-format "CITATION.cff" 's/^date-released: .*/date-released: 2026-13-40/'
  expect_rejected kustomize-base-mismatch "deploy/kustomize/base/deployment.yaml" 's/9\.9\.9/9.9.8/'
  expect_rejected kustomize-admission-mismatch "deploy/kustomize/admission/deployment.yaml" 's/9\.9\.9/9.9.8/'

  local missing_dir="$tmp/missing-internal-version"
  cp -R "$fixtures" "$missing_dir"
  rm "$missing_dir/internal/version/version.go"
  if check_root "$missing_dir" >/dev/null 2>&1; then
    echo "verify-chart-version: self-test failed: missing internal/version/version.go was accepted" >&2
    rm -rf "$tmp"
    return 1
  fi

  rm -rf "$tmp"
  echo "verify-chart-version: self-test passed"
}

if (( run_self_test )); then
  self_test
  exit 0
fi

status=0
check_root "$root" || status=$?
exit "$status"
