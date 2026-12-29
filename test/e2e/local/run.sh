#!/usr/bin/env bash
# Local loopback smoke check: no cluster, no Docker, no external network.
# Builds the binary, starts the extender on loopback with an isolated temporary
# telemetry directory and admin token, pushes a fixture snapshot through
# `telemetry collect`, checks the standard kube-scheduler extender paths plus
# the audit/config/recover commands, and checks the journal-backed `serve`
# admission API on loopback. The temporary directory and child processes are
# always cleaned up.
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
serve_pid=""
cleanup() {
  if [ -n "$extender_pid" ]; then
    kill "$extender_pid" >/dev/null 2>&1 || true
    wait "$extender_pid" >/dev/null 2>&1 || true
  fi
  if [ -n "$serve_pid" ]; then
    kill "$serve_pid" >/dev/null 2>&1 || true
    wait "$serve_pid" >/dev/null 2>&1 || true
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
owner_token="$(od -An -N16 -tx1 /dev/urandom 2>/dev/null | tr -d ' \r\n' || true)"
if [ -z "$owner_token" ]; then
  owner_token="localsmokeowner${RANDOM}${RANDOM}"
fi
observer_token="$(od -An -N16 -tx1 /dev/urandom 2>/dev/null | tr -d ' \r\n' || true)"
if [ -z "$observer_token" ]; then
  observer_token="localsmokeobserver${RANDOM}${RANDOM}"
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
[ "$dra_status" = "200" ] ||
  fail "filter did not pass through DRA claims with HTTP 200: $dra_status $(cat "$tmp/filter-dra.out")"
grep -Fq '"NodeNames":["node-a"]' "$tmp/filter-dra.out" ||
  fail "filter did not pass the DRA-claim pod through: $(cat "$tmp/filter-dra.out")"

curl -fsS -H 'Content-Type: application/json' --data-binary @"$tmp/prioritize.json" \
  "http://$addr/extender/prioritize" >"$tmp/prioritize.out"
grep -Fq '"Host":"node-a"' "$tmp/prioritize.out" ||
  fail "prioritize omitted node-a: $(cat "$tmp/prioritize.out")"

cat >"$tmp/audit.json" <<'EOF'
{
  "cards": [
    {
      "id": "node-a/card-0", "node": "node-a", "slice_count": 4, "used_slices": 0,
      "memory_mib": 4096, "declared_free_mib": 4096, "measured_free_mib": 4096,
      "measured_used_mib": 0, "sensitive_used_mib": 0,
      "measured_at_millis": 1000, "stale": false
    }
  ],
  "leases": [],
  "base_declared": {"node-a/card-0": 4096}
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
      "ID": "lease-1", "PodID": "pod-idle", "PodUID": "pod-uid-idle",
      "Placement": {"Node": "node-a", "CardID": "node-a/card-0"},
      "State": "active", "StartMillis": 1000, "EndMillis": 0, "PodBoundMillis": 1000,
      "LastActiveMillis": $idle_ms, "MemoryMiB": 1024, "Slices": 1,
      "Tenant": "", "Sensitive": false
    },
    {
      "ID": "lease-2", "PodID": "pod-live", "PodUID": "pod-uid-live",
      "Placement": {"Node": "node-a", "CardID": "node-a/card-0"},
      "State": "active", "StartMillis": 1000, "EndMillis": 0, "PodBoundMillis": 1000,
      "LastActiveMillis": $live_ms, "MemoryMiB": 1024, "Slices": 1,
      "Tenant": "", "Sensitive": false
    },
    {
      "ID": "lease-3", "PodID": "pod-pending",
      "Placement": {"Node": "node-a", "CardID": "node-a/card-0"},
      "State": "pending", "StartMillis": 1000, "EndMillis": 0,
      "LastActiveMillis": $idle_ms, "MemoryMiB": 1024, "Slices": 1,
      "Tenant": "", "Sensitive": false
    }
  ]
}
EOF
"$bin" recover -journal "$tmp/recover-journal.json" -snapshot "$tmp/snapshot.json" \
  -now-millis "$now_ms" -idle-after 30s -max-age 60s >"$tmp/recover.out"
grep -Fq 'recover: recovered 1 card(s); reclaimed 1 lease(s); remaining 2 live lease(s)' "$tmp/recover.out" ||
  fail "recover did not reclaim only the pending lease: $(cat "$tmp/recover.out")"
grep -Fq 'recover: reclaimed lease-3 pod=pod-pending card=node-a/card-0' "$tmp/recover.out" ||
  fail "recover did not report the pending lease: $(cat "$tmp/recover.out")"
grep -Fq 'recover: live lease-1 pod=pod-idle card=node-a/card-0 state=active' "$tmp/recover.out" ||
  fail "recover reclaimed an active idle lease: $(cat "$tmp/recover.out")"
grep -Fq 'recover: live lease-2 pod=pod-live card=node-a/card-0 state=active' "$tmp/recover.out" ||
  fail "recover did not keep the live lease: $(cat "$tmp/recover.out")"

serve_port="$(free_port)"
while [ "$serve_port" = "$port" ] || [ "$serve_port" = "$admin_port" ]; do
  serve_port="$(free_port)"
done
serve_addr="127.0.0.1:$serve_port"
serve_now_ms="$(( $(date +%s) * 1000 ))"
cat >"$tmp/serve-snapshot.json" <<EOF
{
  "sampled_at_millis": $serve_now_ms,
  "cards": [
    {
      "id": "node-a/card-0", "node": "node-a", "slice_count": 4, "used_slices": 0,
      "memory_mib": 4096, "free_mib": 4096, "used_mib": 0, "declared_free_mib": 4096
    }
  ]
}
EOF
cat >"$tmp/serve-callers.json" <<EOF
{
  "callers": [
    {"name": "smoke-owner", "token": "$owner_token"},
    {"name": "smoke-observer", "token": "$observer_token", "evidence_observer": true}
  ]
}
EOF
"$bin" serve \
  -addr "$serve_addr" \
  -journal "$tmp/serve-journal.json" \
  -audit-log "$tmp/serve-audit.jsonl" \
  -audit-max-bytes 1000 \
  -audit-backups 2 \
  -telemetry-snapshot "$tmp/serve-snapshot.json" \
  -auth-config "$tmp/serve-callers.json" \
  -max-age 300s \
  -margin-mib 0 \
  -require-terminal-evidence=false \
  -interval 1s >"$tmp/serve.log" 2>&1 &
serve_pid=$!

wait_serve_http() {
  local url="$1" label="$2"
  for _ in $(seq 1 100); do
    if curl -fsS --max-time 2 "$url" >/dev/null 2>&1; then
      return 0
    fi
    if ! kill -0 "$serve_pid" 2>/dev/null; then
      echo "local-smoke: serve exited before $label was ready" >&2
      cat "$tmp/serve.log" >&2 || true
      return 1
    fi
    sleep 0.1
  done
  echo "local-smoke: timed out waiting for $label" >&2
  cat "$tmp/serve.log" >&2 || true
  return 1
}
wait_serve_http "http://$serve_addr/healthz" "admission readiness"

cat >"$tmp/admit.json" <<'EOF'
{
  "pod": {"id": "serve-pod-1", "pod_uid": "smoke-pod-uid-1", "slices": 1, "memory_mib": 1024, "tenant": "smoke"},
  "card_id": "node-a/card-0",
  "node": "node-a",
  "request_id": "smoke-admit-1"
}
EOF
curl -fsS -H "Authorization: Bearer $owner_token" -H 'Content-Type: application/json' \
  --data-binary @"$tmp/admit.json" "http://$serve_addr/admit" >"$tmp/admit.out"
grep -Fq '"id":"lease-1"' "$tmp/admit.out" && grep -Fq '"state":"active"' "$tmp/admit.out" ||
  fail "serve admit did not create an active lease: $(cat "$tmp/admit.out")"
curl -fsS -H "Authorization: Bearer $owner_token" -H 'Content-Type: application/json' \
  --data-binary @"$tmp/admit.json" "http://$serve_addr/admit" >"$tmp/admit-replay.out"
grep -Fq '"id":"lease-1"' "$tmp/admit-replay.out" && grep -Fq '"replayed":true' "$tmp/admit-replay.out" ||
  fail "serve idempotent replay did not return the original lease: $(cat "$tmp/admit-replay.out")"

complete_now_ms="$(python -c 'import time; print(int(time.time()*1000))' 2>/dev/null || printf '%s' "$(( $(date +%s) * 1000 ))")"
no_evidence_status="$(curl -sS -o "$tmp/complete-no-evidence.out" -w '%{http_code}' \
  -H "Authorization: Bearer $owner_token" -H 'Content-Type: application/json' \
  --data '{"lease_id":"lease-1","request_id":"smoke-no-evidence"}' "http://$serve_addr/complete")"
[ "$no_evidence_status" = "409" ] &&
  grep -Fq '"code":"terminal_evidence_required"' "$tmp/complete-no-evidence.out" ||
  fail "serve accepted an active-lease complete without terminal evidence: HTTP $no_evidence_status $(cat "$tmp/complete-no-evidence.out")"
owner_evidence="$(cat <<EOF
{"lease_id":"lease-1","request_id":"smoke-owner-self-attest","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":$complete_now_ms,"pod_gone_at_millis":$complete_now_ms,"device_released_at_millis":$complete_now_ms,"lease_id":"lease-1","pod_uid":"smoke-pod-uid-1","card_id":"node-a/card-0","node":"node-a"}}
EOF
)"
owner_attest_status="$(curl -sS -o "$tmp/complete-owner.out" -w '%{http_code}' \
  -H "Authorization: Bearer $owner_token" -H 'Content-Type: application/json' \
  --data "$owner_evidence" "http://$serve_addr/complete")"
[ "$owner_attest_status" = "403" ] &&
  grep -Fq 'evidence observer' "$tmp/complete-owner.out" ||
  fail "serve accepted owner self-attested evidence: HTTP $owner_attest_status $(cat "$tmp/complete-owner.out")"
complete_evidence="$(cat <<EOF
{"lease_id":"lease-1","request_id":"smoke-complete-1","terminal_evidence":{"pod_gone":true,"device_released":true,"observed_at_millis":$complete_now_ms,"pod_gone_at_millis":$complete_now_ms,"device_released_at_millis":$complete_now_ms,"lease_id":"lease-1","pod_uid":"smoke-pod-uid-1","card_id":"node-a/card-0","node":"node-a"}}
EOF
)"
curl -fsS -H "Authorization: Bearer $observer_token" -H 'Content-Type: application/json' \
  --data "$complete_evidence" "http://$serve_addr/complete" >"$tmp/complete.out"
grep -Fq '"state":"released"' "$tmp/complete.out" ||
  fail "serve complete did not release the lease: $(cat "$tmp/complete.out")"
curl -fsS -H "Authorization: Bearer $observer_token" -H 'Content-Type: application/json' \
  --data "$complete_evidence" "http://$serve_addr/complete" >"$tmp/complete-replay.out"
grep -Fq '"state":"released"' "$tmp/complete-replay.out" && grep -Fq '"replayed":true' "$tmp/complete-replay.out" ||
  fail "serve complete replay did not return the released lease: $(cat "$tmp/complete-replay.out")"

curl -fsS -H "Authorization: Bearer $owner_token" "http://$serve_addr/status" >"$tmp/serve-status.out"
grep -Fq '"live":0' "$tmp/serve-status.out" && grep -Fq '"terminal":1' "$tmp/serve-status.out" ||
  fail "serve status did not report the terminal lease: $(cat "$tmp/serve-status.out")"
unauth_status="$(curl -sS -o "$tmp/serve-unauth.out" -w '%{http_code}' "http://$serve_addr/status")"
[ "$unauth_status" = "401" ] ||
  fail "serve accepted an unauthenticated status request with HTTP $unauth_status"
[ -s "$tmp/serve-journal.json" ] ||
  fail "serve did not persist the lease journal"
[ -s "$tmp/serve-audit.jsonl" ] ||
  fail "serve did not write the admission audit log"
[ -s "$tmp/serve-audit.jsonl.1" ] ||
  fail "serve did not rotate the admission audit log at -audit-max-bytes"
cat "$tmp"/serve-audit.jsonl* >"$tmp/serve-audit-all.out"
grep -Fq '"kind":"admit"' "$tmp/serve-audit-all.out" && grep -Fq '"kind":"complete"' "$tmp/serve-audit-all.out" ||
  fail "serve audit log is missing decision events: $(cat "$tmp/serve-audit-all.out")"

kill "$serve_pid" >/dev/null 2>&1 || true
wait "$serve_pid" >/dev/null 2>&1 || true
serve_pid=""
"$bin" backup create \
  -journal "$tmp/serve-journal.json" \
  -audit-log "$tmp/serve-audit.jsonl" \
  -output "$tmp/serve-backup" >"$tmp/backup-create.out"
"$bin" backup verify -input "$tmp/serve-backup" >"$tmp/backup-verify.out"
"$bin" backup restore \
  -input "$tmp/serve-backup" \
  -journal "$tmp/serve-restored-journal.json" \
  -audit-log "$tmp/serve-restored-audit.jsonl" >"$tmp/backup-restore.out"
[ -s "$tmp/serve-restored-journal.json" ] && [ -s "$tmp/serve-restored-audit.jsonl" ] ||
  fail "backup restore did not write the journal/audit pair"

echo "local-smoke: ok (filter admit/reject, DRA pass-through, prioritize, audit, backup, config, recover, serve)"
