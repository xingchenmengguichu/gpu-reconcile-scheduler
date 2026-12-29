#!/usr/bin/env bash
# Active single-node closed loop on kind (ADR 0027).
#
# Components: active admission service, lease-aware standard extender, second
# kube-scheduler, lease-gate controller, and independent evidence observer.
# The telemetry snapshot and the observer device-release snapshot are synthetic
# functional evidence for this single-node plumbing test. They are not
# claim-grade out-of-memory or GPU evidence.
#
# Assertions:
#   1. A gated GPU Pod becomes bound by the second scheduler only after the
#      gate controller reserves, binds, and activates a lease, writes the lease
#      annotations, and removes the scheduling gate. Admission /status and the
#      read-only /live-leases view report the active lease with the Pod UID.
#   2. A GPU Pod without a matching live lease is rejected by the extender
#      filter with lease_missing and stays unbound.
#   3. Deleting the bound Pod while the observer device-release snapshot is
#      still above baseline blocks terminal evidence, keeps the lease active,
#      and blocks a second Pod from acquiring capacity. After the snapshot
#      reports the device released, the observer completes the terminal
#      transition and a new Pod can acquire the returned capacity.
#
# Requirements: docker, kind, kubectl, curl, python3, base64. The extender
# image runs the admission service too; the lease-controller and gate
# controller images are built from their Dockerfiles and loaded into kind.
#
# Environment:
#   CLUSTER_NAME              kind cluster name (default gpu-reconcile-active-loop-<pid>)
#   NAMESPACE                 test namespace (default gpu-reconcile-active-loop)
#   EXTENDER_IMAGE            extender/admission image tag (default gpu-reconcile-scheduler:e2e)
#   LEASE_CONTROLLER_IMAGE    lease-controller image tag (default gpu-reconcile-scheduler:lease-controller-e2e)
#   LEASE_GATE_CONTROLLER_IMAGE gate-controller image tag (default gpu-reconcile-scheduler:lease-gate-controller-e2e)
#   SCHEDULER_IMAGE           kube-scheduler image (default pinned v1.35.8 digest)
#   NODE_IMAGE                kind node image (default pinned v1.35.8 digest)
#   WORKLOAD_IMAGE            pause workload image (default pinned pause:3.9 digest)
#   SKIP_CLUSTER_CREATE       set to 1 when the cluster already exists
#   KEEP_CLUSTER              set to 1 to keep the cluster after the run
#   KEEP_RESOURCES            set to 1 to keep the namespace (and, for a
#                             script-created cluster, the cluster) for debugging
set -euo pipefail

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-active-loop-$$}"
NAMESPACE="${NAMESPACE:-gpu-reconcile-active-loop}"
EXTENDER_IMAGE="${EXTENDER_IMAGE:-gpu-reconcile-scheduler:e2e}"
LEASE_CONTROLLER_IMAGE="${LEASE_CONTROLLER_IMAGE:-gpu-reconcile-scheduler:lease-controller-e2e}"
LEASE_GATE_CONTROLLER_IMAGE="${LEASE_GATE_CONTROLLER_IMAGE:-gpu-reconcile-scheduler:lease-gate-controller-e2e}"
SCHEDULER_IMAGE="${SCHEDULER_IMAGE:-registry.k8s.io/kube-scheduler:v1.35.8@sha256:f4334826c53876b700f73cd06a69c405c6f882a4116c5813786e046ee6eca1ac}"
NODE_IMAGE="${NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
WORKLOAD_IMAGE="${WORKLOAD_IMAGE:-registry.k8s.io/pause:3.9@sha256:7031c1b283388d2c2e09b57badb803c05ebed362dc88d84b480cc47f72a21097}"
SKIP_CLUSTER_CREATE="${SKIP_CLUSTER_CREATE:-0}"
KEEP_CLUSTER="${KEEP_CLUSTER:-0}"
KEEP_RESOURCES="${KEEP_RESOURCES:-0}"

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
validate_image EXTENDER_IMAGE "$EXTENDER_IMAGE"
validate_image LEASE_CONTROLLER_IMAGE "$LEASE_CONTROLLER_IMAGE"
validate_image LEASE_GATE_CONTROLLER_IMAGE "$LEASE_GATE_CONTROLLER_IMAGE"
validate_image SCHEDULER_IMAGE "$SCHEDULER_IMAGE"
validate_image NODE_IMAGE "$NODE_IMAGE"
validate_image WORKLOAD_IMAGE "$WORKLOAD_IMAGE"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

for tool in docker kind kubectl curl python3 base64; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "e2e: missing required tool: $tool" >&2
    exit 1
  fi
done

# Isolate kubectl from the operator's default kubeconfig. A local run must
# never act on the current context, and a deleted kind context must fail
# instead of falling back to a real cluster.
KUBECONFIG_DIR="$(mktemp -d)"
export KUBECONFIG="${KUBECONFIG_DIR}/kubeconfig"
tmp="$KUBECONFIG_DIR/work"
mkdir -p "$tmp"

created_cluster=0
namespace_created=0
pf_pids=()
PF_PORT=""
debug_dumped=0

dump_debug() {
  if [ "$debug_dumped" = "1" ]; then
    return 0
  fi
  debug_dumped=1
  echo "=== active-loop e2e debug ===" >&2
  kubectl get nodes -o wide >&2 2>&1
  kubectl -n "$NAMESPACE" get pods -o wide >&2 2>&1
  kubectl -n "$NAMESPACE" describe pods >&2 2>&1
  kubectl -n "$NAMESPACE" get events --sort-by=.lastTimestamp >&2 2>&1
  for deployment in admission lease-aware-extender lease-gate-controller observer active-loop-scheduler; do
    echo "=== logs deployment/${deployment} ===" >&2
    kubectl -n "$NAMESPACE" logs "deployment/${deployment}" --all-containers --tail=300 >&2 2>&1
  done
  echo "=== observer release snapshot ===" >&2
  kubectl -n "$NAMESPACE" get configmap observer-release-snapshot -o yaml >&2 2>&1
  echo "=== cluster events ===" >&2
  kubectl get events -A --sort-by=.lastTimestamp 2>&1 | tail -80 >&2
  local log
  for log in "$tmp"/*-port-forward.log; do
    if [ -f "$log" ]; then
      echo "=== $(basename "$log") ===" >&2
      cat "$log" >&2
    fi
  done
}

cleanup() {
  local rc=$?
  set +e
  if [ "$rc" -ne 0 ]; then
    dump_debug
  fi
  local pid
  if [ "${#pf_pids[@]}" -gt 0 ]; then
    for pid in "${pf_pids[@]}"; do
      kill "$pid" >/dev/null 2>&1
      wait "$pid" >/dev/null 2>&1
    done
  fi
  if [ "$namespace_created" = "1" ] && [ "$KEEP_RESOURCES" != "1" ]; then
    kubectl -n "$NAMESPACE" delete namespace "$NAMESPACE" --ignore-not-found --wait=false >/dev/null 2>&1
  fi
  if [ "$created_cluster" = "1" ] && [ "$KEEP_CLUSTER" != "1" ] && [ "$KEEP_RESOURCES" != "1" ]; then
    kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1
  fi
  rm -rf "$KUBECONFIG_DIR"
}
trap cleanup EXIT

die() {
  echo "e2e: $*" >&2
  exit 1
}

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

pick_port() {
  python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()'
}

start_port_forward() {
  local service="$1" remote_port="$2" log_name="$3"
  PF_PORT="$(pick_port)"
  kubectl -n "$NAMESPACE" port-forward "svc/$service" "$PF_PORT:$remote_port" >"$tmp/$log_name" 2>&1 &
  pf_pids+=("$!")
}

wait_http() {
  local url="$1" name="$2"
  for _ in $(seq 1 60); do
    if curl -fsS "$url" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  die "$name did not become reachable at $url"
}

if kind get clusters 2>/dev/null | grep -qx "$CLUSTER_NAME"; then
  kind export kubeconfig --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG"
else
  if [ "$SKIP_CLUSTER_CREATE" = "1" ]; then
    die "cluster $CLUSTER_NAME does not exist and SKIP_CLUSTER_CREATE=1"
  fi
  echo "== creating kind cluster $CLUSTER_NAME ($NODE_IMAGE) =="
  kind create cluster --name "$CLUSTER_NAME" --image "$NODE_IMAGE" --wait 240s
  created_cluster=1
  kind export kubeconfig --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG"
fi

if ! kubectl wait --for=condition=Ready node --all --timeout=180s; then
  die "kind node did not become ready"
fi
node_count="$(kubectl get nodes --no-headers 2>/dev/null | wc -l | tr -d ' ')"
if [ "$node_count" != "1" ]; then
  die "single-node scope requires exactly one node, found $node_count"
fi
node_name="$(kubectl get nodes -o jsonpath='{.items[0].metadata.name}')"
if [ -z "$node_name" ]; then
  die "cluster has no node"
fi
echo "== single node: $node_name =="

echo "== building images =="
docker build --file deploy/images/Dockerfile.extender --tag "$EXTENDER_IMAGE" .
docker build --file deploy/images/Dockerfile.lease-controller --tag "$LEASE_CONTROLLER_IMAGE" .
docker build --file deploy/images/Dockerfile.lease-gate-controller --tag "$LEASE_GATE_CONTROLLER_IMAGE" .

echo "== loading images into kind =="
load_image "$EXTENDER_IMAGE"
load_image "$LEASE_CONTROLLER_IMAGE"
load_image "$LEASE_GATE_CONTROLLER_IMAGE"

echo "== creating namespace, credentials, and snapshots =="
kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f -
namespace_created=1

now_ms="$(python3 -c 'import time; print(int(time.time() * 1000))')"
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

# The observer's independent device-release source starts with occupied
# capacity above baseline so release evidence is blocked until the final step.
cat >"$tmp/release-snapshot.json" <<EOF
{
  "sampled_at_millis": $now_ms,
  "cards": [
    {
      "id": "gpu-0",
      "node": "$node_name",
      "form": "timeslice",
      "slice_count": 8,
      "used_slices": 1,
      "measured_used_slices": 1,
      "measured_slice_known": true,
      "memory_mib": 24576,
      "free_mib": 20480,
      "used_mib": 4096,
      "sampled_at_millis": $now_ms
    }
  ]
}
EOF
kubectl -n "$NAMESPACE" create configmap observer-release-snapshot \
  --from-file=release-snapshot.json="$tmp/release-snapshot.json" \
  --dry-run=client -o yaml | kubectl apply -f -

owner_token="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
observer_token="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
reader_token="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
if [ -z "$owner_token" ] || [ -z "$observer_token" ] || [ -z "$reader_token" ] ||
   [ "$owner_token" = "$observer_token" ] || [ "$owner_token" = "$reader_token" ] || [ "$observer_token" = "$reader_token" ]; then
  die "could not generate distinct owner, observer, and reader tokens"
fi
cat >"$tmp/callers.json" <<EOF
{"callers":[
  {"name":"owner","token":"$owner_token"},
  {"name":"observer","token":"$observer_token","evidence_observer":true},
  {"name":"reader","token":"$reader_token","read_only":true}
]}
EOF
chmod 0600 "$tmp/callers.json"
kubectl -n "$NAMESPACE" create secret generic admission-credentials \
  --from-file=callers.json="$tmp/callers.json" \
  --from-literal=owner-token="$owner_token" \
  --from-literal=observer-token="$observer_token" \
  --from-literal=reader-token="$reader_token" \
  --dry-run=client -o yaml | kubectl apply -f -

render_manifest() {
  local source="$1" target="$2"
  sed \
    -e "s|NAMESPACE_PLACEHOLDER|$NAMESPACE|g" \
    -e "s|NODE_NAME_PLACEHOLDER|$node_name|g" \
    -e "s|ADMISSION_IMAGE_PLACEHOLDER|$EXTENDER_IMAGE|g" \
    -e "s|EXTENDER_IMAGE_PLACEHOLDER|$EXTENDER_IMAGE|g" \
    -e "s|LEASE_CONTROLLER_IMAGE_PLACEHOLDER|$LEASE_CONTROLLER_IMAGE|g" \
    -e "s|LEASE_GATE_CONTROLLER_IMAGE_PLACEHOLDER|$LEASE_GATE_CONTROLLER_IMAGE|g" \
    -e "s|SCHEDULER_IMAGE_PLACEHOLDER|$SCHEDULER_IMAGE|g" \
    "test/e2e/active-loop/manifests/$source" >"$tmp/$target"
}

echo "== deploying admission, extender, gate controller, observer, and scheduler =="
render_manifest admission.yaml admission.yaml
render_manifest extender.yaml extender.yaml
render_manifest lease-gate-controller.yaml lease-gate-controller.yaml
render_manifest observer.yaml observer.yaml
render_manifest scheduler-rbac.yaml scheduler-rbac.yaml
kubectl apply -f "$tmp/admission.yaml"
kubectl apply -f "$tmp/extender.yaml"
kubectl apply -f "$tmp/lease-gate-controller.yaml"
kubectl apply -f "$tmp/observer.yaml"
kubectl apply -f "$tmp/scheduler-rbac.yaml"

kubectl -n "$NAMESPACE" apply -f - <<'EOF'
apiVersion: v1
kind: Secret
metadata:
  name: active-loop-scheduler-token
  annotations:
    kubernetes.io/service-account.name: active-loop-scheduler
type: kubernetes.io/service-account-token
EOF
scheduler_token=""
for _ in $(seq 1 60); do
  scheduler_token="$(kubectl -n "$NAMESPACE" get secret active-loop-scheduler-token -o jsonpath='{.data.token}' 2>/dev/null | base64 -d 2>/dev/null || true)"
  if [ -n "$scheduler_token" ]; then
    break
  fi
  sleep 1
done
if [ -z "$scheduler_token" ]; then
  die "the scheduler service account token was not populated"
fi
scheduler_ca="$(kubectl -n "$NAMESPACE" get secret active-loop-scheduler-token -o jsonpath='{.data.ca\.crt}')"
if [ -z "$scheduler_ca" ]; then
  die "the scheduler service account CA was not populated"
fi
cat >"$tmp/kubeconfig" <<EOF
apiVersion: v1
kind: Config
clusters:
  - name: cluster
    cluster:
      server: https://kubernetes.default.svc
      certificate-authority-data: $scheduler_ca
users:
  - name: scheduler
    user:
      token: $scheduler_token
contexts:
  - name: scheduler
    context:
      cluster: cluster
      user: scheduler
current-context: scheduler
EOF
kubectl -n "$NAMESPACE" create secret generic active-loop-scheduler-kubeconfig \
  --from-file=kubeconfig="$tmp/kubeconfig" \
  --dry-run=client -o yaml | kubectl apply -f -

sed "s/NAMESPACE/$NAMESPACE/g" test/e2e/kind/scheduler-config.yaml >"$tmp/scheduler-config.yaml"
kubectl -n "$NAMESPACE" create configmap active-loop-scheduler-config \
  --from-file=config.yaml="$tmp/scheduler-config.yaml" \
  --dry-run=client -o yaml | kubectl apply -f -
render_manifest scheduler.yaml scheduler.yaml
kubectl apply -f "$tmp/scheduler.yaml"

for deployment in admission lease-aware-extender lease-gate-controller observer active-loop-scheduler; do
  if ! kubectl -n "$NAMESPACE" rollout status "deployment/$deployment" --timeout=180s; then
    die "deployment $deployment did not become ready"
  fi
done

echo "== opening port-forwards =="
start_port_forward admission 8080 admission-port-forward.log
admission_port="$PF_PORT"
wait_http "http://127.0.0.1:$admission_port/readyz" "admission port-forward"
start_port_forward gpu-reconcile-scheduler 8080 extender-port-forward.log
extender_port="$PF_PORT"
wait_http "http://127.0.0.1:$extender_port/healthz" "extender port-forward"
start_port_forward observer 9093 observer-port-forward.log
observer_port="$PF_PORT"
wait_http "http://127.0.0.1:$observer_port/healthz" "observer port-forward"

admission_status() {
  curl -fsS -H "Authorization: Bearer $owner_token" "http://127.0.0.1:$admission_port/status"
}

admission_live_leases() {
  curl -fsS -H "Authorization: Bearer $reader_token" "http://127.0.0.1:$admission_port/live-leases"
}

echo "== scenario 1: gated GPU Pod reserves, activates, and binds through the closed loop =="
cat >"$tmp/pod-bound.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-bound
  annotations:
    gpu-reconcile/memory-mib: "24576"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  schedulingGates:
    - name: gpu-reconcile/lease-bound
  containers:
    - name: app
      image: $WORKLOAD_IMAGE
      resources:
        requests:
          nvidia.com/gpu: "1"
        limits:
          nvidia.com/gpu: "1"
EOF
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-bound.yaml"
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-bound --timeout=120s; then
  die "gpu-bound was not scheduled"
fi

bound_lease_id=""
for _ in $(seq 1 60); do
  bound_gates="$(kubectl -n "$NAMESPACE" get pod gpu-bound -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
  bound_lease_id="$(kubectl -n "$NAMESPACE" get pod gpu-bound -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
  bound_lease_card="$(kubectl -n "$NAMESPACE" get pod gpu-bound -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-card-id']}" 2>/dev/null || true)"
  bound_lease_node="$(kubectl -n "$NAMESPACE" get pod gpu-bound -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-node']}" 2>/dev/null || true)"
  if [ -z "$bound_gates" ] && [ -n "$bound_lease_id" ]; then
    break
  fi
  sleep 1
done
if [ -n "$bound_gates" ]; then
  die "gpu-bound still carries scheduling gates: $bound_gates"
fi
if [ -z "$bound_lease_id" ]; then
  die "gpu-bound has no lease-id annotation"
fi
if [ "$bound_lease_card" != "gpu-0" ] || [ "$bound_lease_node" != "$node_name" ]; then
  die "gpu-bound lease annotations are card=$bound_lease_card node=$bound_lease_node"
fi
bound_node="$(kubectl -n "$NAMESPACE" get pod gpu-bound -o jsonpath='{.spec.nodeName}')"
if [ "$bound_node" != "$node_name" ]; then
  die "gpu-bound landed on $bound_node, want $node_name"
fi
bound_pod_uid="$(kubectl -n "$NAMESPACE" get pod gpu-bound -o jsonpath='{.metadata.uid}')"
if [ -z "$bound_pod_uid" ]; then
  die "gpu-bound has no Pod UID"
fi

status="$(admission_status)"
python3 - "$status" "$bound_lease_id" "$bound_pod_uid" "$node_name" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid, node_name = sys.argv[2:5]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "active":
    raise SystemExit(f"lease {lease_id!r} state is {lease.get('state')!r}, want active")
if lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"lease pod UID {lease.get('pod_uid')!r} does not match pod {pod_uid!r}")
if lease.get("card_id") != "gpu-0" or lease.get("node") != node_name:
    raise SystemExit(f"unexpected lease placement: {lease}")
if lease.get("slices") != 1 or lease.get("memory_mib") != 24576:
    raise SystemExit(f"unexpected lease commitment: {lease}")
print(f"lease {lease_id} active pod={pod_uid} card=gpu-0 node={node_name}")
PY

live="$(admission_live_leases)"
python3 - "$live" "$bound_lease_id" "$bound_pod_uid" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id, pod_uid = sys.argv[2:4]
matches = [lease for lease in live.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1 or matches[0].get("pod_uid") != pod_uid or matches[0].get("state") != "active":
    raise SystemExit(f"read-only live-leases view missing active lease {lease_id!r}: {live}")
print(f"read-only live-leases view reports active lease {lease_id}")
PY

echo "== scenario 2: a GPU Pod without a matching live lease is rejected =="
cat >"$tmp/filter-no-lease.json" <<EOF
{
  "Pod": {
    "metadata": {
      "name": "gpu-no-lease",
      "namespace": "$NAMESPACE",
      "uid": "active-loop-no-lease-uid",
      "annotations": {"gpu-reconcile/memory-mib": "1024"}
    },
    "spec": {
      "containers": [
        {"resources": {"requests": {"nvidia.com/gpu": "1"}}}
      ]
    }
  },
  "NodeNames": ["$node_name"]
}
EOF
filter_result="$(curl -fsS -H 'Content-Type: application/json' \
  --data-binary @"$tmp/filter-no-lease.json" \
  "http://127.0.0.1:$extender_port/extender/filter")"
python3 - "$filter_result" "$node_name" <<'PY'
import json, sys
result = json.loads(sys.argv[1])
node_name = sys.argv[2]
failed = result.get("FailedNodes") or {}
if failed.get(node_name) != "lease_missing":
    raise SystemExit(f"expected FailedNodes[{node_name!r}]=lease_missing, got {result}")
if result.get("NodeNames"):
    raise SystemExit(f"expected no admitted nodes for a lease-less GPU Pod, got {result}")
print(f"extender filter rejected lease-less GPU Pod on {node_name}: lease_missing")
PY

cat >"$tmp/pod-no-lease.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-no-lease
  annotations:
    gpu-reconcile/memory-mib: "1024"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  containers:
    - name: app
      image: $WORKLOAD_IMAGE
      resources:
        requests:
          nvidia.com/gpu: "1"
        limits:
          nvidia.com/gpu: "1"
EOF
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-no-lease.yaml"
sleep 10
no_lease_node="$(kubectl -n "$NAMESPACE" get pod gpu-no-lease -o jsonpath='{.spec.nodeName}' 2>/dev/null || true)"
no_lease_phase="$(kubectl -n "$NAMESPACE" get pod gpu-no-lease -o jsonpath='{.status.phase}' 2>/dev/null || true)"
if [ -n "$no_lease_node" ]; then
  die "gpu-no-lease was bound to $no_lease_node"
fi
if [ "$no_lease_phase" != "Pending" ]; then
  die "gpu-no-lease phase is $no_lease_phase, want Pending"
fi
if ! kubectl -n "$NAMESPACE" delete pod gpu-no-lease --wait=true --timeout=60s; then
  die "could not delete gpu-no-lease"
fi

echo "== scenario 3: Pod deletion keeps the lease active until device release is observed =="
if ! kubectl -n "$NAMESPACE" delete pod gpu-bound --wait=true --timeout=90s; then
  die "could not delete gpu-bound"
fi

blocked_seen=0
for _ in $(seq 1 60); do
  observer_metrics="$(curl -fsS "http://127.0.0.1:$observer_port/metrics" 2>/dev/null || true)"
  if grep -Fq 'lease_controller_evidence_blocked_total{action="abort",reason="device_release_unconfirmed"}' <<<"$observer_metrics"; then
    blocked_seen=1
    break
  fi
  sleep 2
done
if [ "$blocked_seen" != "1" ]; then
  die "observer did not report blocked terminal evidence after Pod deletion"
fi

status="$(admission_status)"
python3 - "$status" "$bound_lease_id" "$bound_pod_uid" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid = sys.argv[2:4]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "active" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"lease changed before device release evidence: {lease}")
print(f"lease {lease_id} remains active after Pod deletion and missing grace")
PY

cat >"$tmp/pod-blocked.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-blocked
  annotations:
    gpu-reconcile/memory-mib: "1024"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  schedulingGates:
    - name: gpu-reconcile/lease-bound
  containers:
    - name: app
      image: $WORKLOAD_IMAGE
      resources:
        requests:
          nvidia.com/gpu: "1"
        limits:
          nvidia.com/gpu: "1"
EOF
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-blocked.yaml"
sleep 8
blocked_node="$(kubectl -n "$NAMESPACE" get pod gpu-blocked -o jsonpath='{.spec.nodeName}' 2>/dev/null || true)"
blocked_lease="$(kubectl -n "$NAMESPACE" get pod gpu-blocked -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
blocked_gates="$(kubectl -n "$NAMESPACE" get pod gpu-blocked -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
if [ -n "$blocked_node" ]; then
  die "gpu-blocked was bound to $blocked_node while capacity was held"
fi
if [ -n "$blocked_lease" ]; then
  die "gpu-blocked acquired a lease $blocked_lease while capacity was held"
fi
if ! grep -Fq 'gpu-reconcile/lease-bound' <<<"$blocked_gates"; then
  die "gpu-blocked lost its scheduling gate while capacity was held: $blocked_gates"
fi
live="$(admission_live_leases)"
python3 - "$live" "$bound_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
leases = live.get("leases", [])
if len(leases) != 1 or leases[0].get("id") != lease_id or leases[0].get("state") != "active":
    raise SystemExit(f"expected only active lease {lease_id!r}, found {leases}")
print(f"no second live lease was created while lease {lease_id} occupies capacity")
PY
if ! kubectl -n "$NAMESPACE" delete pod gpu-blocked --wait=true --timeout=60s; then
  die "could not delete gpu-blocked"
fi

echo "== updating the observer device-release snapshot =="
release_now_ms="$(python3 -c 'import time; print(int(time.time() * 1000))')"
cat >"$tmp/release-snapshot.json" <<EOF
{
  "sampled_at_millis": $release_now_ms,
  "cards": [
    {
      "id": "gpu-0",
      "node": "$node_name",
      "form": "timeslice",
      "slice_count": 8,
      "used_slices": 0,
      "measured_used_slices": 0,
      "measured_slice_known": true,
      "memory_mib": 24576,
      "free_mib": 24576,
      "used_mib": 0,
      "sampled_at_millis": $release_now_ms
    }
  ]
}
EOF
kubectl -n "$NAMESPACE" create configmap observer-release-snapshot \
  --from-file=release-snapshot.json="$tmp/release-snapshot.json" \
  --dry-run=client -o yaml | kubectl apply -f -

terminal_state=""
for _ in $(seq 1 120); do
  status="$(admission_status 2>/dev/null || true)"
  terminal_state="$(python3 - "$status" "$bound_lease_id" <<'PY' 2>/dev/null || true
import json, sys
status = json.loads(sys.argv[1])
lease_id = sys.argv[2]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(1)
lease = matches[0]
if lease.get("state") not in ("released", "failed", "expired"):
    raise SystemExit(1)
print(lease["state"])
PY
)"
  if [ -n "$terminal_state" ]; then
    break
  fi
  sleep 2
done
if [ -z "$terminal_state" ]; then
  die "lease $bound_lease_id did not reach a terminal state after device release observation"
fi
observer_metrics="$(curl -fsS "http://127.0.0.1:$observer_port/metrics" 2>/dev/null || true)"
if ! grep -Fq 'lease_controller_actions_total{action="abort",outcome="ok"}' <<<"$observer_metrics"; then
  die "observer did not record a successful terminal action"
fi
live="$(admission_live_leases)"
python3 - "$live" "$bound_lease_id" "$terminal_state" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id, terminal_state = sys.argv[2:4]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(f"terminal lease {lease_id!r} is still live: {live}")
print(f"lease {lease_id} terminal state={terminal_state}; capacity returned once")
PY

echo "== scenario 4: returned capacity is usable by a new Pod =="
cat >"$tmp/pod-after-release.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-after-release
  annotations:
    gpu-reconcile/memory-mib: "1024"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  schedulingGates:
    - name: gpu-reconcile/lease-bound
  containers:
    - name: app
      image: $WORKLOAD_IMAGE
      resources:
        requests:
          nvidia.com/gpu: "1"
        limits:
          nvidia.com/gpu: "1"
EOF
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-after-release.yaml"
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-after-release --timeout=120s; then
  die "gpu-after-release was not scheduled"
fi
new_lease_id=""
for _ in $(seq 1 60); do
  new_gates="$(kubectl -n "$NAMESPACE" get pod gpu-after-release -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
  new_lease_id="$(kubectl -n "$NAMESPACE" get pod gpu-after-release -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
  if [ -z "$new_gates" ] && [ -n "$new_lease_id" ]; then
    break
  fi
  sleep 1
done
if [ -n "$new_gates" ] || [ -z "$new_lease_id" ]; then
  die "gpu-after-release did not clear its gate and record a lease annotation"
fi
if [ "$new_lease_id" = "$bound_lease_id" ]; then
  die "gpu-after-release reused the terminal lease ID $bound_lease_id"
fi
new_node="$(kubectl -n "$NAMESPACE" get pod gpu-after-release -o jsonpath='{.spec.nodeName}')"
if [ "$new_node" != "$node_name" ]; then
  die "gpu-after-release landed on $new_node, want $node_name"
fi
new_pod_uid="$(kubectl -n "$NAMESPACE" get pod gpu-after-release -o jsonpath='{.metadata.uid}')"
status="$(admission_status)"
python3 - "$status" "$new_lease_id" "$new_pod_uid" "$node_name" "$terminal_state" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid, node_name, old_state = sys.argv[2:6]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "active" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"unexpected new lease: {lease}")
if lease.get("card_id") != "gpu-0" or lease.get("node") != node_name:
    raise SystemExit(f"unexpected new lease placement: {lease}")
if lease.get("slices") != 1 or lease.get("memory_mib") != 1024:
    raise SystemExit(f"unexpected new lease commitment: {lease}")
print(f"new lease {lease_id} active pod={pod_uid} after previous terminal state={old_state}")
PY

echo "e2e active-loop: passed"
echo "e2e active-loop: synthetic functional evidence only; kind telemetry and device-release snapshots validate plumbing and are not claim-grade out-of-memory or GPU evidence"
