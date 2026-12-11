#!/usr/bin/env bash
# Run the deterministic reference scenarios. Set VERIFY=0 to skip the expected
# line check, or pass a single scenario name (reconcile, interference, ledger,
# real-gap) to run just that scenario.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

scenario="${1:-all}"

go build ./...
output="$(go run ./cmd/sim -scenario "$scenario")"
printf '%s\n' "$output"

if [[ "$scenario" != "all" ]]; then
  exit 0
fi

if [[ "${VERIFY:-1}" != "1" ]]; then
  exit 0
fi

expected=(
  'scenario=reconcile-gate stock=4/8 reconcile=8/8 startup_failures=4->0'
  'scenario=interference stock=0/8 aware=8/8'
  'scenario=ledger instantaneous=9.51pp cumulative=1.19pp'
  'scenario=real-gap H=0..6144 gap=1088+H spearman=1.0'
  'H=0MiB gap=1088MiB'
  'H=6144MiB gap=7232MiB'
)

status=0
for line in "${expected[@]}"; do
  if ! printf '%s\n' "$output" | grep -Fq -- "$line"; then
    printf 'demo: missing expected line: %s\n' "$line" >&2
    status=1
  fi
done

if (( status != 0 )); then
  echo "demo: reference output drifted from the documented numbers" >&2
fi

exit "$status"
