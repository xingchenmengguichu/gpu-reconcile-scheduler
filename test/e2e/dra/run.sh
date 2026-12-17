#!/usr/bin/env bash
# DRA conformance on a single-node kind cluster: a real kubelet discovers the
# driver through plugin registration, the default scheduler (with
# DynamicResourceAllocation enabled) allocates ResourceClaims, the driver
# prepares CDI devices, and the container runtime injects them.
#
# Assertions:
#   1. The driver DaemonSet becomes ready and publishes a ResourceSlice with
#      two synthetic devices.
#   2. Two pods start, each with a distinct GPU_RECONCILE_FAKE_DEVICE env var
#      and a readable CDI mount.
#   3. A third claim stays unallocated because both devices are held, and its
#      pod stays Pending.
#
# Requirements: docker, kind, kubectl. The driver image is built from
# deploy/images/Dockerfile.dra-driver and never pushed. Devices are synthetic;
# this proves the scheduling and device plumbing, not GPU hardware.
#
# Environment:
#   CLUSTER_NAME        kind cluster name (default gpu-reconcile-dra-<pid>;
#                       the suffix keeps concurrent runs from sharing or
#                       deleting each other's clusters)
#   NAMESPACE           namespace for the driver and workload (default dra-driver)
#   IMAGE               driver image tag (default dra-driver:e2e)
#   NODE_IMAGE          kind node image (default kindest/node:v1.35.8, digest pinned)
#   SKIP_CLUSTER_CREATE set to 1 when the cluster already exists
#   KEEP_CLUSTER        set to 1 to keep the cluster after the run
set -euo pipefail

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-dra-$$}"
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

# Every kubectl call runs against an isolated kubeconfig that only ever holds
# this script's kind cluster. If the cluster is gone, kubectl fails instead of
# falling back to whatever context the operator's default kubeconfig has,
# which could be a real cluster.
KUBECONFIG_DIR="$(mktemp -d)"
export KUBECONFIG="${KUBECONFIG_DIR}/kubeconfig"

cleanup() {
  if [[ "$KEEP_CLUSTER" != "1" && "$SKIP_CLUSTER_CREATE" != "1" ]]; then
    kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
  fi
  rm -rf "$KUBECONFIG_DIR"
}
trap cleanup EXIT

# load_image loads an image into the kind node. `kind load docker-image` uses
# ctr import with --digests, which fails on Docker Desktop when the containerd
# image store is enabled; the fallback streams the saved tar through stdin,
# which avoids file-path rewriting on Windows Git Bash clients entirely.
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

echo "== building driver image $IMAGE =="
docker build -f deploy/images/Dockerfile.dra-driver -t "$IMAGE" .
# The workload image is busybox rebuilt locally: pulled images can lose blobs
# in `docker save` under the containerd image store, which breaks the import.
docker build -f deploy/images/Dockerfile.dra-workload -t dra-workload:e2e .

if [[ "$SKIP_CLUSTER_CREATE" != "1" ]]; then
  echo "== creating kind cluster $CLUSTER_NAME ($NODE_IMAGE) =="
  kind create cluster --name "$CLUSTER_NAME" --image "$NODE_IMAGE" --config deploy/dra/kind-config.yaml --wait 300s
else
  # Reuse an existing cluster but still point the isolated kubeconfig at it.
  kind export kubeconfig --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG"
fi

echo "== loading images into kind =="
load_image "$IMAGE"
load_image dra-workload:e2e

# The driver's CDI spec injects one stand-in character device per synthetic
# GPU; CDI device nodes cannot be renamed, so the node must pre-create them.
echo "== creating stand-in device nodes on the node =="
node="$(kind get nodes --name "$CLUSTER_NAME" | head -1)"
docker exec "$node" sh -c 'for d in 0 1; do [ -e /dev/gpu-reconcile-fake-gpu-$d ] || { mknod /dev/gpu-reconcile-fake-gpu-$d c 1 3 && chmod 444 /dev/gpu-reconcile-fake-gpu-$d; }; done'
# The driver DaemonSet runs as non-root UID 65532; its hostPath plugin and
# CDI directories must be writable by that UID on this throwaway node.
docker exec "$node" sh -c 'mkdir -p /var/lib/kubelet/plugins_registry /var/run/cdi && chown 65532:65532 /var/lib/kubelet/plugins_registry /var/run/cdi'

echo "== deploying RBAC, DeviceClass, and DaemonSet =="
kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f deploy/dra/rbac.yaml
kubectl apply -f deploy/dra/deviceclass.yaml
kubectl apply -f deploy/dra/daemonset.yaml
kubectl -n "$NAMESPACE" rollout status daemonset/dra-driver --timeout=180s

echo "== waiting for the ResourceSlice =="
slice=""
for _ in $(seq 1 60); do
  slice="$(kubectl get resourceslices -o name 2>/dev/null | grep dra.gpu-reconcile.io || true)"
  if [[ -n "$slice" ]]; then
    break
  fi
  sleep 2
done
if [[ -z "$slice" ]]; then
  echo "e2e: driver never published a ResourceSlice" >&2
  kubectl -n "$NAMESPACE" logs daemonset/dra-driver || true
  exit 1
fi
devices="$(kubectl get resourceslices -o jsonpath="{range .items[?(@.spec.driver=='dra.gpu-reconcile.io')]}{.spec.devices[*].name}{'\n'}{end}")"
device_count="$(printf '%s' "$devices" | wc -w | tr -d '[:space:]')"
echo "published devices: $devices"
if [[ "$device_count" != "2" ]]; then
  echo "e2e: expected 2 published devices, got $device_count" >&2
  exit 1
fi

echo "== applying claims and pods =="
kubectl apply -f deploy/dra/workload.yaml

wait_for_pods() {
  for _ in $(seq 1 90); do
    ready1="$(kubectl -n "$NAMESPACE" get pod dra-conformance-1 -o jsonpath='{.status.phase}' 2>/dev/null || echo Missing)"
    ready2="$(kubectl -n "$NAMESPACE" get pod dra-conformance-2 -o jsonpath='{.status.phase}' 2>/dev/null || echo Missing)"
    if [[ "$ready1" == "Running" && "$ready2" == "Running" ]]; then
      return 0
    fi
    sleep 2
  done
  return 1
}
if ! wait_for_pods; then
  echo "e2e: workload pods never reached Running" >&2
  kubectl -n "$NAMESPACE" get pods || true
  kubectl -n "$NAMESPACE" describe pod dra-conformance-1 || true
  kubectl -n "$NAMESPACE" logs daemonset/dra-driver || true
  exit 1
fi

echo "== asserting per-pod device injection =="
device1="$(kubectl -n "$NAMESPACE" logs pod/dra-conformance-1 | head -2 | tr '\n' ' ')"
device2="$(kubectl -n "$NAMESPACE" logs pod/dra-conformance-2 | head -2 | tr '\n' ' ')"
echo "pod1: $device1"
echo "pod2: $device2"
if ! grep -q "DEVICE=gpu-" <<<"$device1" || ! grep -q "MOUNT_OK" <<<"$device1"; then
  echo "e2e: pod 1 has no injected device or mount: $device1" >&2
  exit 1
fi
if ! grep -q "DEVICE=gpu-" <<<"$device2" || ! grep -q "MOUNT_OK" <<<"$device2"; then
  echo "e2e: pod 2 has no injected device or mount: $device2" >&2
  exit 1
fi
dev1="${device1#DEVICE=}"; dev1="${dev1%% *}"
dev2="${device2#DEVICE=}"; dev2="${dev2%% *}"
if [[ "$dev1" == "$dev2" ]]; then
  echo "e2e: both pods got device $dev1; exclusivity failed" >&2
  exit 1
fi

echo "== asserting the third claim stays unallocated =="
for _ in $(seq 1 60); do
  # An unreachable cluster must fail the run, never count as "not Running".
  if ! phase3="$(kubectl -n "$NAMESPACE" get pod dra-conformance-3 -o jsonpath='{.status.phase}' 2>/dev/null)"; then
    echo "e2e: cluster unreachable while checking the over-subscribed claim" >&2
    exit 1
  fi
  if ! alloc3="$(kubectl -n "$NAMESPACE" get resourceclaim fake-gpu-3 -o jsonpath='{.status.allocation}' 2>/dev/null)"; then
    echo "e2e: cluster unreachable while reading the over-subscribed claim" >&2
    exit 1
  fi
  if [[ "$alloc3" != "" ]]; then
    echo "e2e: over-subscribed claim got an allocation: $alloc3" >&2
    exit 1
  fi
  if [[ "$phase3" == "Running" || "$phase3" == "Succeeded" ]]; then
    echo "e2e: over-subscribed pod started" >&2
    exit 1
  fi
  sleep 2
done
echo "over-subscribed claim correctly unallocated (pod phase: $phase3)"

state_entries() {
  docker exec "$node" sh -c 'grep -o claimUid /var/lib/kubelet/plugins_registry/dra.gpu-reconcile.io/state.json 2>/dev/null | wc -l' | tr -d '[:space:]'
}
cdi_specs() {
  docker exec "$node" sh -c 'ls /var/run/cdi/gpu-reconcile-*.yaml 2>/dev/null | wc -l' | tr -d '[:space:]'
}

echo "== asserting host CDI specs and prepared-claim state before restart =="
if [[ "$(cdi_specs)" != "2" ]]; then
  echo "e2e: expected 2 host CDI specs before restart, found $(cdi_specs)" >&2
  exit 1
fi
if [[ "$(state_entries)" != "2" ]]; then
  echo "e2e: expected 2 prepared-claim state entries before restart, found $(state_entries)" >&2
  exit 1
fi
# Remove the host CDI spec files so the restart must reconstruct them from the
# persisted state file instead of succeeding because stale files were already
# present. The driver pod's in-memory state is discarded by deleting the pod.
docker exec "$node" sh -c 'rm -f /var/run/cdi/gpu-reconcile-*.yaml'
if [[ "$(cdi_specs)" != "0" ]]; then
  echo "e2e: failed to remove host CDI specs before restart" >&2
  exit 1
fi

echo "== restarting the driver pod (recovery from persisted state) =="
kubectl -n "$NAMESPACE" delete pod -l app=dra-driver
kubectl -n "$NAMESPACE" rollout status daemonset/dra-driver --timeout=180s
cdi_count="0"
for _ in $(seq 1 60); do
  cdi_count="$(cdi_specs)"
  if [[ "$cdi_count" == "2" ]]; then
    break
  fi
  sleep 2
done
if [[ "$cdi_count" != "2" ]]; then
  echo "e2e: CDI spec files were not reconstructed after restart (found $cdi_count)" >&2
  kubectl -n "$NAMESPACE" logs -l app=dra-driver --tail=100 || true
  exit 1
fi
cdi_body="$(docker exec "$node" sh -c 'cat /var/run/cdi/gpu-reconcile-*.yaml')"
for d in "$dev1" "$dev2"; do
  if ! grep -q "name: $d" <<<"$cdi_body"; then
    echo "e2e: reconstructed CDI specs miss recovered device $d" >&2
    exit 1
  fi
done
phase1="$(kubectl -n "$NAMESPACE" get pod dra-conformance-1 -o jsonpath='{.status.phase}')"
phase2="$(kubectl -n "$NAMESPACE" get pod dra-conformance-2 -o jsonpath='{.status.phase}')"
if [[ "$phase1" != "Running" || "$phase2" != "Running" ]]; then
  echo "e2e: workload pods disturbed by driver restart: $phase1/$phase2" >&2
  exit 1
fi
generation="$(kubectl get resourceslices -o jsonpath="{range .items[?(@.spec.driver=='dra.gpu-reconcile.io')]}{.spec.pool.generation}{end}")"
if [[ "$generation" != "1" ]]; then
  echo "e2e: unchanged device set bumped the generation to $generation" >&2
  exit 1
fi
if ! alloc3="$(kubectl -n "$NAMESPACE" get resourceclaim fake-gpu-3 -o jsonpath='{.status.allocation}' 2>/dev/null)"; then
  echo "e2e: cluster unreachable while checking the over-subscribed claim after restart" >&2
  exit 1
fi
if [[ "$alloc3" != "" ]]; then
  echo "e2e: over-subscribed claim was allocated after restart: $alloc3" >&2
  exit 1
fi
if [[ "$(state_entries)" != "2" ]]; then
  echo "e2e: prepared-claim state was not preserved across restart" >&2
  exit 1
fi
echo "driver restart reconstructed both CDI specs from state; old pods stayed Running at generation $generation"

echo "== asserting a device-set change is refused while old claims are prepared =="
kubectl -n "$NAMESPACE" patch daemonset dra-driver --type=json \
  -p='[{"op":"replace","path":"/spec/template/spec/containers/0/args/1","value":"-device-count=1"}]'
refused="0"
for _ in $(seq 1 60); do
  driver_pods="$(kubectl -n "$NAMESPACE" get pods -l app=dra-driver -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null | tr -d '\r' || true)"
  while IFS= read -r driver_pod; do
    [[ -z "$driver_pod" ]] && continue
    driver_log="$(kubectl -n "$NAMESPACE" logs "$driver_pod" --tail=100 2>/dev/null || true)"
    if grep -q "refusing to change the device set" <<<"$driver_log"; then
      refused="1"
      break
    fi
  done <<<"$driver_pods"
  if [[ "$refused" == "1" ]]; then
    break
  fi
  sleep 2
done
if [[ "$refused" != "1" ]]; then
  echo "e2e: driver did not refuse a device-set change while prepared claims existed" >&2
  kubectl -n "$NAMESPACE" get pods || true
  kubectl -n "$NAMESPACE" logs -l app=dra-driver --tail=100 || true
  exit 1
fi
sleep 2
# Kubelet deletes ResourceSlices for a driver whose plugin stays deregistered
# past its wipe delay. That is safe here (no slice means no new allocations);
# if the slice still exists it must never carry a new generation or a reduced
# device set.
generation="$(kubectl get resourceslices -o jsonpath="{range .items[?(@.spec.driver=='dra.gpu-reconcile.io')]}{.spec.pool.generation}{end}" 2>/dev/null || true)"
devices_after="$(kubectl get resourceslices -o jsonpath="{range .items[?(@.spec.driver=='dra.gpu-reconcile.io')]}{.spec.devices[*].name}{' '}{end}" 2>/dev/null || true)"
device_count_after="$(printf '%s' "$devices_after" | wc -w | tr -d '[:space:]')"
if [[ -n "$generation" ]]; then
  if [[ "$generation" != "1" || "$device_count_after" != "2" ]]; then
    echo "e2e: refused device-set change mutated the slice (generation=$generation devices=$device_count_after)" >&2
    exit 1
  fi
else
  echo "driver refused device-set change and kubelet removed the stale ResourceSlice; state and CDI specs remain authoritative"
fi
phase1="$(kubectl -n "$NAMESPACE" get pod dra-conformance-1 -o jsonpath='{.status.phase}')"
phase2="$(kubectl -n "$NAMESPACE" get pod dra-conformance-2 -o jsonpath='{.status.phase}')"
if [[ "$phase1" != "Running" || "$phase2" != "Running" ]]; then
  echo "e2e: old workload pods disturbed by refused device-set change: $phase1/$phase2" >&2
  exit 1
fi
if [[ "$(cdi_specs)" != "2" || "$(state_entries)" != "2" ]]; then
  echo "e2e: refused device-set change removed host CDI specs or state entries" >&2
  exit 1
fi
echo "device-set change refused; state, CDI specs, and running pods stayed intact"

echo "== restoring the original device count and waiting for recovery =="
kubectl -n "$NAMESPACE" patch daemonset dra-driver --type=json \
  -p='[{"op":"replace","path":"/spec/template/spec/containers/0/args/1","value":"-device-count=2"}]'
kubectl -n "$NAMESPACE" rollout status daemonset/dra-driver --timeout=180s
recovered="0"
for _ in $(seq 1 60); do
  generation="$(kubectl get resourceslices -o jsonpath="{range .items[?(@.spec.driver=='dra.gpu-reconcile.io')]}{.spec.pool.generation}{end}" 2>/dev/null || true)"
  devices_after="$(kubectl get resourceslices -o jsonpath="{range .items[?(@.spec.driver=='dra.gpu-reconcile.io')]}{.spec.devices[*].name}{' '}{end}" 2>/dev/null || true)"
  device_count_after="$(printf '%s' "$devices_after" | wc -w | tr -d '[:space:]')"
  phase1="$(kubectl -n "$NAMESPACE" get pod dra-conformance-1 -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  phase2="$(kubectl -n "$NAMESPACE" get pod dra-conformance-2 -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  if [[ "$generation" == "1" && "$device_count_after" == "2" && "$(cdi_specs)" == "2" && "$(state_entries)" == "2" && "$phase1" == "Running" && "$phase2" == "Running" ]]; then
    recovered="1"
    break
  fi
  sleep 2
done
if [[ "$recovered" != "1" ]]; then
  echo "e2e: driver did not recover after restoring device-count=2 (generation=$generation devices=$device_count_after)" >&2
  kubectl -n "$NAMESPACE" get pods || true
  kubectl -n "$NAMESPACE" logs -l app=dra-driver --tail=100 || true
  exit 1
fi
echo "driver recovered original claims after restoring device-count=2"

echo "== DRA conformance passed =="
