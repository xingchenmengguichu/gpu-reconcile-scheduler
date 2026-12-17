#!/usr/bin/env bash
# Two-node DRA conformance on kind: one driver replica per node, one
# ResourceSlice per node with a node-named pool, and claims that the default
# scheduler can spread across the nodes. The pool name is the node name, so
# two nodes never collide on the same pool.
#
# Assertions:
#   1. Both driver DaemonSet pods become ready.
#   2. Each node publishes its own ResourceSlice: same driver, distinct
#      pool names equal to their node names, two devices each.
#   3. The three-claim workload reaches Running (four devices across two
#      nodes are enough), proving allocation spans both nodes.
#
# Requirements: docker, kind, kubectl. Devices are synthetic stand-in nodes;
# this proves multi-node pool separation and scheduling, not GPU hardware.
#
# Environment:
#   CLUSTER_NAME        kind cluster name (default gpu-reconcile-dra-multi-<pid>)
#   NAMESPACE           namespace for the driver and workload (default dra-driver)
#   IMAGE               driver image tag (default dra-driver:e2e)
#   NODE_IMAGE          kind node image (default kindest/node:v1.35.8, digest pinned)
#   SKIP_CLUSTER_CREATE set to 1 when the cluster already exists
#   KEEP_CLUSTER        set to 1 to keep the cluster after the run
set -euo pipefail

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-dra-multi-$$}"
NAMESPACE="${NAMESPACE:-dra-driver}"
IMAGE="${IMAGE:-dra-driver:e2e}"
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
validate_image NODE_IMAGE "$NODE_IMAGE"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

for tool in docker kind kubectl; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "e2e: missing tool: $tool" >&2
    exit 1
  fi
done

# Same isolation as the single-node script: kubectl only ever sees this run's
# throwaway kubeconfig, so a vanished kind context cannot fall back to the
# operator's default kubeconfig.
KUBECONFIG_DIR="$(mktemp -d)"
export KUBECONFIG="${KUBECONFIG_DIR}/kubeconfig"

cleanup() {
  if [[ "$KEEP_CLUSTER" != "1" && "$SKIP_CLUSTER_CREATE" != "1" ]]; then
    kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
  fi
  rm -rf "$KUBECONFIG_DIR"
}
trap cleanup EXIT

# load_image loads an image into every kind node. `kind load docker-image`
# imports with --digests, which fails on Docker Desktop when the containerd
# image store is enabled; the fallback streams the saved tar through stdin.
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

echo "== building images =="
docker build -f deploy/images/Dockerfile.dra-driver -t "$IMAGE" .
docker build -f deploy/images/Dockerfile.dra-workload -t dra-workload:e2e .

if [[ "$SKIP_CLUSTER_CREATE" != "1" ]]; then
  echo "== creating two-node kind cluster $CLUSTER_NAME ($NODE_IMAGE) =="
  kind create cluster --name "$CLUSTER_NAME" --image "$NODE_IMAGE" --config deploy/dra/kind-config-multi.yaml --wait 300s
else
  kind export kubeconfig --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG"
fi

node_count="$(kind get nodes --name "$CLUSTER_NAME" | wc -l | tr -d '[:space:]')"
if [[ "$node_count" != "2" ]]; then
  echo "e2e: expected 2 nodes, found $node_count" >&2
  exit 1
fi

echo "== loading images into kind =="
load_image "$IMAGE"
load_image dra-workload:e2e

echo "== creating stand-in device nodes on every node =="
while IFS= read -r node; do
  docker exec "$node" sh -c 'for d in 0 1; do [ -e /dev/gpu-reconcile-fake-gpu-$d ] || { mknod /dev/gpu-reconcile-fake-gpu-$d c 1 3 && chmod 444 /dev/gpu-reconcile-fake-gpu-$d; }; done'
done < <(kind get nodes --name "$CLUSTER_NAME")

echo "== deploying RBAC, DeviceClass, and DaemonSet =="
kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f deploy/dra/rbac.yaml
kubectl apply -f deploy/dra/deviceclass.yaml
kubectl apply -f deploy/dra/daemonset.yaml
kubectl -n "$NAMESPACE" rollout status daemonset/dra-driver --timeout=180s

echo "== waiting for one ResourceSlice per node =="
slice_count=0
for _ in $(seq 1 60); do
  slice_count="$(kubectl get resourceslices -o jsonpath="{range .items[?(@.spec.driver=='dra.gpu-reconcile.io')]}{.spec.pool.name}{'\n'}{end}" | wc -w | tr -d '[:space:]')"
  if [[ "$slice_count" == "2" ]]; then
    break
  fi
  sleep 2
done
if [[ "$slice_count" != "2" ]]; then
  echo "e2e: expected 2 ResourceSlices, found $slice_count" >&2
  kubectl get resourceslices -o yaml || true
  exit 1
fi

echo "== asserting node-named pools and device counts =="
pools="$(kubectl get resourceslices -o jsonpath="{range .items[?(@.spec.driver=='dra.gpu-reconcile.io')]}{.spec.pool.name}{' '}{.spec.nodeName}{'\n'}{end}")"
echo "$pools"
distinct_pools="$(printf '%s\n' "$pools" | awk '{print $1}' | sort -u | wc -l | tr -d '[:space:]')"
if [[ "$distinct_pools" != "2" ]]; then
  echo "e2e: expected 2 distinct pool names, found $distinct_pools" >&2
  exit 1
fi
if ! printf '%s\n' "$pools" | awk '{if ($1 != $2) {exit 1}}'; then
  echo "e2e: a pool name does not match its node name" >&2
  exit 1
fi
devices="$(kubectl get resourceslices -o jsonpath="{range .items[?(@.spec.driver=='dra.gpu-reconcile.io')]}{.spec.devices[*].name}{'\n'}{end}")"
device_count="$(printf '%s' "$devices" | wc -w | tr -d '[:space:]')"
if [[ "$device_count" != "4" ]]; then
  echo "e2e: expected 4 published devices across two nodes, found $device_count" >&2
  exit 1
fi
echo "published devices: $device_count across 2 pools"

echo "== applying claims and pods =="
kubectl apply -f deploy/dra/workload.yaml

running=0
total=0
for _ in $(seq 1 90); do
  if ! phases="$(kubectl -n "$NAMESPACE" get pods -l app=dra-conformance -o jsonpath='{range .items[*]}{.status.phase}{"\n"}{end}' 2>/dev/null)"; then
    echo "e2e: cluster unreachable while checking the workload" >&2
    exit 1
  fi
  total="$(printf '%s\n' "$phases" | grep -c . || true)"
  running="$(printf '%s\n' "$phases" | grep -c '^Running$' || true)"
  if [[ "$total" -eq 3 && "$running" -eq 3 ]]; then
    break
  fi
  sleep 2
done
if [[ "$total" -ne 3 || "$running" -ne 3 ]]; then
  echo "e2e: expected 3 Running workload pods, found running=$running total=$total" >&2
  kubectl -n "$NAMESPACE" get pods -l app=dra-conformance -o wide || true
  kubectl -n "$NAMESPACE" describe pod dra-conformance-3 || true
  kubectl -n "$NAMESPACE" get resourceclaims -o yaml || true
  kubectl get resourceslices -o yaml || true
  kubectl -n kube-system logs -l component=kube-scheduler --tail=100 || true
  exit 1
fi

echo "== asserting per-pod device injection =="
for pod in dra-conformance-1 dra-conformance-2 dra-conformance-3; do
  pod_logs=""
  for _ in $(seq 1 30); do
    if pod_logs="$(kubectl -n "$NAMESPACE" logs "pod/$pod" 2>/dev/null)" &&
      grep -q 'DEVICE=gpu-' <<<"$pod_logs" && grep -q 'MOUNT_OK' <<<"$pod_logs"; then
      break
    fi
    sleep 1
  done
  if ! grep -q 'DEVICE=gpu-' <<<"$pod_logs" || ! grep -q 'MOUNT_OK' <<<"$pod_logs"; then
    echo "e2e: $pod has no injected device or mount: $pod_logs" >&2
    exit 1
  fi
done

echo "== asserting the pods spread device allocation across nodes =="
# tr strips the CR that Windows kubectl adds, which would otherwise count one
# node twice.
nodes_used="$(kubectl -n "$NAMESPACE" get pods -l app=dra-conformance -o jsonpath='{range .items[*]}{.spec.nodeName}{"\n"}{end}' | tr -d '\r' | sort -u | wc -l | tr -d '[:space:]')"
echo "nodes hosting workloads: $nodes_used"
if [[ "$nodes_used" -lt 2 ]]; then
  echo "e2e: the workload did not span both nodes" >&2
  exit 1
fi

echo "== multi-node DRA conformance passed =="
