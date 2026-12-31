#!/usr/bin/env bash
# L1 design-gate spike for multi-card DRA exact binding on a single-node kind
# cluster. Synthetic devices only; no admission service, lease activation, or
# real GPU is involved. The run answers whether Kubernetes 1.35 accepts a
# gated Pod that references a ResourceClaim which does not exist yet, whether
# the controller sequence (create exact claim, then remove the gate) binds the
# target device, and which negative selectors stay unallocated.
#
# Assertions:
#   1. A gated Pod with a resourceClaimName that does not exist is accepted by
#      the API server and stays Pending/SchedulingGated.
#   2. Removing the gate while the claim is still missing leaves the Pod
#      blocked (not Running) and allocates nothing.
#   3. Creating an exact ResourceClaim for gpu-0 while the Pod is gated leaves
#      the claim unallocated; removing the gate makes the scheduler allocate
#      gpu-0, bind the Pod, and inject gpu-0 into the container.
#   4. A second exact claim binds the other synthetic device gpu-1; only that
#      device is injected.
#   5. A selector naming the wrong card/device combination and a second claim
#      for an already held card both stay unallocated with the Pod Pending.
#   6. Deleting a gated Pod before removing the gate leaves an unallocated
#      claim that must be cleaned up explicitly.
#   7. Deleting a running Pod lets kubelet unprepare the claim; the driver
#      removes its prepared-state entry and CDI spec, and no duplicate
#      allocation remains.
#
# Lease/claim activation mismatch is not exercised here: deploy/dra runs the
# driver without -admission-url, so no lease is created or activated. That
# fail-closed path is covered by the claim and driver unit tests.
#
# Requirements: docker, kind, kubectl. Set KIND_BIN if kind is not on PATH.
# The script creates a uniquely named cluster and always deletes it.
#
# Environment:
#   CLUSTER_NAME     kind cluster name (default gpu-reconcile-multicard-spike-<pid>)
#   NAMESPACE        workload namespace (default multicard-spike)
#   DRIVER_NAMESPACE driver namespace (default dra-driver)
#   DRIVER_IMAGE     driver image tag (default dra-driver:e2e)
#   WORKLOAD_IMAGE   workload image tag (default dra-workload:e2e)
#   NODE_IMAGE       kind node image (default pinned kindest/node:v1.35.8)
#   KIND_BIN         kind executable (default kind)
set -euo pipefail

# Keep POSIX container paths intact when the script runs under Windows Git Bash.
export MSYS_NO_PATHCONV=1

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-multicard-spike-$$}"
NAMESPACE="${NAMESPACE:-multicard-spike}"
DRIVER_NAMESPACE="${DRIVER_NAMESPACE:-dra-driver}"
DRIVER_IMAGE="${DRIVER_IMAGE:-dra-driver:e2e}"
WORKLOAD_IMAGE="${WORKLOAD_IMAGE:-dra-workload:e2e}"
NODE_IMAGE="${NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
KIND_BIN="${KIND_BIN:-kind}"
DRIVER_NAME="dra.gpu-reconcile.io"
DEVICE_CLASS="gpu-reconcile"
SCHEDULING_GATE="gpu-reconcile/lease-bound"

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
validate_dns_name DRIVER_NAMESPACE "$DRIVER_NAMESPACE"
validate_image DRIVER_IMAGE "$DRIVER_IMAGE"
validate_image WORKLOAD_IMAGE "$WORKLOAD_IMAGE"
validate_image NODE_IMAGE "$NODE_IMAGE"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

if ! command -v "$KIND_BIN" >/dev/null 2>&1; then
  echo "e2e: missing tool: kind (set KIND_BIN to the kind executable)" >&2
  exit 1
fi
for tool in docker kubectl; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "e2e: missing tool: $tool" >&2
    exit 1
  fi
done

if "$KIND_BIN" get clusters 2>/dev/null | grep -qx "$CLUSTER_NAME"; then
  echo "e2e: kind cluster $CLUSTER_NAME already exists; use a unique CLUSTER_NAME" >&2
  exit 1
fi

KUBECONFIG_DIR="$(mktemp -d)"
WORK_DIR="$(mktemp -d)"
export KUBECONFIG="${KUBECONFIG_DIR}/kubeconfig"

cluster_created=0
cleanup() {
  local status=$?
  if [[ "$cluster_created" == "1" ]]; then
    "$KIND_BIN" delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
  fi
  rm -rf "$KUBECONFIG_DIR" "$WORK_DIR"
  if [[ "$status" != "0" ]]; then
    echo "e2e: multicard spike failed; cluster $CLUSTER_NAME cleaned up" >&2
  fi
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

load_image() {
  local image="$1"
  if "$KIND_BIN" load docker-image "$image" --name "$CLUSTER_NAME" 2>/dev/null; then
    return 0
  fi
  echo "kind load failed for $image; falling back to ctr import" >&2
  local node
  while IFS= read -r node; do
    docker save "$image" | docker exec -i "$node" ctr --namespace=k8s.io images import --all-platforms -
  done < <("$KIND_BIN" get nodes --name "$CLUSTER_NAME")
}

kube() {
  kubectl --kubeconfig "$KUBECONFIG" "$@"
}

wait_for_pod_phase() {
  local pod="$1" want="$2" attempts="${3:-45}" phase=""
  for _ in $(seq 1 "$attempts"); do
    if phase="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.status.phase}' 2>/dev/null)"; then
      if [[ "$phase" == "$want" ]]; then
        return 0
      fi
    fi
    sleep 2
  done
  return 1
}

wait_for_pod_running() {
  local pod="$1" attempts="${2:-60}"
  wait_for_pod_phase "$pod" Running "$attempts"
}

wait_for_pod_gone() {
  local pod="$1" attempts="${2:-30}"
  for _ in $(seq 1 "$attempts"); do
    if ! kube -n "$NAMESPACE" get pod "$pod" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  return 1
}

wait_for_claim_gone() {
  local claim="$1" attempts="${2:-30}"
  for _ in $(seq 1 "$attempts"); do
    if ! kube -n "$NAMESPACE" get resourceclaim "$claim" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  return 1
}

wait_for_failed_scheduling() {
  local pod="$1" attempts="${2:-45}"
  for _ in $(seq 1 "$attempts"); do
    if kube -n "$NAMESPACE" get events --field-selector "involvedObject.name=$pod" 2>/dev/null | grep -q "FailedScheduling"; then
      return 0
    fi
    sleep 2
  done
  return 1
}

claim_allocation() {
  kube -n "$NAMESPACE" get resourceclaim "$1" -o jsonpath='{.status.allocation}' 2>/dev/null || true
}

apply_exact_claim() {
  local claim="$1" device="$2" card="$3"
  cat <<EOF | kube apply -f -
apiVersion: resource.k8s.io/v1
kind: ResourceClaim
metadata:
  name: $claim
  namespace: $NAMESPACE
spec:
  devices:
    requests:
      - name: gpu
        exactly:
          deviceClassName: $DEVICE_CLASS
          allocationMode: ExactCount
          count: 1
          selectors:
            - cel:
                expression: 'device.driver == "$DRIVER_NAME" && device.attributes["gpu-reconcile.io"]["type"] == "fake-gpu" && device.attributes["gpu-reconcile.io"]["node"] == "$NODE" && device.attributes["gpu-reconcile.io"]["device_id"] == "$device" && device.attributes["gpu-reconcile.io"]["card_id"] == "$card"'
EOF
}

apply_workload_pod() {
  local pod="$1" claim="$2" gated="$3"
  local gates=""
  if [[ "$gated" == "1" ]]; then
    gates="  schedulingGates:
    - name: $SCHEDULING_GATE
"
  fi
  cat <<EOF | kube apply -f -
apiVersion: v1
kind: Pod
metadata:
  name: $pod
  namespace: $NAMESPACE
spec:
  restartPolicy: Never
$gates  tolerations:
    - key: node-role.kubernetes.io/control-plane
      operator: Exists
      effect: NoSchedule
  resourceClaims:
    - name: gpu
      resourceClaimName: $claim
  containers:
    - name: workload
      image: $WORKLOAD_IMAGE
      imagePullPolicy: IfNotPresent
      command:
        - sh
        - -c
        - "echo DEVICE=\$GPU_RECONCILE_FAKE_DEVICE CLAIM=\$GPU_RECONCILE_CLAIM; cat /dev/gpu-reconcile-fake-\$GPU_RECONCILE_FAKE_DEVICE >/dev/null && echo MOUNT_OK; sleep 300"
      resources:
        claims:
          - name: gpu
EOF
}

remove_scheduling_gate() {
  local pod="$1"
  kube -n "$NAMESPACE" patch pod "$pod" --type=json \
    -p='[{"op":"replace","path":"/spec/schedulingGates","value":[]}]' >/dev/null
}

echo "== building images =="
docker build -f deploy/images/Dockerfile.dra-driver -t "$DRIVER_IMAGE" .
docker build -f deploy/images/Dockerfile.dra-workload -t "$WORKLOAD_IMAGE" .

echo "== creating kind cluster $CLUSTER_NAME ($NODE_IMAGE) =="
cluster_created=1
"$KIND_BIN" create cluster --name "$CLUSTER_NAME" --image "$NODE_IMAGE" --config deploy/dra/kind-config.yaml --wait 300s
"$KIND_BIN" export kubeconfig --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG"

echo "== loading images into kind =="
load_image "$DRIVER_IMAGE"
load_image "$WORKLOAD_IMAGE"

node="$("$KIND_BIN" get nodes --name "$CLUSTER_NAME" | head -1 | tr -d '\r')"
if [[ -z "$node" ]]; then
  fail "kind returned no node for $CLUSTER_NAME"
fi
echo "== preparing synthetic stand-in devices on $node =="
docker exec "$node" sh -c 'for d in 0 1; do [ -e /dev/gpu-reconcile-fake-gpu-$d ] || { mknod /dev/gpu-reconcile-fake-gpu-$d c 1 3 && chmod 444 /dev/gpu-reconcile-fake-gpu-$d; }; done'

echo "== deploying RBAC, DeviceClass, and DaemonSet from deploy/dra =="
kube create namespace "$DRIVER_NAMESPACE" --dry-run=client -o yaml | kube apply -f -
kube apply -f deploy/dra/rbac.yaml
kube apply -f deploy/dra/deviceclass.yaml
kube apply -f deploy/dra/daemonset.yaml
kube -n "$DRIVER_NAMESPACE" rollout status daemonset/dra-driver --timeout=180s

echo "== waiting for the ResourceSlice with two synthetic devices =="
slice=""
for _ in $(seq 1 60); do
  slice="$(kube get resourceslices -o name 2>/dev/null | grep "$DRIVER_NAME" || true)"
  if [[ -n "$slice" ]]; then
    break
  fi
  sleep 2
done
if [[ -z "$slice" ]]; then
  kube -n "$DRIVER_NAMESPACE" logs daemonset/dra-driver --tail=100 || true
  fail "driver never published a ResourceSlice"
fi
kube get resourceslices -o yaml >"$WORK_DIR/resourceslice.yaml"
cat "$WORK_DIR/resourceslice.yaml"
if ! grep -Fq "gpu-reconcile.io/card_id:" "$WORK_DIR/resourceslice.yaml"; then
  fail "published ResourceSlice has no card_id attribute"
fi
published="$(kube get resourceslices -o jsonpath='{range .items[?(@.spec.driver=="dra.gpu-reconcile.io")]}{.spec.devices[*].name}{" "}{end}' | tr -d '\r')"
read -r -a devices <<<"$published"
if [[ "${#devices[@]}" != "2" ]]; then
  fail "expected 2 published synthetic devices, got ${#devices[@]}: $published"
fi
NODE="$(kube get nodes -o jsonpath='{.items[0].metadata.name}' | tr -d '\r')"
DEVICE_A="${devices[0]}"
DEVICE_B="${devices[1]}"
CARD_A="$DEVICE_A"
CARD_B="$DEVICE_B"
echo "published devices: ${devices[*]} (node=$NODE; default synthetic publisher sets card_id = device_id)"
kube create namespace "$NAMESPACE" --dry-run=client -o yaml | kube apply -f -

echo "== scenario 1: gated Pod referencing a non-existent ResourceClaim =="
apply_workload_pod spike-gated-missing spike-claim-missing 1
sleep 5
phase="$(kube -n "$NAMESPACE" get pod spike-gated-missing -o jsonpath='{.status.phase}')"
reason="$(kube -n "$NAMESPACE" get pod spike-gated-missing -o jsonpath='{.status.conditions[?(@.type=="PodScheduled")].reason}')"
gate="$(kube -n "$NAMESPACE" get pod spike-gated-missing -o jsonpath='{.spec.schedulingGates[0].name}')"
echo "pod accepted: phase=$phase reason=$reason gate=$gate"
if [[ "$phase" != "Pending" || "$reason" != "SchedulingGated" || "$gate" != "$SCHEDULING_GATE" ]]; then
  fail "gated Pod with missing claim was not accepted as Pending/SchedulingGated"
fi
if kube -n "$NAMESPACE" get resourceclaim spike-claim-missing >/dev/null 2>&1; then
  fail "missing claim unexpectedly exists"
fi
sleep 6
phase="$(kube -n "$NAMESPACE" get pod spike-gated-missing -o jsonpath='{.status.phase}')"
if [[ "$phase" != "Pending" ]]; then
  fail "gated Pod with missing claim left Pending: $phase"
fi
echo "PASS: API server accepted gated Pod with missing claim; Pod stayed Pending (phase=$phase)"

echo "== scenario 2: removing the gate while the claim is still absent =="
remove_scheduling_gate spike-gated-missing
sleep 10
phase="$(kube -n "$NAMESPACE" get pod spike-gated-missing -o jsonpath='{.status.phase}')"
reason="$(kube -n "$NAMESPACE" get pod spike-gated-missing -o jsonpath='{.status.conditions[?(@.type=="PodScheduled")].reason}')"
echo "after gate removed without claim: phase=$phase reason=$reason"
if [[ "$phase" == "Running" || "$phase" == "Succeeded" ]]; then
  fail "Pod entered $phase without a ResourceClaim"
fi
if kube -n "$NAMESPACE" get resourceclaim spike-claim-missing >/dev/null 2>&1; then
  fail "claim spike-claim-missing appeared unexpectedly"
fi
echo "PASS: gate removal without a claim does not run the Pod (phase=$phase, reason=$reason)"

echo "== scenario 3: exact claim for $DEVICE_A, then gate removal =="
apply_workload_pod spike-exact-gpu0 spike-claim-exact-gpu0 1
sleep 4
if ! kube -n "$NAMESPACE" get resourceclaim spike-claim-exact-gpu0 >/dev/null 2>&1; then
  echo "claim spike-claim-exact-gpu0 does not exist yet (as expected before controller creation)"
fi
apply_exact_claim spike-claim-exact-gpu0 "$DEVICE_A" "$CARD_A"
sleep 6
alloc="$(claim_allocation spike-claim-exact-gpu0)"
phase="$(kube -n "$NAMESPACE" get pod spike-exact-gpu0 -o jsonpath='{.status.phase}')"
reason="$(kube -n "$NAMESPACE" get pod spike-exact-gpu0 -o jsonpath='{.status.conditions[?(@.type=="PodScheduled")].reason}')"
echo "while gated: claim allocation='$alloc' pod phase=$phase reason=$reason"
if [[ -n "$alloc" ]]; then
  fail "claim was allocated while the Pod was gated: $alloc"
fi
if [[ "$phase" != "Pending" || "$reason" != "SchedulingGated" ]]; then
  fail "gated Pod was not held: phase=$phase reason=$reason"
fi
remove_scheduling_gate spike-exact-gpu0
if ! wait_for_pod_running spike-exact-gpu0 60; then
  kube -n "$NAMESPACE" describe pod spike-exact-gpu0 || true
  kube -n "$NAMESPACE" get events --sort-by=.lastTimestamp || true
  fail "Pod spike-exact-gpu0 never reached Running"
fi
alloc="$(claim_allocation spike-claim-exact-gpu0)"
if ! grep -Fq "\"device\":\"$DEVICE_A\"" <<<"$alloc"; then
  fail "claim allocation does not name $DEVICE_A: $alloc"
fi
if ! grep -Fq "\"pool\":\"$NODE\"" <<<"$alloc"; then
  fail "claim allocation does not name pool/node $NODE: $alloc"
fi
pod_node="$(kube -n "$NAMESPACE" get pod spike-exact-gpu0 -o jsonpath='{.spec.nodeName}')"
logs=""
for _ in $(seq 1 30); do
  logs="$(kube -n "$NAMESPACE" logs pod/spike-exact-gpu0 2>/dev/null | head -2 | tr '\n' ' ' || true)"
  if grep -Fq "DEVICE=$DEVICE_A" <<<"$logs" && grep -Fq "MOUNT_OK" <<<"$logs"; then
    break
  fi
  sleep 1
done
echo "pod node=$pod_node allocation=$alloc logs=$logs"
if ! grep -Fq "DEVICE=$DEVICE_A" <<<"$logs" || ! grep -Fq "MOUNT_OK" <<<"$logs"; then
  fail "pod did not receive exact device $DEVICE_A: $logs"
fi
if [[ "$pod_node" != "$NODE" ]]; then
  fail "pod scheduled on $pod_node, want $NODE"
fi
kube -n "$NAMESPACE" get events --field-selector "involvedObject.name=spike-exact-gpu0" --sort-by=.lastTimestamp | tail -5
echo "PASS: exact claim allocated $DEVICE_A on $NODE and container injected it"

echo "== scenario 4: exact claim for the other synthetic device $DEVICE_B =="
apply_exact_claim spike-claim-exact-gpu1 "$DEVICE_B" "$CARD_B"
apply_workload_pod spike-exact-gpu1 spike-claim-exact-gpu1 0
if ! wait_for_pod_running spike-exact-gpu1 60; then
  kube -n "$NAMESPACE" describe pod spike-exact-gpu1 || true
  fail "Pod spike-exact-gpu1 never reached Running"
fi
alloc1="$(claim_allocation spike-claim-exact-gpu1)"
logs1=""
for _ in $(seq 1 30); do
  logs1="$(kube -n "$NAMESPACE" logs pod/spike-exact-gpu1 2>/dev/null | head -2 | tr '\n' ' ' || true)"
  if grep -Fq "DEVICE=$DEVICE_B" <<<"$logs1" && grep -Fq "MOUNT_OK" <<<"$logs1"; then
    break
  fi
  sleep 1
done
echo "gpu1 allocation=$alloc1 logs=$logs1"
if ! grep -Fq "\"device\":\"$DEVICE_B\"" <<<"$alloc1" || ! grep -Fq "DEVICE=$DEVICE_B" <<<"$logs1" || ! grep -Fq "MOUNT_OK" <<<"$logs1"; then
  fail "second exact claim did not bind $DEVICE_B"
fi
if [[ "$alloc" == "$alloc1" ]]; then
  fail "both claims received the same allocation result"
fi
echo "PASS: second exact claim bound $DEVICE_B; both cards are independently exact-bound"

echo "== scenario 5: negative exact selectors =="
apply_exact_claim spike-claim-wrong-combo "$DEVICE_A" "$CARD_B"
apply_workload_pod spike-wrong-combo spike-claim-wrong-combo 0
apply_exact_claim spike-claim-second-gpu0 "$DEVICE_A" "$CARD_A"
apply_workload_pod spike-second-gpu0 spike-claim-second-gpu0 0
if ! wait_for_failed_scheduling spike-wrong-combo 45; then
  fail "wrong card/device claim did not fail scheduling"
fi
if ! wait_for_failed_scheduling spike-second-gpu0 45; then
  fail "duplicate card claim did not fail scheduling"
fi
sleep 4
for pod in spike-wrong-combo spike-second-gpu0; do
  phase="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.status.phase}')"
  echo "$pod phase=$phase"
  if [[ "$phase" == "Running" || "$phase" == "Succeeded" ]]; then
    fail "$pod unexpectedly reached $phase"
  fi
done
for claim in spike-claim-wrong-combo spike-claim-second-gpu0; do
  alloc_bad="$(claim_allocation "$claim")"
  echo "$claim allocation='$alloc_bad'"
  if [[ -n "$alloc_bad" ]]; then
    fail "$claim unexpectedly allocated: $alloc_bad"
  fi
done
kube -n "$NAMESPACE" get events --field-selector "involvedObject.name=spike-wrong-combo" --sort-by=.lastTimestamp | tail -3
kube -n "$NAMESPACE" get events --field-selector "involvedObject.name=spike-second-gpu0" --sort-by=.lastTimestamp | tail -3
echo "PASS: wrong card/device and duplicate-card selectors stayed unallocated (Pods Pending)"

# Remove the pending negatives before any running Pod is deleted so they cannot
# be scheduled later during cleanup.
kube -n "$NAMESPACE" delete pod spike-wrong-combo spike-second-gpu0 --wait=true >/dev/null
kube -n "$NAMESPACE" delete resourceclaim spike-claim-wrong-combo spike-claim-second-gpu0 --wait=true >/dev/null

echo "== scenario 6: deleting a gated Pod before gate removal =="
apply_workload_pod spike-early-pod spike-early-claim 1
sleep 4
apply_exact_claim spike-early-claim "$DEVICE_A" "$CARD_A"
sleep 4
alloc_early="$(claim_allocation spike-early-claim)"
phase_early="$(kube -n "$NAMESPACE" get pod spike-early-pod -o jsonpath='{.status.phase}')"
echo "early: pod phase=$phase_early claim allocation='$alloc_early'"
if [[ -n "$alloc_early" ]]; then
  fail "early-delete claim allocated before pod was deleted"
fi
kube -n "$NAMESPACE" delete pod spike-early-pod --wait=true >/dev/null
if ! wait_for_pod_gone spike-early-pod; then
  fail "spike-early-pod still exists after delete"
fi
alloc_early="$(claim_allocation spike-early-claim)"
if ! kube -n "$NAMESPACE" get resourceclaim spike-early-claim >/dev/null 2>&1; then
  echo "claim spike-early-claim was auto-deleted with the Pod"
else
  echo "claim spike-early-claim remains after Pod deletion: allocation='$alloc_early'"
  if [[ -n "$alloc_early" ]]; then
    fail "early-delete claim got an allocation while the Pod was gone"
  fi
fi
kube -n "$NAMESPACE" delete resourceclaim spike-early-claim --wait=true >/dev/null
if ! wait_for_claim_gone spike-early-claim; then
  fail "claim cleanup did not delete spike-early-claim"
fi
echo "PASS: early Pod deletion left no allocation; explicit claim cleanup removed the claim"

echo "== scenario 7: deleting a running Pod and observing driver unprepare =="
claim_uid="$(kube -n "$NAMESPACE" get resourceclaim spike-claim-exact-gpu0 -o jsonpath='{.metadata.uid}' | tr -d '\r')"
state_path="/var/lib/kubelet/plugins_registry/dra.gpu-reconcile.io/state.json"
state_before="$(docker exec "$node" cat "$state_path" 2>/dev/null || true)"
if ! grep -Fq "$claim_uid" <<<"$state_before"; then
  fail "driver prepared state does not contain claim UID $claim_uid before Pod delete"
fi
cdi_before="$(docker exec "$node" sh -c 'ls /var/run/cdi/gpu-reconcile-*.yaml 2>/dev/null | wc -l' | tr -d '[:space:]')"
kube -n "$NAMESPACE" delete pod spike-exact-gpu0 --wait=true >/dev/null
if ! wait_for_pod_gone spike-exact-gpu0; then
  fail "spike-exact-gpu0 still exists after delete"
fi
state_after=""
for _ in $(seq 1 30); do
  state_after="$(docker exec "$node" cat "$state_path" 2>/dev/null || true)"
  if ! grep -Fq "$claim_uid" <<<"$state_after"; then
    break
  fi
  sleep 1
done
if grep -Fq "$claim_uid" <<<"$state_after"; then
  fail "driver prepared state still contains claim UID $claim_uid after Pod delete"
fi
cdi_after="$(docker exec "$node" sh -c 'ls /var/run/cdi/gpu-reconcile-*.yaml 2>/dev/null | wc -l' | tr -d '[:space:]')"
alloc_after_delete="$(claim_allocation spike-claim-exact-gpu0)"
echo "before: cdi=$cdi_before; after Pod delete: claim allocation='$alloc_after_delete' cdi=$cdi_after"
echo "driver state after Pod delete: $state_after"
if [[ "$cdi_after" -ge "$cdi_before" ]]; then
  fail "CDI spec count did not decrease after Pod delete ($cdi_before -> $cdi_after)"
fi
if [[ -n "$alloc_after_delete" ]]; then
  echo "note: claim spike-claim-exact-gpu0 retained an allocation after Pod deletion: $alloc_after_delete"
fi
remaining_alloc="$(kube -n "$NAMESPACE" get resourceclaims -o jsonpath='{range .items[*]}{.metadata.name}: {.status.allocation}{"\n"}{end}' | tr -d '\r')"
echo "remaining claims after first Pod delete:"
printf '%s\n' "$remaining_alloc"
kube -n "$NAMESPACE" delete pod spike-exact-gpu1 --wait=true >/dev/null
if ! wait_for_pod_gone spike-exact-gpu1; then
  fail "spike-exact-gpu1 still exists after delete"
fi
sleep 3
cdi_final="$(docker exec "$node" sh -c 'ls /var/run/cdi/gpu-reconcile-*.yaml 2>/dev/null | wc -l' | tr -d '[:space:]')"
state_final="$(docker exec "$node" cat "$state_path" 2>/dev/null || true)"
echo "after deleting both running Pods: cdi=$cdi_final state=$state_final"
if [[ "$cdi_final" != "0" ]]; then
  fail "CDI specs remain after deleting all running Pods: $cdi_final"
fi
for claim in spike-claim-exact-gpu0 spike-claim-exact-gpu1; do
  kube -n "$NAMESPACE" delete resourceclaim "$claim" --wait=true >/dev/null
done
kube -n "$NAMESPACE" delete pod spike-gated-missing --wait=true >/dev/null
sleep 2
remaining_pods="$(kube -n "$NAMESPACE" get pods --no-headers 2>/dev/null || true)"
if [[ -n "$remaining_pods" ]]; then
  echo "remaining pods after cleanup:"
  printf '%s\n' "$remaining_pods"
fi
echo "NOTE: lease activation and claim/lease name mismatch fail-closed are not exercised by this API-level spike (deploy/dra runs without -admission-url); see plugins/kube-scheduler/claim and plugins/dra-driver unit tests."
echo "== multicard DRA spike passed (synthetic fixtures; claim_grade=false) =="
