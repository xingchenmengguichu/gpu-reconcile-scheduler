#!/usr/bin/env bash
# Validate the observability assets without requiring a cluster.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

py=python
if ! "$py" -c 'import sys' >/dev/null 2>&1; then
  py=python3
fi
"$py" - <<'PY'
import json
import pathlib
import sys

paths = [
    *sorted(pathlib.Path("deploy/dashboards").glob("*.json")),
    pathlib.Path("deploy/observability/admission/snapshot.json"),
    pathlib.Path(".mcp.json.example"),
]
for path in paths:
    with path.open(encoding="utf-8") as handle:
        json.load(handle)
print(f"observability: {len(paths)} JSON file(s) parse")
PY

for file in \
  deploy/observability/docker-compose.yaml \
  deploy/observability/prometheus/prometheus.yml \
  deploy/observability/alertmanager/alertmanager.yml \
  deploy/observability/grafana/provisioning/datasources/datasources.yaml \
  deploy/observability/grafana/provisioning/dashboards/dashboards.yaml \
  deploy/prometheus/rules.yaml \
  deploy/prometheus/rules-core.yaml \
  deploy/prometheus/recording.yaml \
  deploy/prometheus/tests/rules_test.yaml; do
  [[ -f "$file" ]] || { echo "observability: missing $file" >&2; exit 1; }
done

if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
  docker compose -f deploy/observability/docker-compose.yaml config >/dev/null
  echo "observability: docker compose config is valid"
else
  echo "observability: docker compose is required but unavailable" >&2
  exit 1
fi

if [[ -f hack/observability-smoke.sh ]]; then
  bash -n hack/observability-smoke.sh
  echo "observability: smoke script syntax is valid"
else
  echo "observability: hack/observability-smoke.sh is missing" >&2
  exit 1
fi

if command -v promtool >/dev/null 2>&1; then
  promtool check rules deploy/prometheus/rules.yaml deploy/prometheus/rules-core.yaml deploy/prometheus/recording.yaml
  (cd deploy/prometheus/tests && promtool test rules rules_test.yaml)
  echo "observability: promtool rules and rule unit tests are valid"
elif command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; then
  docker run --rm \
    -v "$root:/work" -w /work \
    --entrypoint promtool \
    prom/prometheus:v2.55.1@sha256:2659f4c2ebb718e7695cb9b25ffa7d6be64db013daba13e05c875451cf51b0d3 \
    check rules deploy/prometheus/rules.yaml deploy/prometheus/rules-core.yaml deploy/prometheus/recording.yaml
  docker run --rm \
    -v "$root:/work" -w /work/deploy/prometheus/tests \
    --entrypoint promtool \
    prom/prometheus:v2.55.1@sha256:2659f4c2ebb718e7695cb9b25ffa7d6be64db013daba13e05c875451cf51b0d3 \
    test rules rules_test.yaml
  echo "observability: promtool rules and rule unit tests are valid"
else
  echo "observability: promtool or Docker is required but unavailable" >&2
  exit 1
fi
