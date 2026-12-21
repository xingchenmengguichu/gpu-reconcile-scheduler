#!/usr/bin/env bash
# Regenerate deterministic experiment outputs into a temporary directory and
# compare them byte-for-byte with the frozen checked-in artifacts. This never
# writes into the repository and never updates frozen files.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail=0
checked=0

run_and_compare() {
  local label="$1" out="$2" frozen="$3"
  shift 3
  if [[ ! -f "$frozen" ]]; then
    echo "evidence-repro: $label missing frozen artifact $frozen" >&2
    fail=1
    return
  fi
  if ! go run "./experiments/$label" "$@" -out "$out"; then
    echo "evidence-repro: $label runner failed" >&2
    fail=1
    return
  fi
  if ! cmp -s "$out" "$frozen"; then
    echo "evidence-repro: $label regenerated output differs from $frozen" >&2
    fail=1
    return
  fi
  checked=$((checked + 1))
  echo "evidence-repro: $label ok"
}

run_and_compare contract-model-v2 "$tmp/contract-model-v2.csv" experiments/contract-model-v2/data/contract-model-v2.csv
run_and_compare contract-model-v3 "$tmp/contract-model-v3.csv" experiments/contract-model-v3/data/contract-model-v3.csv
run_and_compare slice-accounting "$tmp/slice-accounting.csv" experiments/slice-accounting/data/slice-accounting.csv
run_and_compare strict-hard-end "$tmp/strict-hard-end.csv" experiments/strict-hard-end/data/strict-hard-end.csv
run_and_compare lease-identity "$tmp/lease-identity.csv" experiments/lease-identity/data/lease-identity.csv
run_and_compare controller-progress "$tmp/controller-progress.csv" experiments/controller-progress/data/controller-progress.csv
run_and_compare deadline-queue "$tmp/deadline-queue.csv" experiments/deadline-queue/data/deadline-queue.csv
run_and_compare telemetry-queue "$tmp/telemetry-queue.csv" experiments/telemetry-queue/data/telemetry-queue.csv
run_and_compare binding-freshness "$tmp/binding-freshness.csv" experiments/binding-freshness/data/binding-freshness.csv
run_and_compare lifecycle-evidence "$tmp/lifecycle-evidence.csv" experiments/lifecycle-evidence/data/lifecycle-evidence.csv
run_and_compare hold-safe "$tmp/hold-safe.csv" experiments/hold-safe/data/hold-safe.csv
run_and_compare integrated-stress "$tmp/integrated-stress.csv" experiments/integrated-stress/data/integrated-stress.csv

if [[ ! -f experiments/duration-fairness/data/duration-fairness.csv || ! -f experiments/duration-fairness/data/duration-fairness-summary.csv ]]; then
  echo "evidence-repro: duration-fairness frozen artifacts missing" >&2
  fail=1
else
  if ! go run ./experiments/duration-fairness \
    -out "$tmp/duration-fairness.csv" \
    -summary "$tmp/duration-fairness-summary.csv"; then
    echo "evidence-repro: duration-fairness runner failed" >&2
    fail=1
  elif ! cmp -s "$tmp/duration-fairness.csv" experiments/duration-fairness/data/duration-fairness.csv; then
    echo "evidence-repro: duration-fairness raw output differs" >&2
    fail=1
  elif ! cmp -s "$tmp/duration-fairness-summary.csv" experiments/duration-fairness/data/duration-fairness-summary.csv; then
    echo "evidence-repro: duration-fairness summary output differs" >&2
    fail=1
  else
    checked=$((checked + 1))
    echo "evidence-repro: duration-fairness ok"
  fi
fi

if [[ "$fail" != 0 ]]; then
  echo "evidence-repro: FAILED ($checked artifacts verified)" >&2
  exit 1
fi
echo "evidence-repro: all $checked deterministic artifacts reproduced byte-for-byte"
