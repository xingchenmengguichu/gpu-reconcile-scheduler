#!/usr/bin/env bash
# Start a temporary local single-node etcd and run the ETCD_ENDPOINT-gated
# backend and adapter integration tests. No binary, data dir, or credentials
# are committed; everything is created under a temporary directory and removed.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$root"

etcd_bin="${ETCD_BIN:-}"
if [[ -z "$etcd_bin" ]]; then
  etcd_bin="$(command -v etcd || true)"
fi
if [[ -z "$etcd_bin" ]]; then
  echo "etcd binary not found: set ETCD_BIN or install etcd v3.7.x on PATH" >&2
  exit 2
fi

client_port="${ETCD_CLIENT_PORT:-23790}"
peer_port="${ETCD_PEER_PORT:-23800}"
endpoint="http://127.0.0.1:${client_port}"
tmp="$(mktemp -d)"
pid=""

cleanup() {
  if [[ -n "$pid" ]]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT

"$etcd_bin" \
  --name wt79-local \
  --data-dir "$tmp/data" \
  --listen-client-urls "$endpoint" \
  --advertise-client-urls "$endpoint" \
  --listen-peer-urls "http://127.0.0.1:${peer_port}" \
  --initial-advertise-peer-urls "http://127.0.0.1:${peer_port}" \
  --initial-cluster "wt79-local=http://127.0.0.1:${peer_port}" \
  --initial-cluster-state new \
  --log-level error >"$tmp/etcd.log" 2>&1 &
pid=$!

ready=0
for _ in $(seq 1 100); do
  if curl -fsS "${endpoint}/health" >/dev/null 2>&1; then
    ready=1
    break
  fi
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "etcd exited before becoming ready:" >&2
    cat "$tmp/etcd.log" >&2
    exit 1
  fi
  sleep 0.2
done
if [[ "$ready" != 1 ]]; then
  echo "etcd did not become ready at $endpoint:" >&2
  cat "$tmp/etcd.log" >&2
  exit 1
fi
echo "local etcd ready at $endpoint"

go_test_flags="${GO_TEST_FLAGS:--race -count=1}"
(
  cd backends/etcd
  # shellcheck disable=SC2086
  ETCD_ENDPOINT="$endpoint" go test $go_test_flags ./...
)

if [[ "${RUN_ADAPTER_TESTS:-1}" == "1" ]]; then
  (
    cd test/integration/etcd-adapter
    # shellcheck disable=SC2086
    ETCD_ENDPOINT="$endpoint" go test -tags k8s $go_test_flags ./...
  )
fi
