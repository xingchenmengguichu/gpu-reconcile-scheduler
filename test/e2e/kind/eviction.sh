#!/usr/bin/env bash
# Local policy/v1 Eviction smoke test against a kind kube-apiserver. The Go
# helper in experiments/eviction-smoke calls the real Eviction API with an
# explicit API URL, bearer token file, and CA file; it never reads kubeconfig.
# A PDB-protected pod must be rejected with 429 and stay running; allowed pods
# must be evicted and disappear, including one through NewEvictionHook.
#
# Requirements: docker, kind, kubectl, base64, go. No GPU is needed. When
# Docker or kind is unavailable the script prints a SKIP notice and exits 0.
#
# Environment:
#   CLUSTER_NAME        kind cluster name (default gpu-reconcile-eviction-<pid>)
#   NAMESPACE           namespace for the test resources
#   NODE_IMAGE          kind node image (default kindest/node:v1.35.8, digest pinned)
#   SKIP_CLUSTER_CREATE set to 1 when the cluster already exists
#   KEEP_CLUSTER        set to 1 to keep the cluster after the run
#   HOOK_CHECK          set to 0 to skip the NewEvictionHook probe
set -euo pipefail

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-eviction-$$}"
NAMESPACE="${NAMESPACE:-gpu-reconcile-eviction-$$}"
NODE_IMAGE="${NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
SKIP_CLUSTER_CREATE="${SKIP_CLUSTER_CREATE:-0}"
KEEP_CLUSTER="${KEEP_CLUSTER:-0}"
HOOK_CHECK="${HOOK_CHECK:-1}"

validate_dns_name() {
  case "$2" in
    ""|*[!a-z0-9-]*|[-]*)
      echo "e2e: invalid $1: $2" >&2
      exit 1
      ;;
  esac
}

validate_image() {
  case "$2" in
    ""|*[!A-Za-z0-9._:/@-]*)
      echo "e2e: invalid $1: $2" >&2
      exit 1
      ;;
  esac
}

validate_dns_name CLUSTER_NAME "$CLUSTER_NAME"
validate_dns_name NAMESPACE "$NAMESPACE"
validate_image NODE_IMAGE "$NODE_IMAGE"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

# Isolate kubectl and kind from the operator's default kubeconfig. The trap
# removes the temporary credentials and any cluster created by this run.
KUBECONFIG_DIR="$(mktemp -d)"
export KUBECONFIG="${KUBECONFIG_DIR}/kubeconfig"
tmp="$KUBECONFIG_DIR/work"
mkdir -p "$tmp"
created_cluster=0
namespace_created=0
cleanup() {
  if [ "$created_cluster" = "1" ] && [ "$KEEP_CLUSTER" != "1" ]; then
    kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
  elif [ "$namespace_created" = "1" ] && [ "$KEEP_CLUSTER" != "1" ]; then
    kubectl delete namespace "$NAMESPACE" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  fi
  rm -rf "$KUBECONFIG_DIR"
}
trap cleanup EXIT

if ! command -v docker >/dev/null 2>&1 || ! docker info >/dev/null 2>&1; then
  echo "SKIP: eviction smoke requires a running Docker daemon; skipping"
  exit 0
fi
if ! command -v kind >/dev/null 2>&1; then
  echo "SKIP: eviction smoke requires kind; skipping"
  exit 0
fi

for tool in kubectl base64; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "e2e: missing required tool: $tool" >&2
    exit 1
  fi
done
go_bin="${GO:-go}"
if ! command -v "$go_bin" >/dev/null 2>&1; then
  echo "e2e: missing required tool: go" >&2
  exit 1
fi

probe_bin="$tmp/eviction-smoke"
case "$(uname -s 2>/dev/null || true)" in
  MINGW*|MSYS*|CYGWIN*) probe_bin="$tmp/eviction-smoke.exe" ;;
esac
"$go_bin" build -o "$probe_bin" ./experiments/eviction-smoke

if ! kind get clusters 2>/dev/null | grep -qx "$CLUSTER_NAME"; then
  if [ "$SKIP_CLUSTER_CREATE" = "1" ]; then
    echo "e2e: cluster $CLUSTER_NAME does not exist and SKIP_CLUSTER_CREATE=1" >&2
    exit 1
  fi
  kind create cluster --name "$CLUSTER_NAME" --image "$NODE_IMAGE" --kubeconfig "$KUBECONFIG" --wait 180s
  created_cluster=1
else
  kind export kubeconfig --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG"
fi

kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f -
namespace_created=1
kubectl wait --for=condition=Ready node --all --timeout=180s

sed "s/NAMESPACE/$NAMESPACE/g" test/e2e/kind/eviction-rbac.yaml >"$tmp/eviction-rbac.yaml"
kubectl apply -f "$tmp/eviction-rbac.yaml"
sed "s/NAMESPACE/$NAMESPACE/g" test/e2e/kind/eviction.yaml >"$tmp/eviction.yaml"
kubectl apply -f "$tmp/eviction.yaml"

for pod in eviction-smoke-protected eviction-smoke-allowed eviction-smoke-hook; do
  kubectl -n "$NAMESPACE" wait --for=condition=Ready "pod/$pod" --timeout=120s
done

pdb_ready=0
for _ in $(seq 1 60); do
  status="$(kubectl -n "$NAMESPACE" get poddisruptionbudget eviction-smoke-pdb \
    -o jsonpath='{.status.currentHealthy}:{.status.desiredHealthy}:{.status.disruptionsAllowed}' 2>/dev/null || true)"
  if [ "$status" = "1:1:0" ]; then
    pdb_ready=1
    break
  fi
  sleep 1
done
if [ "$pdb_ready" != "1" ]; then
  echo "e2e: PDB did not settle to healthy=1 desired=1 disruptions=0" >&2
  kubectl -n "$NAMESPACE" get poddisruptionbudget eviction-smoke-pdb -o yaml >&2 || true
  exit 1
fi

token_b64=""
for _ in $(seq 1 60); do
  token_b64="$(kubectl -n "$NAMESPACE" get secret eviction-smoke-probe-token \
    -o jsonpath='{.data.token}' 2>/dev/null || true)"
  if [ -n "$token_b64" ]; then
    break
  fi
  sleep 1
done
if [ -z "$token_b64" ]; then
  echo "e2e: the probe service account token was not populated" >&2
  exit 1
fi
printf '%s' "$token_b64" | base64 -d | tr -d '\r\n' >"$tmp/token"
unset token_b64

ca_b64="$(kubectl -n "$NAMESPACE" get secret eviction-smoke-probe-token \
  -o jsonpath='{.data.ca\.crt}' 2>/dev/null || true)"
if [ -z "$ca_b64" ]; then
  echo "e2e: the probe service account CA was not populated" >&2
  exit 1
fi
printf '%s' "$ca_b64" | base64 -d >"$tmp/ca.crt"
unset ca_b64
chmod 600 "$tmp/token" "$tmp/ca.crt"
if [ ! -s "$tmp/token" ] || [ ! -s "$tmp/ca.crt" ]; then
  echo "e2e: the probe token or CA file is empty" >&2
  exit 1
fi

api_url="$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}' | tr -d '\r\n')"
if [ -z "$api_url" ]; then
  echo "e2e: could not determine the API server URL" >&2
  exit 1
fi

run_probe() {
  "$probe_bin" -api-url "$api_url" -token-file "$tmp/token" -ca-file "$tmp/ca.crt" "$@"
}

wait_pod_gone() {
  local pod="$1"
  for _ in $(seq 1 120); do
    if ! kubectl -n "$NAMESPACE" get pod "$pod" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  return 1
}

if ! protected_output="$(run_probe -action evict -namespace "$NAMESPACE" -pod eviction-smoke-protected -expect pdb 2>"$tmp/protected.err")"; then
  echo "e2e: PDB-protected eviction probe failed" >&2
  cat "$tmp/protected.err" >&2 || true
  exit 1
fi
if ! grep -q 'outcome=pdb' <<<"$protected_output" || ! grep -q 'status=429' <<<"$protected_output"; then
  echo "e2e: PDB-protected pod did not return the expected 429 PDB rejection: $protected_output" >&2
  exit 1
fi
protected_state="$(kubectl -n "$NAMESPACE" get pod eviction-smoke-protected -o jsonpath='{.status.phase}:{.metadata.deletionTimestamp}' 2>/dev/null || true)"
if [ "$protected_state" != "Running:" ]; then
  echo "e2e: PDB-protected pod changed after rejected eviction: $protected_state" >&2
  exit 1
fi

if ! allowed_output="$(run_probe -action evict -namespace "$NAMESPACE" -pod eviction-smoke-allowed -expect accepted 2>"$tmp/allowed.err")"; then
  echo "e2e: allowed eviction probe failed" >&2
  cat "$tmp/allowed.err" >&2 || true
  exit 1
fi
if ! grep -q 'outcome=accepted' <<<"$allowed_output" || ! grep -Eq 'status=20[0-9]' <<<"$allowed_output"; then
  echo "e2e: allowed pod was not accepted for eviction: $allowed_output" >&2
  exit 1
fi
if ! wait_pod_gone eviction-smoke-allowed; then
  echo "e2e: allowed pod did not disappear after eviction" >&2
  kubectl -n "$NAMESPACE" get pod eviction-smoke-allowed -o yaml >&2 || true
  exit 1
fi

if [ "$HOOK_CHECK" != "0" ]; then
  if ! hook_output="$(run_probe -action hook -namespace "$NAMESPACE" -pod eviction-smoke-hook -expect accepted 2>"$tmp/hook.err")"; then
    echo "e2e: NewEvictionHook probe failed" >&2
    cat "$tmp/hook.err" >&2 || true
    exit 1
  fi
  if ! grep -q 'outcome=accepted' <<<"$hook_output" || ! grep -q 'victim_state=failed' <<<"$hook_output" || ! grep -q 'incoming_state=active' <<<"$hook_output"; then
    echo "e2e: NewEvictionHook probe returned unexpected output: $hook_output" >&2
    exit 1
  fi
  if ! wait_pod_gone eviction-smoke-hook; then
    echo "e2e: NewEvictionHook pod did not disappear after eviction" >&2
    kubectl -n "$NAMESPACE" get pod eviction-smoke-hook -o yaml >&2 || true
    exit 1
  fi
fi

if [ "$HOOK_CHECK" = "0" ]; then
  echo "e2e: eviction smoke passed: protected pod rejected with 429 PDB; allowed pod evicted; hook probe skipped"
else
  echo "e2e: eviction smoke passed: protected pod rejected with 429 PDB; allowed pod evicted; NewEvictionHook verified"
fi
