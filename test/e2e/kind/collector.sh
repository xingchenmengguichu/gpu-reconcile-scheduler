#!/usr/bin/env bash
# End-to-end collector image check: build the collector image, run
# `telemetry collect` against a fixture CSV inside kind, push the snapshot to
# the extender admin endpoint, and assert the standard filter admits a pod from
# the free snapshot and rejects it from the full one.
#
# Requirements: docker, kind, kubectl, curl. No GPU is needed; the fixture CSV
# stands in for nvidia-smi.
#
# Environment:
#   CLUSTER_NAME        kind cluster name (default gpu-reconcile-collector-<pid>)
#   NAMESPACE           namespace for the extender and collector (default
#                       gpu-reconcile-collector)
#   EXTENDER_IMAGE      extender image tag (default gpu-reconcile-scheduler:collector-e2e)
#   COLLECTOR_IMAGE     collector image tag (default gpu-reconcile-collector:e2e)
#   NODE_IMAGE          kind node image (default kindest/node:v1.35.8, digest pinned)
#   SKIP_COLLECTOR_BUILD set to 1 to load a prebuilt collector image (the CLI
#                       binary is the same as the extender image)
#   SKIP_CLUSTER_CREATE set to 1 when the cluster already exists
#   KEEP_CLUSTER        set to 1 to keep the cluster after the run
set -euo pipefail

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-collector-$$}"
NAMESPACE="${NAMESPACE:-gpu-reconcile-collector}"
EXTENDER_IMAGE="${EXTENDER_IMAGE:-gpu-reconcile-scheduler:collector-e2e}"
COLLECTOR_IMAGE="${COLLECTOR_IMAGE:-gpu-reconcile-collector:e2e}"
NODE_IMAGE="${NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
SKIP_COLLECTOR_BUILD="${SKIP_COLLECTOR_BUILD:-0}"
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
validate_image EXTENDER_IMAGE "$EXTENDER_IMAGE"
validate_image COLLECTOR_IMAGE "$COLLECTOR_IMAGE"
validate_image NODE_IMAGE "$NODE_IMAGE"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

for tool in docker kind kubectl curl; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "e2e: missing required tool: $tool" >&2
    exit 1
  fi
done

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
docker build --file deploy/images/Dockerfile.extender --tag "$EXTENDER_IMAGE" .
load_image "$EXTENDER_IMAGE"

if [ "$SKIP_COLLECTOR_BUILD" = "1" ]; then
  echo "e2e: using the prebuilt collector image $COLLECTOR_IMAGE"
  if ! docker image inspect "$COLLECTOR_IMAGE" >/dev/null 2>&1; then
    echo "e2e: collector image $COLLECTOR_IMAGE is not present locally" >&2
    exit 1
  fi
  load_image "$COLLECTOR_IMAGE"
else
  echo "e2e: building and loading the collector image"
  docker build --file deploy/images/Dockerfile.collector --tag "$COLLECTOR_IMAGE" .
  load_image "$COLLECTOR_IMAGE"
fi

kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f -
kubectl wait --for=condition=Ready node --all --timeout=180s
node_name="$(kubectl get nodes -o jsonpath='{.items[0].metadata.name}' | tr -d '\r')"
if [ -z "$node_name" ]; then
  echo "e2e: cluster has no node" >&2
  exit 1
fi

admin_token="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
kubectl -n "$NAMESPACE" create secret generic capacity-token \
  --from-literal=token="$admin_token" \
  --dry-run=client -o yaml | kubectl apply -f -

sed -e "s|IMAGE_PLACEHOLDER|$EXTENDER_IMAGE|g" test/e2e/kind/capacity-extender.yaml >"$tmp/extender.yaml"
kubectl -n "$NAMESPACE" apply -f "$tmp/extender.yaml"
kubectl -n "$NAMESPACE" rollout status deployment/gpu-reconcile-capacity --timeout=180s

# Wait for the Service endpoint and kube-proxy routing before starting the
# collector Job. rollout status covers the main HTTP listener; the admin port
# Service path can lag briefly and a one-shot collector Job would fail on the
# first connection refusal instead of testing ingestion.
admin_endpoint=""
for _ in $(seq 1 60); do
  admin_endpoint="$(kubectl -n "$NAMESPACE" get endpoints gpu-reconcile-capacity -o jsonpath='{.subsets[0].addresses[0].ip}' 2>/dev/null || true)"
  if [ -n "$admin_endpoint" ]; then
    break
  fi
  sleep 1
done
if [ -z "$admin_endpoint" ]; then
  echo "e2e: gpu-reconcile-capacity has no ready Service endpoint" >&2
  kubectl -n "$NAMESPACE" describe endpoints gpu-reconcile-capacity >&2 || true
  exit 1
fi
sleep 2

kubectl -n "$NAMESPACE" create configmap collector-fixture-free \
  --from-literal=gpu.csv='0, 4096, 0, 4096' \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl -n "$NAMESPACE" create configmap collector-fixture-full \
  --from-literal=gpu.csv='0, 4096, 4096, 0' \
  --dry-run=client -o yaml | kubectl apply -f -

apply_job() {
  local name="$1" fixture="$2"
  kubectl -n "$NAMESPACE" apply -f - <<EOF
apiVersion: batch/v1
kind: Job
metadata:
  name: $name
spec:
  backoffLimit: 2
  template:
    metadata:
      labels:
        app: collector-e2e
    spec:
      restartPolicy: Never
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: collector
          image: $COLLECTOR_IMAGE
          imagePullPolicy: Never
          command: ["/usr/local/bin/gpu-reconcile-scheduler"]
          args:
            - telemetry
            - collect
            - -input
            - /fixtures/gpu.csv
            - -output
            - /tmp/snapshot.json
            - -node
            - \$(NODE_NAME)
            - -form
            - timeslice
            - -slice-count
            - "8"
            - -push-url
            - http://gpu-reconcile-capacity:9091/admin/telemetry?node=\$(NODE_NAME)
            - -push-token-env
            - EXTENDER_ADMIN_TOKEN
          env:
            - name: NODE_NAME
              valueFrom:
                fieldRef:
                  fieldPath: spec.nodeName
            - name: EXTENDER_ADMIN_TOKEN
              valueFrom:
                secretKeyRef:
                  name: capacity-token
                  key: token
          volumeMounts:
            - name: fixtures
              mountPath: /fixtures
              readOnly: true
            - name: tmp
              mountPath: /tmp
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop:
                - ALL
      volumes:
        - name: fixtures
          configMap:
            name: $fixture
        - name: tmp
          emptyDir: {}
EOF
}

wait_job() {
  local name="$1"
  if ! kubectl -n "$NAMESPACE" wait --for=condition=Complete "job/$name" --timeout=180s; then
    echo "e2e: $name did not Complete within 180s" >&2
    kubectl -n "$NAMESPACE" describe "job/$name" >&2 || true
    kubectl -n "$NAMESPACE" get pods -l "job-name=$name" -o wide >&2 || true
    kubectl -n "$NAMESPACE" describe pods -l "job-name=$name" >&2 || true
    kubectl -n "$NAMESPACE" logs -l "job-name=$name" --tail=100 >&2 || true
    kubectl -n "$NAMESPACE" get endpoints gpu-reconcile-capacity -o yaml >&2 || true
    kubectl -n "$NAMESPACE" logs deployment/gpu-reconcile-capacity --tail=100 >&2 || true
    exit 1
  fi
  kubectl -n "$NAMESPACE" logs "job/$name" --tail=20
  if ! kubectl -n "$NAMESPACE" logs "job/$name" | grep -q 'pushed 1 card(s)'; then
    echo "e2e: $name did not report a successful push" >&2
    kubectl -n "$NAMESPACE" describe "job/$name" >&2 || true
    kubectl -n "$NAMESPACE" logs -l "job-name=$name" --tail=100 >&2 || true
    exit 1
  fi
}

metrics() {
  kubectl -n "$NAMESPACE" get --raw "/api/v1/namespaces/$NAMESPACE/services/gpu-reconcile-capacity:8080/proxy/metrics"
}

echo "e2e: running the collector with a free 4 GiB card"
apply_job collector-push-free collector-fixture-free
wait_job collector-push-free
metrics >"$tmp/metrics-free.txt"
if ! grep -q 'telemetry_ingest_total{result="ok"} 1' "$tmp/metrics-free.txt"; then
  echo "e2e: the admin endpoint did not record the free push" >&2
  cat "$tmp/metrics-free.txt" >&2
  exit 1
fi

PF_PORT="${PF_PORT:-$((20000 + ($$ % 20000)))}"
echo "e2e: starting the extender port-forward on 127.0.0.1:$PF_PORT"
kubectl -n "$NAMESPACE" port-forward service/gpu-reconcile-capacity "$PF_PORT":8080 >/dev/null 2>&1 &
pf_pid=$!
forward_ready=0
for _ in $(seq 1 30); do
  if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PF_PORT/healthz" 2>/dev/null)" = "200" ]; then
    forward_ready=1
    break
  fi
  sleep 1
done
if [ "$forward_ready" != "1" ]; then
  echo "e2e: the extender port-forward never became reachable on 127.0.0.1:$PF_PORT" >&2
  exit 1
fi

pod_body() {
  local name="$1"
  cat <<EOF
{"Pod":{"metadata":{"name":"$name","namespace":"default","annotations":{"gpu-reconcile/memory-mib":"1024"}},"spec":{"containers":[{"resources":{"requests":{"nvidia.com/gpu":"1"}}}]}},"NodeNames":["$node_name"]}
EOF
}

filter() {
  curl -fsS -X POST -H 'Content-Type: application/json' -d "$1" "http://127.0.0.1:$PF_PORT/extender/filter"
}

sleep 1
free_response="$(filter "$(pod_body collector-free)")"
if ! printf '%s' "$free_response" | grep -Fq "\"NodeNames\":[\"$node_name\"]"; then
  echo "e2e: the free snapshot did not admit the node: $free_response" >&2
  exit 1
fi
if printf '%s' "$free_response" | grep -Fq 'measured_shortfall'; then
  echo "e2e: the free snapshot response also contained a rejection: $free_response" >&2
  exit 1
fi
echo "e2e: the free snapshot admits the node"

echo "e2e: running the collector with a full 4 GiB card"
apply_job collector-push-full collector-fixture-full
wait_job collector-push-full
sleep 1
full_response="$(filter "$(pod_body collector-full)")"
if ! printf '%s' "$full_response" | grep -q 'measured_shortfall'; then
  echo "e2e: the full snapshot did not reject the node: $full_response" >&2
  exit 1
fi
metrics >"$tmp/metrics-full.txt"
if ! grep -q 'telemetry_ingest_total{result="ok"} 2' "$tmp/metrics-full.txt"; then
  echo "e2e: the admin endpoint did not record the full push" >&2
  cat "$tmp/metrics-full.txt" >&2
  exit 1
fi
if ! grep -q 'reason="measured_shortfall"' "$tmp/metrics-full.txt"; then
  echo "e2e: the extender metrics do not record a measured_shortfall rejection" >&2
  cat "$tmp/metrics-full.txt" >&2
  exit 1
fi

echo "e2e: collector image passed: free snapshot admitted, full snapshot rejected with measured_shortfall"
