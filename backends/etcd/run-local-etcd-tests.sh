#!/usr/bin/env bash
# Start a temporary local single-node etcd (plaintext listener plus an optional
# TLS-only listener with ephemeral certs) and run the ETCD_ENDPOINT /
# ETCD_TLS_ENDPOINT-gated backend and adapter integration tests, followed by the
# gated two-process serve-etcd HA and etcdctl/etcdutl snapshot-restore drill
# when those tools are available. No binary, data dir, or credentials are
# committed; everything is created under a temporary directory and removed.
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

host_path() {
  local path="$1"
  if [[ "$path" == /* ]] && command -v cygpath >/dev/null 2>&1; then
    cygpath -m "$path"
  else
    printf '%s\n' "$path"
  fi
}

resolve_tool() {
  local name="$1"
  local configured="$2"
  if [[ -n "$configured" ]]; then
    printf '%s\n' "$configured"
    return 0
  fi
  local dir
  dir="$(dirname "$etcd_bin")"
  local candidate
  for candidate in "$dir/$name" "$dir/$name.exe"; do
    if [[ -x "$candidate" ]]; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done
  command -v "$name" 2>/dev/null || return 1
}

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

# Automated two-process HA and snapshot restore drill. etcdctl/etcdutl are
# required for the operator-style snapshot save/restore steps; CI installs the
# official etcd release archive whose sibling binaries satisfy resolve_tool.
if [[ "${RUN_HA_DRILL:-1}" != "1" ]]; then
  echo "SKIP real etcd HA drill: RUN_HA_DRILL=${RUN_HA_DRILL:-} (set RUN_HA_DRILL=1 to enable)" >&2
else
  etcdctl_bin="$(resolve_tool etcdctl "${ETCDCTL_BIN:-}" || true)"
  etcdutl_bin="$(resolve_tool etcdutl "${ETCDUTL_BIN:-}" || true)"
  if [[ -z "$etcdctl_bin" || -z "$etcdutl_bin" ]]; then
    echo "etcdctl/etcdutl not found: set ETCDCTL_BIN and ETCDUTL_BIN, install etcd v3.7.x tools on PATH, or place them next to ETCD_BIN" >&2
    if [[ -n "${CI:-}" || "${REQUIRE_ETCD_HA_DRILL:-0}" == "1" ]]; then
      echo "real etcd HA drill requires etcdctl and etcdutl in CI" >&2
      exit 1
    fi
    echo "SKIP real etcd HA drill: etcdctl/etcdutl are unavailable outside CI" >&2
  else
    exe_suffix=""
    case "$(uname -s)" in
      MINGW*|MSYS*|CYGWIN*) exe_suffix=".exe" ;;
    esac
    serve_etcd_bin="$tmp/serve-etcd${exe_suffix}"
    (
      cd backends/etcd
      go build -o "$serve_etcd_bin" ./cmd/serve-etcd
    )
    export ETCD_HA_DRILL=1
    export SERVE_ETCD_BIN
    SERVE_ETCD_BIN="$(host_path "$serve_etcd_bin")"
    export ETCD_BIN
    ETCD_BIN="$(host_path "$etcd_bin")"
    export ETCDCTL_BIN
    ETCDCTL_BIN="$(host_path "$etcdctl_bin")"
    export ETCDUTL_BIN
    ETCDUTL_BIN="$(host_path "$etcdutl_bin")"
    echo "running real etcd HA drill (temporary etcd, two serve-etcd processes, snapshot save/restore)"
    (
      cd backends/etcd
      # shellcheck disable=SC2086
      go test $go_test_flags -run '^TestEtcdHADrillAgainstRealEtcd$' -v .
    )
  fi
fi
