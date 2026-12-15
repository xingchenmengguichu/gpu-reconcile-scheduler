#!/usr/bin/env bash
# Local loopback smoke check: no cluster, no Docker, no external network.
# Builds the binary, starts the extender on loopback with an isolated temporary
# telemetry directory and admin token, pushes a fixture snapshot through
# `telemetry collect`, and checks the standard kube-scheduler extender paths
# plus the audit and config CLI commands. The temporary directory and child
# process are always cleaned up.
#
# Requirements: go, curl, and python/python3 for free-port selection (falls
# back to a high random port if neither is available).
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

go_bin="${GO:-go}"
for tool in "$go_bin" curl; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "local-smoke: missing required tool: $tool" >&2
    exit 1
  fi
done

tmp="$(mktemp -d)"
extender_pid=""
cleanup() {
  if [ -n "$extender_pid" ]; then
    kill "$extender_pid" >/dev/null 2>&1 || true
    wait "$extender_pid" >/dev/null 2>&1 || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT INT TERM

goos="$("$go_bin" env GOOS)"
bin="$tmp/gpu-reconcile-scheduler"
if [ "$goos" = "windows" ]; then
  bin="$bin.exe"
fi
"$go_bin" build -o "$bin" ./cmd/gpu-reconcile-scheduler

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

port="$(free_port)"
admin_port="$(free_port)"
while [ "$admin_port" = "$port" ]; do
  admin_port="$(free_port)"
done
addr="127.0.0.1:$port"
admin_addr="127.0.0.1:$admin_port"

token="$(od -An -N16 -tx1 /dev/urandom 2>/dev/null | tr -d ' \r\n' || true)"
if [ -z "$token" ]; then
  token="localsmoke${RANDOM}${RANDOM}"
fi

mkdir -p "$tmp/telemetry"
printf '0, 4096, 0, 4096\n' >"$tmp/gpu.csv"

"$bin" extender \
  -addr "$addr" \
  -admin-addr "$admin_addr" \
  -admin-token "$token" \
  -telemetry-dir "$tmp/telemetry" \
  -require-telemetry \
  -max-age 60s >"$tmp/extender.log" 2>&1 &
extender_pid=$!

wait_http() {
  local url="$1" label="$2"
  for _ in $(seq 1 100); do
    if curl -fsS --max-time 2 "$url" >/dev/null 2>&1; then
      return 0
    fi
    if ! kill -0 "$extender_pid" 2>/dev/null; then
      echo "local-smoke: extender exited before $label was ready" >&2
      cat "$tmp/extender.log" >&2 || true
      return 1
    fi
    sleep 0.1
  done
  echo "local-smoke: timed out waiting for $label" >&2
  cat "$tmp/extender.log" >&2 || true
  return 1
}

fail() {
  echo "local-smoke: $1" >&2
  exit 1
}

wait_http "http://$admin_addr/healthz" "admin healthz"

EXTENDER_ADMIN_TOKEN="$token" "$bin" telemetry collect \
  -input "$tmp/gpu.csv" \
  -output "$tmp/snapshot.json" \
  -node node-a \
  -slice-count 4 \
  -push-url "http://$admin_addr/admin/telemetry" \
  -push-token-env EXTENDER_ADMIN_TOKEN >"$tmp/collect.log"
wait_http "http://$addr/readyz" "standard extender readiness"

cat >"$tmp/filter-ok.json" <<'EOF'
{
  "Pod": {
    "metadata": {"name": "smoke-gpu", "namespace": "default", "uid": "smoke-1"},
    "spec": {"containers": [{"resources": {"requests": {"nvidia.com/gpu": "1", "nvidia.com/gpumem": "1024"}}}]}
  },
  "NodeNames": ["node-a"]
}
EOF
cat >"$tmp/filter-big.json" <<'EOF'
{
  "Pod": {
    "metadata": {"name": "smoke-big", "namespace": "default", "uid": "smoke-2"},
    "spec": {"containers": [{"resources": {"requests": {"nvidia.com/gpu": "5", "nvidia.com/gpumem": "1024"}}}]}
  },
  "NodeNames": ["node-a"]
}
EOF
cat >"$tmp/filter-dra.json" <<'EOF'
{
  "Pod": {
    "metadata": {"name": "smoke-dra", "namespace": "default", "uid": "smoke-3"},
    "spec": {
      "resourceClaims": [{"name": "gpu"}],
      "containers": [{"resources": {"requests": {"nvidia.com/gpu": "1"}}}]
    }
  },
  "NodeNames": ["node-a"]
}
EOF
cat >"$tmp/prioritize.json" <<'EOF'
{
  "Pod": {
    "metadata": {"name": "smoke-gpu", "namespace": "default", "uid": "smoke-1"},
    "spec": {"containers": [{"resources": {"requests": {"nvidia.com/gpu": "1", "nvidia.com/gpumem": "1024"}}}]}
  },
  "NodeNames": ["node-a"]
}
EOF

curl -fsS -H 'Content-Type: application/json' --data-binary @"$tmp/filter-ok.json" \
  "http://$addr/extender/filter" >"$tmp/filter-ok.out"
grep -Fq '"NodeNames":["node-a"]' "$tmp/filter-ok.out" ||
  fail "filter did not admit node-a: $(cat "$tmp/filter-ok.out")"

curl -fsS -H 'Content-Type: application/json' --data-binary @"$tmp/filter-big.json" \
  "http://$addr/extender/filter" >"$tmp/filter-big.out"
grep -Fq '"FailedNodes":{"node-a":"slices"}' "$tmp/filter-big.out" ||
  fail "filter did not reject the oversized pod with slices: $(cat "$tmp/filter-big.out")"

dra_status="$(curl -sS -o "$tmp/filter-dra.out" -w '%{http_code}' \
  -H 'Content-Type: application/json' --data-binary @"$tmp/filter-dra.json" \
  "http://$addr/extender/filter")"
[ "$dra_status" = "400" ] ||
  fail "filter accepted DRA claims with HTTP $dra_status: $(cat "$tmp/filter-dra.out")"

curl -fsS -H 'Content-Type: application/json' --data-binary @"$tmp/prioritize.json" \
  "http://$addr/extender/prioritize" >"$tmp/prioritize.out"
grep -Fq '"Host":"node-a"' "$tmp/prioritize.out" ||
  fail "prioritize omitted node-a: $(cat "$tmp/prioritize.out")"

cat >"$tmp/audit.json" <<'EOF'
{
  "cards": [
    {
      "id": "card-0", "node": "node-a", "slice_count": 4, "used_slices": 0,
      "memory_mib": 4096, "declared_free_mib": 4096, "measured_free_mib": 4096,
      "measured_used_mib": 0, "sensitive_used_mib": 0,
      "measured_at_millis": 1000, "stale": false
    }
  ],
  "leases": [],
  "base_declared": {"card-0": 4096}
}
EOF
"$bin" audit -input "$tmp/audit.json" >"$tmp/audit.out"
grep -Fq 'audit: clean (1 cards, 0 leases)' "$tmp/audit.out" ||
  fail "audit did not report a clean snapshot: $(cat "$tmp/audit.out")"

cat >"$tmp/config.json" <<'EOF'
{
  "config_version": "v1",
  "cluster": {"nodes": 1, "cards_per_node": 1, "memory_mib": 4096, "slice_count": 4},
  "telemetry": {"max_age": "60s", "sample_interval": "1s"},
  "reconcile": {"enabled": true, "margin_mib": 512},
  "scoring": {"interference_weight": 1.0, "gap_weight": 1.0, "packing_weight": 0.5}
}
EOF
"$bin" config validate -config "$tmp/config.json" >"$tmp/config.out"
grep -Fq '"config_version": "v1"' "$tmp/config.out" ||
  fail "config validate rejected the fixture: $(cat "$tmp/config.out")"

now_ms="$(( $(date +%s) * 1000 + 5000 ))"
idle_ms="$((now_ms - 60000))"
live_ms="$((now_ms - 1000))"
cat >"$tmp/recover-journal.json" <<EOF
{
  "version": 1,
  "leases": [
    {
      "ID": "lease-1", "PodID": "pod-idle",
      "Placement": {"Node": "node-a", "CardID": "card-0"},
      "State": "active", "StartMillis": 1000, "EndMillis": 0,
      "LastActiveMillis": $idle_ms, "MemoryMiB": 1024, "Slices": 1,
      "Tenant": "", "Sensitive": false
    },
    {
      "ID": "lease-2", "PodID": "pod-live",
      "Placement": {"Node": "node-a", "CardID": "card-0"},
      "State": "active", "StartMillis": 1000, "EndMillis": 0,
      "LastActiveMillis": $live_ms, "MemoryMiB": 1024, "Slices": 1,
      "Tenant": "", "Sensitive": false
    }
  ]
}
EOF
"$bin" recover -journal "$tmp/recover-journal.json" -snapshot "$tmp/snapshot.json" \
  -now-millis "$now_ms" -idle-after 30s >"$tmp/recover.out"
grep -Fq 'recover: recovered 1 card(s); reclaimed 1 lease(s); remaining 1 live lease(s)' "$tmp/recover.out" ||
  fail "recover did not reclaim the idle lease: $(cat "$tmp/recover.out")"
grep -Fq 'recover: reclaimed lease-1 pod=pod-idle card=card-0' "$tmp/recover.out" ||
  fail "recover did not report the idle lease: $(cat "$tmp/recover.out")"
grep -Fq 'recover: live lease-2 pod=pod-live card=card-0 state=active' "$tmp/recover.out" ||
  fail "recover did not keep the live lease: $(cat "$tmp/recover.out")"

echo "local-smoke: ok (filter admit/reject, DRA rejection, prioritize, audit, config, recover)"
