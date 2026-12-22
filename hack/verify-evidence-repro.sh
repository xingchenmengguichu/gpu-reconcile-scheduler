#!/usr/bin/env bash
# Regenerate deterministic experiment outputs into a temporary directory and
# compare them byte-for-byte with the frozen checked-in artifacts. This never
# writes into the repository and never updates frozen files. Timing, live
# cluster, host-measurement, input-driven, and upstream-only experiments are
# classified in experiments/README.md and intentionally excluded here.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail=0
checked=0

compare_file() {
  local label="$1" generated="$2" frozen="$3"
  if [[ ! -f "$frozen" ]]; then
    echo "evidence-repro: $label missing frozen artifact $frozen" >&2
    fail=1
    return
  fi
  if [[ ! -f "$generated" ]]; then
    echo "evidence-repro: $label did not generate $generated" >&2
    fail=1
    return
  fi
  if ! cmp -s "$generated" "$frozen"; then
    echo "evidence-repro: $label regenerated output differs from $frozen" >&2
    fail=1
    return
  fi
  checked=$((checked + 1))
  echo "evidence-repro: $label ok"
}

run_and_compare() {
  local label="$1" out="$2" frozen="$3"
  shift 3
  if ! go run "./experiments/$label" "$@" -out "$out"; then
    echo "evidence-repro: $label runner failed" >&2
    fail=1
    return
  fi
  compare_file "$label" "$out" "$frozen"
}

run_and_compare contract-model "$tmp/contract-model.csv" experiments/contract-model/data/contract-model.csv
run_and_compare contract-model-v2 "$tmp/contract-model-v2.csv" experiments/contract-model-v2/data/contract-model-v2.csv
run_and_compare contract-model-v3 "$tmp/contract-model-v3.csv" experiments/contract-model-v3/data/contract-model-v3.csv
run_and_compare contract-model-v4 "$tmp/contract-model-v4.csv" experiments/contract-model-v4/data/contract-model-v4.csv
run_and_compare contract-model-v5 "$tmp/contract-model-v5.csv" experiments/contract-model-v5/data/contract-model-v5.csv
run_and_compare contract-model-v6 "$tmp/contract-model-v6.csv" experiments/contract-model-v6/data/contract-model-v6.csv
run_and_compare contract-model-v7 "$tmp/contract-model-v7.csv" experiments/contract-model-v7/data/contract-model-v7.csv
run_and_compare contract-refinement "$tmp/contract-refinement.csv" experiments/contract-refinement/data/contract-refinement.csv
run_and_compare contract-refinement-v2 "$tmp/contract-refinement-v2.csv" experiments/contract-refinement-v2/data/contract-refinement-v2.csv
run_and_compare contract-refinement-v3 "$tmp/contract-refinement-v3.csv" experiments/contract-refinement-v3/data/contract-refinement-v3.csv
run_and_compare contract-refinement-v4 "$tmp/contract-refinement-v4.csv" experiments/contract-refinement-v4/data/contract-refinement-v4.csv
run_and_compare contract-closure-matrix "$tmp/contract-closure-matrix.csv" experiments/contract-closure-matrix/data/contract-closure-matrix.csv
run_and_compare slice-accounting "$tmp/slice-accounting.csv" experiments/slice-accounting/data/slice-accounting.csv
run_and_compare slice-accounting-e2e "$tmp/slice-accounting-e2e.csv" experiments/slice-accounting-e2e/data/slice-accounting-e2e.csv
run_and_compare provider-profile-cdi "$tmp/provider-profile-cdi.csv" experiments/provider-profile-cdi/data/provider-profile-cdi.csv
run_and_compare strict-hard-end "$tmp/strict-hard-end.csv" experiments/strict-hard-end/data/strict-hard-end.csv
run_and_compare lease-identity "$tmp/lease-identity.csv" experiments/lease-identity/data/lease-identity.csv
run_and_compare controller-progress "$tmp/controller-progress.csv" experiments/controller-progress/data/controller-progress.csv
run_and_compare deadline-queue "$tmp/deadline-queue.csv" experiments/deadline-queue/data/deadline-queue.csv
run_and_compare telemetry-queue "$tmp/telemetry-queue.csv" experiments/telemetry-queue/data/telemetry-queue.csv
run_and_compare binding-freshness "$tmp/binding-freshness.csv" experiments/binding-freshness/data/binding-freshness.csv
run_and_compare lifecycle-evidence "$tmp/lifecycle-evidence.csv" experiments/lifecycle-evidence/data/lifecycle-evidence.csv
run_and_compare hold-safe "$tmp/hold-safe.csv" experiments/hold-safe/data/hold-safe.csv
run_and_compare integrated-stress "$tmp/integrated-stress.csv" experiments/integrated-stress/data/integrated-stress.csv
run_and_compare dense-capacity "$tmp/dense-capacity.csv" experiments/dense-capacity/data/dense-capacity.csv
run_and_compare dense-sensitivity "$tmp/dense-sensitivity.csv" experiments/dense-sensitivity/data/dense-sensitivity.csv
run_and_compare gap-sweep "$tmp/gap-sweep.csv" experiments/gap-sweep/data/gap-sweep.csv
run_and_compare recovery-comparison "$tmp/recovery-comparison.csv" experiments/recovery-comparison/data/recovery-comparison.csv
run_and_compare telemetry-noise "$tmp/telemetry-noise.csv" experiments/telemetry-noise/data/telemetry-noise.csv -run 1

if ! go run ./experiments/comparison-matrix \
  -out "$tmp/comparison-matrix.csv" \
  -summary "$tmp/comparison-matrix-summary.csv"; then
  echo "evidence-repro: comparison-matrix runner failed" >&2
  fail=1
else
  compare_file "comparison-matrix" "$tmp/comparison-matrix.csv" experiments/comparison-matrix/data/comparison-matrix.csv
  compare_file "comparison-matrix summary" "$tmp/comparison-matrix-summary.csv" experiments/comparison-matrix/data/comparison-matrix-summary.csv
fi

if ! go run ./experiments/gate-sensitivity \
  -out "$tmp/gate-sensitivity.csv" \
  -weight-out "$tmp/weight-sensitivity.csv"; then
  echo "evidence-repro: gate-sensitivity runner failed" >&2
  fail=1
else
  compare_file "gate-sensitivity" "$tmp/gate-sensitivity.csv" experiments/gate-sensitivity/data/gate-sensitivity.csv
  compare_file "gate-sensitivity weight" "$tmp/weight-sensitivity.csv" experiments/gate-sensitivity/data/weight-sensitivity.csv
fi

if ! go run ./experiments/ledger-wiring \
  -out "$tmp/ledger-wiring.csv" \
  -summary "$tmp/ledger-wiring-summary.csv"; then
  echo "evidence-repro: ledger-wiring runner failed" >&2
  fail=1
else
  compare_file "ledger-wiring" "$tmp/ledger-wiring.csv" experiments/ledger-wiring/data/ledger-wiring.csv
  compare_file "ledger-wiring summary" "$tmp/ledger-wiring-summary.csv" experiments/ledger-wiring/data/ledger-wiring-summary.csv
fi

if ! go run ./experiments/reservation-ablation \
  -out "$tmp/reservation-ablation.csv" \
  -runs-out "$tmp/reservation-ablation-runs.csv" \
  -reclaim-out "$tmp/reservation-ablation-reclaim.csv"; then
  echo "evidence-repro: reservation-ablation runner failed" >&2
  fail=1
else
  compare_file "reservation-ablation" "$tmp/reservation-ablation.csv" experiments/reservation-ablation/data/reservation-ablation.csv
  compare_file "reservation-ablation runs" "$tmp/reservation-ablation-runs.csv" experiments/reservation-ablation/data/reservation-ablation-runs.csv
  compare_file "reservation-ablation reclaim" "$tmp/reservation-ablation-reclaim.csv" experiments/reservation-ablation/data/reservation-ablation-reclaim.csv
fi

# The scale-10k latency CSV records wall-clock samples, architecture, and CPU
# metadata and is intentionally not byte-reproducible. The trace CSV is.
if ! go run ./experiments/scale-10k \
  -run 1 \
  -out "$tmp/scale-10k.csv" \
  -latency-out "$tmp/scale-10k-latency.csv"; then
  echo "evidence-repro: scale-10k runner failed" >&2
  fail=1
else
  compare_file "scale-10k trace" "$tmp/scale-10k.csv" experiments/scale-10k/data/scale-10k.csv
fi

if ! (cd plugins/kube-scheduler && CONTROLLER_LOOP_OUT=stdout go test -v -count=1 -run '^TestControllerLoopMatrix$' ./cmd/reservation-controller) \
  | awk '/^BEGIN_CONTROLLER_LOOP_CSV$/{inside=1;next} /^END_CONTROLLER_LOOP_CSV$/{inside=0} inside' >"$tmp/controller-loop.csv"; then
  echo "evidence-repro: controller-loop runner failed" >&2
  fail=1
else
  compare_file "controller-loop" "$tmp/controller-loop.csv" experiments/controller-loop/data/controller-loop.csv
fi

if ! (cd plugins/kube-scheduler && CONTROLLER_RESTART_OUT=stdout go test -v -count=1 -run '^TestControllerAdmissionRestartMatrix$' ./cmd/reservation-controller) \
  | awk '/^BEGIN_CONTROLLER_RESTART_CSV$/{inside=1;next} /^END_CONTROLLER_RESTART_CSV$/{inside=0} inside' >"$tmp/controller-admission-restart.csv"; then
  echo "evidence-repro: controller-admission-restart runner failed" >&2
  fail=1
else
  compare_file "controller-admission-restart" "$tmp/controller-admission-restart.csv" experiments/controller-admission-restart/data/controller-admission-restart.csv
fi

if ! (cd plugins/kube-scheduler && CONTROLLER_RESTART_V2_OUT=stdout go test -v -tags k8s -count=1 -run '^TestControllerAdmissionRestartV2Matrix$' ./cmd/reservation-controller) \
  | awk '/^BEGIN_CONTROLLER_RESTART_V2_CSV$/{inside=1;next} /^END_CONTROLLER_RESTART_V2_CSV$/{inside=0} inside' >"$tmp/controller-admission-restart-v2.csv"; then
  echo "evidence-repro: controller-admission-restart-v2 runner failed" >&2
  fail=1
else
  compare_file "controller-admission-restart-v2" "$tmp/controller-admission-restart-v2.csv" experiments/controller-admission-restart-v2/data/controller-admission-restart-v2.csv
fi

if ! (cd plugins/kube-scheduler && CONTROLLER_RESET_FAULT_OUT=stdout go test -v -tags k8s -count=1 -run '^TestControllerResetFaultMatrix$' ./cmd/reservation-controller) \
  | awk '/^BEGIN_CONTROLLER_RESET_FAULT_CSV$/{inside=1;next} /^END_CONTROLLER_RESET_FAULT_CSV$/{inside=0} inside' >"$tmp/controller-reset-faults.csv"; then
  echo "evidence-repro: controller-reset-faults runner failed" >&2
  fail=1
else
  compare_file "controller-reset-faults" "$tmp/controller-reset-faults.csv" experiments/controller-reset-faults/data/controller-reset-faults.csv
fi

if [[ ! -f experiments/duration-fairness/data/duration-fairness.csv || ! -f experiments/duration-fairness/data/duration-fairness-summary.csv ]]; then
  echo "evidence-repro: duration-fairness frozen artifacts missing" >&2
  fail=1
else
  if ! go run ./experiments/duration-fairness \
    -out "$tmp/duration-fairness.csv" \
    -summary "$tmp/duration-fairness-summary.csv"; then
    echo "evidence-repro: duration-fairness runner failed" >&2
    fail=1
  else
    compare_file "duration-fairness" "$tmp/duration-fairness.csv" experiments/duration-fairness/data/duration-fairness.csv
    compare_file "duration-fairness summary" "$tmp/duration-fairness-summary.csv" experiments/duration-fairness/data/duration-fairness-summary.csv
  fi
fi

if [[ "$fail" != 0 ]]; then
  echo "evidence-repro: FAILED ($checked artifacts verified)" >&2
  exit 1
fi
echo "evidence-repro: all $checked deterministic artifacts reproduced byte-for-byte"
