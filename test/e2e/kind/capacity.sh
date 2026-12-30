#!/usr/bin/env bash
# End-to-end capacity ledger check: the extender's standard filter consumes a
# telemetry directory this script updates through the admin ingestion endpoint
# after every bind — the same contract the collector uses. Four 1 GiB pods fit
# a 4 GiB card; the fifth is rejected with measured_shortfall because the
# pushed ledger says the card is full.
#
# Requirements: docker, kind, kubectl, curl. The extender image is built from
# deploy/images/Dockerfile.extender and loaded into the kind cluster.
#
# Environment:
#   CLUSTER_NAME        kind cluster name (default gpu-reconcile-capacity-<pid>)
#   NAMESPACE           namespace for the extender and scheduler
#   IMAGE               extender image tag (default gpu-reconcile-scheduler:capacity)
#   SCHEDULER_IMAGE     kube-scheduler image (default kube-scheduler:v1.35.8)
#   NODE_IMAGE          kind node image (default kindest/node:v1.35.8, digest pinned)
#   SKIP_CLUSTER_CREATE set to 1 when the cluster already exists
#   KEEP_CLUSTER        set to 1 to keep the cluster after the run
set -euo pipefail

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-capacity-$$}"
NAMESPACE="${NAMESPACE:-gpu-reconcile-capacity}"
IMAGE="${IMAGE:-gpu-reconcile-scheduler:capacity}"
SCHEDULER_IMAGE="${SCHEDULER_IMAGE:-registry.k8s.io/kube-scheduler:v1.35.8@sha256:f4334826c53876b700f73cd06a69c405c6f882a4116c5813786e046ee6eca1ac}"
NODE_IMAGE="${NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
SKIP_CLUSTER_CREATE="${SKIP_CLUSTER_CREATE:-0}"
KEEP_CLUSTER="${KEEP_CLUSTER:-0}"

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
validate_image IMAGE "$IMAGE"
validate_image SCHEDULER_IMAGE "$SCHEDULER_IMAGE"
validate_image NODE_IMAGE "$NODE_IMAGE"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

for tool in docker kind kubectl curl base64; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "e2e: missing required tool: $tool" >&2
    exit 1
  fi
done

# Isolate kubectl from the operator's default kubeconfig, like the DRA scripts.
KUBECONFIG_DIR="$(mktemp -d)"
export KUBECONFIG="${KUBECONFIG_DIR}/kubeconfig"
tmp="$KUBECONFIG_DIR/work"
mkdir -p "$tmp"

created_cluster=0
pf_pid=""
cleanup() {
  if [ -n "$pf_pid" ]; then
    kill "$pf_pid" >/dev/null 2>&1 || true
  fi
  if [ "$created_cluster" = "1" ] && [ "$KEEP_CLUSTER" != "1" ]; then
    kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
  fi
  rm -rf "$KUBECONFIG_DIR"
}
trap cleanup EXIT

load_image() {
  local image="$1"
  if kind load docker-image "$image" --name "$CLUSTER_NAME" 2>/dev/null; then
    return 0
  fi
  echo "kind load failed for $image; falling back to ctr import" >&2
  local node
  while IFS= read -r node; do
    docker save "$image" | docker exec -i "$node" ctr --namespace=k8s.io images import --all-platforms -
  done < <(kind get nodes --name "$CLUSTER_NAME")
}

if ! kind get clusters 2>/dev/null | grep -qx "$CLUSTER_NAME"; then
  if [ "$SKIP_CLUSTER_CREATE" = "1" ]; then
    echo "e2e: cluster $CLUSTER_NAME does not exist and SKIP_CLUSTER_CREATE=1" >&2
    exit 1
  fi
  kind create cluster --name "$CLUSTER_NAME" --image "$NODE_IMAGE" --wait 180s
  created_cluster=1
else
  kind export kubeconfig --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG"
fi

echo "e2e: building and loading the extender image"
docker build --file deploy/images/Dockerfile.extender --tag "$IMAGE" .
load_image "$IMAGE"

kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f -
kubectl wait --for=condition=Ready node --all --timeout=180s
node_name="$(kubectl get nodes -o jsonpath='{.items[0].metadata.name}')"
if [ -z "$node_name" ]; then
  echo "e2e: cluster has no node" >&2
  exit 1
fi

# A per-run random token: no credential literal lives in the repository.
admin_token="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
kubectl -n "$NAMESPACE" create secret generic capacity-token \
  --from-literal=token="$admin_token" \
  --dry-run=client -o yaml | kubectl apply -f -

sed -e "s|IMAGE_PLACEHOLDER|$IMAGE|g" test/e2e/kind/capacity-extender.yaml >"$tmp/extender.yaml"
kubectl -n "$NAMESPACE" apply -f "$tmp/extender.yaml"
kubectl -n "$NAMESPACE" rollout status deployment/gpu-reconcile-capacity --timeout=180s

# The second scheduler instance opts pods in with its own schedulerName so a
# co-located scheduler from another e2e (same cluster, different namespace)
# cannot pick up these pods, and calls the capacity extender through its
# Service.
sed -e "s/NAMESPACE/$NAMESPACE/g" -e "s/gpu-reconcile-scheduler\./gpu-reconcile-capacity./g" \
  -e "s/schedulerName: gpu-reconcile-scheduler/schedulerName: gpu-reconcile-capacity-scheduler/" \
  test/e2e/kind/scheduler-config.yaml >"$tmp/scheduler-config.yaml"
kubectl -n "$NAMESPACE" create configmap scheduler-config \
  --from-file=config.yaml="$tmp/scheduler-config.yaml" \
  --dry-run=client -o yaml | kubectl apply -f -

# The scheduler Deployment mounts a kubeconfig built from its service-account
# token, mirroring the extender e2e.
kubectl -n "$NAMESPACE" apply -f - <<'EOF'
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
  echo "e2e: the scheduler service account token was not populated" >&2
  exit 1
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
  --dry-run=client -o yaml | kubectl apply -f -

sed -e "s|SCHEDULER_IMAGE|$SCHEDULER_IMAGE|g" -e "s/NAMESPACE/$NAMESPACE/g" \
  -e "s|gpu-reconcile-scheduler-secondary|gpu-reconcile-capacity-scheduler|g" \
  -e "s|gpu-reconcile-e2e-scheduler|gpu-reconcile-capacity-scheduler-rbac|g" \
  test/e2e/kind/scheduler.yaml >"$tmp/scheduler.yaml"
kubectl -n "$NAMESPACE" apply -f "$tmp/scheduler.yaml"
kubectl -n "$NAMESPACE" rollout status deployment/gpu-reconcile-capacity-scheduler --timeout=180s

now_ms() { date +%s%3N; }
last_sample_ms=0

push_snapshot() {
  local used="$1"
  local now free body code
  now="$(now_ms)"
  # The extender rejects a snapshot stamped ahead of its own clock. Keep the
  # client stamp one second behind; the deployment's long positive max-age
  # still accepts the older sample.
  # Also keep samples strictly increasing: rapid consecutive pushes can land in
  # the same millisecond, and the admin endpoint rejects a non-newer sample.
  now=$((now - 1000))
  if (( now <= last_sample_ms )); then
    now=$((last_sample_ms + 1))
  fi
  last_sample_ms=$now
  free=$((4096 - 1024 * used))
  body=$(cat <<EOF
{"sampled_at_millis": $now, "cards": [{"id": "gpu-0", "node": "$node_name", "form": "timeslice", "slice_count": 8, "used_slices": $used, "memory_mib": 4096, "free_mib": $free, "used_mib": $((1024 * used)), "sampled_at_millis": $now}]}
EOF
)
  code="$(curl -sS -o "$tmp/telemetry-response.json" -w '%{http_code}' \
    -H "Authorization: Bearer $admin_token" \
    -X POST -d "$body" "$admin_url" || true)"
  if [ "$code" != "200" ]; then
    echo "e2e: telemetry push failed: HTTP $code: $(cat "$tmp/telemetry-response.json" 2>/dev/null)" >&2
    return 1
  fi
}

# A random local port avoids colliding with a stale forward from an earlier
# run; a 200 from /healthz through the forward proves the tunnel reaches the
# admin listener before any push is attempted.
PF_PORT="${PF_PORT:-$((20000 + ($$ % 20000)))}"
echo "e2e: starting the admin port-forward on 127.0.0.1:$PF_PORT"
kubectl -n "$NAMESPACE" port-forward service/gpu-reconcile-capacity "$PF_PORT":9091 >/dev/null 2>&1 &
pf_pid=$!
admin_url="http://127.0.0.1:$PF_PORT/admin/telemetry?node=$node_name"
forward_ready=0
for _ in $(seq 1 30); do
  if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PF_PORT/healthz" 2>/dev/null)" = "200" ]; then
    forward_ready=1
    break
  fi
  sleep 1
done
if [ "$forward_ready" != "1" ]; then
  echo "e2e: the admin port-forward never became reachable on 127.0.0.1:$PF_PORT" >&2
  exit 1
fi

ready=0
for _ in $(seq 1 60); do
  if push_snapshot 0; then
    ready=1
    break
  fi
  sleep 1
done
if [ "$ready" != "1" ]; then
  echo "e2e: the admin ingestion endpoint never accepted a push" >&2
  exit 1
fi

make_pod() {
  local name="$1"
  cat <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: $name
  annotations:
    gpu-reconcile/memory-mib: "1024"
spec:
  schedulerName: gpu-reconcile-capacity-scheduler
  restartPolicy: Never
  containers:
    - name: app
      image: registry.k8s.io/pause:3.9@sha256:7031c1b283388d2c2e09b57badb803c05ebed362dc88d84b480cc47f72a21097
      resources:
        requests:
          nvidia.com/gpu: "1"
        limits:
          nvidia.com/gpu: "1"
EOF
}

wait_scheduled() {
  local name="$1" result
  for _ in $(seq 1 60); do
    result="$(kubectl -n "$NAMESPACE" get pod "$name" -o jsonpath='{.spec.nodeName}' 2>/dev/null || true)"
    if [ -n "$result" ]; then
      return 0
    fi
    sleep 1
  done
  return 1
}

echo "e2e: pushing the empty ledger and filling four pods"
push_snapshot 0
for i in $(seq 1 4); do
  make_pod "capacity-pod-$i" | kubectl -n "$NAMESPACE" apply -f - >/dev/null
  if ! wait_scheduled "capacity-pod-$i"; then
    echo "e2e: capacity-pod-$i was not scheduled within the ledger window" >&2
    kubectl -n "$NAMESPACE" get pods -o wide >&2 || true
    exit 1
  fi
  push_snapshot "$i"
  echo "e2e: pod $i bound; ledger now used_slices=$i free=$((4096 - 1024 * i))"
done

echo "e2e: the fifth pod must be rejected by the pushed ledger"
# The scheduler retries the filtered pod on its own cadence; give the pushed
# snapshot a moment to be visible before the assertion window opens.
sleep 2
make_pod "capacity-pod-5" | kubectl -n "$NAMESPACE" apply -f - >/dev/null
for _ in $(seq 1 30); do
  node5="$(kubectl -n "$NAMESPACE" get pod capacity-pod-5 -o jsonpath='{.spec.nodeName}' 2>/dev/null || true)"
  if [ -n "$node5" ]; then
    echo "e2e: capacity-pod-5 was bound to $node5; the ledger did not reject it" >&2
    echo "--- capacity extender logs ---" >&2
    kubectl -n "$NAMESPACE" logs deployment/gpu-reconcile-capacity --tail=40 >&2 || true
    echo "--- capacity pod describe ---" >&2
    kubectl -n "$NAMESPACE" describe pod capacity-pod-5 >&2 || true
    echo "--- extender filter metrics ---" >&2
    kubectl -n "$NAMESPACE" get --raw "/api/v1/namespaces/$NAMESPACE/services/gpu-reconcile-capacity:8080/proxy/metrics" 2>&1 | grep -E "reason=|filter" >&2 || true
    exit 1
  fi
  sleep 1
done

echo "e2e: asserting the measured_shortfall rejection"
if ! kubectl -n "$NAMESPACE" get --raw "/api/v1/namespaces/$NAMESPACE/services/gpu-reconcile-capacity:8080/proxy/metrics" 2>/dev/null \
  | grep -q 'reason="measured_shortfall"'; then
  echo "e2e: metrics do not record a measured_shortfall rejection" >&2
  kubectl -n "$NAMESPACE" get --raw "/api/v1/namespaces/$NAMESPACE/services/gpu-reconcile-capacity:8080/proxy/metrics" >&2 || true
  exit 1
fi

echo "e2e: capacity ledger passed: 4 pods bound, the fifth rejected with measured_shortfall"
