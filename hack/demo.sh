#!/usr/bin/env bash
# Run the deterministic reference scenarios. Set VERIFY=0 to skip the expected
# line check, or pass a single scenario name (reconcile, interference, reclaim,
# ledger, real-gap) to run just that scenario.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

scenario="${1:-all}"

go_bin="${GO:-go}"
"$go_bin" build ./...
output="$("$go_bin" run ./cmd/gpu-reconcile-scheduler sim -scenario "$scenario")"
printf '%s\n' "$output"

if [[ "$scenario" != "all" ]]; then
  exit 0
fi

if [[ "${VERIFY:-1}" != "1" ]]; then
  exit 0
fi

expected=()
while IFS= read -r line; do
  [[ -n "$line" ]] && expected+=("$line")
done < "$root/hack/expected-demo.txt"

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
