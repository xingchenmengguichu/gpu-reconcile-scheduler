#!/usr/bin/env bash
# Real-GPU k3s single-node smoke. Assumes an existing single-node k3s node
# with the NVIDIA container runtime and NVIDIA device plugin configured with
# time-slicing replicas=4 (node allocatable nvidia.com/gpu >= 4). It deploys
# the extender and a second kube-scheduler, runs four concurrent time-sliced
# GPU pods, pushes one live nvidia-smi CSV through the collector, checks the
# extender filter admit/reject outcomes, and optionally exercises the
# standalone admission HTTP lifecycle.
#
# Every prerequisite is checked first. Missing prerequisites print a skip
# notice and exit 0 unless REQUIRE_K3S_GPU=1 is set. The script never prints or
# stores raw GPU UUIDs, pod IPs, or node IPs in repository files; it works in a
# temporary directory and removes the resources it created unless
# KEEP_RESOURCES=1 is set.
#
# Environment:
#   NAMESPACE             namespace for the smoke (default gpu-reconcile-system)
#   NODE_NAME             node to use; required when more than one node exists
#   EXTENDER_IMAGE        local image with the gpu-reconcile-scheduler binary
#                         (default localhost/gpu-reconcile-scheduler:k3s-smoke)
#   SCHEDULER_IMAGE       kube-scheduler v1.35.8 image (default: the Aliyun
#                         mirror digest used by the recorded run)
#   CUDA_IMAGE            pod image with nvidia-smi (default nvcr.io/nvidia/cuda
#                         digest used by the recorded run)
#   GPU_CSV_FILE          use this nvidia-smi CSV instead of querying the host
#   SKIP_EXTENDER_BUILD   set to 1 when EXTENDER_IMAGE is already loaded into
#                         the k3s containerd image store
#   RUN_ADMISSION_SMOKE   set to 0 to skip the optional admission lifecycle
#   REQUIRE_K3S_GPU       set to 1 to fail instead of skipping on missing
#                         prerequisites
#   KEEP_RESOURCES        set to 1 to leave applied objects for inspection
#   KEEP_TEMP             set to 1 to keep the temporary working directory
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$root"

NAMESPACE="${NAMESPACE:-gpu-reconcile-system}"
EXTENDER_IMAGE="${EXTENDER_IMAGE:-localhost/gpu-reconcile-scheduler:k3s-smoke}"
SCHEDULER_IMAGE="${SCHEDULER_IMAGE:-registry.aliyuncs.com/google_containers/kube-scheduler:v1.35.8@sha256:773b2b5775a7f13c6dd9b681ba798d8918e2bd6489b0d69f4c0a74f04bf451dc}"
CUDA_IMAGE="${CUDA_IMAGE:-nvcr.io/nvidia/cuda@sha256:80d4d9ac041242f6ae5d05f9be262b3374e0e0b8bb5a49c6c3e94e192cde4a44}"
SKIP_EXTENDER_BUILD="${SKIP_EXTENDER_BUILD:-0}"
RUN_ADMISSION_SMOKE="${RUN_ADMISSION_SMOKE:-1}"
REQUIRE_K3S_GPU="${REQUIRE_K3S_GPU:-0}"
KEEP_RESOURCES="${KEEP_RESOURCES:-0}"
KEEP_TEMP="${KEEP_TEMP:-0}"

fail() {
  echo "k3s-gpu-smoke: $*" >&2
  exit 1
}

skip() {
  if [ "$REQUIRE_K3S_GPU" = "1" ]; then
    fail "$*"
  fi
  echo "k3s-gpu-smoke: $*; skipped"
  exit 0
}

validate_dns_name() {
  case "$2" in
    ""|*[!a-z0-9-]*|[-]*)
      fail "invalid $1: $2"
      ;;
  esac
}

validate_image() {
  case "$2" in
    ""|*[!A-Za-z0-9._:/@-]*)
      fail "invalid $1: $2"
      ;;
  esac
}

validate_dns_name NAMESPACE "$NAMESPACE"
validate_image EXTENDER_IMAGE "$EXTENDER_IMAGE"
validate_image SCHEDULER_IMAGE "$SCHEDULER_IMAGE"
validate_image CUDA_IMAGE "$CUDA_IMAGE"

for tool in kubectl curl base64 od; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    skip "missing required tool: $tool"
  fi
done

if ! command -v nvidia-smi >/dev/null 2>&1 && [ -z "${GPU_CSV_FILE:-}" ]; then
  skip "nvidia-smi is unavailable and GPU_CSV_FILE is not set"
fi
if [ -n "${GPU_CSV_FILE:-}" ] && [ ! -f "$GPU_CSV_FILE" ]; then
  skip "GPU_CSV_FILE does not exist: $GPU_CSV_FILE"
fi
if [ "$SKIP_EXTENDER_BUILD" != "1" ]; then
  for tool in docker k3s; do
    if ! command -v "$tool" >/dev/null 2>&1; then
      skip "missing $tool to build/import EXTENDER_IMAGE (or preload it and set SKIP_EXTENDER_BUILD=1)"
    fi
  done
fi

if ! kubectl get nodes --request-timeout=10s >/dev/null 2>&1; then
  skip "no reachable Kubernetes cluster for the current kubeconfig"
fi

node_list="$(kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true)"
if [ -z "$node_list" ]; then
  skip "the cluster has no nodes"
fi
if [ -z "${NODE_NAME:-}" ]; then
  node_count="$(printf '%s\n' "$node_list" | grep -c . || true)"
  if [ "$node_count" != "1" ]; then
    skip "the cluster has $node_count nodes; this is a single-node smoke (set NODE_NAME)"
  fi
  NODE_NAME="$(printf '%s\n' "$node_list" | head -n1)"
else
  if ! printf '%s\n' "$node_list" | grep -Fqx -- "$NODE_NAME"; then
    skip "node NODE_NAME=$NODE_NAME is not in the cluster"
  fi
fi

node_ready="$(kubectl get node "$NODE_NAME" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)"
if [ "$node_ready" != "True" ]; then
  skip "node $NODE_NAME is not Ready"
fi
kubelet_version="$(kubectl get node "$NODE_NAME" -o jsonpath='{.status.nodeInfo.kubeletVersion}' 2>/dev/null || true)"
case "$kubelet_version" in
  *+k3s*) ;;
  *) skip "node $NODE_NAME is not k3s (kubelet version $kubelet_version)" ;;
esac
gpu_allocatable="$(kubectl get node "$NODE_NAME" -o jsonpath="{.status.allocatable.nvidia\.com/gpu}" 2>/dev/null || true)"
case "$gpu_allocatable" in
  ''|*[!0-9]*) skip "node $NODE_NAME has no nvidia.com/gpu allocatable resource" ;;
esac
if [ "$gpu_allocatable" -lt 4 ]; then
  skip "node $NODE_NAME allocatable nvidia.com/gpu=$gpu_allocatable, want at least 4"
fi
device_plugin_images="$(kubectl get pods -A -o jsonpath='{range .items[*]}{range .spec.containers[*]}{.image}{"\n"}{end}{end}' 2>/dev/null || true)"
if ! printf '%s\n' "$device_plugin_images" | grep -q 'k8s-device-plugin'; then
  skip "no NVIDIA device plugin pod image is present in the cluster"
fi

tmp="$(mktemp -d)"
pf_pid=""
applied=0
cleanup() {
  status=$?
  set +e
  if [ -n "$pf_pid" ]; then
    kill "$pf_pid" >/dev/null 2>&1
    wait "$pf_pid" >/dev/null 2>&1
  fi
  if [ "$applied" = "1" ] && [ "$KEEP_RESOURCES" != "1" ]; then
    kubectl -n "$NAMESPACE" delete pod ts-gpu-0 ts-gpu-1 ts-gpu-2 ts-gpu-3 gpu-fit gpu-too-big --ignore-not-found >/dev/null 2>&1
    kubectl -n "$NAMESPACE" delete job collector-push --ignore-not-found >/dev/null 2>&1
    kubectl -n "$NAMESPACE" delete deployment admission-smoke gpu-reconcile-scheduler-secondary gpu-reconcile-scheduler --ignore-not-found >/dev/null 2>&1
    kubectl -n "$NAMESPACE" delete service admission-smoke gpu-reconcile-scheduler --ignore-not-found >/dev/null 2>&1
    kubectl -n "$NAMESPACE" delete configmap admission-telemetry collector-fixture scheduler-config --ignore-not-found >/dev/null 2>&1
    kubectl -n "$NAMESPACE" delete secret extender-admin-token scheduler-kubeconfig scheduler-token admission-auth --ignore-not-found >/dev/null 2>&1
    kubectl delete clusterrolebinding gpu-reconcile-k3s-scheduler gpu-reconcile-k3s-scheduler-builtin --ignore-not-found >/dev/null 2>&1
    kubectl delete clusterrole gpu-reconcile-k3s-scheduler --ignore-not-found >/dev/null 2>&1
    kubectl -n "$NAMESPACE" delete serviceaccount scheduler --ignore-not-found >/dev/null 2>&1
  fi
  if [ "$KEEP_TEMP" = "1" ]; then
    echo "k3s-gpu-smoke: kept temporary directory: $tmp"
  else
    rm -rf "$tmp"
  fi
  exit "$status"
}
trap cleanup EXIT

if [ -n "${GPU_CSV_FILE:-}" ]; then
  cp "$GPU_CSV_FILE" "$tmp/gpu.csv"
else
  nvidia-smi --query-gpu=index,memory.total,memory.used,memory.free --format=csv,noheader,nounits >"$tmp/gpu.csv" || fail "nvidia-smi query failed"
fi
if [ ! -s "$tmp/gpu.csv" ]; then
  fail "the GPU CSV is empty"
fi

if [ "$SKIP_EXTENDER_BUILD" != "1" ]; then
  echo "k3s-gpu-smoke: building $EXTENDER_IMAGE and importing it into k3s containerd"
  docker build --file deploy/images/Dockerfile.extender --tag "$EXTENDER_IMAGE" . >/dev/null
  docker save "$EXTENDER_IMAGE" | k3s ctr -n k8s.io images import - >/dev/null
fi

applied=1
kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f - >/dev/null

admin_token="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
if [ -z "$admin_token" ]; then
  fail "could not generate a per-run admin token"
fi
kubectl -n "$NAMESPACE" create secret generic extender-admin-token \
  --from-literal=token="$admin_token" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null

sed -e "s|EXTENDER_IMAGE_PLACEHOLDER|$EXTENDER_IMAGE|g" \
  experiments/k3s-gpu-smoke/manifests/extender.yaml >"$tmp/extender.yaml"
kubectl -n "$NAMESPACE" apply -f "$tmp/extender.yaml" >/dev/null
kubectl -n "$NAMESPACE" rollout status deployment/gpu-reconcile-scheduler --timeout=180s >/dev/null
echo "k3s-gpu-smoke: extender ready"

# The scheduler Deployment mounts a kubeconfig built from its service-account
# token; the token Secret is created fresh for this run.
kubectl -n "$NAMESPACE" delete secret scheduler-token scheduler-kubeconfig --ignore-not-found >/dev/null 2>&1 || true
kubectl -n "$NAMESPACE" apply -f - >/dev/null <<'EOF'
apiVersion: v1
kind: ServiceAccount
metadata:
  name: scheduler
---
apiVersion: v1
kind: Secret
metadata:
  name: scheduler-token
  annotations:
    kubernetes.io/service-account.name: scheduler
type: kubernetes.io/service-account-token
EOF
token=""
for _ in $(seq 1 60); do
  token="$(kubectl -n "$NAMESPACE" get secret scheduler-token -o jsonpath='{.data.token}' 2>/dev/null | base64 -d 2>/dev/null || true)"
  if [ -n "$token" ]; then
    break
  fi
  sleep 1
done
if [ -z "$token" ]; then
  fail "the scheduler service account token was not populated"
fi
ca="$(kubectl -n "$NAMESPACE" get secret scheduler-token -o jsonpath='{.data.ca\.crt}')"
cat >"$tmp/kubeconfig" <<EOF
apiVersion: v1
kind: Config
clusters:
  - name: cluster
    cluster:
      server: https://kubernetes.default.svc
      certificate-authority-data: $ca
users:
  - name: scheduler
    user:
      token: $token
contexts:
  - name: scheduler
    context:
      cluster: cluster
      user: scheduler
current-context: scheduler
EOF
kubectl -n "$NAMESPACE" create secret generic scheduler-kubeconfig \
  --from-file=kubeconfig="$tmp/kubeconfig" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
sed "s/NAMESPACE/$NAMESPACE/g" experiments/k3s-gpu-smoke/manifests/scheduler-config.yaml >"$tmp/scheduler-config.yaml"
kubectl -n "$NAMESPACE" create configmap scheduler-config \
  --from-file=config.yaml="$tmp/scheduler-config.yaml" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
sed -e "s|SCHEDULER_IMAGE|$SCHEDULER_IMAGE|g" -e "s/NAMESPACE/$NAMESPACE/g" \
  experiments/k3s-gpu-smoke/manifests/scheduler.yaml >"$tmp/scheduler.yaml"
kubectl -n "$NAMESPACE" apply -f "$tmp/scheduler.yaml" >/dev/null
kubectl -n "$NAMESPACE" rollout status deployment/gpu-reconcile-scheduler-secondary --timeout=180s >/dev/null
echo "k3s-gpu-smoke: secondary scheduler ready"

wait_pod_running() {
  local pod="$1" attempts="${2:-120}" phase=""
  for _ in $(seq 1 "$attempts"); do
    phase="$(kubectl -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    case "$phase" in
      Running|Succeeded) return 0 ;;
      Failed) fail "pod $pod failed" ;;
    esac
    sleep 1
  done
  fail "pod $pod did not reach Running (phase=$phase)"
}

wait_pod_log_line() {
  local pod="$1" pattern="$2" attempts="${3:-60}" log=""
  for _ in $(seq 1 "$attempts"); do
    log="$(kubectl -n "$NAMESPACE" logs "$pod" 2>/dev/null || true)"
    if printf '%s' "$log" | grep -q -- "$pattern"; then
      printf '%s\n' "$log"
      return 0
    fi
    sleep 1
  done
  return 1
}

kubectl -n "$NAMESPACE" delete pod ts-gpu-0 ts-gpu-1 ts-gpu-2 ts-gpu-3 --ignore-not-found >/dev/null 2>&1 || true
sed -e "s|CUDA_IMAGE_PLACEHOLDER|$CUDA_IMAGE|g" \
  experiments/k3s-gpu-smoke/manifests/timeslicing-pods.yaml | kubectl -n "$NAMESPACE" apply -f - >/dev/null
all_running=0
for _ in $(seq 1 120); do
  all_running=1
  for pod in ts-gpu-0 ts-gpu-1 ts-gpu-2 ts-gpu-3; do
    phase="$(kubectl -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    if [ "$phase" != "Running" ]; then
      all_running=0
      break
    fi
  done
  if [ "$all_running" = "1" ]; then
    break
  fi
  sleep 1
done
if [ "$all_running" != "1" ]; then
  fail "four GPU pods did not run concurrently"
fi
first_uuid=""
first_line=""
for pod in ts-gpu-0 ts-gpu-1 ts-gpu-2 ts-gpu-3; do
  log="$(wait_pod_log_line "$pod" 'GPU 0:' 60 || true)"
  if [ -z "$log" ]; then
    fail "pod $pod did not print a GPU line"
  fi
  uuid="$(printf '%s\n' "$log" | sed -nE 's/.*\(UUID: ([^)]+)\).*/\1/p' | head -n1)"
  line="$(printf '%s\n' "$log" | sed -nE 's/\(UUID: [^)]*\)/(UUID: <redacted>)/p' | head -n1)"
  if [ -z "$uuid" ]; then
    fail "pod $pod GPU line has no UUID to compare"
  fi
  if [ -z "$first_uuid" ]; then
    first_uuid="$uuid"
    first_line="$line"
  elif [ "$uuid" != "$first_uuid" ]; then
    fail "GPU pods did not all report the same physical GPU"
  fi
done
echo "k3s-gpu-smoke: four GPU pods ran concurrently; all reported the same physical GPU: $first_line"
kubectl -n "$NAMESPACE" delete pod ts-gpu-0 ts-gpu-1 ts-gpu-2 ts-gpu-3 --ignore-not-found >/dev/null 2>&1 || true

kubectl -n "$NAMESPACE" create configmap collector-fixture \
  --from-file=gpu.csv="$tmp/gpu.csv" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$NAMESPACE" delete job collector-push --ignore-not-found >/dev/null 2>&1 || true
sed -e "s|EXTENDER_IMAGE_PLACEHOLDER|$EXTENDER_IMAGE|g" -e "s/NAMESPACE/$NAMESPACE/g" \
  experiments/k3s-gpu-smoke/manifests/collector-job.yaml | kubectl -n "$NAMESPACE" apply -f - >/dev/null
if ! kubectl -n "$NAMESPACE" wait --for=condition=Complete job/collector-push --timeout=180s >/dev/null; then
  kubectl -n "$NAMESPACE" logs job/collector-push --tail=50 >&2 || true
  fail "collector-push job did not complete"
fi
collector_log="$(kubectl -n "$NAMESPACE" logs job/collector-push --tail=20)"
if ! printf '%s\n' "$collector_log" | grep -q 'wrote 1 card(s)'; then
  fail "collector did not write one card"
fi
if ! printf '%s\n' "$collector_log" | grep -q 'pushed 1 card(s)'; then
  fail "collector did not push one card"
fi
echo "k3s-gpu-smoke: collector wrote 1 card(s) and pushed 1 card(s)"

sleep 1
kubectl -n "$NAMESPACE" delete pod gpu-fit gpu-too-big --ignore-not-found >/dev/null 2>&1 || true
sed -e "s|CUDA_IMAGE_PLACEHOLDER|$CUDA_IMAGE|g" \
  experiments/k3s-gpu-smoke/manifests/scheduling-pods.yaml | kubectl -n "$NAMESPACE" apply -f - >/dev/null

fit_node=""
for _ in $(seq 1 120); do
  fit_node="$(kubectl -n "$NAMESPACE" get pod gpu-fit -o jsonpath='{.spec.nodeName}' 2>/dev/null || true)"
  if [ -n "$fit_node" ]; then
    break
  fi
  sleep 1
done
if [ "$fit_node" != "$NODE_NAME" ]; then
  fail "gpu-fit was not scheduled onto the smoke node (nodeName='$fit_node')"
fi
wait_pod_running gpu-fit 120
if ! wait_pod_log_line gpu-fit 'GPU 0:' 60 >/dev/null; then
  fail "gpu-fit did not run nvidia-smi"
fi
echo "k3s-gpu-smoke: gpu-fit scheduled and ran"

too_big_rejected=0
for _ in $(seq 1 90); do
  too_big_node="$(kubectl -n "$NAMESPACE" get pod gpu-too-big -o jsonpath='{.spec.nodeName}' 2>/dev/null || true)"
  if [ -n "$too_big_node" ]; then
    fail "gpu-too-big was bound; measured_shortfall rejection did not hold"
  fi
  describe="$(kubectl -n "$NAMESPACE" describe pod gpu-too-big 2>/dev/null || true)"
  if printf '%s\n' "$describe" | grep -q 'measured_shortfall'; then
    too_big_rejected=1
    break
  fi
  sleep 1
done
if [ "$too_big_rejected" != "1" ]; then
  fail "gpu-too-big did not record a measured_shortfall rejection"
fi

metrics="$(kubectl -n "$NAMESPACE" get --raw "/api/v1/namespaces/$NAMESPACE/services/gpu-reconcile-scheduler:8080/proxy/metrics" 2>/dev/null || true)"
if [ -z "$metrics" ]; then
  fail "could not read extender metrics"
fi
printf '%s\n' "$metrics" >"$tmp/metrics.txt"
if ! printf '%s\n' "$metrics" | grep -Eq 'reconcile_decisions_total\{[^}]*decision="admit"[^}]*reason="ok"\} [1-9]'; then
  fail "extender metrics do not record an admitted gpu-fit request"
fi
if ! printf '%s\n' "$metrics" | grep -Eq 'reconcile_decisions_total\{[^}]*decision="reject"[^}]*reason="measured_shortfall"\} [1-9]'; then
  fail "extender metrics do not record a measured_shortfall rejection"
fi
if ! printf '%s\n' "$metrics" | grep -Eq 'telemetry_ingest_total\{result="ok"\} [1-9]'; then
  fail "extender metrics do not record a telemetry ingest"
fi
echo "k3s-gpu-smoke: extender filter outcomes recorded:"
grep -E '^(extender_requests_total|reconcile_decisions_total|telemetry_ingest_total)' "$tmp/metrics.txt" \
  | sed "s|$NODE_NAME|smoke-node|g"

if [ "$RUN_ADMISSION_SMOKE" = "1" ]; then
  admission_owner_token="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
  if [ -z "$admission_owner_token" ]; then
    fail "could not generate a per-run admission owner token"
  fi
  admission_observer_token="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
  if [ -z "$admission_observer_token" ] || [ "$admission_observer_token" = "$admission_owner_token" ]; then
    fail "could not generate a distinct per-run admission observer token"
  fi
  cat >"$tmp/admission-callers.json" <<EOF
{"callers":[{"name":"owner","token":"$admission_owner_token"},{"name":"observer","token":"$admission_observer_token","evidence_observer":true}]}
EOF
  kubectl -n "$NAMESPACE" create secret generic admission-auth \
    --from-file=callers.json="$tmp/admission-callers.json" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  admission_now_ms="$(( $(date +%s%N) / 1000000 ))"
  sed -E -e "s|smoke-node|$NODE_NAME|g" \
    -e "s|(\"sampled_at_millis\": )[0-9]+|\1$admission_now_ms|g" \
    experiments/k3s-gpu-smoke/data/snapshot.json >"$tmp/admission-snapshot.json"
  kubectl -n "$NAMESPACE" create configmap admission-telemetry \
    --from-file=snapshot.json="$tmp/admission-snapshot.json" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  sed -e "s|EXTENDER_IMAGE_PLACEHOLDER|$EXTENDER_IMAGE|g" \
    experiments/k3s-gpu-smoke/manifests/admission.yaml | kubectl -n "$NAMESPACE" apply -f - >/dev/null
  kubectl -n "$NAMESPACE" rollout status deployment/admission-smoke --timeout=180s >/dev/null
  PF_PORT="${PF_PORT:-$((20000 + ($$ % 20000)))}"
  kubectl -n "$NAMESPACE" port-forward service/admission-smoke "$PF_PORT":8080 >/dev/null 2>&1 &
  pf_pid=$!
  ready=0
  for _ in $(seq 1 60); do
    if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PF_PORT/readyz" 2>/dev/null || true)" = "200" ]; then
      ready=1
      break
    fi
    sleep 1
  done
  if [ "$ready" != "1" ]; then
    fail "admission serve readiness endpoint did not return 200"
  fi
  admit_body="{\"pod\":{\"id\":\"admission-smoke-pod\",\"pod_uid\":\"admission-smoke-pod-uid\",\"slices\":1,\"memory_mib\":1024,\"tenant\":\"smoke\"},\"card_id\":\"$NODE_NAME/card-0\",\"node\":\"$NODE_NAME\",\"request_id\":\"admission-smoke-1\"}"
  admit_response="$(curl -fsS -H "Authorization: Bearer $admission_owner_token" -H 'Content-Type: application/json' -d "$admit_body" "http://127.0.0.1:$PF_PORT/admit")"
  if ! printf '%s' "$admit_response" | grep -Fq '"state":"active"'; then
    fail "POST /admit did not return an active lease"
  fi
  if ! printf '%s' "$admit_response" | grep -Fq '"id":"lease-1"'; then
    fail "POST /admit did not return lease-1"
  fi
  if ! printf '%s' "$admit_response" | grep -Fq '"memory_mib":1024'; then
    fail "POST /admit did not return the 1024 MiB lease"
  fi
  complete_now_ms="$(( $(date +%s%N) / 1000000 ))"
  terminal_evidence="{\"pod_gone\":true,\"device_released\":true,\"observed_at_millis\":$complete_now_ms,\"pod_gone_at_millis\":$complete_now_ms,\"device_released_at_millis\":$complete_now_ms,\"lease_id\":\"lease-1\",\"pod_uid\":\"admission-smoke-pod-uid\",\"card_id\":\"$NODE_NAME/card-0\",\"node\":\"$NODE_NAME\"}"
  owner_self_attest="{\"lease_id\":\"lease-1\",\"request_id\":\"admission-smoke-owner-self-attest\",\"terminal_evidence\":$terminal_evidence}"
  owner_attest_status="$(curl -sS -o "$tmp/admission-owner-self-attest.json" -w '%{http_code}' -H "Authorization: Bearer $admission_owner_token" -H 'Content-Type: application/json' -d "$owner_self_attest" "http://127.0.0.1:$PF_PORT/complete")"
  if [ "$owner_attest_status" != "403" ]; then
    fail "owner self-attested POST /complete returned HTTP $owner_attest_status, want 403"
  fi
  observer_complete="{\"lease_id\":\"lease-1\",\"request_id\":\"admission-smoke-complete-1\",\"terminal_evidence\":$terminal_evidence}"
  complete_response="$(curl -fsS -H "Authorization: Bearer $admission_observer_token" -H 'Content-Type: application/json' -d "$observer_complete" "http://127.0.0.1:$PF_PORT/complete")"
  if ! printf '%s' "$complete_response" | grep -Fq '"state":"released"'; then
    fail "POST /complete did not return a released lease"
  fi
  echo "k3s-gpu-smoke: admission smoke returned lease-1 active then released (card smoke-node/card-0, 1024 MiB)"
fi

echo "k3s-gpu-smoke: passed"
