#!/usr/bin/env bash
# End-to-end check: a real kube-scheduler instance calls the extender's
# standard protocol and binds a GPU pod to the node whose card passed the gate.
#
# Requirements: docker, kind, kubectl, curl. The extender image is built from
# deploy/images/Dockerfile.extender and loaded into the kind cluster.
#
# Environment:
#   CLUSTER_NAME        kind cluster name (default gpu-reconcile-e2e)
#   NAMESPACE           namespace for the extender and scheduler
#   IMAGE               extender image tag (default gpu-reconcile-scheduler:e2e)
#   SCHEDULER_IMAGE     kube-scheduler image
#   SKIP_CLUSTER_CREATE set to 1 when the cluster already exists
#   KEEP_CLUSTER        set to 1 to keep the cluster after the run
set -euo pipefail

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-e2e}"
NAMESPACE="${NAMESPACE:-gpu-reconcile-system}"
IMAGE="${IMAGE:-gpu-reconcile-scheduler:e2e}"
SCHEDULER_IMAGE="${SCHEDULER_IMAGE:-registry.k8s.io/kube-scheduler:v1.31.14}"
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

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

for tool in docker kind kubectl curl base64; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "e2e: missing required tool: $tool" >&2
    exit 1
  fi
done

tmp="$(mktemp -d)"
created_cluster=0
pf_pid=""
cleanup() {
  if [ -n "$pf_pid" ]; then
    kill "$pf_pid" >/dev/null 2>&1 || true
  fi
  if [ "$created_cluster" = "1" ] && [ "$KEEP_CLUSTER" != "1" ]; then
    kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT

if ! kind get clusters 2>/dev/null | grep -qx "$CLUSTER_NAME"; then
  if [ "$SKIP_CLUSTER_CREATE" = "1" ]; then
    echo "e2e: cluster $CLUSTER_NAME does not exist and SKIP_CLUSTER_CREATE=1" >&2
    exit 1
  fi
  kind create cluster --name "$CLUSTER_NAME" --wait 180s
  created_cluster=1
fi

echo "e2e: building and loading the extender image"
docker build --file deploy/images/Dockerfile.extender --tag "$IMAGE" .
kind load docker-image "$IMAGE" --name "$CLUSTER_NAME"

kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f -
kubectl wait --for=condition=Ready node --all --timeout=180s
node_name="$(kubectl get nodes -o jsonpath='{.items[0].metadata.name}')"
if [ -z "$node_name" ]; then
  echo "e2e: cluster has no node" >&2
  exit 1
fi
now_ms="$(($(date +%s) * 1000))"

cat >"$tmp/snapshot.json" <<EOF
{
  "sampled_at_millis": $now_ms,
  "cards": [
    {
      "id": "gpu-0",
      "node": "$node_name",
      "form": "timeslice",
      "slice_count": 8,
      "used_slices": 0,
      "memory_mib": 24576,
      "free_mib": 24576,
      "used_mib": 0,
      "sampled_at_millis": $now_ms
    }
  ]
}
EOF

kubectl -n "$NAMESPACE" create configmap telemetry-snapshot \
  --from-file=snapshot.json="$tmp/snapshot.json" \
  --dry-run=client -o yaml | kubectl apply -f -

kubectl -n "$NAMESPACE" apply -f test/e2e/kind/extender.yaml
kubectl -n "$NAMESPACE" rollout status deployment/gpu-reconcile-scheduler --timeout=180s

kubectl -n "$NAMESPACE" apply -f test/e2e/kind/scheduler.yaml
kubectl create clusterrolebinding gpu-reconcile-e2e-scheduler \
  --clusterrole=system:kube-scheduler \
  --serviceaccount="$NAMESPACE:scheduler" \
  --dry-run=client -o yaml | kubectl apply -f -

kubectl -n "$NAMESPACE" apply -f - <<'EOF'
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

sed "s/NAMESPACE/$NAMESPACE/g" test/e2e/kind/scheduler-config.yaml >"$tmp/scheduler-config.yaml"
kubectl -n "$NAMESPACE" create configmap scheduler-config \
  --from-file=config.yaml="$tmp/scheduler-config.yaml" \
  --dry-run=client -o yaml | kubectl apply -f -

sed "s|SCHEDULER_IMAGE|$SCHEDULER_IMAGE|g" test/e2e/kind/scheduler.yaml >"$tmp/scheduler.yaml"
kubectl -n "$NAMESPACE" apply -f "$tmp/scheduler.yaml"
kubectl -n "$NAMESPACE" rollout status deployment/gpu-reconcile-scheduler-secondary --timeout=180s

cat >"$tmp/pods.yaml" <<'EOF'
apiVersion: v1
kind: Pod
metadata:
  name: gpu-fit
  annotations:
    gpu-reconcile/memory-mib: "1024"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  containers:
    - name: app
      image: registry.k8s.io/pause:3.9
      resources:
        requests:
          nvidia.com/gpu: "1"
        limits:
          nvidia.com/gpu: "1"
---
apiVersion: v1
kind: Pod
metadata:
  name: gpu-too-big
  annotations:
    gpu-reconcile/memory-mib: "999999"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  containers:
    - name: app
      image: registry.k8s.io/pause:3.9
      resources:
        requests:
          nvidia.com/gpu: "1"
        limits:
          nvidia.com/gpu: "1"
EOF
kubectl -n "$NAMESPACE" apply -f "$tmp/pods.yaml"

kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-fit --timeout=120s
bound="$(kubectl -n "$NAMESPACE" get pod gpu-fit -o jsonpath='{.spec.nodeName}')"
if [ "$bound" != "$node_name" ]; then
  echo "e2e: gpu-fit landed on $bound, want $node_name" >&2
  kubectl -n "$NAMESPACE" describe pod gpu-fit >&2
  exit 1
fi

reason=""
for _ in $(seq 1 30); do
  describe="$(kubectl -n "$NAMESPACE" describe pod gpu-too-big 2>/dev/null || true)"
  if grep -q "measured_shortfall" <<<"$describe"; then
    reason="measured_shortfall"
    break
  fi
  sleep 1
done
if [ -z "$reason" ]; then
  echo "e2e: gpu-too-big was not rejected with measured_shortfall" >&2
  kubectl -n "$NAMESPACE" describe pod gpu-too-big >&2
  exit 1
fi
too_big_node="$(kubectl -n "$NAMESPACE" get pod gpu-too-big -o jsonpath='{.spec.nodeName}')"
if [ -n "$too_big_node" ]; then
  echo "e2e: gpu-too-big was bound to $too_big_node" >&2
  exit 1
fi

kubectl -n "$NAMESPACE" port-forward svc/gpu-reconcile-scheduler 18080:8080 >/dev/null 2>&1 &
pf_pid=$!
for _ in $(seq 1 20); do
  if curl -fsS http://127.0.0.1:18080/healthz >/dev/null 2>&1; then
    break
  fi
  sleep 0.5
done
if ! curl -fsS http://127.0.0.1:18080/metrics | grep -q 'extender_requests_total{method="standard_filter"}'; then
  echo "e2e: the extender did not record a standard_filter request" >&2
  exit 1
fi
kill "$pf_pid" >/dev/null 2>&1 || true
pf_pid=""

echo "e2e: gpu-fit scheduled on $node_name; gpu-too-big rejected with measured_shortfall"
