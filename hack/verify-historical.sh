#!/usr/bin/env bash
# Historical, non-required verification suite: byte reproduction of frozen
# experiment artifacts, provenance/status/navigation locks, layout and pin
# guards, release helper tests, and chart/kustomize/manifest/observability
# static checks. Active verification is hack/verify-active.sh and make verify.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

go_bin="${GO:-go}"
gofmt_bin="${GOFMT:-gofmt}"

files="$("$gofmt_bin" -l .)"
if [[ -n "$files" ]]; then
  echo "verify-historical: gofmt found unformatted files:" >&2
  printf '%s\n' "$files" >&2
  exit 1
fi

"$go_bin" vet ./...
"$go_bin" test -race ./...

bash hack/verify-evidence-repro.sh
bash hack/verify-docs.sh
bash hack/verify-layout.sh
bash hack/verify-action-pins.sh --self-test
bash hack/verify-action-pins.sh
bash hack/verify-ruleset.sh
bash hack/verify-chart-version.sh
bash hack/verify-image-pins.sh
bash test/release/run.sh
bash hack/verify-chart.sh
bash hack/verify-kustomize.sh
bash hack/verify-manifests.sh
bash hack/verify-observability.sh

echo "verify-historical: historical checks completed"
