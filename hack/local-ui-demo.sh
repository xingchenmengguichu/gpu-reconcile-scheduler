#!/usr/bin/env bash
# Run a local read-only panel demo on loopback with no cluster and no GPU.
# Builds the binary, starts a single-writer admission API with a synthetic
# multi-card snapshot, seeds active, released, and pending leases through the
# local admission API, then starts the read-only panel.
#
# The panel and admission bind loopback only. The admission read_only token is
# written to a 0600 token file and only its path is printed; token values are
# never printed. Temporary processes and files are removed on exit.
#
# Environment:
#   ADMISSION_PORT, PANEL_PORT   optional loopback ports (default: free ports)
#   LOCAL_UI_DEMO_NO_WAIT=1      run the checks and exit instead of waiting
#
# The cards and events panel views require the admission GET /cards and
# GET /events endpoints. This script checks both and exits with a clear error
# when the admission server does not expose them.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

go_bin="${GO:-go}"
for tool in "$go_bin" curl; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "local-ui-demo: missing required tool: $tool" >&2
    exit 1
  fi
done

tmp="$(mktemp -d)"
chmod 700 "$tmp" 2>/dev/null || true
umask 077
serve_pid=""
panel_pid=""

cleanup() {
  local status=$?
  case "$status" in
    0|130|143) ;;
    *)
      if [ -n "$panel_pid" ] && [ -f "$tmp/panel.log" ]; then
        echo "local-ui-demo: panel log (tail):" >&2
        tail -n 30 "$tmp/panel.log" >&2 || true
      fi
      if [ -n "$serve_pid" ] && [ -f "$tmp/serve.log" ]; then
        echo "local-ui-demo: admission log (tail):" >&2
        tail -n 30 "$tmp/serve.log" >&2 || true
      fi
      ;;
  esac
  if [ -n "$panel_pid" ]; then
    kill "$panel_pid" >/dev/null 2>&1 || true
    wait "$panel_pid" >/dev/null 2>&1 || true
  fi
  if [ -n "$serve_pid" ]; then
    kill "$serve_pid" >/dev/null 2>&1 || true
    wait "$serve_pid" >/dev/null 2>&1 || true
  fi
  rm -rf "$tmp"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

fail() {
  echo "local-ui-demo: $1" >&2
  exit 1
}

free_port() {
  local port=""
  if command -v python3 >/dev/null 2>&1; then
    port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()' 2>/dev/null || true)"
  fi
  if [ -z "$port" ] && command -v python >/dev/null 2>&1; then
    port="$(python -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()' 2>/dev/null || true)"
  fi
  if [ -z "$port" ]; then
    port="$((20000 + RANDOM % 20000))"
  fi
  printf '%s\n' "$port"
}

validate_port() {
  local name="$1" value="$2"
  case "$value" in
    ''|*[!0-9]*) fail "$name must be a numeric TCP port" ;;
  esac
  if (( value < 1 || value > 65535 )); then
    fail "$name must be between 1 and 65535"
  fi
}

admission_port="${ADMISSION_PORT:-$(free_port)}"
panel_port="${PANEL_PORT:-$(free_port)}"
validate_port ADMISSION_PORT "$admission_port"
validate_port PANEL_PORT "$panel_port"
while [ "$panel_port" = "$admission_port" ]; do
  if [ -n "${PANEL_PORT:-}" ]; then
    fail "PANEL_PORT must differ from ADMISSION_PORT"
  fi
  panel_port="$(free_port)"
done

serve_addr="127.0.0.1:$admission_port"
panel_addr="127.0.0.1:$panel_port"

new_token() {
  local value=""
  value="$(od -An -N16 -tx1 /dev/urandom 2>/dev/null | tr -d ' \r\n' || true)"
  if [ -z "$value" ]; then
    value="localdemo${RANDOM}${RANDOM}${RANDOM}"
  fi
  printf '%s\n' "$value"
}

now_millis() {
  local value=""
  if command -v python3 >/dev/null 2>&1; then
    value="$(python3 -c 'import time; print(int(time.time()*1000))' 2>/dev/null || true)"
  fi
  if [ -z "$value" ] && command -v python >/dev/null 2>&1; then
    value="$(python -c 'import time; print(int(time.time()*1000))' 2>/dev/null || true)"
  fi
  if [ -z "$value" ]; then
    value="$(date +%s%3N 2>/dev/null || true)"
    case "$value" in
      ''|*[!0-9]*) value="" ;;
    esac
  fi
  if [ -z "$value" ]; then
    value="$(( $(date +%s) * 1000 ))"
  fi
  printf '%s\n' "$value"
}

owner_token="$(new_token)"
observer_token="$(new_token)"
reader_token="$(new_token)"
token_file="$tmp/panel-token"
printf '%s\n' "$reader_token" >"$token_file"
chmod 600 "$token_file"
owner_curl="$tmp/owner.curl"
observer_curl="$tmp/observer.curl"
printf 'header = "Authorization: Bearer %s"\n' "$owner_token" >"$owner_curl"
printf 'header = "Authorization: Bearer %s"\n' "$observer_token" >"$observer_curl"
chmod 600 "$owner_curl" "$observer_curl"

goos="$("$go_bin" env GOOS)"
bin="$tmp/gpu-reconcile-scheduler"
if [ "$goos" = "windows" ]; then
  bin="$bin.exe"
fi
if ! "$go_bin" build -o "$bin" ./cmd/gpu-reconcile-scheduler; then
  fail "build failed"
fi

snapshot_now="$(now_millis)"
declared_at="$((snapshot_now - 1000))"
cat >"$tmp/snapshot.json" <<EOF
{
  "sampled_at_millis": $snapshot_now,
  "cards": [
    {
      "id": "node-a/card-gpu0", "node": "node-a", "uuid": "demo-gpu-0001", "pci_address": "0000:01:00.0",
      "form": "timeslice", "slice_count": 4, "used_slices": 0, "memory_mib": 16384,
      "free_mib": 12288, "used_mib": 4096, "declared_free_mib": 14336,
      "declared_source": "allocator", "allocator_id": "demo-allocator", "allocator_epoch": 1,
      "allocator_sequence": 1, "declared_sampled_at_millis": $declared_at
    },
    {
      "id": "node-a/card-gpu1", "node": "node-a", "uuid": "demo-gpu-0002", "pci_address": "0000:02:00.0",
      "form": "timeslice", "slice_count": 4, "used_slices": 0, "memory_mib": 16384,
      "free_mib": 16384, "used_mib": 0, "declared_free_mib": 16384,
      "declared_source": "allocator", "allocator_id": "demo-allocator", "allocator_epoch": 1,
      "allocator_sequence": 2, "declared_sampled_at_millis": $declared_at
    },
    {
      "id": "node-a/card-gpu2", "node": "node-a", "uuid": "demo-gpu-0003", "pci_address": "0000:03:00.0",
      "form": "timeslice", "slice_count": 2, "used_slices": 0, "memory_mib": 8192,
      "free_mib": 6144, "used_mib": 2048, "declared_free_mib": 6144,
      "declared_source": "allocator", "allocator_id": "demo-allocator", "allocator_epoch": 1,
      "allocator_sequence": 3, "declared_sampled_at_millis": $declared_at
    }
  ]
}
EOF

cat >"$tmp/callers.json" <<EOF
{
  "callers": [
    {"name": "demo-owner", "token": "$owner_token"},
    {"name": "demo-observer", "token": "$observer_token", "evidence_observer": true},
    {"name": "demo-reader", "token": "$reader_token", "read_only": true}
  ]
}
EOF
chmod 600 "$tmp/callers.json"

cat >"$tmp/node-zones.json" <<'EOF'
{"zones":{"node-a":"zone-a"}}
EOF

"$bin" serve \
  -addr "$serve_addr" \
  -journal "$tmp/journal.json" \
  -telemetry-snapshot "$tmp/snapshot.json" \
  -node-zones-file "$tmp/node-zones.json" \
  -auth-config "$tmp/callers.json" \
  -audit-log "$tmp/audit.jsonl" \
  -max-age 1h \
  -evidence-max-age 300s \
  -max-live-leases-per-card 1 \
  -idle-after 0 \
  -interval 1s \
  -margin-mib 512 >"$tmp/serve.log" 2>&1 &
serve_pid=$!

wait_http() {
  local url="$1" label="$2" pid="$3" attempts="${4:-120}"
  local index
  for ((index = 0; index < attempts; index++)); do
    if curl -fsS --max-time 2 "$url" >/dev/null 2>&1; then
      return 0
    fi
    if ! kill -0 "$pid" 2>/dev/null; then
      echo "local-ui-demo: process exited before $label was ready" >&2
      return 1
    fi
    sleep 0.1
  done
  echo "local-ui-demo: timed out waiting for $label at $url" >&2
  return 1
}

wait_http "http://$serve_addr/readyz" "admission readiness" "$serve_pid"

api_post() {
  local curl_cfg="$1" path="$2" body="$3" out="$4"
  local status
  status="$(curl -sS -o "$out" -w '%{http_code}' -K "$curl_cfg" -H 'Content-Type: application/json' --data-binary @"$body" "http://$serve_addr$path")"
  if [ "$status" != "200" ]; then
    echo "local-ui-demo: POST $path returned HTTP $status: $(cat "$out")" >&2
    return 1
  fi
}

lease_id_from() {
  local file="$1" id
  id="$(grep -o '"id":"[^"]*"' "$file" | head -n 1 | sed 's/^"id":"//;s/"$//')"
  if [ -z "$id" ]; then
    echo "local-ui-demo: could not parse lease id from $file" >&2
    return 1
  fi
  printf '%s\n' "$id"
}

cat >"$tmp/reserve-active.json" <<'EOF'
{"pod":{"id":"demo-pod-active","pod_uid":"demo-uid-active","slices":1,"memory_mib":1024,"tenant":"demo"},"card_id":"node-a/card-gpu0","node":"node-a","request_id":"demo-reserve-active"}
EOF
api_post "$owner_curl" "/reserve" "$tmp/reserve-active.json" "$tmp/reserve-active.out"
lease_active="$(lease_id_from "$tmp/reserve-active.out")"
cat >"$tmp/activate-active.json" <<EOF
{"lease_id":"$lease_active","request_id":"demo-activate-active"}
EOF
api_post "$owner_curl" "/activate" "$tmp/activate-active.json" "$tmp/activate-active.out"
grep -Fq '"state":"active"' "$tmp/activate-active.out" || fail "active lease did not reach active"

cat >"$tmp/reserve-released.json" <<'EOF'
{"pod":{"id":"demo-pod-released","pod_uid":"demo-uid-released","slices":1,"memory_mib":1024,"tenant":"demo"},"card_id":"node-a/card-gpu1","node":"node-a","request_id":"demo-reserve-released"}
EOF
api_post "$owner_curl" "/reserve" "$tmp/reserve-released.json" "$tmp/reserve-released.out"
lease_released="$(lease_id_from "$tmp/reserve-released.out")"
cat >"$tmp/activate-released.json" <<EOF
{"lease_id":"$lease_released","request_id":"demo-activate-released"}
EOF
api_post "$owner_curl" "/activate" "$tmp/activate-released.json" "$tmp/activate-released.out"
grep -Fq '"state":"active"' "$tmp/activate-released.out" || fail "released lease did not reach active"
complete_now="$(now_millis)"
cat >"$tmp/complete-released.json" <<EOF
{"lease_id":"$lease_released","request_id":"demo-complete-released","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":$complete_now,"pod_gone_at_millis":$complete_now,"device_released_at_millis":$complete_now,"lease_id":"$lease_released","pod_uid":"demo-uid-released","card_id":"node-a/card-gpu1","node":"node-a"}}
EOF
api_post "$observer_curl" "/complete" "$tmp/complete-released.json" "$tmp/complete-released.out"
grep -Fq '"state":"released"' "$tmp/complete-released.out" || fail "completed lease did not reach released"

cat >"$tmp/reserve-pending.json" <<'EOF'
{"pod":{"id":"demo-pod-pending","pod_uid":"demo-uid-pending","slices":1,"memory_mib":512,"tenant":"demo"},"card_id":"node-a/card-gpu2","node":"node-a","request_id":"demo-reserve-pending"}
EOF
api_post "$owner_curl" "/reserve" "$tmp/reserve-pending.json" "$tmp/reserve-pending.out"
grep -Fq '"state":"pending"' "$tmp/reserve-pending.out" || fail "pending lease did not reach pending"

operations_log="$tmp/operations.jsonl"
"$bin" catalog \
  -admission-url "http://$serve_addr" \
  -token-file "$token_file" \
  -operations-log "$operations_log" \
  -actor local-demo \
  -role operator >"$tmp/catalog-cli.txt"

"$bin" panel \
  -listen "$panel_addr" \
  -admission-url "http://$serve_addr" \
  -token-file "$token_file" \
  -operations-log "$operations_log" \
  -component "admission=http://$serve_addr" \
  -timeout 5s >"$tmp/panel.log" 2>&1 &
panel_pid=$!

wait_http "http://$panel_addr/healthz" "panel readiness" "$panel_pid"

check_view_available() {
  local name="$1" out="$tmp/check-$1.json" status
  status="$(curl -sS -o "$out" -w '%{http_code}' "http://$panel_addr/api/$name")"
  if [ "$status" != "200" ]; then
    echo "local-ui-demo: panel /api/$name returned HTTP $status: $(cat "$out")" >&2
    return 1
  fi
  if grep -Fq '"available":false' "$out"; then
    echo "local-ui-demo: admission GET /$name is not available; the card, catalog, topology, and event views require the matching read-only admission endpoints." >&2
    echo "local-ui-demo: rerun this script after the read-only admission endpoints are integrated." >&2
    return 1
  fi
}

if ! check_view_available cards; then
  exit 1
fi
if ! check_view_available catalog; then
  exit 1
fi
if ! check_view_available events; then
  exit 1
fi
if ! check_view_available topology; then
  exit 1
fi
if ! check_view_available operations; then
  exit 1
fi
curl -fsS "http://$panel_addr/api/operations" >"$tmp/operations.json"
grep -Fq '"source":"cli"' "$tmp/operations.json" || fail "operations did not include the CLI catalog record"
grep -Fq '"action":"catalog.query"' "$tmp/operations.json" || fail "operations did not include the CLI catalog action"
grep -Fq '"source":"api"' "$tmp/operations.json" || fail "operations did not include API audit records"
curl -fsS "http://$panel_addr/api/catalog" >"$tmp/catalog.json"
grep -Fq '"total":3' "$tmp/catalog.json" || fail "catalog did not report 3 cards"
curl -fsS "http://$panel_addr/api/topology" >"$tmp/topology.json"
grep -Fq '"node_count":1' "$tmp/topology.json" || fail "topology did not report 1 node"
grep -Fq '"zone_count":1' "$tmp/topology.json" || fail "topology did not report 1 zone"

curl -fsS "http://$panel_addr/api/overview" >"$tmp/overview.json"
grep -Fq '"live":2' "$tmp/overview.json" || fail "overview did not report 2 live leases"
grep -Fq '"terminal":1' "$tmp/overview.json" || fail "overview did not report 1 terminal lease"
curl -fsS "http://$panel_addr/api/components" >"$tmp/components.json"
grep -Fq '"name":"admission"' "$tmp/components.json" || fail "component readiness did not include admission"

echo "local-ui-demo: panel is ready at http://$panel_addr/"
echo "local-ui-demo: admission is listening at http://$serve_addr (loopback only)"
echo "local-ui-demo: seeded 3 cards and 3 leases (1 active, 1 pending, 1 released)"
echo "local-ui-demo: reader token file: $token_file (value not printed; removed on exit)"
echo "local-ui-demo: temporary directory: $tmp"

if [ "${LOCAL_UI_DEMO_NO_WAIT:-0}" = "1" ]; then
  echo "local-ui-demo: checks passed; exiting because LOCAL_UI_DEMO_NO_WAIT=1"
  exit 0
fi

echo "local-ui-demo: open the panel URL above; press Ctrl-C to stop and remove temporary files."
wait "$panel_pid"
