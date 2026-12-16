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
  deploy/prometheus/recording.yaml; do
  [[ -f "$file" ]] || { echo "observability: missing $file" >&2; exit 1; }
done

if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
  docker compose -f deploy/observability/docker-compose.yaml config >/dev/null
  echo "observability: docker compose config is valid"
else
  echo "observability: docker compose is unavailable; compose config skipped"
fi

if [[ -f hack/observability-smoke.sh ]]; then
  bash -n hack/observability-smoke.sh
  echo "observability: smoke script syntax is valid"
fi

if command -v promtool >/dev/null 2>&1; then
  promtool check rules deploy/prometheus/rules.yaml deploy/prometheus/rules-core.yaml deploy/prometheus/recording.yaml
  echo "observability: promtool rules are valid"
else
  echo "observability: promtool is unavailable; rule check skipped"
fi
