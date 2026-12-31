#!/usr/bin/env bash
# Multi-node and multi-zone DRA gate e2e on a two-node kind cluster.
#
# Scope and limits:
#   - Two kind nodes, each with two synthetic DRA devices mapped to canonical
#     card IDs <node>/card-0 and <node>/card-1.
#   - Production admission serve (directory telemetry, node-zone catalog,
#     static DRA device map, named callers, persistent journal), the real
#     lease-gate-controller multi-card path with no fixed node, the synthetic
#     DRA driver, and the real evidence observer.
#   - Pods request a zone through nodeSelector topology.kubernetes.io/zone and
#     must land on the selected node; a zone with no free card stays gated even
#     while another node has capacity; releasing a Pod with fresh evidence
#     returns capacity to that zone.
#   - Synthetic devices and synthetic telemetry only. No real GPU, NVIDIA DRA,
#     multi-zone hardware, or claim-grade result is claimed.
#
# Requirements: docker, kind (or KIND_BIN), kubectl, openssl, base64, curl, python.
# The script creates a uniquely named cluster and always deletes it.
set -euo pipefail

export MSYS_NO_PATHCONV=1

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-multinode-$$}"
NAMESPACE="${NAMESPACE:-multinode}"
SYSTEM_NAMESPACE="${SYSTEM_NAMESPACE:-multinode-system}"
DRIVER_NAMESPACE="${DRIVER_NAMESPACE:-dra-driver}"
DRIVER_IMAGE="${DRIVER_IMAGE:-dra-driver:e2e}"
WORKLOAD_IMAGE="${WORKLOAD_IMAGE:-dra-workload:e2e}"
GATE_IMAGE="${GATE_IMAGE:-lease-gate-controller:e2e}"
ADMISSION_IMAGE="${ADMISSION_IMAGE:-admission:e2e}"
OBSERVER_IMAGE="${OBSERVER_IMAGE:-lease-controller:e2e}"
NODE_IMAGE="${NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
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
validate_image ADMISSION_IMAGE "$ADMISSION_IMAGE"
validate_image OBSERVER_IMAGE "$OBSERVER_IMAGE"
validate_image NODE_IMAGE "$NODE_IMAGE"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

for tool in docker "$KIND_BIN" kubectl openssl base64 curl; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "e2e: missing tool: $tool" >&2
    exit 1
  fi
done
if command -v python >/dev/null 2>&1 && python -c 'import json' >/dev/null 2>&1; then
  PYTHON_BIN=python
elif command -v python3 >/dev/null 2>&1 && python3 -c 'import json' >/dev/null 2>&1; then
  PYTHON_BIN=python3
else
  echo "e2e: missing python with json support" >&2
  exit 1
fi

if "$KIND_BIN" get clusters 2>/dev/null | grep -qx "$CLUSTER_NAME"; then
  echo "e2e: kind cluster $CLUSTER_NAME already exists; use a unique CLUSTER_NAME" >&2
  exit 1
fi

KUBECONFIG_DIR="$(mktemp -d)"
WORK_DIR="$(mktemp -d)"
export KUBECONFIG="${KUBECONFIG_DIR}/kubeconfig"
WORK_DIR_REAL="$WORK_DIR"
if command -v cygpath >/dev/null 2>&1; then
  WORK_DIR_REAL="$(cygpath -m "$WORK_DIR")"
fi

cluster_created=0
port_forward_pid=""
cleanup() {
  local status=$?
  if [[ -n "$port_forward_pid" ]]; then
    kill "$port_forward_pid" >/dev/null 2>&1 || true
  fi
  if [[ "$cluster_created" == "1" ]]; then
    "$KIND_BIN" delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
  fi
  rm -rf "$KUBECONFIG_DIR" "$WORK_DIR"
  if [[ "$status" != "0" ]]; then
    echo "e2e: multinode run failed; cluster $CLUSTER_NAME cleaned up" >&2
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
  local namespace="$1" pod="$2" want="$3" attempts="${4:-90}" phase=""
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
  local namespace="$1" pod="$2" attempts="${3:-90}" gates=""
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
  kube -n "$NAMESPACE" get events --sort-by=.lastTimestamp | tail -25 || true
  kube -n "$SYSTEM_NAMESPACE" logs deployment/admission --tail=80 || true
  kube -n "$SYSTEM_NAMESPACE" logs deployment/lease-gate-controller --tail=80 || true
  kube -n "$SYSTEM_NAMESPACE" logs deployment/observer --tail=80 || true
  kube -n "$DRIVER_NAMESPACE" logs daemonset/dra-driver --tail=80 || true
}

apply_workload_pod() {
  local pod="$1" zone="$2"
  cat <<EOF | kube apply -f -
apiVersion: v1
kind: Pod
metadata:
  name: $pod
  namespace: $NAMESPACE
spec:
  restartPolicy: Never
  terminationGracePeriodSeconds: 0
  schedulerName: default-scheduler
  tolerations:
    - key: node-role.kubernetes.io/control-plane
      operator: Exists
      effect: NoSchedule
  nodeSelector:
    topology.kubernetes.io/zone: $zone
  containers:
    - name: workload
      image: $WORKLOAD_IMAGE
      imagePullPolicy: IfNotPresent
      command:
        - sh
        - -c
        - "echo DEVICE=\$GPU_RECONCILE_FAKE_DEVICE; sleep 300"
      resources:
        requests:
          nvidia.com/gpu: "1"
          nvidia.com/gpumem: "1024"
        limits:
          nvidia.com/gpu: "1"
          nvidia.com/gpumem: "1024"
EOF
}

apply_unzoned_workload_pod() {
  local pod="$1"
  cat <<EOF | kube apply -f -
apiVersion: v1
kind: Pod
metadata:
  name: $pod
  namespace: $NAMESPACE
spec:
  restartPolicy: Never
  terminationGracePeriodSeconds: 0
  schedulerName: default-scheduler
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
        - "echo DEVICE=\$GPU_RECONCILE_FAKE_DEVICE; sleep 300"
      resources:
        requests:
          nvidia.com/gpu: "1"
          nvidia.com/gpumem: "1024"
        limits:
          nvidia.com/gpu: "1"
          nvidia.com/gpumem: "1024"
EOF
}

lease_for_pod() {
  local pod_id="$1"
  curl -sS -H "Authorization: Bearer $OWNER_TOKEN" "http://127.0.0.1:18090/status" |
    "$PYTHON_BIN" -c '
import json, sys
pod_id = sys.argv[1]
data = json.load(sys.stdin)
for lease in data.get("leases", []):
    if lease.get("pod_id") == pod_id:
        print("%s|%s|%s|%s|%s" % (lease.get("id"), lease.get("state"), lease.get("node"), lease.get("card_id"), lease.get("device_id")))
        raise SystemExit(0)
raise SystemExit(1)
' "$pod_id"
}

assert_running_and_bound() {
  local pod="$1" want_zone="$2" want_node="$3"
  if ! wait_for_gate_removed "$NAMESPACE" "$pod" 90; then
    dump_diagnostics "$pod"
    fail "pod $pod scheduling gate was not removed"
  fi
  if ! wait_for_pod_phase "$NAMESPACE" "$pod" Running 120; then
    dump_diagnostics "$pod"
    fail "pod $pod never reached Running"
  fi
  local node zone node_selector lease_id lease_node lease_card lease_device
  node="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.spec.nodeName}' | tr -d '\r')"
  zone="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.annotations.gpu-reconcile/lease-node}' | tr -d '\r')"
  node_selector="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.spec.nodeSelector.topology\.kubernetes\.io/zone}' | tr -d '\r')"
  lease_id="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.annotations.gpu-reconcile/lease-id}' | tr -d '\r')"
  lease_node="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.annotations.gpu-reconcile/lease-node}' | tr -d '\r')"
  lease_card="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.annotations.gpu-reconcile/lease-card-id}' | tr -d '\r')"
  if [[ -z "$lease_id" || -z "$lease_node" || -z "$lease_card" ]]; then
    dump_diagnostics "$pod"
    fail "pod $pod is missing lease annotations"
  fi
  if [[ "$node_selector" != "$want_zone" || "$zone" != "$want_node" || "$lease_node" != "$want_node" || "$node" != "$want_node" ]]; then
    dump_diagnostics "$pod"
    fail "pod $pod placement mismatch: pod node=$node selector=$node_selector lease node=$lease_node want zone=$want_zone node=$want_node"
  fi
  local status_line
  if ! status_line="$(lease_for_pod "$NAMESPACE/$pod")"; then
    dump_diagnostics "$pod"
    fail "pod $pod has no admission lease"
  fi
  lease_device="$(printf '%s' "$status_line" | cut -d'|' -f5)"
  if [[ "$(printf '%s' "$status_line" | cut -d'|' -f2)" != "active" ]]; then
    dump_diagnostics "$pod"
    fail "pod $pod lease is not active: $status_line"
  fi
  if [[ "$(printf '%s' "$status_line" | cut -d'|' -f3)" != "$want_node" || "$(printf '%s' "$status_line" | cut -d'|' -f4)" != "$lease_card" ]]; then
    fail "pod $pod lease placement differs from annotations: $status_line vs $lease_card/$lease_node"
  fi
  if [[ "$lease_device" != "$lease_card" && "$lease_device" != "$want_node/"* ]]; then
    fail "pod $pod lease device is not canonical: $lease_device"
  fi
  local claim_name claim_selector
  claim_name="$(kube -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.spec.resourceClaims[0].resourceClaimName}' | tr -d '\r')"
  if [[ -z "$claim_name" ]]; then
    fail "pod $pod has no injected ResourceClaim reference"
  fi
  claim_selector="$(kube -n "$NAMESPACE" get resourceclaim "$claim_name" -o jsonpath='{.spec.devices.requests[0].exactly.selectors[0].cel.expression}' | tr -d '\r')"
  local lease_device_name="${lease_device#*/}"
  for expected in "$DRIVER_NAME" "$want_node" "$lease_card" "$lease_device_name"; do
    if [[ "$claim_selector" != *"$expected"* ]]; then
      dump_diagnostics "$pod"
      fail "claim $claim_name selector $claim_selector is missing $expected"
    fi
  done
  echo "$node|$lease_card|$lease_device|$lease_id"
}

echo "== building images =="
docker build -f deploy/images/Dockerfile.dra-driver -t "$DRIVER_IMAGE" .
docker build -f deploy/images/Dockerfile.dra-workload -t "$WORKLOAD_IMAGE" .
docker build -f deploy/images/Dockerfile.lease-gate-controller -t "$GATE_IMAGE" .
docker build -f deploy/images/Dockerfile.extender -t "$ADMISSION_IMAGE" .
docker build -f deploy/images/Dockerfile.lease-controller -t "$OBSERVER_IMAGE" .

echo "== creating two-node kind cluster $CLUSTER_NAME =="
cluster_created=1
"$KIND_BIN" create cluster --name "$CLUSTER_NAME" --image "$NODE_IMAGE" --config deploy/dra/kind-config-multi.yaml --wait 300s
"$KIND_BIN" export kubeconfig --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG"

echo "== loading images =="
for image in "$DRIVER_IMAGE" "$WORKLOAD_IMAGE" "$GATE_IMAGE" "$ADMISSION_IMAGE" "$OBSERVER_IMAGE"; do
  load_image "$image"
done

mapfile -t NODES < <(kube get nodes -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' | tr -d '\r')
if [[ "${#NODES[@]}" != "2" ]]; then
  fail "expected two kind nodes, got ${#NODES[@]}"
fi
NODE_A="${NODES[0]}"
NODE_B="${NODES[1]}"
echo "== nodes: $NODE_A (zone-a), $NODE_B (zone-b) =="
kube label node "$NODE_A" topology.kubernetes.io/zone=zone-a --overwrite >/dev/null
kube label node "$NODE_B" topology.kubernetes.io/zone=zone-b --overwrite >/dev/null

echo "== preparing synthetic devices on both nodes =="
for node in "$NODE_A" "$NODE_B"; do
  docker exec "$node" sh -c 'for d in 0 1; do [ -e /dev/gpu-reconcile-fake-gpu-$d ] || { mknod /dev/gpu-reconcile-fake-gpu-$d c 1 3 && chmod 444 /dev/gpu-reconcile-fake-gpu-$d; }; done'
done

CARDS_A_0="$NODE_A/card-0"
CARDS_A_1="$NODE_A/card-1"
CARDS_B_0="$NODE_B/card-0"
CARDS_B_1="$NODE_B/card-1"

write_snapshots() {
  local now_ms="$(( $(date +%s) * 1000 ))"
  cat >"$WORK_DIR/node-a.json" <<EOF
{"sampled_at_millis":$now_ms,"cards":[
{"id":"$CARDS_A_0","node":"$NODE_A","form":"whole","slice_count":1,"used_slices":0,"memory_mib":8192,"free_mib":8192,"used_mib":0,"declared_free_mib":8192,"declared_source":"static-capacity"},
{"id":"$CARDS_A_1","node":"$NODE_A","form":"whole","slice_count":1,"used_slices":0,"memory_mib":8192,"free_mib":8192,"used_mib":0,"declared_free_mib":8192,"declared_source":"static-capacity"}
]}
EOF
  cat >"$WORK_DIR/node-b.json" <<EOF
{"sampled_at_millis":$now_ms,"cards":[
{"id":"$CARDS_B_0","node":"$NODE_B","form":"whole","slice_count":1,"used_slices":0,"memory_mib":8192,"free_mib":8192,"used_mib":0,"declared_free_mib":8192,"declared_source":"static-capacity"},
{"id":"$CARDS_B_1","node":"$NODE_B","form":"whole","slice_count":1,"used_slices":0,"memory_mib":8192,"free_mib":8192,"used_mib":0,"declared_free_mib":8192,"declared_source":"static-capacity"}
]}
EOF
}
write_snapshots
cat >"$WORK_DIR/device-map.json" <<EOF
{"devices":[
{"pool":"$NODE_A","device":"gpu-0","node":"$NODE_A","card_id":"$CARDS_A_0","form":"whole","memory_mib":8192,"slice_count":1},
{"pool":"$NODE_A","device":"gpu-1","node":"$NODE_A","card_id":"$CARDS_A_1","form":"whole","memory_mib":8192,"slice_count":1},
{"pool":"$NODE_B","device":"gpu-0","node":"$NODE_B","card_id":"$CARDS_B_0","form":"whole","memory_mib":8192,"slice_count":1},
{"pool":"$NODE_B","device":"gpu-1","node":"$NODE_B","card_id":"$CARDS_B_1","form":"whole","memory_mib":8192,"slice_count":1}
]}
EOF
cat >"$WORK_DIR/zones.json" <<EOF
{"zones":{"$NODE_A":"zone-a","$NODE_B":"zone-b"}}
EOF

OWNER_TOKEN="$(openssl rand -hex 16)"
OBSERVER_TOKEN="$(openssl rand -hex 16)"
READER_TOKEN="$(openssl rand -hex 16)"
printf '%s' "$OWNER_TOKEN" >"$WORK_DIR/owner-token"
printf '%s' "$OBSERVER_TOKEN" >"$WORK_DIR/observer-token"
printf '%s' "$READER_TOKEN" >"$WORK_DIR/reader-token"
cat >"$WORK_DIR/callers.json" <<EOF
{"callers":[
{"name":"owner","token":"$OWNER_TOKEN"},
{"name":"observer","token":"$OBSERVER_TOKEN","evidence_observer":true},
{"name":"reader","token":"$READER_TOKEN","read_only":true}
]}
EOF
chmod 0600 "$WORK_DIR/owner-token" "$WORK_DIR/observer-token" "$WORK_DIR/reader-token" "$WORK_DIR/callers.json"

echo "== creating namespaces, TLS, and configuration =="
for ns in "$SYSTEM_NAMESPACE" "$NAMESPACE" "$DRIVER_NAMESPACE"; do
  kube create namespace "$ns" --dry-run=client -o yaml | kube apply -f - >/dev/null
done
kube label namespace "$NAMESPACE" gpu-reconcile/multinode=enabled --overwrite >/dev/null

tls_dir="$WORK_DIR"
if command -v cygpath >/dev/null 2>&1; then
  tls_dir="$(cygpath -m "$WORK_DIR")"
fi
openssl req -x509 -newkey rsa:2048 -nodes \
  -keyout "$tls_dir/tls.key" -out "$tls_dir/tls.crt" -days 1 \
  -subj "/CN=lease-gate-controller.${SYSTEM_NAMESPACE}.svc" \
  -addext "subjectAltName=DNS:lease-gate-controller.${SYSTEM_NAMESPACE}.svc,DNS:lease-gate-controller.${SYSTEM_NAMESPACE}.svc.cluster.local" >/dev/null 2>&1
webhook_crt_b64="$(base64 <"$WORK_DIR/tls.crt" | tr -d '\n')"
webhook_key_b64="$(base64 <"$WORK_DIR/tls.key" | tr -d '\n')"
cat <<EOF | kube -n "$SYSTEM_NAMESPACE" apply -f - >/dev/null
apiVersion: v1
kind: Secret
metadata:
  name: webhook-tls
type: kubernetes.io/tls
data:
  tls.crt: $webhook_crt_b64
  tls.key: $webhook_key_b64
EOF
kube -n "$SYSTEM_NAMESPACE" create secret generic admission-callers \
  --from-file=callers.json="$WORK_DIR_REAL/callers.json" \
  --from-file=owner-token="$WORK_DIR_REAL/owner-token" \
  --from-file=observer-token="$WORK_DIR_REAL/observer-token" \
  --from-file=reader-token="$WORK_DIR_REAL/reader-token" \
  --dry-run=client -o yaml | kube apply -f - >/dev/null
kube -n "$SYSTEM_NAMESPACE" create configmap multinode-telemetry \
  --from-file=node-a.json="$WORK_DIR_REAL/node-a.json" \
  --from-file=node-b.json="$WORK_DIR_REAL/node-b.json" \
  --dry-run=client -o yaml | kube apply -f - >/dev/null
kube -n "$SYSTEM_NAMESPACE" create configmap multinode-device-map \
  --from-file=device-map.json="$WORK_DIR_REAL/device-map.json" \
  --dry-run=client -o yaml | kube apply -f - >/dev/null
kube -n "$SYSTEM_NAMESPACE" create configmap multinode-node-zones \
  --from-file=zones.json="$WORK_DIR_REAL/zones.json" \
  --dry-run=client -o yaml | kube apply -f - >/dev/null

echo "== deploying synthetic DRA driver with multi-node device map =="
kube -n "$DRIVER_NAMESPACE" create configmap device-map \
  --from-file=device-map.json="$WORK_DIR_REAL/device-map.json" \
  --dry-run=client -o yaml | kube apply -f - >/dev/null
kube apply -f deploy/dra/rbac.yaml -f deploy/dra/deviceclass.yaml -f deploy/dra/daemonset.yaml >/dev/null
cat >"$WORK_DIR/driver-patch.json" <<'EOF'
[
  {"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"-device-map=/etc/dra/device-map.json"},
  {"op":"add","path":"/spec/template/spec/containers/0/volumeMounts/-","value":{"name":"device-map","mountPath":"/etc/dra","readOnly":true}},
  {"op":"add","path":"/spec/template/spec/volumes/-","value":{"name":"device-map","configMap":{"name":"device-map"}}}
]
EOF
kube -n "$DRIVER_NAMESPACE" patch daemonset dra-driver --type=json --patch-file="$WORK_DIR_REAL/driver-patch.json" >/dev/null
kube -n "$DRIVER_NAMESPACE" rollout status daemonset/dra-driver --timeout=180s >/dev/null
slices=""
for _ in $(seq 1 60); do
  slices="$(kube get resourceslices -l "resource.k8s.io/driver=$DRIVER_NAME" -o jsonpath='{range .items[*]}{.spec.nodeName}{"\n"}{end}' 2>/dev/null | tr -d '\r' || true)"
  if [[ -n "$slices" ]] && [[ "$(printf '%s\n' "$slices" | grep -c .)" -ge 2 ]]; then
    break
  fi
  sleep 2
done
kube get resourceslices -o json | "$PYTHON_BIN" -c '
import json, sys
driver, node_a, node_b = sys.argv[1:4]
seen = {}
for item in json.load(sys.stdin).get("items", []):
    spec = item.get("spec", {})
    if spec.get("driver") != driver:
        continue
    node = spec.get("nodeName", "")
    names = sorted(device.get("name", "") for device in spec.get("devices", []))
    seen.setdefault(node, set()).update(names)
for node in (node_a, node_b):
    if seen.get(node) != {"gpu-0", "gpu-1"}:
        print("published devices:", seen, file=sys.stderr)
        raise SystemExit(1)
' "$DRIVER_NAME" "$NODE_A" "$NODE_B" || fail "ResourceSlice publication does not contain two devices per node"

echo "== deploying production admission serve =="
cat <<EOF | kube -n "$SYSTEM_NAMESPACE" apply -f - >/dev/null
apiVersion: v1
kind: ServiceAccount
metadata:
  name: admission
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: admission
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: admission
  template:
    metadata:
      labels:
        app: admission
    spec:
      serviceAccountName: admission
      tolerations:
        - key: node-role.kubernetes.io/control-plane
          operator: Exists
          effect: NoSchedule
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: admission
          image: $ADMISSION_IMAGE
          imagePullPolicy: IfNotPresent
          command: ["/usr/local/bin/gpu-reconcile-scheduler", "serve"]
          args:
            - -addr=:8080
            - -journal=/data/leases.json
            - -telemetry-dir=/etc/gpu-reconcile/telemetry
            - -device-map=/etc/gpu-reconcile/device-map/device-map.json
            - -node-zones-file=/etc/gpu-reconcile/node-zones/zones.json
            - -auth-config=/etc/gpu-reconcile/auth/callers.json
            - -margin-mib=0
            - -max-age=30m
            - -declared-max-age-millis=1800000
            - -evidence-max-age=10m
            - -max-live-leases-per-card=1
            - -form-policy=strict
            - -idle-after=5m
            - -retention=24h
            - -interval=2s
          ports:
            - name: http
              containerPort: 8080
          readinessProbe:
            httpGet:
              path: /readyz
              port: http
            initialDelaySeconds: 2
            periodSeconds: 3
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop: ["ALL"]
          volumeMounts:
            - name: data
              mountPath: /data
            - name: telemetry
              mountPath: /etc/gpu-reconcile/telemetry
              readOnly: true
            - name: device-map
              mountPath: /etc/gpu-reconcile/device-map
              readOnly: true
            - name: node-zones
              mountPath: /etc/gpu-reconcile/node-zones
              readOnly: true
            - name: auth
              mountPath: /etc/gpu-reconcile/auth
              readOnly: true
      volumes:
        - name: data
          emptyDir: {}
        - name: telemetry
          configMap:
            name: multinode-telemetry
        - name: device-map
          configMap:
            name: multinode-device-map
        - name: node-zones
          configMap:
            name: multinode-node-zones
        - name: auth
          secret:
            secretName: admission-callers
---
apiVersion: v1
kind: Service
metadata:
  name: admission
spec:
  selector:
    app: admission
  ports:
    - name: http
      port: 8080
      targetPort: http
EOF
kube -n "$SYSTEM_NAMESPACE" rollout status deployment/admission --timeout=120s >/dev/null

echo "== deploying multi-card gate controller without a fixed node =="
cat <<EOF | kube apply -f - >/dev/null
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
    verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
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
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: controller
          image: $GATE_IMAGE
          imagePullPolicy: IfNotPresent
          args:
            - -multi-card
            - -admission-url=http://admission:8080
            - -admission-token-env=ADMISSION_TOKEN
            - -namespace=$NAMESPACE
            - -webhook-scheduler-name=default-scheduler
            - -webhook-enforce-scheduler=true
            - -interval=1s
            - -resync=5s
            - -retry-base=300ms
            - -retry-max=3s
            - -webhook-listen=:9443
            - -webhook-cert=/etc/webhook-tls/tls.crt
            - -webhook-key=/etc/webhook-tls/tls.key
            - -metrics-addr=0.0.0.0:9094
            - -claim-driver=$DRIVER_NAME
            - -claim-device-class=$DEVICE_CLASS
            - -claim-attribute-domain=$ATTRIBUTE_DOMAIN
          env:
            - name: ADMISSION_TOKEN
              valueFrom:
                secretKeyRef:
                  name: admission-callers
                  key: owner-token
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
            periodSeconds: 3
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop: ["ALL"]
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
EOF
kube -n "$SYSTEM_NAMESPACE" rollout status deployment/lease-gate-controller --timeout=120s >/dev/null
ca_bundle="$(base64 <"$WORK_DIR/tls.crt" | tr -d '\n')"
cat <<EOF | kube apply -f - >/dev/null
apiVersion: admissionregistration.k8s.io/v1
kind: MutatingWebhookConfiguration
metadata:
  name: gpu-reconcile-multinode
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
        gpu-reconcile/multinode: enabled
EOF
kube get mutatingwebhookconfiguration gpu-reconcile-multinode >/dev/null

echo "== deploying evidence observer =="
cat <<EOF | kube apply -f - >/dev/null
apiVersion: v1
kind: ServiceAccount
metadata:
  name: observer
  namespace: $SYSTEM_NAMESPACE
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: observer
  namespace: $NAMESPACE
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list", "watch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: observer
  namespace: $NAMESPACE
subjects:
  - kind: ServiceAccount
    name: observer
    namespace: $SYSTEM_NAMESPACE
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: observer
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: observer
  namespace: $SYSTEM_NAMESPACE
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: observer
  template:
    metadata:
      labels:
        app: observer
    spec:
      serviceAccountName: observer
      tolerations:
        - key: node-role.kubernetes.io/control-plane
          operator: Exists
          effect: NoSchedule
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: observer
          image: $OBSERVER_IMAGE
          imagePullPolicy: IfNotPresent
          args:
            - -role=observer
            - -admission-url=http://admission:8080
            - -admission-token-env=ADMISSION_OBSERVER_TOKEN
            - -lease-read-url=http://admission:8080
            - -lease-read-token-env=ADMISSION_READ_TOKEN
            - -namespace=$NAMESPACE
            - -require-terminal-evidence=true
            - -device-release-snapshot-dir=/etc/gpu-reconcile/telemetry
            - -device-release-source=static-capacity
            - -device-release-max-age=30m
            - -evidence-max-age=10m
            - -device-release-baseline-used-mib=0
            - -device-release-baseline-used-slices=0
            - -interval=1s
            - -resync=5s
            - -missing-grace=2s
            - -metrics-addr=0.0.0.0:9093
          env:
            - name: ADMISSION_OBSERVER_TOKEN
              valueFrom:
                secretKeyRef:
                  name: admission-callers
                  key: observer-token
            - name: ADMISSION_READ_TOKEN
              valueFrom:
                secretKeyRef:
                  name: admission-callers
                  key: reader-token
          ports:
            - name: metrics
              containerPort: 9093
          readinessProbe:
            httpGet:
              path: /readyz
              port: metrics
            initialDelaySeconds: 2
            periodSeconds: 3
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop: ["ALL"]
          volumeMounts:
            - name: telemetry
              mountPath: /etc/gpu-reconcile/telemetry
              readOnly: true
      volumes:
        - name: telemetry
          configMap:
            name: multinode-telemetry
EOF
kube -n "$SYSTEM_NAMESPACE" rollout status deployment/observer --timeout=120s >/dev/null

echo "== forwarding admission on loopback =="
kube -n "$SYSTEM_NAMESPACE" port-forward service/admission 18090:8080 >"$WORK_DIR/port-forward.log" 2>&1 &
port_forward_pid=$!
for _ in $(seq 1 60); do
  if curl -fsS "http://127.0.0.1:18090/healthz" >/dev/null 2>&1; then
    break
  fi
  sleep 0.5
done
if ! curl -fsS "http://127.0.0.1:18090/healthz" >/dev/null 2>&1; then
  cat "$WORK_DIR/port-forward.log" >&2 || true
  fail "admission port-forward did not become healthy"
fi

echo "== scenario: zone selection, cross-node occupancy, zone saturation, evidence release =="
apply_workload_pod pod-zone-b-1 zone-b
RESULT_B1="$(assert_running_and_bound pod-zone-b-1 zone-b "$NODE_B")"
apply_workload_pod pod-zone-a-1 zone-a
RESULT_A1="$(assert_running_and_bound pod-zone-a-1 zone-a "$NODE_A")"
apply_workload_pod pod-zone-b-2 zone-b
RESULT_B2="$(assert_running_and_bound pod-zone-b-2 zone-b "$NODE_B")"

CARD_B1="$(printf '%s' "$RESULT_B1" | cut -d'|' -f2)"
CARD_B2="$(printf '%s' "$RESULT_B2" | cut -d'|' -f2)"
CARD_A1="$(printf '%s' "$RESULT_A1" | cut -d'|' -f2)"
if [[ "$CARD_B1" == "$CARD_B2" || "$CARD_B1" == "$CARD_A1" || "$CARD_B2" == "$CARD_A1" ]]; then
  fail "first three pods did not receive distinct cards: $RESULT_A1 | $RESULT_B1 | $RESULT_B2"
fi

apply_workload_pod pod-zone-b-saturated zone-b
sleep 6
gates="$(kube -n "$NAMESPACE" get pod pod-zone-b-saturated -o jsonpath='{.spec.schedulingGates[*].name}' | tr -d '\r' || true)"
if [[ "$gates" != *"$SCHEDULING_GATE"* ]]; then
  dump_diagnostics pod-zone-b-saturated
  fail "zone-b saturated pod lost its scheduling gate"
fi
if lease_for_pod "$NAMESPACE/pod-zone-b-saturated" >/dev/null 2>&1; then
  fail "zone-b saturated pod acquired a lease despite both zone-b cards being occupied"
fi
saturated_claims="$(kube -n "$NAMESPACE" get resourceclaims -o jsonpath='{range .items[*]}{.metadata.annotations.gpu-reconcile\.io/pod-name}{"\n"}{end}' 2>/dev/null | tr -d '\r' | grep -c '^pod-zone-b-saturated$' || true)"
if [[ "$saturated_claims" != "0" ]]; then
  fail "zone-b saturated pod unexpectedly has a deterministic ResourceClaim"
fi

echo "== asserting a Pod outside the saturated zone still schedules =="
apply_unzoned_workload_pod pod-any-1
if ! wait_for_gate_removed "$NAMESPACE" pod-any-1 90; then
  dump_diagnostics pod-any-1
  fail "unzoned pod did not schedule on the remaining node-a card"
fi
if ! wait_for_pod_phase "$NAMESPACE" pod-any-1 Running 120; then
  dump_diagnostics pod-any-1
  fail "unzoned pod never reached Running"
fi
ANY_NODE="$(kube -n "$NAMESPACE" get pod pod-any-1 -o jsonpath='{.spec.nodeName}' | tr -d '\r')"
if [[ "$ANY_NODE" != "$NODE_A" && "$ANY_NODE" != "$NODE_B" ]]; then
  fail "unzoned pod landed on unexpected node $ANY_NODE"
fi

echo "== deleting a zone-b Pod and requiring evidence-gated release before reuse =="
RELEASED_CARD="$CARD_B1"
RELEASED_LEASE="$(printf '%s' "$RESULT_B1" | cut -d'|' -f4)"
refresh_telemetry_configmap() {
  write_snapshots
  kube -n "$SYSTEM_NAMESPACE" create configmap multinode-telemetry \
    --from-file=node-a.json="$WORK_DIR_REAL/node-a.json" \
    --from-file=node-b.json="$WORK_DIR_REAL/node-b.json" \
    --dry-run=client -o yaml | kube apply -f - >/dev/null
}
kube -n "$NAMESPACE" delete pod pod-zone-b-1 --wait=true >/dev/null
# The observer requires the release sample timestamp to be ordered after its
# own Pod-gone confirmation, so refresh telemetry after the deletion event has
# had time to reach the informer and keep refreshing while the volume updates.
sleep 3
refresh_telemetry_configmap
released=0
for attempt in $(seq 1 180); do
  if [[ $((attempt % 20)) == 0 ]]; then
    refresh_telemetry_configmap
  fi
  state="$(curl -sS -H "Authorization: Bearer $OWNER_TOKEN" "http://127.0.0.1:18090/status" |
    "$PYTHON_BIN" -c '
import json, sys
lease_id = sys.argv[1]
for lease in json.load(sys.stdin).get("leases", []):
    if lease.get("id") == lease_id:
        print(lease.get("state"))
        break
' "$RELEASED_LEASE")"
  if [[ "$state" == "released" || "$state" == "failed" ]]; then
    released=1
    break
  fi
  sleep 1
done
if [[ "$released" != "1" ]]; then
  dump_diagnostics pod-zone-b-1
  fail "released zone-b lease $RELEASED_LEASE did not become released with observer evidence"
fi
if ! wait_for_gate_removed "$NAMESPACE" pod-zone-b-saturated 120; then
  dump_diagnostics pod-zone-b-saturated
  fail "saturated zone-b pod did not schedule after capacity returned"
fi
if ! wait_for_pod_phase "$NAMESPACE" pod-zone-b-saturated Running 120; then
  dump_diagnostics pod-zone-b-saturated
  fail "saturated zone-b pod never reached Running after capacity returned"
fi
SAT_NODE="$(kube -n "$NAMESPACE" get pod pod-zone-b-saturated -o jsonpath='{.spec.nodeName}' | tr -d '\r')"
SAT_CARD="$(kube -n "$NAMESPACE" get pod pod-zone-b-saturated -o jsonpath='{.metadata.annotations.gpu-reconcile/lease-card-id}' | tr -d '\r')"
if [[ "$SAT_NODE" != "$NODE_B" || "$SAT_CARD" != "$RELEASED_CARD" ]]; then
  dump_diagnostics pod-zone-b-saturated
  fail "capacity return assigned $SAT_NODE/$SAT_CARD, want $NODE_B/$RELEASED_CARD"
fi
if [[ "$CARD_B2" == "$SAT_CARD" ]]; then
  fail "capacity returned twice to the same card"
fi

echo "== asserting zone-a saturation keeps unzoned work off occupied cards =="
apply_workload_pod pod-zone-a-saturated zone-a
sleep 5
if lease_for_pod "$NAMESPACE/pod-zone-a-saturated" >/dev/null 2>&1; then
  fail "pod acquired a lease when the whole cluster was occupied"
fi

echo "== multinode DRA gate passed (two nodes, zones, production admission, observer evidence; synthetic; claim_grade=false) =="
