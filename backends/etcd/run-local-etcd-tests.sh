#!/usr/bin/env bash
# Start a temporary local single-node etcd (plaintext listener plus an optional
# TLS-only listener with ephemeral certs) and run the ETCD_ENDPOINT /
# ETCD_TLS_ENDPOINT-gated backend and adapter integration tests. No binary,
# data dir, or credentials are committed; everything is created under a
# temporary directory and removed.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$root"

# Git Bash/MSYS rewrites arguments starting with "/" into Windows paths; keep
# OpenSSL's "/CN=..." subject arguments intact while leaving file paths alone.
export MSYS2_ARG_CONV_EXCL="${MSYS2_ARG_CONV_EXCL:-}${MSYS2_ARG_CONV_EXCL:+;}/CN="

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
tls_client_port="${ETCD_TLS_CLIENT_PORT:-23792}"
endpoint="http://127.0.0.1:${client_port}"
tls_endpoint="https://127.0.0.1:${tls_client_port}"
tmp="$(mktemp -d)"
pid=""
tls_enabled=0

cleanup() {
  if [[ -n "$pid" ]]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT

if command -v openssl >/dev/null 2>&1; then
  mkdir -p "$tmp/tls"
  openssl req -x509 -newkey rsa:2048 -nodes \
    -keyout "$tmp/tls/ca.key" -out "$tmp/tls/ca.crt" \
    -days 2 -sha256 -subj "/CN=gpu-reconcile-local-etcd-ca" \
    -addext "basicConstraints=critical,CA:TRUE" \
    -addext "keyUsage=critical,keyCertSign,cRLSign" >/dev/null 2>&1
  openssl req -newkey rsa:2048 -nodes \
    -keyout "$tmp/tls/server.key" -out "$tmp/tls/server.csr" \
    -subj "/CN=127.0.0.1" >/dev/null 2>&1
  printf '%s\n' \
    'basicConstraints=CA:FALSE' \
    'keyUsage=critical,digitalSignature,keyEncipherment' \
    'extendedKeyUsage=serverAuth' \
    'subjectAltName=IP:127.0.0.1,DNS:localhost' >"$tmp/tls/server.ext"
  openssl x509 -req -in "$tmp/tls/server.csr" \
    -CA "$tmp/tls/ca.crt" -CAkey "$tmp/tls/ca.key" -set_serial 1001 \
    -days 2 -sha256 -extfile "$tmp/tls/server.ext" \
    -out "$tmp/tls/server.crt" >/dev/null 2>&1
  openssl req -newkey rsa:2048 -nodes \
    -keyout "$tmp/tls/client.key" -out "$tmp/tls/client.csr" \
    -subj "/CN=gpu-reconcile-local-etcd-client" >/dev/null 2>&1
  printf '%s\n' \
    'basicConstraints=CA:FALSE' \
    'keyUsage=critical,digitalSignature' \
    'extendedKeyUsage=clientAuth' >"$tmp/tls/client.ext"
  openssl x509 -req -in "$tmp/tls/client.csr" \
    -CA "$tmp/tls/ca.crt" -CAkey "$tmp/tls/ca.key" -set_serial 1002 \
    -days 2 -sha256 -extfile "$tmp/tls/client.ext" \
    -out "$tmp/tls/client.crt" >/dev/null 2>&1
  chmod 600 "$tmp/tls/ca.key" "$tmp/tls/server.key" "$tmp/tls/client.key"
  tls_enabled=1
else
  echo "SKIP TLS real-etcd test: openssl not found; ETCD_TLS_* not set" >&2
fi

listen_client_urls="$endpoint"
advertise_client_urls="$endpoint"
if [[ "$tls_enabled" == 1 ]]; then
  listen_client_urls="${endpoint},${tls_endpoint}"
  advertise_client_urls="${endpoint},${tls_endpoint}"
fi

etcd_args=(
  --name wt79-local
  --data-dir "$tmp/data"
  --listen-client-urls "$listen_client_urls"
  --advertise-client-urls "$advertise_client_urls"
  --listen-peer-urls "http://127.0.0.1:${peer_port}"
  --initial-advertise-peer-urls "http://127.0.0.1:${peer_port}"
  --initial-cluster "wt79-local=http://127.0.0.1:${peer_port}"
  --initial-cluster-state new
  --log-level error
)
if [[ "$tls_enabled" == 1 ]]; then
  etcd_args+=(
    --cert-file "$tmp/tls/server.crt"
    --key-file "$tmp/tls/server.key"
    --trusted-ca-file "$tmp/tls/ca.crt"
    --client-cert-auth=true
  )
fi
"$etcd_bin" "${etcd_args[@]}" >"$tmp/etcd.log" 2>&1 &
pid=$!

plain_ready=0
tls_ready=0
if [[ "$tls_enabled" != 1 ]]; then
  tls_ready=1
fi
etcd_ready=0
for _ in $(seq 1 100); do
  if [[ "$plain_ready" != 1 ]] && curl -fsS "${endpoint}/health" >/dev/null 2>&1; then
    plain_ready=1
  fi
  if [[ "$tls_ready" != 1 ]]; then
    if (exec 3<>"/dev/tcp/127.0.0.1/${tls_client_port}") 2>/dev/null; then
      tls_ready=1
    fi
  fi
  if [[ "$plain_ready" == 1 && "$tls_ready" == 1 ]]; then
    etcd_ready=1
    break
  fi
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "etcd exited before becoming ready:" >&2
    cat "$tmp/etcd.log" >&2
    exit 1
  fi
  sleep 0.2
done
if [[ "$etcd_ready" != 1 ]]; then
  echo "etcd did not become ready at $endpoint (TLS listener $tls_endpoint):" >&2
  cat "$tmp/etcd.log" >&2
  exit 1
fi
echo "local etcd ready at $endpoint"
if [[ "$tls_enabled" == 1 ]]; then
  echo "local TLS etcd listener ready at $tls_endpoint (ephemeral CA/server/client certs)"
fi

go_test_flags="${GO_TEST_FLAGS:--race -count=1}"
export ETCD_ENDPOINT="$endpoint"
if [[ "$tls_enabled" == 1 ]]; then
  export ETCD_TLS_ENDPOINT="$tls_endpoint"
  export ETCD_TLS_CA="$tmp/tls/ca.crt"
  export ETCD_TLS_CERT="$tmp/tls/client.crt"
  export ETCD_TLS_KEY="$tmp/tls/client.key"
fi

(
  cd backends/etcd
  # shellcheck disable=SC2086
  go test $go_test_flags ./...
)

if [[ "$tls_enabled" == 1 ]]; then
  tls_log="$tmp/tls-test.log"
  if ! (
    cd backends/etcd
    # shellcheck disable=SC2086
    go test $go_test_flags -run '^TestBackendTLSConfigAgainstRealEtcd$' -v . 2>&1 | tee "$tls_log"
  ); then
    echo "TLS real-etcd test failed" >&2
    exit 1
  fi
  if grep -q -- '--- SKIP: TestBackendTLSConfigAgainstRealEtcd' "$tls_log"; then
    echo "TLS real-etcd test was skipped unexpectedly" >&2
    exit 1
  fi
  if ! grep -q -- '--- PASS: TestBackendTLSConfigAgainstRealEtcd' "$tls_log"; then
    echo "TLS real-etcd test did not report PASS" >&2
    exit 1
  fi
fi

if [[ "${RUN_ADAPTER_TESTS:-1}" == "1" ]]; then
  (
    cd test/integration/etcd-adapter
    # shellcheck disable=SC2086
    go test -tags k8s $go_test_flags ./...
  )
fi
