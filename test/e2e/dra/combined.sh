#!/usr/bin/env bash
# Combined DRA-first preallocation conformance on a single-node kind cluster:
# admission service + DRA driver + one-shot placement-controller.
#
# Assertions:
#   1. The placement-controller reserves a pending placement lease, then creates
#      a ResourceClaim whose exact CEL selector names the chosen driver, node,
#      device, and canonical card, and a Pod referencing that claim.
#   2. The driver prepares the exact device, activates the preallocated lease
#      (same lease ID), and the Pod runs with CDI injection.
#   3. A competing claim with the same exact selector stays unallocated.
#   4. Deleting the Pod makes kubelet unprepare; the harness observer submits
#      matching terminal evidence and the preallocated lease is released.
#
# Requirements: docker, kind, kubectl, curl, python3. Synthetic devices only;
# this proves the combined scheduling/lease/CDI plumbing, not GPU hardware.
#
# Environment:
#   CLUSTER_NAME        kind cluster name (default gpu-reconcile-combined-<pid>)
#   NAMESPACE           workload namespace (default dra-driver)
#   NODE_IMAGE          kind node image (default kindest/node:v1.35.8 digest pinned)
#   SKIP_CLUSTER_CREATE set to 1 when the cluster already exists
#   KEEP_CLUSTER        set to 1 to keep the cluster after the run
set -euo pipefail

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-combined-$$}"
NAMESPACE="${NAMESPACE:-dra-driver}"
NODE_IMAGE="${NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
SKIP_CLUSTER_CREATE="${SKIP_CLUSTER_CREATE:-0}"
KEEP_CLUSTER="${KEEP_CLUSTER:-0}"
DRIVER_IMAGE="dra-driver:e2e"
ADMISSION_IMAGE="gpu-reconcile-admission:e2e"
PLACEMENT_IMAGE="placement-controller:e2e"
RESERVATION_IMAGE="reservation-controller:e2e"
WORKLOAD_IMAGE="dra-workload:e2e"

validate_dns_name() {
  case "$2" in
    ""|*[!a-z0-9-]*|[-]*)
      echo "e2e: invalid $1: $2" >&2
      exit 1
      ;;
  esac
}

validate_dns_name CLUSTER_NAME "$CLUSTER_NAME"
validate_dns_name NAMESPACE "$NAMESPACE"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

for tool in docker kind kubectl curl python3; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "e2e: missing tool: $tool" >&2
    exit 1
  fi
done

KUBECONFIG_DIR="$(mktemp -d)"
WORK_DIR="$(mktemp -d)"
export KUBECONFIG="${KUBECONFIG_DIR}/kubeconfig"
ADMISSION_PF_PID=""
ADMISSION_PF_PORT=""

cleanup() {
  if [[ -n "${ADMISSION_PF_PID:-}" ]]; then
    kill "$ADMISSION_PF_PID" >/dev/null 2>&1 || true
    wait "$ADMISSION_PF_PID" >/dev/null 2>&1 || true
  fi
  if [[ "$KEEP_CLUSTER" != "1" && "$SKIP_CLUSTER_CREATE" != "1" ]]; then
    kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
  fi
  rm -rf "$KUBECONFIG_DIR" "$WORK_DIR"
}
trap cleanup EXIT

# The active admission contract separates the lease owner from the evidence
# observer. Components receive the owner token; this harness keeps the observer
# token only to submit matching terminal release evidence after Pod deletion.
ADMISSION_OWNER_TOKEN="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
ADMISSION_OBSERVER_TOKEN="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
if [[ -z "$ADMISSION_OWNER_TOKEN" || -z "$ADMISSION_OBSERVER_TOKEN" || "$ADMISSION_OWNER_TOKEN" == "$ADMISSION_OBSERVER_TOKEN" ]]; then
  echo "e2e: could not generate distinct admission owner and observer tokens" >&2
  exit 1
fi

load_image() {
  local image="$1"
  if kind load docker-image "$image" --name "$CLUSTER_NAME" 2>/dev/null; then
    return 0
  fi
  local node
  while IFS= read -r node; do
    docker save "$image" | docker exec -i "$node" ctr --namespace=k8s.io images import --all-platforms -
  done < <(kind get nodes --name "$CLUSTER_NAME")
}

start_admission_port_forward() {
  local ready attempt
  for attempt in 1 2 3; do
    ADMISSION_PF_PORT="$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')"
    kubectl -n "$NAMESPACE" port-forward svc/admission "$ADMISSION_PF_PORT":8081 >"$WORK_DIR/admission-port-forward.log" 2>&1 &
    ADMISSION_PF_PID=$!
    ready=0
    for _ in $(seq 1 60); do
      if ! kill -0 "$ADMISSION_PF_PID" 2>/dev/null; then
        break
      fi
      if curl -fsS "http://127.0.0.1:$ADMISSION_PF_PORT/readyz" >/dev/null 2>&1; then
        ready=1
        break
      fi
      sleep 1
    done
    if [[ "$ready" == "1" ]]; then
      return 0
    fi
    kill "$ADMISSION_PF_PID" >/dev/null 2>&1 || true
    wait "$ADMISSION_PF_PID" >/dev/null 2>&1 || true
    ADMISSION_PF_PID=""
  done
  echo "e2e: admission status port-forward did not become ready" >&2
  cat "$WORK_DIR/admission-port-forward.log" >&2 || true
  return 1
}

admission_status() {
  curl -fsS -H "Authorization: Bearer $ADMISSION_OWNER_TOKEN" \
    "http://127.0.0.1:$ADMISSION_PF_PORT/status"
}

complete_lease_as_observer() {
  local claim_id="$1" status_file request_payload
  status_file="$WORK_DIR/admission-status.json"
  admission_status >"$status_file"
  request_payload="$(python3 - "$status_file" "$claim_id" <<'PY'
import json, sys, time

with open(sys.argv[1], encoding="utf-8") as handle:
    status = json.load(handle)
claim_id = sys.argv[2]
live = [
    lease
    for lease in status.get("leases", [])
    if lease.get("claim_id") == claim_id and lease.get("state") in ("pending", "active")
]
if len(live) != 1:
    raise SystemExit(f"expected one live lease for {claim_id}, found {live}")
lease = live[0]
for field in ("id", "pod_uid", "card_id", "node"):
    if not lease.get(field):
        raise SystemExit(f"lease for {claim_id} is missing {field}: {lease}")
observed_at = int(time.time() * 1000)
evidence = {
    "pod_gone": True,
    "device_released": True,
    "observed_at_millis": observed_at,
    "pod_gone_at_millis": observed_at,
    "device_released_at_millis": observed_at,
    "lease_id": lease["id"],
    "pod_uid": lease["pod_uid"],
    "card_id": lease["card_id"],
    "node": lease["node"],
}
for field in ("device_id", "partition_id", "claim_uid"):
    if lease.get(field):
        evidence[field] = lease[field]
print(json.dumps({
    "lease_id": lease["id"],
    "request_id": "e2e-observer-complete-" + lease["id"],
    "terminal_evidence": evidence,
}))
PY
)"
  curl -fsS -H "Authorization: Bearer $ADMISSION_OBSERVER_TOKEN" \
    -H 'Content-Type: application/json' \
    --data-binary "$request_payload" \
    "http://127.0.0.1:$ADMISSION_PF_PORT/complete" >"$WORK_DIR/observer-complete.json"
}

wait_pod_deleting_or_gone() {
  local pod="$1"
  for _ in $(seq 1 60); do
    if ! kubectl -n "$NAMESPACE" get pod "$pod" >/dev/null 2>&1; then
      return 0
    fi
    if [[ -n "$(kubectl -n "$NAMESPACE" get pod "$pod" -o jsonpath='{.metadata.deletionTimestamp}' 2>/dev/null || true)" ]]; then
      return 0
    fi
    sleep 1
  done
  return 1
}

echo "== building images =="
docker build -f deploy/images/Dockerfile.dra-driver -t "$DRIVER_IMAGE" .
docker build -f deploy/images/Dockerfile.extender -t "$ADMISSION_IMAGE" .
docker build -f deploy/images/Dockerfile.dra-workload -t "$WORKLOAD_IMAGE" .
docker build -f deploy/images/Dockerfile.placement-controller -t "$PLACEMENT_IMAGE" .
docker build -f deploy/images/Dockerfile.reservation-controller -t "$RESERVATION_IMAGE" .

if [[ "$SKIP_CLUSTER_CREATE" != "1" ]]; then
  echo "== creating kind cluster $CLUSTER_NAME ($NODE_IMAGE) =="
  kind create cluster --name "$CLUSTER_NAME" --image "$NODE_IMAGE" --config deploy/dra/kind-config.yaml --wait 300s
else
  kind export kubeconfig --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG"
fi

echo "== loading images into kind =="
load_image "$DRIVER_IMAGE"
load_image "$ADMISSION_IMAGE"
load_image "$PLACEMENT_IMAGE"
load_image "$RESERVATION_IMAGE"
load_image "$WORKLOAD_IMAGE"

node="$(kind get nodes --name "$CLUSTER_NAME" | head -1)"
echo "== creating stand-in device nodes on $node =="
docker exec "$node" sh -c 'for d in 0 1; do [ -e /dev/gpu-reconcile-fake-gpu-$d ] || { mknod /dev/gpu-reconcile-fake-gpu-$d c 1 3 && chmod 444 /dev/gpu-reconcile-fake-gpu-$d; }; done'

now_ms="$(( $(date +%s) * 1000 ))"
card0="$node/card-0"
card1="$node/card-1"
cat > "$WORK_DIR/snapshot.json" <<EOF
{"sampled_at_millis":$now_ms,"cards":[
{"id":"$card0","node":"$node","form":"whole","slice_count":1,"used_slices":0,"memory_mib":8192,"free_mib":8192,"used_mib":0,"sampled_at_millis":$now_ms},
{"id":"$card1","node":"$node","form":"whole","slice_count":1,"used_slices":0,"memory_mib":8192,"free_mib":8192,"used_mib":0,"sampled_at_millis":$now_ms}
]}
EOF
cat > "$WORK_DIR/device-map.json" <<EOF
{"devices":[
{"pool":"$node","device":"gpu-0","node":"$node","card_id":"$card0","form":"whole","memory_mib":8192,"slice_count":1},
{"pool":"$node","device":"gpu-1","node":"$node","card_id":"$card1","form":"whole","memory_mib":8192,"slice_count":1}
]}
EOF
cat > "$WORK_DIR/request-1.json" <<EOF
{"id":"prealloc-1","namespace":"$NAMESPACE","claim_name":"prealloc-claim-1","pod_name":"prealloc-pod-1",
 "pod":{"id":"$NAMESPACE/prealloc-pod-1","pod_uid":"uid-prealloc-1","slices":1,"memory_mib":8192,"duration_millis":600000,"tenant":"e2e"},
 "earliest_start_millis":0,"duration_millis":600000,"pod_image":"$WORKLOAD_IMAGE","pod_command":["sleep","300"],
 "tolerations":[{"key":"node-role.kubernetes.io/control-plane","operator":"Exists","effect":"NoSchedule"}]}
EOF

kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f -
cat > "$WORK_DIR/callers.json" <<EOF
{"callers":[{"name":"owner","token":"$ADMISSION_OWNER_TOKEN"},{"name":"observer","token":"$ADMISSION_OBSERVER_TOKEN","evidence_observer":true}]}
EOF
chmod 0600 "$WORK_DIR/callers.json"
kubectl -n "$NAMESPACE" create secret generic admission-callers \
  --from-file=callers.json="$WORK_DIR/callers.json" \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl -n "$NAMESPACE" create configmap combined-files \
  --from-file=snapshot.json="$WORK_DIR/snapshot.json" \
  --from-file=device-map.json="$WORK_DIR/device-map.json" \
  --dry-run=client -o yaml | kubectl apply -f -

echo "== deploying admission service =="
cat > "$WORK_DIR/admission.yaml" <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: admission
  namespace: $NAMESPACE
  labels: {app: admission}
spec:
  replicas: 1
  selector:
    matchLabels: {app: admission}
  template:
    metadata:
      labels: {app: admission}
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile: {type: RuntimeDefault}
      tolerations:
        - key: node-role.kubernetes.io/control-plane
          operator: Exists
          effect: NoSchedule
      containers:
        - name: admission
          image: $ADMISSION_IMAGE
          imagePullPolicy: IfNotPresent
          command:
            - /usr/local/bin/gpu-reconcile-scheduler
            - serve
            - -addr=:8081
            - -journal=/data/leases.json
            - -telemetry-snapshot=/etc/admission/snapshot.json
            - -device-map=/etc/admission/device-map.json
            - -auth-config=/etc/admission-auth/callers.json
            - -margin-mib=0
            - -max-age=10m
          ports:
            - containerPort: 8081
              name: http
          readinessProbe:
            httpGet: {path: /readyz, port: 8081}
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: ["ALL"]}
          volumeMounts:
            - name: files
              mountPath: /etc/admission
              readOnly: true
            - name: admission-auth
              mountPath: /etc/admission-auth
              readOnly: true
            - name: data
              mountPath: /data
      volumes:
        - name: files
          configMap:
            name: combined-files
        - name: admission-auth
          secret:
            secretName: admission-callers
        - name: data
          emptyDir: {}
---
apiVersion: v1
kind: Service
metadata:
  name: admission
  namespace: $NAMESPACE
spec:
  selector: {app: admission}
  ports:
    - name: http
      port: 8081
      targetPort: 8081
EOF
kubectl apply -f "$WORK_DIR/admission.yaml"
kubectl -n "$NAMESPACE" rollout status deployment/admission --timeout=180s
start_admission_port_forward

echo "== deploying DRA driver with admission + exact device mapping =="
kubectl apply -f deploy/dra/rbac.yaml
kubectl apply -f deploy/dra/deviceclass.yaml
cat > "$WORK_DIR/dra-driver.yaml" <<EOF
apiVersion: apps/v1
kind: DaemonSet
metadata:
  name: dra-driver
  namespace: $NAMESPACE
  labels: {app: dra-driver}
spec:
  selector:
    matchLabels: {app: dra-driver}
  template:
    metadata:
      labels: {app: dra-driver}
    spec:
      serviceAccountName: dra-driver
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        seccompProfile: {type: RuntimeDefault}
      tolerations:
        - key: node-role.kubernetes.io/control-plane
          operator: Exists
          effect: NoSchedule
      initContainers:
        - name: prepare-host-dirs
          image: $DRIVER_IMAGE
          imagePullPolicy: IfNotPresent
          args:
            - -prepare-host-dirs
            - -plugin-dir=/var/lib/kubelet/plugins_registry
            - -cdi-dir=/var/run/cdi
          securityContext:
            runAsNonRoot: false
            runAsUser: 0
            runAsGroup: 0
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: ["ALL"], add: ["CHOWN"]}
          volumeMounts:
            - {name: plugins, mountPath: /var/lib/kubelet/plugins_registry}
            - {name: cdi, mountPath: /var/run/cdi}
      containers:
        - name: driver
          image: $DRIVER_IMAGE
          imagePullPolicy: IfNotPresent
          args:
            - -driver-name=dra.gpu-reconcile.io
            - -device-map=/etc/dra/device-map.json
            - -admission-url=http://admission:8081
            - -admission-token-env=ADMISSION_TOKEN
            - -admission-timeout=5s
          env:
            - name: NODE_NAME
              valueFrom:
                fieldRef: {fieldPath: spec.nodeName}
            - name: ADMISSION_TOKEN
              value: "$ADMISSION_OWNER_TOKEN"
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: ["ALL"]}
          volumeMounts:
            - {name: plugins, mountPath: /var/lib/kubelet/plugins_registry}
            - {name: cdi, mountPath: /var/run/cdi}
            - {name: device-map, mountPath: /etc/dra, readOnly: true}
      volumes:
        - name: plugins
          hostPath: {path: /var/lib/kubelet/plugins_registry, type: DirectoryOrCreate}
        - name: cdi
          hostPath: {path: /var/run/cdi, type: DirectoryOrCreate}
        - name: device-map
          configMap:
            name: combined-files
            items:
              - {key: device-map.json, path: device-map.json}
EOF
kubectl apply -f "$WORK_DIR/dra-driver.yaml"
kubectl -n "$NAMESPACE" rollout status daemonset/dra-driver --timeout=180s

echo "== granting placement-controller namespace RBAC =="
cat > "$WORK_DIR/placement-rbac.yaml" <<EOF
apiVersion: v1
kind: ServiceAccount
metadata: {name: placement-controller, namespace: $NAMESPACE}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: placement-controller, namespace: $NAMESPACE}
rules:
  - apiGroups: ["resource.k8s.io"]
    resources: ["resourceclaims"]
    verbs: ["create", "get", "delete"]
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["create", "get", "delete"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: placement-controller, namespace: $NAMESPACE}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: placement-controller}
subjects:
  - {kind: ServiceAccount, name: placement-controller, namespace: $NAMESPACE}
EOF
kubectl apply -f "$WORK_DIR/placement-rbac.yaml"

echo "== running placement-controller =="
kubectl -n "$NAMESPACE" create configmap placement-request-1 \
  --from-file=request.json="$WORK_DIR/request-1.json" --dry-run=client -o yaml | kubectl apply -f -
cat > "$WORK_DIR/placement-job.yaml" <<EOF
apiVersion: batch/v1
kind: Job
metadata: {name: placement-1, namespace: $NAMESPACE}
spec:
  backoffLimit: 0
  template:
    spec:
      restartPolicy: Never
      serviceAccountName: placement-controller
      tolerations:
        - key: node-role.kubernetes.io/control-plane
          operator: Exists
          effect: NoSchedule
      containers:
        - name: placement
          image: $PLACEMENT_IMAGE
          imagePullPolicy: IfNotPresent
          args:
            - -admission-url=http://admission:8081
            - -admission-token-env=ADMISSION_TOKEN
            - -request-file=/etc/placement-request/request.json
            - -telemetry-snapshot=/etc/placement/snapshot.json
            - -device-map=/etc/placement/device-map.json
            - -namespace=$NAMESPACE
            - -driver-name=dra.gpu-reconcile.io
            - -device-class=gpu-reconcile
            - -margin-mib=0
            - -max-age=10m
            - -create-pod=true
          env:
            - name: ADMISSION_TOKEN
              value: "$ADMISSION_OWNER_TOKEN"
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: ["ALL"]}
          volumeMounts:
            - {name: files, mountPath: /etc/placement, readOnly: true}
            - {name: request, mountPath: /etc/placement-request, readOnly: true}
      volumes:
        - name: files
          configMap:
            name: combined-files
            items:
              - {key: snapshot.json, path: snapshot.json}
              - {key: device-map.json, path: device-map.json}
        - name: request
          configMap:
            name: placement-request-1
            items:
              - {key: request.json, path: request.json}
EOF
kubectl apply -f "$WORK_DIR/placement-job.yaml"
if ! kubectl -n "$NAMESPACE" wait --for=condition=complete job/placement-1 --timeout=120s; then
  kubectl -n "$NAMESPACE" logs job/placement-1 || true
  kubectl -n "$NAMESPACE" describe job/placement-1 || true
  exit 1
fi
kubectl -n "$NAMESPACE" logs job/placement-1

echo "== waiting for the preallocated pod and verifying CDI =="
kubectl -n "$NAMESPACE" wait --for=condition=Ready pod/prealloc-pod-1 --timeout=180s
exec_out="$(kubectl -n "$NAMESPACE" exec prealloc-pod-1 -- sh -c 'echo DEVICE=$GPU_RECONCILE_FAKE_DEVICE; cat /dev/gpu-reconcile-fake-$GPU_RECONCILE_FAKE_DEVICE >/dev/null && echo MOUNT_OK')"
echo "$exec_out"
if ! grep -q 'DEVICE=gpu-' <<<"$exec_out" || ! grep -q 'MOUNT_OK' <<<"$exec_out"; then
  echo "e2e: preallocated pod has no injected device or mount: $exec_out" >&2
  exit 1
fi
dev="$(printf '%s\n' "$exec_out" | head -1 | sed 's/^DEVICE=//')"
selector="$(kubectl -n "$NAMESPACE" get resourceclaim prealloc-claim-1 -o jsonpath='{.spec.devices.requests[0].exactly.selectors[0].cel.expression}')"
echo "selector: $selector"
for want in "device.driver == \"dra.gpu-reconcile.io\"" "\"device_id\"] == \"$dev\"" "\"card_id\"] == \"$node/card-" "\"node\"] == \"$node\""; do
  if ! grep -Fq -- "$want" <<<"$selector"; then
    echo "e2e: claim selector misses $want: $selector" >&2
    exit 1
  fi
done

echo "== verifying the preallocated admission lease is active on the same device =="
prealloc_pod_uid="$(kubectl -n "$NAMESPACE" get pod prealloc-pod-1 -o jsonpath='{.metadata.uid}')"
if [[ -z "$prealloc_pod_uid" ]]; then
  echo "e2e: preallocated pod has no UID" >&2
  exit 1
fi
status="$(admission_status)"
python3 - "$status" "$NAMESPACE/prealloc-claim-1" "$node/$dev" "$prealloc_pod_uid" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
claim_id, device_id, pod_uid = sys.argv[2:5]
live = [l for l in status.get("leases", []) if l.get("state") in ("pending", "active")]
matches = [l for l in live if l.get("claim_id") == claim_id]
if len(matches) != 1:
    raise SystemExit(f"expected one live preallocated lease for {claim_id}, found {matches}")
lease = matches[0]
if lease.get("source") != "placement" or lease.get("state") != "active" or lease.get("device_id") != device_id:
    raise SystemExit(f"unexpected preallocated lease: {lease}")
if lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"preallocated lease pod UID {lease.get('pod_uid')!r} does not match bound pod {pod_uid!r}")
print(f"leased {lease['id']} claim={claim_id} pod={pod_uid} device={device_id} state={lease['state']}")
PY

echo "== competing claim with the same exact selector must stay unallocated =="
cat > "$WORK_DIR/competitor.yaml" <<EOF
apiVersion: resource.k8s.io/v1
kind: ResourceClaim
metadata: {name: competitor-claim, namespace: $NAMESPACE}
spec:
  devices:
    requests:
      - name: gpu
        exactly:
          deviceClassName: gpu-reconcile
          allocationMode: ExactCount
          count: 1
          selectors:
            - cel:
                expression: '$selector'
---
apiVersion: v1
kind: Pod
metadata: {name: competitor-pod, namespace: $NAMESPACE}
spec:
  restartPolicy: Never
  tolerations:
    - key: node-role.kubernetes.io/control-plane
      operator: Exists
      effect: NoSchedule
  resourceClaims:
    - name: gpu
      resourceClaimName: competitor-claim
  containers:
    - name: test
      image: $WORKLOAD_IMAGE
      command: ["sleep", "300"]
      resources:
        claims:
          - name: gpu
EOF
kubectl apply -f "$WORK_DIR/competitor.yaml"
for _ in $(seq 1 10); do
  alloc="$(kubectl -n "$NAMESPACE" get resourceclaim competitor-claim -o jsonpath='{.status.allocation}' 2>/dev/null || true)"
  if [[ -n "$alloc" ]]; then
    echo "e2e: competing claim got an allocation: $alloc" >&2
    exit 1
  fi
  sleep 2
done
echo "competing claim stayed unallocated"
# Remove the rejected competitor so it cannot claim the device after the first
# Pod is deleted and steal it from the reservation scenario.
kubectl -n "$NAMESPACE" delete pod competitor-pod --wait=true --timeout=90s || true
kubectl -n "$NAMESPACE" delete resourceclaim competitor-claim --wait=true --timeout=90s || true

echo "== deleting the pod releases the preallocated lease at unprepare =="
kubectl -n "$NAMESPACE" delete pod prealloc-pod-1 --wait=false
if ! wait_pod_deleting_or_gone prealloc-pod-1; then
  echo "e2e: preallocated pod did not start deleting" >&2
  exit 1
fi
complete_lease_as_observer "$NAMESPACE/prealloc-claim-1"
if kubectl -n "$NAMESPACE" get pod prealloc-pod-1 >/dev/null 2>&1; then
  kubectl -n "$NAMESPACE" wait --for=delete pod/prealloc-pod-1 --timeout=90s >/dev/null
fi
released=false
for _ in $(seq 1 30); do
  status="$(admission_status)"
  if python3 - "$status" "$NAMESPACE/prealloc-claim-1" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
claim_id = sys.argv[2]
live = [l for l in status.get("leases", []) if l.get("claim_id") == claim_id and l.get("state") in ("pending", "active")]
raise SystemExit(0 if not live else 1)
PY
  then
    released=true
    break
  fi
  sleep 2
done
if [[ "$released" != "true" ]]; then
  echo "e2e: preallocated lease was not released after pod deletion" >&2
  exit 1
fi
echo "preallocated lease released after unprepare"

echo "== reservation controller: hold -> exact claim -> start Pod -> driver adopt =="
res_claim="gpu-res-$(python3 -c 'import hashlib; print(hashlib.sha256(b"reservation-claim:res-1").hexdigest()[:12])')"
res_pod="${res_claim}-pod"
res_start="$(( $(date +%s) * 1000 + 15000 ))"
cat > "$WORK_DIR/reservation-queue.json" <<EOF
{"requests":[{
  "ID":"res-1",
  "Pod":{"ID":"$NAMESPACE/res-pod-1","Slices":1,"MemoryMiB":8192,"DurationMillis":600000},
  "EarliestStartMillis":$res_start,
  "DurationMillis":600000,
  "Contact":"user@example.invalid",
  "Namespace":"$NAMESPACE",
  "PodImage":"$WORKLOAD_IMAGE",
  "PodCommand":["sleep","300"],
  "Tolerations":[{"Key":"node-role.kubernetes.io/control-plane","Operator":"Exists","Effect":"NoSchedule"}]
}],"bookings":[]}
EOF
kubectl -n "$NAMESPACE" create configmap reservation-seed \
  --from-file=queue.json="$WORK_DIR/reservation-queue.json" \
  --dry-run=client -o yaml | kubectl apply -f -
cat > "$WORK_DIR/reservation-rbac.yaml" <<EOF
apiVersion: v1
kind: ServiceAccount
metadata: {name: reservation-controller, namespace: $NAMESPACE}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: reservation-controller, namespace: $NAMESPACE}
rules:
  - apiGroups: ["resource.k8s.io"]
    resources: ["resourceclaims"]
    verbs: ["get", "list", "watch", "create", "delete"]
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list", "watch", "create", "delete"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: reservation-controller-nodes}
rules:
  - apiGroups: [""]
    resources: ["nodes"]
    verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: reservation-controller-nodes}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: reservation-controller-nodes}
subjects:
  - {kind: ServiceAccount, name: reservation-controller, namespace: $NAMESPACE}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: reservation-controller, namespace: $NAMESPACE}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: reservation-controller}
subjects:
  - {kind: ServiceAccount, name: reservation-controller, namespace: $NAMESPACE}
EOF
kubectl apply -f "$WORK_DIR/reservation-rbac.yaml"
cat > "$WORK_DIR/reservation-controller.yaml" <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: reservation-controller
  namespace: $NAMESPACE
  labels: {app: reservation-controller}
spec:
  replicas: 1
  strategy: {type: Recreate}
  selector:
    matchLabels: {app: reservation-controller}
  template:
    metadata:
      labels: {app: reservation-controller}
    spec:
      serviceAccountName: reservation-controller
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile: {type: RuntimeDefault}
      tolerations:
        - key: node-role.kubernetes.io/control-plane
          operator: Exists
          effect: NoSchedule
      initContainers:
        - name: seed-queue
          image: $WORKLOAD_IMAGE
          imagePullPolicy: IfNotPresent
          command:
            - sh
            - -c
            - if [ ! -f /data/reservations.json ]; then cp /etc/seed/queue.json /data/reservations.json; fi
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: ["ALL"]}
          volumeMounts:
            - {name: seed, mountPath: /etc/seed, readOnly: true}
            - {name: data, mountPath: /data}
      containers:
        - name: controller
          image: $RESERVATION_IMAGE
          imagePullPolicy: IfNotPresent
          args:
            - -admission-url=http://admission:8081
            - -admission-token-env=ADMISSION_TOKEN
            - -queue-file=/data/reservations.json
            - -notifications-file=/data/notifications.json
            - -telemetry-snapshot=/etc/reservation/snapshot.json
            - -device-map=/etc/reservation/device-map.json
            - -create-workloads
            - -driver-name=dra.gpu-reconcile.io
            - -device-class=gpu-reconcile
            - -workload-namespace=$NAMESPACE
            - -interval=1s
            - -hold-before=3s
            - -reminder-lead=6s
            - -margin-mib=0
            - -max-age=10m
            - -metrics-addr=0.0.0.0:9092
          env:
            - name: ADMISSION_TOKEN
              value: "$ADMISSION_OWNER_TOKEN"
          ports:
            - containerPort: 9092
              name: metrics
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: ["ALL"]}
          volumeMounts:
            - {name: files, mountPath: /etc/reservation, readOnly: true}
            - {name: data, mountPath: /data}
      volumes:
        - name: files
          configMap:
            name: combined-files
            items:
              - {key: snapshot.json, path: snapshot.json}
              - {key: device-map.json, path: device-map.json}
        - name: seed
          configMap:
            name: reservation-seed
        - name: data
          emptyDir: {}
EOF
kubectl apply -f "$WORK_DIR/reservation-controller.yaml"
kubectl -n "$NAMESPACE" rollout status deployment/reservation-controller --timeout=120s
res_found=false
for _ in $(seq 1 75); do
  if kubectl -n "$NAMESPACE" get pod "$res_pod" >/dev/null 2>&1; then
    res_found=true
    break
  fi
  sleep 2
done
if [[ "$res_found" != "true" ]]; then
  kubectl -n "$NAMESPACE" logs deployment/reservation-controller -c controller || true
  kubectl -n "$NAMESPACE" get resourceclaims,resourceclaimtemplates -o name || true
  echo "e2e: reservation pod $res_pod was not created" >&2
  exit 1
fi
if ! kubectl -n "$NAMESPACE" wait --for=condition=Ready "pod/$res_pod" --timeout=120s; then
  kubectl -n "$NAMESPACE" logs deployment/reservation-controller -c controller || true
  kubectl -n "$NAMESPACE" describe "pod/$res_pod" || true
  exit 1
fi
res_out="$(kubectl -n "$NAMESPACE" exec "$res_pod" -- sh -c 'echo DEVICE=$GPU_RECONCILE_FAKE_DEVICE; cat /dev/gpu-reconcile-fake-$GPU_RECONCILE_FAKE_DEVICE >/dev/null && echo MOUNT_OK')"
echo "$res_out"
if ! grep -q 'DEVICE=gpu-' <<<"$res_out" || ! grep -q 'MOUNT_OK' <<<"$res_out"; then
  echo "e2e: reservation pod has no injected device: $res_out" >&2
  exit 1
fi
res_dev="$(printf '%s\n' "$res_out" | head -1 | sed 's/^DEVICE=//')"
res_claim_uid="$(kubectl -n "$NAMESPACE" get resourceclaim "$res_claim" -o jsonpath='{.metadata.uid}')"
res_pod_uid="$(kubectl -n "$NAMESPACE" get pod "$res_pod" -o jsonpath='{.metadata.uid}')"
res_selector="$(kubectl -n "$NAMESPACE" get resourceclaim "$res_claim" -o jsonpath='{.spec.devices.requests[0].exactly.selectors[0].cel.expression}')"
echo "reservation selector: $res_selector"
status="$(admission_status)"
python3 - "$status" "$NAMESPACE/$res_claim" "$res_claim_uid" "$res_pod_uid" "$node/$res_dev" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
claim_id, claim_uid, pod_uid, device_id = sys.argv[2:6]
live = [l for l in status.get("leases", []) if l.get("claim_id") == claim_id and l.get("state") in ("pending", "active")]
if len(live) != 1:
    raise SystemExit(f"expected one live reservation lease for {claim_id}, found {live}")
lease = live[0]
if (lease.get("source") != "reservation" or lease.get("state") != "active" or
        lease.get("claim_uid") != claim_uid or lease.get("pod_uid") != pod_uid or
        lease.get("device_id") != device_id):
    raise SystemExit(f"unexpected reservation lease: {lease}")
print(f"reservation leased {lease['id']} claim={claim_id} pod={pod_uid} device={device_id} state={lease['state']}")
PY
kubectl -n "$NAMESPACE" delete pod "$res_pod" --wait=false
if ! wait_pod_deleting_or_gone "$res_pod"; then
  echo "e2e: reservation pod did not start deleting" >&2
  exit 1
fi
complete_lease_as_observer "$NAMESPACE/$res_claim"
if kubectl -n "$NAMESPACE" get pod "$res_pod" >/dev/null 2>&1; then
  kubectl -n "$NAMESPACE" wait --for=delete "pod/$res_pod" --timeout=90s >/dev/null
fi
res_released=false
for _ in $(seq 1 30); do
  status="$(admission_status)"
  if python3 - "$status" "$NAMESPACE/$res_claim" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
claim_id = sys.argv[2]
live = [l for l in status.get("leases", []) if l.get("claim_id") == claim_id and l.get("state") in ("pending", "active")]
raise SystemExit(0 if not live else 1)
PY
  then
    res_released=true
    break
  fi
  sleep 2
done
if [[ "$res_released" != "true" ]]; then
  kubectl -n "$NAMESPACE" logs deployment/reservation-controller -c controller || true
  echo "e2e: reservation lease was not released after pod deletion" >&2
  exit 1
fi
echo "reservation lease released after unprepare"
echo "e2e combined: passed"
