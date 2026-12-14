#!/usr/bin/env bash
# Check that every reference scenario line is printed by the simulator and
# appears in the README files and in the evidence page that owns it.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

go_bin="${GO:-go}"
output="$("$go_bin" run ./cmd/gpu-reconcile-scheduler sim -scenario all)"
status=0

check_file() {
  local file="$1" line="$2"
  if ! grep -Fq -- "$line" "$file"; then
    echo "docs: $file is missing: $line" >&2
    status=1
  fi
}

while IFS= read -r line; do
  [[ -z "$line" ]] && continue
  if ! printf '%s\n' "$output" | grep -Fq -- "$line"; then
    echo "docs: simulator output is missing: $line" >&2
    status=1
  fi
  if [[ "$line" == scenario=* ]]; then
    check_file README.md "$line"
    check_file README.zh-CN.md "$line"
    case "$line" in
      scenario=reconcile-gate*) check_file evidence/reconcile-gate.md "$line" ;;
      scenario=interference*) check_file evidence/interference-placement.md "$line" ;;
      scenario=reclaim*) check_file evidence/idle-reclaim.md "$line" ;;
      scenario=ledger*) check_file evidence/governance-ledger.md "$line" ;;
      scenario=real-gap*) check_file evidence/real-gap-anchor.md "$line" ;;
      scenario=dense*) check_file evidence/dense-packing.md "$line" ;;
    esac
  fi
done < hack/expected-demo.txt

if (( status == 0 )); then
  echo "docs: reference lines match the simulator, the READMEs, and the evidence pages"
fi

if ! cmp -s pkg/scenarios/data/real-gap.csv experiments/real-gap-anchor/data/real-gap.csv; then
  echo "docs: the embedded real-gap.csv and the experiment data file differ" >&2
  status=1
fi
exit "$status"
