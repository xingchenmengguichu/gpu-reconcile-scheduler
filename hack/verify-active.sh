#!/usr/bin/env bash
# Format-check, vet, build, and race-test the active root packages listed in
# hack/active-packages.txt. Historical experiments and nested modules are not
# part of this check.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

go_bin="${GO:-go}"
gofmt_bin="${GOFMT:-gofmt}"

mapfile -t packages < <(grep -vE '^[[:space:]]*(#|$)' hack/active-packages.txt)
if (( ${#packages[@]} == 0 )); then
  echo "verify-active: hack/active-packages.txt has no package entries" >&2
  exit 2
fi

dirs=()
for package in "${packages[@]}"; do
  dirs+=("${package#./}")
done

mapfile -t go_files < <(find "${dirs[@]}" -type f -name '*.go' | sort)
if (( ${#go_files[@]} == 0 )); then
  echo "verify-active: no Go files found under the active package list" >&2
  exit 2
fi

unformatted="$("$gofmt_bin" -l "${go_files[@]}")"
if [[ -n "$unformatted" ]]; then
  echo "verify-active: gofmt found unformatted active files:" >&2
  printf '%s\n' "$unformatted" >&2
  exit 1
fi

"$go_bin" vet "${packages[@]}"
build_packages=()
for package in "${packages[@]}"; do
  dir="${package#./}"
  if find "$dir" -maxdepth 1 -type f -name '*.go' ! -name '*_test.go' -print -quit | grep -q .; then
    build_packages+=("$package")
  fi
done
if (( ${#build_packages[@]} > 0 )); then
  "$go_bin" build "${build_packages[@]}"
fi
"$go_bin" test -race "${packages[@]}"
bash hack/verify-active-experiments.sh

echo "verify-active: ${#packages[@]} active package(s) formatted, vetted, built, and tested with race"
