#!/usr/bin/env bash
# Run the local observability stack and verify runtime provisioning, scrape
# targets, recording rules, admission traffic, Grafana routes, and the
# Alertmanager-to-sink delivery path. This is a demo smoke, not a production
# or SLA test. It skips with a notice when Docker is unavailable unless
# REQUIRE_DOCKER=1 is set.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

compose_file="deploy/observability/docker-compose.yaml"
project="gpu-reconcile-observability-smoke"

if ! command -v docker >/dev/null 2>&1 || ! docker info >/dev/null 2>&1; then
  if [[ "${REQUIRE_DOCKER:-0}" == "1" ]]; then
    echo "observability-smoke: docker is unavailable" >&2
    exit 1
  fi
  echo "observability-smoke: docker is unavailable; live smoke skipped"
  exit 0
fi

py=python
if ! "$py" -c 'import sys' >/dev/null 2>&1; then
  py=python3
fi

compose() {
  docker compose -p "$project" -f "$compose_file" "$@"
}

started=0
cleanup() {
  status=$?
  if (( status != 0 )) && (( started == 1 )); then
    compose ps >&2 || true
    compose logs --no-color --tail=80 >&2 || true
  fi
  if (( started == 1 )); then
    compose down -v --remove-orphans >/dev/null 2>&1 || true
  fi
  exit "$status"
}
trap cleanup EXIT

wait_for_url() {
  local name="$1" url="$2" service="$3" attempts="${4:-120}"
  local exited
  for ((i = 0; i < attempts; i++)); do
    exited="$(compose ps --status exited --services 2>/dev/null || true)"
    if grep -Fxq -- "$service" <<<"$exited"; then
      echo "observability-smoke: $service exited before $name was ready" >&2
      compose logs --no-color --tail=80 "$service" >&2 || true
      return 1
    fi
    if curl -fsS --max-time 2 "$url" >/dev/null 2>&1; then
      echo "observability-smoke: $name ready"
      return 0
    fi
    sleep 1
  done
  echo "observability-smoke: timed out waiting for $name at $url" >&2
  return 1
}

compose up -d --build
started=1

wait_for_url "admission" "http://127.0.0.1:8081/healthz" "admission"
wait_for_url "prometheus" "http://127.0.0.1:9091/-/ready" "prometheus"
wait_for_url "alertmanager" "http://127.0.0.1:9093/-/ready" "alertmanager"
wait_for_url "grafana" "http://127.0.0.1:3000/api/health" "grafana"

"$py" - <<'PY'
import json
import time
import urllib.parse
import urllib.request

def get(url):
    with urllib.request.urlopen(url, timeout=5) as response:
        return json.load(response)

# 1. Prometheus has all three scrape targets healthy.
jobs = {"extender", "exporter", "admission"}
deadline = time.time() + 120
health = {}
while time.time() < deadline:
    try:
        targets = get("http://127.0.0.1:9091/api/v1/targets")["data"]["activeTargets"]
        health = {target["labels"].get("job"): target.get("health") for target in targets}
        if all(health.get(job) == "up" for job in jobs):
            break
    except Exception:
        pass
    time.sleep(2)
else:
    raise SystemExit("prometheus targets not up: %r" % (health,))
print("observability-smoke: prometheus targets up: " + ", ".join(sorted(jobs)))

# 2. Every dashboard recording rule is loaded.
rules = get("http://127.0.0.1:9091/api/v1/rules")["data"]["groups"]
records = {
    rule["name"]
    for group in rules
    for rule in group.get("rules", [])
    if rule.get("type") == "recording"
}
expected = {
    "scheduler:extender_request_rate:5m",
    "scheduler:extender_error_ratio:5m",
    "scheduler:reconcile_reject_ratio:5m",
    "scheduler:admission_request_rate:5m",
    "scheduler:admission_error_ratio:5m",
}
missing = expected - records
if missing:
    raise SystemExit("missing recording rules: %s" % sorted(missing))
print("observability-smoke: all recording rules loaded")

# 3. Synthetic admission traffic reaches the API and the admission recording
# rule produces a sample.
deadline = time.time() + 120
last = None
while time.time() < deadline:
    try:
        total = get(
            "http://127.0.0.1:9091/api/v1/query?query="
            + urllib.parse.quote("sum(admission_requests_total)")
        )["data"]["result"]
        recorded = get(
            "http://127.0.0.1:9091/api/v1/query?query="
            + urllib.parse.quote("scheduler:admission_request_rate:5m")
        )["data"]["result"]
        if total and recorded and float(total[0]["value"][1]) > 0:
            print(
                "observability-smoke: admission traffic observed (%s requests)"
                % total[0]["value"][1]
            )
            break
    except Exception as exc:
        last = exc
    time.sleep(2)
else:
    raise SystemExit("admission traffic or recording rule did not appear: %s" % last)

# 4. Grafana has both datasources and the provisioned operations dashboard.
datasources = {item["name"] for item in get("http://127.0.0.1:3000/api/datasources")}
if not {"Prometheus", "Alertmanager"} <= datasources:
    raise SystemExit("grafana datasources = %s" % sorted(datasources))
search = get("http://127.0.0.1:3000/api/search?query=GPU")
uids = {item.get("uid") for item in search}
if "gpu-reconcile-operations" not in uids:
    raise SystemExit("operations dashboard missing from Grafana search: %s" % sorted(uids))
dashboard = get("http://127.0.0.1:3000/api/dashboards/uid/gpu-reconcile-operations")
if not dashboard.get("dashboard"):
    raise SystemExit("operations dashboard body missing")
print("observability-smoke: grafana datasources and operations dashboard provisioned")
PY

# 5. Alertmanager routes a test alert to the alert sink.
curl -fsS -X POST http://127.0.0.1:9093/api/v2/alerts \
  -H 'Content-Type: application/json' \
  -d '[{"labels":{"alertname":"ObservabilitySmoke","severity":"warning","component":"smoke"},"annotations":{"summary":"observability smoke"}}]' >/dev/null
delivered=0
for _ in $(seq 1 60); do
  if compose logs --no-color alert-sink 2>/dev/null | grep -q "alert received: ObservabilitySmoke"; then
    delivered=1
    break
  fi
  sleep 1
done
if [[ "$delivered" != "1" ]]; then
  echo "observability-smoke: Alertmanager did not deliver the test alert to alert-sink" >&2
  exit 1
fi
echo "observability-smoke: Alertmanager delivered test alert to alert-sink"

# 6. Stop the extender and verify the ExtenderDown rule actually fires in
# Prometheus and Alertmanager delivers that fired alert to alert-sink. This
# exercises the scrape-target-down path instead of only posting a synthetic
# alert directly to Alertmanager.
compose stop extender >/dev/null
echo "observability-smoke: extender stopped; waiting for ExtenderDown to fire"
"$py" - <<'PY'
import json
import time
import urllib.request

def get(url):
    with urllib.request.urlopen(url, timeout=5) as response:
        return json.load(response)

deadline = time.time() + 480
state = {}
fired = False
while time.time() < deadline:
    try:
        alerts = get("http://127.0.0.1:9091/api/v1/alerts")["data"]["alerts"]
        state = {}
        for alert in alerts:
            labels = alert.get("labels", {})
            if labels.get("alertname") == "ExtenderDown":
                state["state"] = alert.get("state")
                if alert.get("state") == "firing":
                    fired = True
                    break
        if fired:
            break
    except Exception as exc:
        state["error"] = str(exc)
    time.sleep(2)
if not fired:
    raise SystemExit("ExtenderDown alert did not fire: %r" % (state,))
print("observability-smoke: ExtenderDown alert is firing")
PY

delivered=0
for _ in $(seq 1 120); do
  if compose logs --no-color alert-sink 2>/dev/null | grep -q "alert received: ExtenderDown (firing)"; then
    delivered=1
    break
  fi
  sleep 1
done
if [[ "$delivered" != "1" ]]; then
  echo "observability-smoke: Alertmanager did not deliver ExtenderDown to alert-sink" >&2
  exit 1
fi
echo "observability-smoke: ExtenderDown fired and reached alert-sink"
echo "observability-smoke: passed"
