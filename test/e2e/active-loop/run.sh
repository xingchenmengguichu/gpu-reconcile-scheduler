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
#   2. The mutating admission webhook injects the gate on Pod CREATE for an
#      opted-in GPU Pod, and that Pod completes the same closed loop.
#   3. A GPU Pod without a matching live lease is rejected by the extender
#      filter with lease_missing and stays unbound.
#   4. Owner, partial, missing, unauthorized, and wrong-identity terminal
#      evidence is rejected without changing the active lease; an idempotent
#      complete retry replays without a second capacity return.
#   5. Deleting the bound Pod while the observer device-release snapshot is
#      still above baseline blocks terminal evidence, keeps the lease active,
#      and blocks a second Pod from acquiring capacity while the gate stays in
#      place. After the snapshot reports the device released, the observer
#      completes the terminal transition and a new Pod can acquire capacity.
#   6. Restarting the gate controller and observer while Pods exist preserves
#      active leases and capacity accounting.
#   7. An admission Service outage fails the lease feed closed: the extender
#      filter reports lease_unavailable, prioritize returns 503, and a gated Pod
#      keeps its gate until admission returns.
#   8. A Succeeded Pod submits observer /complete evidence and reaches released.
#
# Requirements: docker, kind, kubectl, curl, python3, base64, openssl. The
# extender image runs the admission service too; the lease-controller and gate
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
#   SCENARIO_MANIFEST         scenario JSON manifest path (default artifacts/e2e/active-loop/scenario-manifest.json)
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
SCENARIO_MANIFEST="${SCENARIO_MANIFEST:-artifacts/e2e/active-loop/scenario-manifest.json}"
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

for tool in docker kind kubectl curl python3 base64 openssl; do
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

scenario_results_file="$tmp/scenario-results.tsv"
: >"$scenario_results_file"
total_checks=0
passed_checks=0
scenario_active=0
scenario_name=""
scenario_status="passed"
scenario_checks=0
scenario_passed=0
scenario_note=""
manifest_written=0
script_status="passed"

begin_scenario() {
  scenario_name="$1"
  scenario_note="${2:-}"
  scenario_status="passed"
  scenario_checks=0
  scenario_passed=0
  scenario_active=1
  echo "== scenario: $scenario_name =="
}

pass_check() {
  [ "$scenario_active" = "1" ] || begin_scenario "setup"
  scenario_checks=$((scenario_checks + 1))
  scenario_passed=$((scenario_passed + 1))
  total_checks=$((total_checks + 1))
  passed_checks=$((passed_checks + 1))
}

fail_check() {
  [ "$scenario_active" = "1" ] || begin_scenario "setup"
  scenario_checks=$((scenario_checks + 1))
  total_checks=$((total_checks + 1))
  scenario_status="failed"
  script_status="failed"
  die "$@"
}

assert_eq() {
  local description="$1" got="$2" want="$3"
  if [ "$got" = "$want" ]; then
    pass_check
  else
    fail_check "$description: got $got, want $want"
  fi
}

assert_true() {
  local description="$1"
  shift
  if "$@"; then
    pass_check
  else
    fail_check "$description"
  fi
}

end_scenario() {
  if [ "$scenario_active" != "1" ]; then
    return 0
  fi
  printf '%s\t%s\t%d\t%d\t%s\n' \
    "$scenario_name" "$scenario_status" "$scenario_passed" "$scenario_checks" "$scenario_note" \
    >>"$scenario_results_file"
  scenario_active=0
}

record_pending_scenario() {
  local name="$1" note="$2"
  printf '%s\t%s\t%d\t%d\t%s\n' "$name" "pending_dependency" 0 0 "$note" >>"$scenario_results_file"
  echo "== scenario: $name: pending dependency =="
}

resolve_image_digest() {
  local image="$1"
  case "$image" in
    *@sha256:*)
      printf '%s' "${image#*@}"
      ;;
    *)
      docker image inspect --format '{{.Id}}' "$image" 2>/dev/null || true
      ;;
  esac
}

write_scenario_manifest() {
  if [ "${manifest_written:-0}" = "1" ]; then
    return 0
  fi
  mkdir -p "$(dirname "$SCENARIO_MANIFEST")"
  local commit_sha="${GITHUB_SHA:-$(git rev-parse HEAD 2>/dev/null || echo unknown)}"
  local extender_digest lease_controller_digest gate_digest scheduler_digest node_digest workload_digest
  extender_digest="$(resolve_image_digest "$EXTENDER_IMAGE")"
  lease_controller_digest="$(resolve_image_digest "$LEASE_CONTROLLER_IMAGE")"
  gate_digest="$(resolve_image_digest "$LEASE_GATE_CONTROLLER_IMAGE")"
  scheduler_digest="$(resolve_image_digest "$SCHEDULER_IMAGE")"
  node_digest="$(resolve_image_digest "$NODE_IMAGE")"
  workload_digest="$(resolve_image_digest "$WORKLOAD_IMAGE")"
  SCENARIO_RESULTS_FILE="$scenario_results_file" \
  SCENARIO_MANIFEST_PATH="$SCENARIO_MANIFEST" \
  SCENARIO_STATUS="$script_status" \
  COMMIT_SHA="$commit_sha" \
  CLUSTER_NAME="$CLUSTER_NAME" \
  NAMESPACE="$NAMESPACE" \
  EXTENDER_REF="$EXTENDER_IMAGE" OPTIONAL_LEASE_REF="$LEASE_CONTROLLER_IMAGE" \
  GATE_REF="$LEASE_GATE_CONTROLLER_IMAGE" SCHEDULER_REF="$SCHEDULER_IMAGE" \
  NODE_REF="$NODE_IMAGE" WORKLOAD_REF="$WORKLOAD_IMAGE" \
  EXTENDER_DIGEST="$extender_digest" OPTIONAL_LEASE_DIGEST="$lease_controller_digest" \
  GATE_DIGEST="$gate_digest" SCHEDULER_DIGEST="$scheduler_digest" \
  NODE_DIGEST="$node_digest" WORKLOAD_DIGEST="$workload_digest" \
  TOTAL_CHECKS="$total_checks" PASSED_CHECKS="$passed_checks" \
  python3 - <<'PY'
import datetime
import json
import os
import pathlib

results_path = pathlib.Path(os.environ["SCENARIO_RESULTS_FILE"])
scenarios = []
for raw_line in results_path.read_text(encoding="utf-8").splitlines():
    if not raw_line.strip():
        continue
    name, status, passed, checks, note = (raw_line.split("\t", 4) + [""] * 5)[:5]
    scenarios.append({
        "name": name,
        "status": status,
        "checks_passed": int(passed),
        "checks_total": int(checks),
        "note": note,
    })
counts = {
    "scenarios_total": len(scenarios),
    "scenarios_passed": sum(1 for item in scenarios if item["status"] == "passed"),
    "scenarios_failed": sum(1 for item in scenarios if item["status"] == "failed"),
    "scenarios_pending_dependency": sum(1 for item in scenarios if item["status"] == "pending_dependency"),
    "checks_total": int(os.environ["TOTAL_CHECKS"]),
    "checks_passed": int(os.environ["PASSED_CHECKS"]),
}
counts["checks_failed"] = counts["checks_total"] - counts["checks_passed"]
images = {
    "extender_admission": {
        "reference": os.environ["EXTENDER_REF"],
        "digest": os.environ["EXTENDER_DIGEST"],
    },
    "lease_controller_observer": {
        "reference": os.environ["OPTIONAL_LEASE_REF"],
        "digest": os.environ["OPTIONAL_LEASE_DIGEST"],
    },
    "lease_gate_controller": {
        "reference": os.environ["GATE_REF"],
        "digest": os.environ["GATE_DIGEST"],
    },
    "kube_scheduler": {
        "reference": os.environ["SCHEDULER_REF"],
        "digest": os.environ["SCHEDULER_DIGEST"],
    },
    "kind_node": {
        "reference": os.environ["NODE_REF"],
        "digest": os.environ["NODE_DIGEST"],
    },
    "workload": {
        "reference": os.environ["WORKLOAD_REF"],
        "digest": os.environ["WORKLOAD_DIGEST"],
    },
}
manifest = {
    "schema": "active-loop-e2e-scenarios/v1",
    "generated_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "status": os.environ["SCENARIO_STATUS"],
    "evidence_class": "synthetic_functional",
    "claim_grade": False,
    "commit": os.environ["COMMIT_SHA"],
    "workflow": os.environ.get("GITHUB_WORKFLOW", "local"),
    "run_id": os.environ.get("GITHUB_RUN_ID", "local"),
    "cluster": os.environ["CLUSTER_NAME"],
    "namespace": os.environ["NAMESPACE"],
    "images": images,
    "counts": counts,
    "pending_dependencies": [
        item["note"] for item in scenarios if item["status"] == "pending_dependency"
    ],
    "scenarios": scenarios,
}
target = pathlib.Path(os.environ["SCENARIO_MANIFEST_PATH"])
target.parent.mkdir(parents=True, exist_ok=True)
target.write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8")
PY
  manifest_written=1
}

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
    script_status="failed"
    dump_debug
  fi
  if [ "$scenario_active" = "1" ]; then
    scenario_status="failed"
    printf '%s\t%s\t%d\t%d\t%s\n' \
      "$scenario_name" "$scenario_status" "$scenario_passed" "$scenario_checks" "$scenario_note" \
      >>"$scenario_results_file"
    scenario_active=0
  fi
  if [ "$manifest_written" != "1" ]; then
    write_scenario_manifest
  fi
  local pid
  if [ "${#pf_pids[@]}" -gt 0 ]; then
    for pid in "${pf_pids[@]}"; do
      kill "$pid" >/dev/null 2>&1
      wait "$pid" >/dev/null 2>&1
    done
  fi
  if [ "$namespace_created" = "1" ] && [ "$KEEP_RESOURCES" != "1" ]; then
    kubectl delete mutatingwebhookconfiguration "${NAMESPACE}-lease-gate-webhook" --ignore-not-found >/dev/null 2>&1
    kubectl -n "$NAMESPACE" delete namespace "$NAMESPACE" --ignore-not-found --wait=false >/dev/null 2>&1
  fi
  if [ "$created_cluster" = "1" ] && [ "$KEEP_CLUSTER" != "1" ] && [ "$KEEP_RESOURCES" != "1" ]; then
    kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1
  fi
  rm -rf "$KUBECONFIG_DIR"
}
trap cleanup EXIT

die() {
  script_status="failed"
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
      "declared_free_mib": 24576,
      "declared_sampled_at_millis": $now_ms,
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
      "declared_free_mib": 20480,
      "declared_sampled_at_millis": $now_ms,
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

webhook_dns="lease-gate-controller.${NAMESPACE}.svc"
cat >"$tmp/webhook-openssl.cnf" <<EOF
[req]
distinguished_name = dn
x509_extensions = v3_ext
prompt = no
[dn]
CN = ${webhook_dns}
[v3_ext]
basicConstraints = critical,CA:TRUE
keyUsage = critical,digitalSignature,keyEncipherment,keyCertSign
extendedKeyUsage = serverAuth
subjectAltName = DNS:${webhook_dns},DNS:lease-gate-controller.${NAMESPACE}.svc.cluster.local
EOF
openssl req -x509 -newkey rsa:2048 -nodes -sha256 -days 2 \
  -config "$tmp/webhook-openssl.cnf" \
  -keyout "$tmp/webhook.key" -out "$tmp/webhook.crt" >/dev/null 2>&1
webhook_ca_bundle="$(python3 -c 'import base64, sys; print(base64.b64encode(open(sys.argv[1], "rb").read()).decode())' "$tmp/webhook.crt")"
kubectl -n "$NAMESPACE" create secret tls lease-gate-controller-webhook-tls \
  --cert="$tmp/webhook.crt" --key="$tmp/webhook.key" \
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
    -e "s|CA_BUNDLE_PLACEHOLDER|$webhook_ca_bundle|g" \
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
start_port_forward lease-gate-controller 9443 webhook-port-forward.log
webhook_port="$PF_PORT"
wait_https_health() {
  local url="$1" name="$2"
  for _ in $(seq 1 60); do
    if curl -kfsS "$url" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  die "$name did not become reachable at $url"
}
wait_https_health "https://127.0.0.1:$webhook_port/healthz" "webhook port-forward"

# Register the /mutate webhook after the controller TLS listener is healthy so
# a failurePolicy=Fail webhook cannot block its own Pod creation.
render_manifest webhook.yaml webhook.yaml
kubectl apply -f "$tmp/webhook.yaml"

admission_status() {
  curl -fsS -H "Authorization: Bearer $owner_token" "http://127.0.0.1:$admission_port/status"
}

admission_live_leases() {
  curl -fsS -H "Authorization: Bearer $reader_token" "http://127.0.0.1:$admission_port/live-leases"
}

fetch_observer_metrics() {
  curl -fsS "http://127.0.0.1:$observer_port/metrics"
}

observer_metric_value() {
  local metric_selector="$1"
  { fetch_observer_metrics 2>/dev/null || true; } | python3 -c '
import sys
selector = sys.argv[1]
total = 0.0
for line in sys.stdin.read().splitlines():
    if line.startswith(selector + " "):
        try:
            total += float(line.split()[-1])
        except ValueError:
            pass
print(int(total))
' "$metric_selector"
}

admission_api_post() {
  local path="$1" token="$2" body_file="$3" output_file="$4"
  if [ -n "$token" ]; then
    curl -sS -o "$output_file" -w '%{http_code}' \
      -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
      --data-binary @"$body_file" "http://127.0.0.1:$admission_port$path"
  else
    curl -sS -o "$output_file" -w '%{http_code}' \
      -H 'Content-Type: application/json' \
      --data-binary @"$body_file" "http://127.0.0.1:$admission_port$path"
  fi
}

refresh_observer_port_forward() {
  start_port_forward observer 9093 observer-port-forward.log
  observer_port="$PF_PORT"
  wait_http "http://127.0.0.1:$observer_port/healthz" "observer port-forward"
}

refresh_extender_port_forward() {
  start_port_forward gpu-reconcile-scheduler 8080 extender-port-forward.log
  extender_port="$PF_PORT"
  wait_http "http://127.0.0.1:$extender_port/healthz" "extender port-forward"
}

write_release_snapshot() {
  local used_slices="$1" measured_used_slices="$2" free_mib="$3" used_mib="$4"
  local snapshot_now_ms
  snapshot_now_ms="$(python3 -c 'import time; print(int(time.time() * 1000))')"
  cat >"$tmp/release-snapshot.json" <<EOF
{
  "sampled_at_millis": $snapshot_now_ms,
  "cards": [
    {
      "id": "gpu-0",
      "node": "$node_name",
      "form": "timeslice",
      "slice_count": 8,
      "used_slices": $used_slices,
      "measured_used_slices": $measured_used_slices,
      "measured_slice_known": true,
      "memory_mib": 24576,
      "free_mib": $free_mib,
      "used_mib": $used_mib,
      "declared_free_mib": $free_mib,
      "declared_sampled_at_millis": $snapshot_now_ms,
      "sampled_at_millis": $snapshot_now_ms
    }
  ]
}
EOF
  kubectl -n "$NAMESPACE" create configmap observer-release-snapshot \
    --from-file=release-snapshot.json="$tmp/release-snapshot.json" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
}

wait_for_lease_state() {
  local lease_id="$1" wanted="$2" timeout_seconds="$3"
  local deadline=$((SECONDS + timeout_seconds)) status lease_state
  while [ "$SECONDS" -lt "$deadline" ]; do
    status="$(admission_status 2>/dev/null || true)"
    lease_state="$(python3 - "$status" "$lease_id" <<'PY' 2>/dev/null || true
import json, sys
try:
    status = json.loads(sys.argv[1])
except Exception:
    raise SystemExit(0)
lease_id = sys.argv[2]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) == 1:
    print(matches[0].get("state", ""))
PY
)"
    if [ "$lease_state" = "$wanted" ] || { [ "$wanted" = "terminal" ] && { [ "$lease_state" = "released" ] || [ "$lease_state" = "failed" ] || [ "$lease_state" = "expired" ]; }; }; then
      printf '%s' "$lease_state"
      return 0
    fi
    sleep 2
  done
  return 1
}

echo "== scenario: closed_loop_bind =="
begin_scenario "closed_loop_bind" "gated GPU Pod reserve, bind, activate, annotate, ungate, and bind"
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
pass_check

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
pass_check
bound_node="$(kubectl -n "$NAMESPACE" get pod gpu-bound -o jsonpath='{.spec.nodeName}')"
if [ "$bound_node" != "$node_name" ]; then
  die "gpu-bound landed on $bound_node, want $node_name"
fi
pass_check
bound_pod_uid="$(kubectl -n "$NAMESPACE" get pod gpu-bound -o jsonpath='{.metadata.uid}')"
if [ -z "$bound_pod_uid" ]; then
  die "gpu-bound has no Pod UID"
fi
pass_check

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
pass_check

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
pass_check
end_scenario

echo "== scenario: strict_lease_rejection =="
begin_scenario "strict_lease_rejection" "GPU Pod without a matching live lease stays unbound"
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
pass_check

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
pass_check
if ! kubectl -n "$NAMESPACE" delete pod gpu-no-lease --wait=true --timeout=60s; then
  die "could not delete gpu-no-lease"
fi
pass_check
end_scenario

echo "== scenario: evidence_rejections =="
begin_scenario "evidence_rejections" "owner, partial, missing, unauthorized, and wrong-identity evidence rejection"
status_before_rejections="$(admission_status)"
python3 - "$tmp" "$bound_lease_id" "$bound_pod_uid" "$node_name" "$status_before_rejections" <<'PY'
import copy
import json
import pathlib
import sys
import time

out = pathlib.Path(sys.argv[1])
lease_id, pod_uid, node_name = sys.argv[2:5]
status = json.loads(sys.argv[5])
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one lease {lease_id!r}, found {matches}")
lease = matches[0]
activation = int(lease.get("activation_millis") or lease.get("start_millis") or 0)
observed = max(activation, int(time.time() * 1000) - 500)
base = {
    "pod_gone": True,
    "device_released": True,
    "observed_at_millis": observed,
    "pod_gone_at_millis": observed,
    "device_released_at_millis": observed,
    "lease_id": lease_id,
    "pod_uid": pod_uid,
    "card_id": "gpu-0",
    "node": node_name,
}
(out / "evidence-revision.txt").write_text(str(status.get("revision", 0)), encoding="utf-8")

def write(name, request_id, evidence):
    payload = {"lease_id": lease_id, "request_id": request_id}
    if evidence is not None:
        payload["terminal_evidence"] = evidence
    (out / name).write_text(json.dumps(payload), encoding="utf-8")

write("reject-missing.json", "reject-missing", None)
partial = copy.deepcopy(base)
partial["device_released"] = False
partial["device_released_at_millis"] = 0
write("reject-partial.json", "reject-partial", partial)
wrong = copy.deepcopy(base)
wrong["pod_uid"] = "uid-wrong-pod"
write("reject-wrong.json", "reject-wrong-pod", wrong)
write("reject-owner.json", "reject-owner", base)
write("reject-unauthorized.json", "reject-unauthorized", base)
write("reject-readonly.json", "reject-readonly", base)
PY
pass_check
code_owner="$(admission_api_post /complete "$owner_token" "$tmp/reject-owner.json" "$tmp/reject-owner.out")"
assert_eq "owner evidence rejected with 403" "$code_owner" "403"
code_unauthorized="$(admission_api_post /complete "" "$tmp/reject-unauthorized.json" "$tmp/reject-unauthorized.out")"
assert_eq "unauthenticated evidence rejected with 401" "$code_unauthorized" "401"
code_readonly="$(admission_api_post /complete "$reader_token" "$tmp/reject-readonly.json" "$tmp/reject-readonly.out")"
assert_eq "read-only caller evidence rejected with 403" "$code_readonly" "403"
code_missing="$(admission_api_post /complete "$observer_token" "$tmp/reject-missing.json" "$tmp/reject-missing.out")"
assert_eq "missing evidence rejected with 409" "$code_missing" "409"
missing_code="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("code",""))' "$tmp/reject-missing.out")"
assert_eq "missing evidence error code" "$missing_code" "terminal_evidence_required"
code_partial="$(admission_api_post /complete "$observer_token" "$tmp/reject-partial.json" "$tmp/reject-partial.out")"
assert_eq "partial evidence rejected with 409" "$code_partial" "409"
partial_code="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("code",""))' "$tmp/reject-partial.out")"
assert_eq "partial evidence error code" "$partial_code" "terminal_evidence_required"
code_wrong="$(admission_api_post /complete "$observer_token" "$tmp/reject-wrong.json" "$tmp/reject-wrong.out")"
assert_eq "wrong-identity evidence rejected with 400" "$code_wrong" "400"
wrong_code="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("code",""))' "$tmp/reject-wrong.out")"
assert_eq "wrong-identity evidence error code" "$wrong_code" "invalid_terminal_evidence"
status_after_rejections="$(admission_status)"
python3 - "$status_after_rejections" "$bound_lease_id" "$bound_pod_uid" "$(cat "$tmp/evidence-revision.txt")" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid, revision = sys.argv[2:5]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "active" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"rejected evidence changed lease: {lease}")
if str(status.get("revision")) != revision:
    raise SystemExit(f"rejected evidence changed revision: {status.get('revision')} != {revision}")
print(f"lease {lease_id} stayed active at revision {revision} after rejected evidence")
PY
pass_check
end_scenario

echo "== scenario: terminal_evidence_gate =="
begin_scenario "terminal_evidence_gate" "Pod deletion blocks evidence, keeps the gate, and returns capacity after device release"
if ! kubectl -n "$NAMESPACE" delete pod gpu-bound --wait=true --timeout=90s; then
  die "could not delete gpu-bound"
fi
pass_check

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
pass_check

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
pass_check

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
pass_check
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
pass_check
if ! kubectl -n "$NAMESPACE" delete pod gpu-blocked --wait=true --timeout=60s; then
  die "could not delete gpu-blocked"
fi
pass_check

echo "== updating the observer device-release snapshot =="
write_release_snapshot 0 0 24576 0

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
pass_check
observer_metrics="$(curl -fsS "http://127.0.0.1:$observer_port/metrics" 2>/dev/null || true)"
if ! grep -Fq 'lease_controller_actions_total{action="abort",outcome="ok"}' <<<"$observer_metrics"; then
  die "observer did not record a successful terminal action"
fi
pass_check
live="$(admission_live_leases)"
python3 - "$live" "$bound_lease_id" "$terminal_state" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id, terminal_state = sys.argv[2:4]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(f"terminal lease {lease_id!r} is still live: {live}")
print(f"lease {lease_id} terminal state={terminal_state}; capacity returned once")
PY
pass_check
end_scenario

echo "== scenario: capacity_reuse =="
begin_scenario "capacity_reuse" "returned capacity serves a new Pod with a new lease"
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
pass_check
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
pass_check
if [ "$new_lease_id" = "$bound_lease_id" ]; then
  die "gpu-after-release reused the terminal lease ID $bound_lease_id"
fi
pass_check
new_node="$(kubectl -n "$NAMESPACE" get pod gpu-after-release -o jsonpath='{.spec.nodeName}')"
if [ "$new_node" != "$node_name" ]; then
  die "gpu-after-release landed on $new_node, want $node_name"
fi
pass_check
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
pass_check
end_scenario

echo "== scenario: idempotent_duplicate_retry =="
begin_scenario "idempotent_duplicate_retry" "complete request id replays and a duplicate new request id is rejected"
retry_reserve_request="$tmp/api-retry-reserve.json"
cat >"$retry_reserve_request" <<EOF
{"pod":{"id":"default/api-retry","slices":1,"memory_mib":512},"card_id":"gpu-0","node":"$node_name","request_id":"api-retry-reserve"}
EOF
retry_reserve_code="$(admission_api_post /reserve "$owner_token" "$retry_reserve_request" "$tmp/api-retry-reserve.out")"
assert_eq "api retry reserve accepted" "$retry_reserve_code" "200"
retry_lease_id="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["lease"]["id"])' "$tmp/api-retry-reserve.out")"
cat >"$tmp/api-retry-bind.json" <<EOF
{"lease_id":"$retry_lease_id","pod_uid":"uid-api-retry","request_id":"api-retry-bind"}
EOF
retry_bind_code="$(admission_api_post /bind "$owner_token" "$tmp/api-retry-bind.json" "$tmp/api-retry-bind.out")"
assert_eq "api retry bind accepted" "$retry_bind_code" "200"
cat >"$tmp/api-retry-activate.json" <<EOF
{"lease_id":"$retry_lease_id","request_id":"api-retry-activate"}
EOF
retry_activate_code="$(admission_api_post /activate "$owner_token" "$tmp/api-retry-activate.json" "$tmp/api-retry-activate.out")"
assert_eq "api retry activate accepted" "$retry_activate_code" "200"
retry_complete_evidence="$(python3 - "$tmp/api-retry-activate.out" "$retry_lease_id" "$node_name" <<'PY'
import json, pathlib, sys, time
activated = json.loads(pathlib.Path(sys.argv[1]).read_text())
lease_id, node_name = sys.argv[2:4]
lease = activated["lease"]
if lease.get("state") != "active" or lease.get("pod_uid") != "uid-api-retry":
    raise SystemExit(f"unexpected activated retry lease: {lease}")
activation = int(lease.get("activation_millis") or lease.get("start_millis") or 0)
observed = max(activation, int(time.time() * 1000) - 500)
evidence = {
    "pod_gone": True,
    "device_released": True,
    "observed_at_millis": observed,
    "pod_gone_at_millis": observed,
    "device_released_at_millis": observed,
    "lease_id": lease_id,
    "pod_uid": "uid-api-retry",
    "card_id": "gpu-0",
    "node": node_name,
}
print(json.dumps({
    "lease_id": lease_id,
    "request_id": "api-retry-complete",
    "terminal_evidence": evidence,
}))
PY
)"
printf '%s' "$retry_complete_evidence" >"$tmp/api-retry-complete.json"
retry_complete_code="$(admission_api_post /complete "$observer_token" "$tmp/api-retry-complete.json" "$tmp/api-retry-complete.out")"
assert_eq "api retry complete accepted" "$retry_complete_code" "200"
python3 - "$tmp/api-retry-complete.out" "$retry_lease_id" <<'PY'
import json, pathlib, sys
response = json.loads(pathlib.Path(sys.argv[1]).read_text())
lease_id = sys.argv[2]
lease = response.get("lease", {})
if lease.get("id") != lease_id or lease.get("state") != "released":
    raise SystemExit(f"retry complete response = {response}")
PY
pass_check
retry_revision="$(python3 -c 'import json,sys; print(json.load(sys.stdin)["revision"])' <<<"$(admission_status)")"
retry_replay_code="$(admission_api_post /complete "$observer_token" "$tmp/api-retry-complete.json" "$tmp/api-retry-complete.out")"
assert_eq "api retry replay accepted" "$retry_replay_code" "200"
python3 - "$tmp/api-retry-complete.out" "$retry_lease_id" <<'PY'
import json, pathlib, sys
response = json.loads(pathlib.Path(sys.argv[1]).read_text())
lease = response.get("lease", {})
if not response.get("replayed") or lease.get("id") != sys.argv[2] or lease.get("state") != "released":
    raise SystemExit(f"retry replay was not idempotent: {response}")
PY
pass_check
retry_revision_after_replay="$(python3 -c 'import json,sys; print(json.load(sys.stdin)["revision"])' <<<"$(admission_status)")"
assert_eq "replay kept admission revision" "$retry_revision_after_replay" "$retry_revision"
python3 - "$tmp/api-retry-complete.json" "$tmp/api-retry-complete-duplicate.json" <<'PY'
import json, pathlib, sys
payload = json.loads(pathlib.Path(sys.argv[1]).read_text())
payload["request_id"] = "api-retry-complete-duplicate"
pathlib.Path(sys.argv[2]).write_text(json.dumps(payload))
PY
retry_duplicate_code="$(admission_api_post /complete "$observer_token" "$tmp/api-retry-complete-duplicate.json" "$tmp/api-retry-complete-duplicate.out")"
assert_eq "duplicate new request id rejected with 409" "$retry_duplicate_code" "409"
retry_revision_after_duplicate="$(python3 -c 'import json,sys; print(json.load(sys.stdin)["revision"])' <<<"$(admission_status)")"
assert_eq "duplicate kept admission revision" "$retry_revision_after_duplicate" "$retry_revision"
live="$(admission_live_leases)"
python3 - "$live" "$retry_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(f"terminal retry lease {lease_id!r} is still live: {live}")
PY
pass_check
end_scenario

echo "== scenario: webhook_gate_injection =="
begin_scenario "webhook_gate_injection" "mutating admission webhook injects the gate and the Pod completes the closed loop"
cat >"$tmp/pod-webhook-dryrun.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-webhook-dryrun
  labels:
    gpu-reconcile/webhook-inject: "true"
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
kubectl -n "$NAMESPACE" apply --dry-run=server -f "$tmp/pod-webhook-dryrun.yaml" -o json >"$tmp/webhook-dryrun.json"
python3 - "$tmp/webhook-dryrun.json" <<'PY'
import json, pathlib, sys
pod = json.loads(pathlib.Path(sys.argv[1]).read_text())
gates = [gate.get("name") for gate in pod.get("spec", {}).get("schedulingGates", [])]
if "gpu-reconcile/lease-bound" not in gates:
    raise SystemExit(f"webhook did not inject the scheduling gate: {gates}")
PY
pass_check
cat >"$tmp/pod-webhook-cpu.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: cpu-webhook-dryrun
  labels:
    gpu-reconcile/webhook-inject: "true"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  containers:
    - name: app
      image: $WORKLOAD_IMAGE
EOF
kubectl -n "$NAMESPACE" apply --dry-run=server -f "$tmp/pod-webhook-cpu.yaml" -o json >"$tmp/webhook-cpu-dryrun.json"
python3 - "$tmp/webhook-cpu-dryrun.json" <<'PY'
import json, pathlib, sys
pod = json.loads(pathlib.Path(sys.argv[1]).read_text())
gates = pod.get("spec", {}).get("schedulingGates") or []
if gates:
    raise SystemExit(f"webhook added a scheduling gate to a CPU Pod: {gates}")
PY
pass_check
cat >"$tmp/pod-webhook.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-webhook
  labels:
    gpu-reconcile/webhook-inject: "true"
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-webhook.yaml"
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-webhook --timeout=120s; then
  die "gpu-webhook was not scheduled through the injected gate"
fi
pass_check
webhook_lease_id=""
webhook_gates=""
for _ in $(seq 1 60); do
  webhook_gates="$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
  webhook_lease_id="$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
  if [ -z "$webhook_gates" ] && [ -n "$webhook_lease_id" ]; then
    break
  fi
  sleep 1
done
if [ -n "$webhook_gates" ] || [ -z "$webhook_lease_id" ]; then
  die "gpu-webhook did not clear its injected gate and record a lease annotation"
fi
pass_check
webhook_pod_uid="$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath='{.metadata.uid}')"
status="$(admission_status)"
python3 - "$status" "$webhook_lease_id" "$webhook_pod_uid" "$node_name" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid, node_name = sys.argv[2:5]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "active" or lease.get("pod_uid") != pod_uid or lease.get("node") != node_name:
    raise SystemExit(f"unexpected webhook lease: {lease}")
PY
pass_check
end_scenario

echo "== scenario: restart_while_pods_exist =="
begin_scenario "restart_while_pods_exist" "gate controller and observer restarts preserve existing Pods and leases"
python3 - "$(admission_status)" "$new_lease_id" "$new_pod_uid" "$webhook_lease_id" "$webhook_pod_uid" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_ids = [sys.argv[2], sys.argv[4]]
pod_uids = [sys.argv[3], sys.argv[5]]
by_id = {lease.get("id"): lease for lease in status.get("leases", [])}
for lease_id, pod_uid in zip(lease_ids, pod_uids):
    lease = by_id.get(lease_id)
    if lease is None or lease.get("state") != "active" or lease.get("pod_uid") != pod_uid:
        raise SystemExit(f"lease {lease_id} not active before restart: {lease}")
PY
pass_check
kubectl -n "$NAMESPACE" rollout restart deployment/lease-gate-controller
kubectl -n "$NAMESPACE" rollout restart deployment/observer
for deployment in lease-gate-controller observer; do
  if ! kubectl -n "$NAMESPACE" rollout status "deployment/$deployment" --timeout=180s; then
    die "deployment $deployment did not recover after restart"
  fi
done
pass_check
refresh_observer_port_forward
python3 - "$(admission_status)" "$new_lease_id" "$new_pod_uid" "$webhook_lease_id" "$webhook_pod_uid" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_ids = [sys.argv[2], sys.argv[4]]
pod_uids = [sys.argv[3], sys.argv[5]]
by_id = {lease.get("id"): lease for lease in status.get("leases", [])}
for lease_id, pod_uid in zip(lease_ids, pod_uids):
    lease = by_id.get(lease_id)
    if lease is None or lease.get("state") != "active" or lease.get("pod_uid") != pod_uid:
        raise SystemExit(f"lease {lease_id} changed during restart: {lease}")
PY
pass_check
live="$(admission_live_leases)"
python3 - "$live" "$new_lease_id" "$webhook_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_ids = sys.argv[2:4]
ids = [lease.get("id") for lease in live.get("leases", [])]
if len(ids) != len(set(ids)):
    raise SystemExit(f"duplicate live lease ids after restart: {ids}")
for lease_id in lease_ids:
    if lease_id not in ids:
        raise SystemExit(f"live lease {lease_id} missing after restart: {live}")
PY
pass_check
assert_eq "gpu-after-release kept its Pod UID" "$(kubectl -n "$NAMESPACE" get pod gpu-after-release -o jsonpath='{.metadata.uid}')" "$new_pod_uid"
assert_eq "gpu-webhook kept its Pod UID" "$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath='{.metadata.uid}')" "$webhook_pod_uid"
assert_eq "gpu-after-release kept its lease annotation" "$(kubectl -n "$NAMESPACE" get pod gpu-after-release -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}")" "$new_lease_id"
assert_eq "gpu-webhook kept its lease annotation" "$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}")" "$webhook_lease_id"
end_scenario

echo "== scenario: admission_outage_fail_closed =="
begin_scenario "admission_outage_fail_closed" "lease feed outage fails closed and gated Pod keeps its gate until recovery"
kubectl -n "$NAMESPACE" patch service admission --type=merge -p '{"spec":{"selector":{"app":"admission-unavailable"}}}' >/dev/null
for _ in $(seq 1 30); do
  endpoints="$(kubectl -n "$NAMESPACE" get endpoints admission -o jsonpath='{.subsets[*].addresses[*].ip}' 2>/dev/null || true)"
  if [ -z "$endpoints" ]; then
    break
  fi
  sleep 1
done
# Existing keep-alive connections can stay pinned to the admission Pod after a
# Service selector change. Restart the clients so the outage test exercises a
# real failed connection instead of an old pinned one.
for deployment in lease-aware-extender lease-gate-controller observer; do
  kubectl -n "$NAMESPACE" rollout restart "deployment/${deployment}" >/dev/null
  kubectl -n "$NAMESPACE" rollout status "deployment/${deployment}" --timeout=180s >/dev/null
done
refresh_extender_port_forward
refresh_observer_port_forward
cat >"$tmp/filter-outage.json" <<EOF
{
  "Pod": {
    "metadata": {
      "name": "gpu-feed-outage",
      "namespace": "$NAMESPACE",
      "uid": "active-loop-feed-outage-uid"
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
filter_outage_result=""
outage_effective=0
for _ in $(seq 1 30); do
  filter_outage_result="$(curl -fsS --max-time 20 -H 'Content-Type: application/json'     --data-binary @"$tmp/filter-outage.json"     "http://127.0.0.1:$extender_port/extender/filter" || true)"
  if python3 - "$filter_outage_result" "$node_name" <<'PY'
import json, sys
try:
    result = json.loads(sys.argv[1])
except Exception:
    raise SystemExit(1)
node_name = sys.argv[2]
failed = result.get("FailedNodes") or {}
raise SystemExit(0 if failed.get(node_name) == "lease_unavailable" and not result.get("NodeNames") else 1)
PY
  then
    outage_effective=1
    break
  fi
  sleep 1
done
if [ "$outage_effective" != "1" ]; then
  die "extender did not fail closed with lease_unavailable during lease feed outage: $filter_outage_result"
fi
python3 - "$filter_outage_result" "$node_name" <<'PY'
import json, sys
result = json.loads(sys.argv[1])
node_name = sys.argv[2]
failed = result.get("FailedNodes") or {}
if failed.get(node_name) != "lease_unavailable":
    raise SystemExit(f"expected FailedNodes[{node_name!r}]=lease_unavailable, got {result}")
if result.get("NodeNames"):
    raise SystemExit(f"expected no admitted nodes during lease feed outage, got {result}")
PY
pass_check
prioritize_code=""
for _ in $(seq 1 30); do
  prioritize_code="$(curl -sS --max-time 20 -o "$tmp/prioritize-outage.out" -w '%{http_code}'     -H 'Content-Type: application/json' --data-binary @"$tmp/filter-outage.json"     "http://127.0.0.1:$extender_port/extender/prioritize" || true)"
  if [ "$prioritize_code" = "503" ]; then
    break
  fi
  sleep 1
done
assert_eq "prioritize fails closed with 503 during lease feed outage" "$prioritize_code" "503"
cat >"$tmp/pod-outage.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-outage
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-outage.yaml"
sleep 6
outage_node="$(kubectl -n "$NAMESPACE" get pod gpu-outage -o jsonpath='{.spec.nodeName}' 2>/dev/null || true)"
outage_gates="$(kubectl -n "$NAMESPACE" get pod gpu-outage -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
outage_lease="$(kubectl -n "$NAMESPACE" get pod gpu-outage -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
if [ -n "$outage_node" ] || [ -n "$outage_lease" ] || ! grep -Fq 'gpu-reconcile/lease-bound' <<<"$outage_gates"; then
  die "gpu-outage was not blocked by the outage: node=$outage_node lease=$outage_lease gates=$outage_gates"
fi
pass_check
kubectl -n "$NAMESPACE" patch service admission --type=merge -p '{"spec":{"selector":{"app":"admission"}}}' >/dev/null
for _ in $(seq 1 60); do
  endpoints="$(kubectl -n "$NAMESPACE" get endpoints admission -o jsonpath='{.subsets[*].addresses[*].ip}' 2>/dev/null || true)"
  if [ -n "$endpoints" ]; then
    break
  fi
  sleep 1
done
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-outage --timeout=120s; then
  die "gpu-outage was not scheduled after admission recovered"
fi
pass_check
outage_lease=""
outage_gates=""
for _ in $(seq 1 60); do
  outage_gates="$(kubectl -n "$NAMESPACE" get pod gpu-outage -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
  outage_lease="$(kubectl -n "$NAMESPACE" get pod gpu-outage -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
  if [ -z "$outage_gates" ] && [ -n "$outage_lease" ]; then
    break
  fi
  sleep 1
done
if [ -n "$outage_gates" ] || [ -z "$outage_lease" ]; then
  die "gpu-outage did not recover after admission returned: gates=$outage_gates lease=$outage_lease"
fi
pass_check
outage_pod_uid="$(kubectl -n "$NAMESPACE" get pod gpu-outage -o jsonpath='{.metadata.uid}')"
status="$(admission_status)"
python3 - "$status" "$outage_lease" "$outage_pod_uid" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid = sys.argv[2:4]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1 or matches[0].get("state") != "active" or matches[0].get("pod_uid") != pod_uid:
    raise SystemExit(f"unexpected recovered outage lease: {matches}")
PY
pass_check
end_scenario

echo "== scenario: succeeded_pod_complete =="
begin_scenario "succeeded_pod_complete" "terminating Succeeded Pod exercises observer /complete"
cat >"$tmp/pod-succeeded.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-succeeded
  annotations:
    gpu-reconcile/memory-mib: "1024"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  schedulingGates:
    - name: gpu-reconcile/lease-bound
  containers:
    - name: done
      image: $EXTENDER_IMAGE
      imagePullPolicy: IfNotPresent
      command:
        - /usr/local/bin/gpu-reconcile-scheduler
        - version
      resources:
        requests:
          nvidia.com/gpu: "1"
        limits:
          nvidia.com/gpu: "1"
EOF
complete_before="$(observer_metric_value 'lease_controller_actions_total{action="complete",outcome="ok"}')"
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-succeeded.yaml"
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-succeeded --timeout=120s; then
  die "gpu-succeeded was not scheduled"
fi
pass_check
succeeded_gates=""
succeeded_lease_id=""
for _ in $(seq 1 60); do
  succeeded_gates="$(kubectl -n "$NAMESPACE" get pod gpu-succeeded -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
  succeeded_lease_id="$(kubectl -n "$NAMESPACE" get pod gpu-succeeded -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
  if [ -z "$succeeded_gates" ] && [ -n "$succeeded_lease_id" ]; then
    break
  fi
  sleep 1
done
if [ -n "$succeeded_gates" ] || [ -z "$succeeded_lease_id" ]; then
  die "gpu-succeeded did not record a lease annotation"
fi
pass_check
succeeded_phase=""
for _ in $(seq 1 120); do
  succeeded_phase="$(kubectl -n "$NAMESPACE" get pod gpu-succeeded -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  if [ "$succeeded_phase" = "Succeeded" ]; then
    break
  fi
  sleep 1
done
assert_eq "gpu-succeeded reached Succeeded phase" "$succeeded_phase" "Succeeded"
succeeded_node="$(kubectl -n "$NAMESPACE" get pod gpu-succeeded -o jsonpath='{.spec.nodeName}')"
assert_eq "gpu-succeeded landed on the node" "$succeeded_node" "$node_name"
write_release_snapshot 0 0 24576 0
succeeded_terminal="$(wait_for_lease_state "$succeeded_lease_id" terminal 240 || true)"
assert_eq "gpu-succeeded lease reached released through observer complete" "$succeeded_terminal" "released"
complete_after="$(observer_metric_value 'lease_controller_actions_total{action="complete",outcome="ok"}')"
assert_eq "observer recorded one complete action" "$((complete_after - complete_before))" "1"
live="$(admission_live_leases)"
python3 - "$live" "$succeeded_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(f"succeeded lease {lease_id!r} is still live: {live}")
PY
pass_check
end_scenario

echo "== scenario: observer_hydration_after_pod_gone =="
hydration_ready="$(admission_live_leases | python3 -c 'import json, sys
live = json.load(sys.stdin)
leases = live.get("leases", [])
print("1" if any(lease.get("pod_id") and lease.get("pod_bound_millis", 0) > 0 for lease in leases) else "0")')"
if [ "$hydration_ready" != "1" ]; then
  record_pending_scenario "observer_hydration_after_pod_gone" "requires admission GET /live-leases pod_id, pod_bound_millis, and claim_uid plus observer startup hydration; skipped until that contract is present"
else
  begin_scenario "observer_hydration_after_pod_gone" "observer restart after Pod-gone hydrates the live lease from admission"
  write_release_snapshot 1 1 20480 4096
  cat >"$tmp/pod-hydrate.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-hydrate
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
  kubectl -n "$NAMESPACE" apply -f "$tmp/pod-hydrate.yaml"
  if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-hydrate --timeout=120s; then
    die "gpu-hydrate was not scheduled"
  fi
  hydrate_lease_id=""
  for _ in $(seq 1 60); do
    hydrate_lease_id="$(kubectl -n "$NAMESPACE" get pod gpu-hydrate -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
    if [ -n "$hydrate_lease_id" ]; then
      break
    fi
    sleep 1
  done
  if [ -z "$hydrate_lease_id" ]; then
    die "gpu-hydrate has no lease annotation"
  fi
  pass_check
  if ! kubectl -n "$NAMESPACE" delete pod gpu-hydrate --wait=true --timeout=90s; then
    die "could not delete gpu-hydrate"
  fi
  pass_check
  kubectl -n "$NAMESPACE" rollout restart deployment/observer
  if ! kubectl -n "$NAMESPACE" rollout status deployment/observer --timeout=180s; then
    die "observer did not restart during hydration scenario"
  fi
  refresh_observer_port_forward
  pass_check
  write_release_snapshot 0 0 24576 0
  hydrate_terminal="$(wait_for_lease_state "$hydrate_lease_id" terminal 240 || true)"
  if [ -z "$hydrate_terminal" ]; then
    die "hydrated observer did not terminalize lease $hydrate_lease_id after release observation"
  fi
  pass_check
  live="$(admission_live_leases)"
  python3 - "$live" "$hydrate_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(f"hydrated lease {lease_id!r} is still live: {live}")
PY
  pass_check
  end_scenario
fi

write_scenario_manifest
echo "e2e active-loop: passed"
echo "e2e active-loop: synthetic functional evidence only; kind telemetry and device-release snapshots validate plumbing and are not claim-grade out-of-memory or GPU evidence"
