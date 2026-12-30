#!/usr/bin/env bash
# Run every active fuzz target listed in hack/fuzz-targets.txt for a bounded
# fuzz time. CI uses a short required smoke; the nightly workflow overrides
# FUZZTIME for a longer run.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

go_bin="${GO:-go}"
fuzz_time="${FUZZTIME:-3s}"
targets_file="hack/fuzz-targets.txt"

if [[ ! -f "$targets_file" ]]; then
  echo "verify-fuzz: $targets_file is missing" >&2
  exit 2
fi

count=0
while IFS=$' \t\r' read -r package target extra; do
  [[ -z "${package:-}" || "$package" == \#* ]] && continue
  if [[ -z "${target:-}" || -n "${extra:-}" ]]; then
    echo "verify-fuzz: malformed target line: $package $target ${extra:-}" >&2
    exit 2
  fi
  if [[ "$package" != ./* ]]; then
    echo "verify-fuzz: package $package must start with ./" >&2
    exit 2
  fi
  echo "verify-fuzz: $package $target (${fuzz_time})"
  "$go_bin" test "$package" -run '^$' -fuzz="^${target}$" -fuzztime="$fuzz_time"
  count=$((count + 1))
done < <(grep -vE '^[[:space:]]*(#|$)' "$targets_file" || true)

if (( count == 0 )); then
  echo "verify-fuzz: $targets_file has no fuzz targets" >&2
  exit 2
fi

echo "verify-fuzz: ${count} active fuzz target(s) completed for ${fuzz_time} each"
