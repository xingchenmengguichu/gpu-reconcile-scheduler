#!/usr/bin/env bash
# Parse the static workload manifests that are not rendered through Helm or
# kustomize in verify-chart.sh / verify-kustomize.sh and assert their
# securityContext fields. Uses PyYAML so the check is structural, not a grep.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

py=python
if ! "$py" -c 'import sys' >/dev/null 2>&1; then
  py=python3
fi
if ! "$py" -c 'import yaml' >/dev/null 2>&1; then
  echo "verify-manifests: python with PyYAML is required" >&2
  exit 2
fi

"$py" hack/check_security_context.py \
  deploy/dra/daemonset.yaml \
  test/e2e/kind/scheduler.yaml \
  deploy/kustomize/base/deployment.yaml \
  deploy/kustomize/admission/deployment.yaml
