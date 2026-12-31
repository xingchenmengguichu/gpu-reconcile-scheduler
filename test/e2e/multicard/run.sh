#!/usr/bin/env bash
# Multi-card DRA gate e2e on a single-node kind cluster. It deploys the real
# lease-gate-controller binary (webhook and reconciler) with the synthetic DRA
# driver from deploy/dra and a minimal fake admission service that implements
# /reserve-selection, /bind, /activate, and /status. It proves that an ordinary
# GPU Pod is enrolled by the webhook, gets a deterministic exact ResourceClaim,
# has its gate removed after lease activation, and receives the selected
# synthetic device.
#
# Scope and limits:
#   - Real DRA driver, gate controller, webhook, Kubernetes 1.35 scheduling and
#     kubelet DRA preparation are exercised.
#   - Admission is the fake in-memory fixture in fake-admission/; it is not a
#     claim-grade admission authority and does not exercise the production L2
#     /reserve-selection implementation.
#   - Synthetic devices only; no real GPU, NVIDIA DRA, multi-node, or real
#     device-release evidence is claimed.
#
# Requirements: docker, kind (or KIND_BIN), kubectl, openssl, base64.
# The script creates a uniquely named cluster and always deletes it.
#
# Environment:
#   CLUSTER_NAME          kind cluster name (default gpu-reconcile-multicard-<pid>)
#   NAMESPACE             workload namespace (default multicard)
#   SYSTEM_NAMESPACE      controller/fake-admission namespace (default multicard-system)
#   DRIVER_NAMESPACE      DRA driver namespace (default dra-driver)
#   DRIVER_IMAGE          driver image tag (default dra-driver:e2e)
#   WORKLOAD_IMAGE        workload image tag (default dra-workload:e2e)
#   GATE_IMAGE            gate controller image tag (default lease-gate-controller:e2e)
#   FAKE_ADMISSION_IMAGE  fake admission image tag (default fake-admission:e2e)
#   NODE_IMAGE            kind node image (default pinned kindest/node:v1.35.8)
#   SCHEDULER_NAME        scheduler name injected by the webhook (default default-scheduler)
#   KIND_BIN              kind executable (default kind)
set -euo pipefail

# Keep POSIX container paths intact when the script runs under Windows Git Bash.
export MSYS_NO_PATHCONV=1

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-multicard-$$}"
NAMESPACE="${NAMESPACE:-multicard}"
SYSTEM_NAMESPACE="${SYSTEM_NAMESPACE:-multicard-system}"
DRIVER_NAMESPACE="${DRIVER_NAMESPACE:-dra-driver}"
DRIVER_IMAGE="${DRIVER_IMAGE:-dra-driver:e2e}"
WORKLOAD_IMAGE="${WORKLOAD_IMAGE:-dra-workload:e2e}"
GATE_IMAGE="${GATE_IMAGE:-lease-gate-controller:e2e}"
FAKE_ADMISSION_IMAGE="${FAKE_ADMISSION_IMAGE:-fake-admission:e2e}"
NODE_IMAGE="${NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
SCHEDULER_NAME="${SCHEDULER_NAME:-default-scheduler}"
KIND_BIN="${KIND_BIN:-kind}"
DRIVER_NAME="dra.gpu-reconcile.io"
DEVICE_CLASS="gpu-reconcile"
ATTRIBUTE_DOMAIN="gpu-reconcile.io"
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
validate_dns_name SYSTEM_NAMESPACE "$SYSTEM_NAMESPACE"
validate_dns_name DRIVER_NAMESPACE "$DRIVER_NAMESPACE"
validate_image DRIVER_IMAGE "$DRIVER_IMAGE"
validate_image WORKLOAD_IMAGE "$WORKLOAD_IMAGE"
validate_image GATE_IMAGE "$GATE_IMAGE"
validate_image FAKE_ADMISSION_IMAGE "$FAKE_ADMISSION_IMAGE"
validate_image NODE_IMAGE "$NODE_IMAGE"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

if ! command -v "$KIND_BIN" >/dev/null 2>&1; then
  echo "e2e: missing tool: kind (set KIND_BIN to the kind executable)" >&2
  exit 1
fi
for tool in docker kubectl openssl base64; do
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
    echo "e2e: multicard gate run failed; cluster $CLUSTER_NAME cleaned up" >&2
  fi
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

kube() {
  kubectl --kubeconfig "$KUBECONFIG" "$@"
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

wait_for_pod_phase() {
  local namespace="$1" pod="$2" want="$3" attempts="${4:-60}" phase=""
  for _ in $(seq 1 "$attempts"); do
    if phase="$(kube -n "$namespace" get pod "$pod" -o jsonpath='{.status.phase}' 2>/dev/null | tr -d '\r')"; then
      if [[ "$phase" == "$want" ]]; then
        return 0
      fi
    fi
    sleep 2
  done
  return 1
}

wait_for_gate_removed() {
  local namespace="$1" pod="$2" attempts="${3:-60}" gates=""
  for _ in $(seq 1 "$attempts"); do
    gates="$(kube -n "$namespace" get pod "$pod" -o jsonpath='{.spec.schedulingGates[*].name}' 2>/dev/null | tr -d '\r' || true)"
    if [[ "$gates" != *"$SCHEDULING_GATE"* ]]; then
      return 0
    fi
    sleep 1
  done
  return 1
}

dump_diagnostics() {
  local pod="$1"
  kube -n "$NAMESPACE" describe pod "$pod" || true
  kube -n "$NAMESPACE" get events --sort-by=.lastTimestamp | tail -20 || true
  kube -n "$SYSTEM_NAMESPACE" logs deployment/lease-gate-controller --tail=80 || true
  kube -n "$DRIVER_NAMESPACE" logs daemonset/dra-driver --tail=80 || true
}

apply_workload_pod() {
  local pod="$1"
  cat <<EOF | kube apply -f -
apiVersion: v1
kind: Pod
metadata:
  name: $pod
  namespace: $NAMESPACE
spec:
  restartPolicy: Never
  tolerations:
    - key: node-role.kubernetes.io/control-plane
      operator: Exists
      effect: NoSchedule
  containers:
    - name: workload
      image: $WORKLOAD_IMAGE
      imagePullPolicy: IfNotPresent
      command:
        - sh
        - -c
        - "echo DEVICE=\$GPU_RECONCILE_FAKE_DEVICE CLAIM=\$GPU_RECONCILE_CLAIM; cat /dev/gpu-reconcile-fake-\$GPU_RECONCILE_FAKE_DEVICE >/dev/null && echo MOUNT_OK; sleep 300"
      resources:
        requests:
          nvidia.com/gpu: "1"
          nvidia.com/gpumem: "1024"
        limits:
          nvidia.com/gpu: "1"
          nvidia.com/gpumem: "1024"
EOF
}

echo "== building images =="
docker build -f deploy/images/Dockerfile.dra-driver -t "$DRIVER_IMAGE" .
docker build -f deploy/images/Dockerfile.dra-workload -t "$WORKLOAD_IMAGE" .
docker build -f deploy/images/Dockerfile.lease-gate-controller -t "$GATE_IMAGE" .
docker build -f test/e2e/multicard/fake-admission/Dockerfile -t "$FAKE_ADMISSION_IMAGE" test/e2e/multicard/fake-admission

echo "== creating kind cluster $CLUSTER_NAME ($NODE_IMAGE) =="
cluster_created=1
"$KIND_BIN" create cluster --name "$CLUSTER_NAME" --image "$NODE_IMAGE" --config deploy/dra/kind-config.yaml --wait 300s
"$KIND_BIN" export kubeconfig --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG"

echo "== loading images into kind =="
load_image "$DRIVER_IMAGE"
load_image "$WORKLOAD_IMAGE"
load_image "$GATE_IMAGE"
load_image "$FAKE_ADMISSION_IMAGE"

node="$("$KIND_BIN" get nodes --name "$CLUSTER_NAME" | head -1 | tr -d '\r')"
if [[ -z "$node" ]]; then
  fail "kind returned no node for $CLUSTER_NAME"
fi
NODE="$(kube get nodes -o jsonpath='{.items[0].metadata.name}' | tr -d '\r')"
if [[ -z "$NODE" ]]; then
  fail "kind node has no name"
fi
echo "== preparing synthetic stand-in devices on $NODE =="
docker exec "$node" sh -c 'for d in 0 1; do [ -e /dev/gpu-reconcile-fake-gpu-$d ] || { mknod /dev/gpu-reconcile-fake-gpu-$d c 1 3 && chmod 444 /dev/gpu-reconcile-fake-gpu-$d; }; done'

echo "== deploying synthetic DRA driver from deploy/dra =="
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
published="$(kube get resourceslices -o jsonpath='{range .items[?(@.spec.driver=="dra.gpu-reconcile.io")]}{.spec.devices[*].name}{" "}{end}' | tr -d '\r')"
read -r -a devices <<<"$published"
if [[ "${#devices[@]}" != "2" ]]; then
  fail "expected 2 published synthetic devices, got ${#devices[@]}: $published"
fi
DEVICE_A="${devices[0]}"
DEVICE_B="${devices[1]}"
echo "published devices: ${devices[*]} (node=$NODE)"

echo "== creating namespaces and webhook TLS material =="
kube create namespace "$SYSTEM_NAMESPACE" --dry-run=client -o yaml | kube apply -f -
kube create namespace "$NAMESPACE" --dry-run=client -o yaml | kube apply -f -
kube label namespace "$NAMESPACE" gpu-reconcile/multicard=enabled --overwrite >/dev/null
tls_dir="$WORK_DIR"
if command -v cygpath >/dev/null 2>&1; then
  # Native openssl on Windows cannot resolve Git Bash /tmp paths.
  tls_dir="$(cygpath -m "$WORK_DIR")"
fi
openssl req -x509 -newkey rsa:2048 -nodes \
  -keyout "$tls_dir/tls.key" -out "$tls_dir/tls.crt" -days 1 \
  -subj "/CN=lease-gate-controller.${SYSTEM_NAMESPACE}.svc" \
  -addext "subjectAltName=DNS:lease-gate-controller.${SYSTEM_NAMESPACE}.svc,DNS:lease-gate-controller.${SYSTEM_NAMESPACE}.svc.cluster.local" >/dev/null 2>&1
webhook_crt_b64="$(base64 <"$WORK_DIR/tls.crt" | tr -d '\n')"
webhook_key_b64="$(base64 <"$WORK_DIR/tls.key" | tr -d '\n')"
cat <<EOF | kube -n "$SYSTEM_NAMESPACE" apply -f -
apiVersion: v1
kind: Secret
metadata:
  name: webhook-tls
type: kubernetes.io/tls
data:
  tls.crt: $webhook_crt_b64
  tls.key: $webhook_key_b64
EOF

echo "== deploying fake admission service =="
cat <<EOF | kube -n "$SYSTEM_NAMESPACE" apply -f -
apiVersion: apps/v1
kind: Deployment
metadata:
  name: fake-admission
spec:
  replicas: 1
  selector:
    matchLabels:
      app: fake-admission
  template:
    metadata:
      labels:
        app: fake-admission
    spec:
      tolerations:
        - key: node-role.kubernetes.io/control-plane
          operator: Exists
          effect: NoSchedule
      containers:
        - name: fake-admission
          image: $FAKE_ADMISSION_IMAGE
          imagePullPolicy: IfNotPresent
          args:
            - -listen=:8080
            - -node=$NODE
            - -devices=$DEVICE_A,$DEVICE_B
          ports:
            - name: http
              containerPort: 8080
          readinessProbe:
            httpGet:
              path: /readyz
              port: http
            initialDelaySeconds: 1
            periodSeconds: 2
---
apiVersion: v1
kind: Service
metadata:
  name: fake-admission
spec:
  selector:
    app: fake-admission
  ports:
    - name: http
      port: 8080
      targetPort: http
EOF
kube -n "$SYSTEM_NAMESPACE" rollout status deployment/fake-admission --timeout=120s

echo "== deploying gate controller RBAC, controller, and webhook service =="
cat <<EOF | kube apply -f -
apiVersion: v1
kind: ServiceAccount
metadata:
  name: lease-gate-controller
  namespace: $SYSTEM_NAMESPACE
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: lease-gate-controller
  namespace: $NAMESPACE
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list", "watch", "patch", "delete"]
  - apiGroups: ["resource.k8s.io"]
    resources: ["resourceclaims"]
    verbs: ["get", "list", "watch", "create", "delete"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: lease-gate-controller
  namespace: $NAMESPACE
subjects:
  - kind: ServiceAccount
    name: lease-gate-controller
    namespace: $SYSTEM_NAMESPACE
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: lease-gate-controller
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: lease-gate-controller
  namespace: $SYSTEM_NAMESPACE
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: lease-gate-controller
  template:
    metadata:
      labels:
        app: lease-gate-controller
    spec:
      serviceAccountName: lease-gate-controller
      tolerations:
        - key: node-role.kubernetes.io/control-plane
          operator: Exists
          effect: NoSchedule
      containers:
        - name: controller
          image: $GATE_IMAGE
          imagePullPolicy: IfNotPresent
          args:
            - -multi-card
            - -admission-url=http://fake-admission:8080
            - -node=$NODE
            - -namespace=$NAMESPACE
            - -webhook-scheduler-name=$SCHEDULER_NAME
            - -webhook-enforce-scheduler=true
            - -interval=1s
            - -resync=5s
            - -retry-base=500ms
            - -retry-max=5s
            - -webhook-listen=:9443
            - -webhook-cert=/etc/webhook-tls/tls.crt
            - -webhook-key=/etc/webhook-tls/tls.key
            - -metrics-addr=0.0.0.0:9094
            - -claim-driver=$DRIVER_NAME
            - -claim-device-class=$DEVICE_CLASS
            - -claim-attribute-domain=$ATTRIBUTE_DOMAIN
          ports:
            - name: webhook
              containerPort: 9443
            - name: metrics
              containerPort: 9094
          readinessProbe:
            httpGet:
              path: /readyz
              port: metrics
            initialDelaySeconds: 2
            periodSeconds: 5
          volumeMounts:
            - name: webhook-tls
              mountPath: /etc/webhook-tls
              readOnly: true
      volumes:
        - name: webhook-tls
          secret:
            secretName: webhook-tls
---
apiVersion: v1
kind: Service
metadata:
  name: lease-gate-controller
  namespace: $SYSTEM_NAMESPACE
spec:
  selector:
    app: lease-gate-controller
  ports:
    - name: webhook
      port: 443
      targetPort: webhook
      protocol: TCP
EOF
kube -n "$SYSTEM_NAMESPACE" rollout status deployment/lease-gate-controller --timeout=120s

echo "== configuring the mutating webhook for the workload namespace =="
ca_bundle="$(base64 <"$WORK_DIR/tls.crt" | tr -d '\n')"
cat <<EOF | kube apply -f -
apiVersion: admissionregistration.k8s.io/v1
kind: MutatingWebhookConfiguration
metadata:
  name: gpu-reconcile-multicard
webhooks:
  - name: lease-gate-controller.gpu-reconcile.io
    admissionReviewVersions: ["v1"]
    sideEffects: None
    failurePolicy: Fail
    timeoutSeconds: 10
    clientConfig:
      service:
        name: lease-gate-controller
        namespace: $SYSTEM_NAMESPACE
        path: /mutate
        port: 443
      caBundle: $ca_bundle
    rules:
      - apiGroups: [""]
        apiVersions: ["v1"]
        operations: ["CREATE"]
        resources: ["pods"]
    namespaceSelector:
      matchLabels:
        gpu-reconcile/multicard: enabled
EOF

assert_running_workload() {
  local pod="$1"
  if ! wait_for_gate_removed "$NAMESPACE" "$pod" 60; then
    dump_diagnostics "$pod"
    fail "pod $pod scheduling gate was not removed"
  fi
  if ! wait_for_pod_phase "$NAMESPACE" "$pod" Running 90; then
    dump_diagnostics "$pod"
    fail "pod $pod never reached Running"
  fi
  local mode slices_ann memory_ann scheduler lease_id lease_card lease_node uid
  mode="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.annotations.gpu-reconcile/mode}' | tr -d '\r')"
  slices_ann="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.annotations.gpu-reconcile/slices}' | tr -d '\r')"
  memory_ann="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.annotations.gpu-reconcile/memory-mib}' | tr -d '\r')"
  scheduler="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.spec.schedulerName}' | tr -d '\r')"
  lease_id="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.annotations.gpu-reconcile/lease-id}' | tr -d '\r')"
  lease_card="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.annotations.gpu-reconcile/lease-card-id}' | tr -d '\r')"
  lease_node="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.annotations.gpu-reconcile/lease-node}' | tr -d '\r')"
  uid="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.uid}' | tr -d '\r')"
  if [[ "$mode" != "multicard-dra" || "$slices_ann" != "1" || "$memory_ann" != "1024" ]]; then
    fail "pod $pod enrollment annotations mode=$mode slices=$slices_ann memory=$memory_ann"
  fi
  if [[ "$scheduler" != "$SCHEDULER_NAME" ]]; then
    fail "pod $pod schedulerName=$scheduler want $SCHEDULER_NAME"
  fi
  if [[ -z "$lease_id" || -z "$lease_card" || "$lease_node" != "$NODE" ]]; then
    fail "pod $pod lease annotations lease=$lease_id card=$lease_card node=$lease_node"
  fi
  local requests
  requests="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.spec.containers[0].resources.requests}' | tr -d '\r')"
  if [[ "$requests" == *nvidia.com/gpu* ]]; then
    fail "pod $pod still carries a competing nvidia.com/gpu request: $requests"
  fi
  local claim_name
  claim_name="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.spec.resourceClaims[0].resourceClaimName}' | tr -d '\r')"
  if [[ -z "$claim_name" || "$claim_name" != gpu-reconcile-* ]]; then
    fail "pod $pod injected claim name=$claim_name"
  fi
  local container_claim
  container_claim="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.spec.containers[0].resources.claims[0].name}' | tr -d '\r')"
  if [[ "$container_claim" != "gpu" ]]; then
    fail "pod $pod container claim name=$container_claim"
  fi
  local claim_lease claim_alloc claim_pod_uid claim_pod_name claim_mode claim_annotations
  claim_annotations="$(kube -n "$NAMESPACE" get resourceclaim "$claim_name" -o go-template='{{range $key, $value := .metadata.annotations}}{{$key}}={{$value}}{{"\n"}}{{end}}' | tr -d '\r')"
  claim_lease="$(printf '%s\n' "$claim_annotations" | grep '^gpu-reconcile.io/lease-id=' | cut -d= -f2-)"
  claim_alloc="$(printf '%s\n' "$claim_annotations" | grep '^gpu-reconcile.io/allocation-id=' | cut -d= -f2-)"
  claim_pod_uid="$(printf '%s\n' "$claim_annotations" | grep '^gpu-reconcile.io/pod-uid=' | cut -d= -f2-)"
  claim_pod_name="$(printf '%s\n' "$claim_annotations" | grep '^gpu-reconcile.io/pod-name=' | cut -d= -f2-)"
  claim_mode="$(printf '%s\n' "$claim_annotations" | grep '^gpu-reconcile.io/mode=' | cut -d= -f2-)"
  if [[ "$claim_lease" != "$lease_id" || -z "$claim_alloc" || "$claim_pod_uid" != "$uid" || "$claim_pod_name" != "$pod" || "$claim_mode" != "multicard-dra" ]]; then
    fail "claim $claim_name annotations lease=$claim_lease alloc=$claim_alloc pod_uid=$claim_pod_uid pod=$claim_pod_name mode=$claim_mode"
  fi
  local selector
  selector="$(kube -n "$NAMESPACE" get resourceclaim "$claim_name" -o jsonpath='{.spec.devices.requests[0].exactly.selectors[0].cel.expression}' | tr -d '\r')"
  for needle in "device.driver == \"$DRIVER_NAME\"" "device.attributes[\"$ATTRIBUTE_DOMAIN\"][\"node\"] == \"$NODE\"" "device.attributes[\"$ATTRIBUTE_DOMAIN\"][\"device_id\"]" "device.attributes[\"$ATTRIBUTE_DOMAIN\"][\"card_id\"]"; do
    if [[ "$selector" != *"$needle"* ]]; then
      fail "claim $claim_name selector $selector misses $needle"
    fi
  done
  local alloc_device alloc_pool
  alloc_device="$(kube -n "$NAMESPACE" get resourceclaim "$claim_name" -o jsonpath='{.status.allocation.devices.results[0].device}' | tr -d '\r')"
  alloc_pool="$(kube -n "$NAMESPACE" get resourceclaim "$claim_name" -o jsonpath='{.status.allocation.devices.results[0].pool}' | tr -d '\r')"
  if [[ -z "$alloc_device" || "$alloc_pool" != "$NODE" ]]; then
    fail "claim $claim_name allocation device=$alloc_device pool=$alloc_pool"
  fi
  if [[ "$alloc_device" != "$DEVICE_A" && "$alloc_device" != "$DEVICE_B" ]]; then
    fail "claim $claim_name allocated unexpected device $alloc_device"
  fi
  if [[ "$lease_card" != "$alloc_device" ]]; then
    fail "lease card $lease_card does not match allocated synthetic device $alloc_device"
  fi
  local logs=""
  for _ in $(seq 1 30); do
    logs="$(kube -n "$NAMESPACE" logs "pod/$pod" 2>/dev/null | head -2 | tr '\n' ' ' || true)"
    if [[ "$logs" == *"DEVICE=$alloc_device"* && "$logs" == *"MOUNT_OK"* ]]; then
      break
    fi
    sleep 1
  done
  echo "pod=$pod lease=$lease_id card=$lease_card device=$alloc_device logs=$logs"
  if [[ "$logs" != *"DEVICE=$alloc_device"* || "$logs" != *"MOUNT_OK"* ]]; then
    fail "pod $pod did not receive device $alloc_device: $logs"
  fi
  LAST_CLAIM_NAME="$claim_name"
  LAST_DEVICE="$alloc_device"
}

echo "== scenario 1: ordinary GPU Pod through webhook and gate controller =="
apply_workload_pod multicard-workload-1
assert_running_workload multicard-workload-1
CLAIM_1="$LAST_CLAIM_NAME"
DEVICE_1="$LAST_DEVICE"
echo "PASS: ordinary GPU Pod enrolled, claim $CLAIM_1 allocated $DEVICE_1, gate removed, device injected"

echo "== scenario 2: second ordinary GPU Pod uses the other synthetic device =="
apply_workload_pod multicard-workload-2
assert_running_workload multicard-workload-2
CLAIM_2="$LAST_CLAIM_NAME"
DEVICE_2="$LAST_DEVICE"
if [[ "$DEVICE_2" == "$DEVICE_1" ]]; then
  fail "both Pods received the same device $DEVICE_1"
fi
if [[ "$CLAIM_2" == "$CLAIM_1" ]]; then
  fail "both Pods referenced the same claim $CLAIM_1"
fi
echo "PASS: second Pod bound the other device $DEVICE_2 (claim $CLAIM_2)"

echo "== scenario 3: a third Pod stays gated with no free card and no claim =="
apply_workload_pod multicard-workload-3
sleep 8
phase3="$(kube -n "$NAMESPACE" get pod multicard-workload-3 -o jsonpath='{.status.phase}' | tr -d '\r')"
gate3="$(kube -n "$NAMESPACE" get pod multicard-workload-3 -o jsonpath='{.spec.schedulingGates[*].name}' | tr -d '\r')"
claim3="$(kube -n "$NAMESPACE" get pod multicard-workload-3 -o jsonpath='{.spec.resourceClaims[0].resourceClaimName}' | tr -d '\r')"
if [[ "$phase3" != "Pending" || "$gate3" != *"$SCHEDULING_GATE"* ]]; then
  dump_diagnostics multicard-workload-3
  fail "third Pod phase=$phase3 gates=$gate3, want Pending and gated"
fi
if kube -n "$NAMESPACE" get resourceclaim "$claim3" >/dev/null 2>&1; then
  fail "third Pod claim $claim3 was created despite no free card"
fi
echo "PASS: third Pod stayed gated with no claim (phase=$phase3)"

echo "== cleanup checks before cluster deletion =="
kube -n "$NAMESPACE" delete pod multicard-workload-3 --wait=true >/dev/null
kube -n "$NAMESPACE" delete pod multicard-workload-1 multicard-workload-2 --wait=true >/dev/null
kube -n "$NAMESPACE" get pods --no-headers 2>/dev/null || true

echo "== multicard DRA gate passed (synthetic fixtures; fake admission; claim_grade=false) =="
