#!/usr/bin/env bash
# WSL2 platform-limited real-GPU functional check for the active loop.
#
# Runs only inside a WSL2 Linux distribution with GPU passthrough. It creates a
# single-node kind cluster whose node bind-mounts the WSL GPU paths, installs
# the packaged activeLoop chart with a collector that runs the real
# nvidia-smi, and runs four checks against the real device:
#
#   a. baseline stability and snapshot freshness from real telemetry
#   b. a lease-gated CUDA Pod allocates, touches, holds, and frees 1 GiB and
#      the real collector observes the allocation
#   c. the observer confirms device release from real telemetry after exit
#   d. a request above the measured free memory is rejected by admission
#
# No NVIDIA container toolkit, CDI spec, root privilege, or Docker
# configuration change is used. The kind node mounts /dev/dxg and read-only
# copies of /usr/lib/wsl/lib and /usr/lib/wsl/drivers; Pods reach them through
# hostPath volumes. A non-privileged Pod cannot open the hostPath device node
# because its device cgroup does not allow it, so the collector and the CUDA
# Pod run privileged. That is a functional-check configuration, not a
# deployment recommendation.
#
# Results are platform-limited (claim_grade=false). WSL2 uses the Windows WDDM
# driver and can overcommit GPU memory. A pass is a functional check, not
# device enforcement, real multi-card, native Linux, or claim-grade evidence.
# The transcript removes GPU identifiers, addresses, and run tokens.
#
# Environment:
#   CLUSTER_NAME, NAMESPACE, RELEASE_NAME   defaults are unique per run
#   IMAGE_VERSION      published component image tag (default 0.0.8)
#   NODE_IMAGE         kind node image, pinned by digest by default
#   WORKLOAD_IMAGE     image with python3 for the CUDA probe
#   OUT_DIR            transcript directory (default artifacts/e2e/wsl2-gpu)
#   HOLD_SECONDS       seconds the probe holds the 1 GiB allocation (default 20)
#   DEVICE_RELEASE_SLACK_MIB  observer baseline above the start-of-run used MiB
#                             (default 256)
#   HELM_TIMEOUT       chart install wait (default 300s); images are loaded
#                      into the node before the install, so no registry pull
#                      happens inside the cluster
#   KEEP_CLUSTER=1     keep the kind cluster after the run (debug only)
#   KIND_BIN, HELM_BIN, KUBECTL_BIN   tool overrides; without KUBECTL_BIN the
#                                     kind node's own kubectl is used
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$root"

CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-wsl2-gpu-$$}"
NAMESPACE="${NAMESPACE:-gpu-reconcile-wsl2-gpu}"
RELEASE_NAME="${RELEASE_NAME:-gpu-reconcile-scheduler}"
CHART_DIR="${CHART_DIR:-}"
IMAGE_REPOSITORY="${IMAGE_REPOSITORY:-ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler}"
IMAGE_VERSION="${IMAGE_VERSION:-0.0.8}"
NODE_IMAGE="${NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
# The scheduler image is digest-pinned for the repository guard; the node
# preloads the same tag and does not resolve the registry digest, so the
# second scheduler manifest references the tag base.
SCHEDULER_IMAGE="${SCHEDULER_IMAGE:-registry.k8s.io/kube-scheduler:v1.35.8@sha256:f4334826c53876b700f73cd06a69c405c6f882a4116c5813786e046ee6eca1ac}"
WORKLOAD_IMAGE="${WORKLOAD_IMAGE:-docker.m.daocloud.io/library/python:3.12-slim@sha256:df5f432ededef71dda688441d1e57f631b2427541ac6cce5cf65da41745d3f76}"
OUT_DIR="${OUT_DIR:-artifacts/e2e/wsl2-gpu}"
GPU_DEVICE_PATH="/dev/dxg"
GPU_LIBRARY_PATH="/usr/lib/wsl/lib"
GPU_DRIVER_PATH="/usr/lib/wsl/drivers"
HOST_PATH_ROOT="/var/lib/gpu-reconcile-wsl2-gpu"
TELEMETRY_HOST_PATH="$HOST_PATH_ROOT/telemetry"
JOURNAL_HOST_PATH="$HOST_PATH_ROOT/admission"
TELEMETRY_MOUNT_PATH="/var/lib/gpu-reconcile/telemetry"
SNAPSHOT_FILE="snapshot.json"
DECLARED_FILE="/etc/gpu-reconcile/declared.json"
ADMISSION_FORWARDED_PORT=18080
REQUEST_MIB=1024
ALLOCATION_MIB=1024
OVERSIZE_MIB=1024
HOLD_SECONDS="${HOLD_SECONDS:-20}"
DEVICE_RELEASE_SLACK_MIB="${DEVICE_RELEASE_SLACK_MIB:-256}"
HELM_TIMEOUT="${HELM_TIMEOUT:-300s}"
KEEP_CLUSTER="${KEEP_CLUSTER:-0}"
KIND_BIN="${KIND_BIN:-$(command -v kind || true)}"
HELM_BIN="${HELM_BIN:-$(command -v helm || true)}"
KUBECTL_BIN="${KUBECTL_BIN:-$(command -v kubectl || true)}"
export KUBECTL_BIN

case "$RELEASE_NAME" in
  *gpu-reconcile-scheduler*) full_name="$RELEASE_NAME" ;;
  *) full_name="$RELEASE_NAME-gpu-reconcile-scheduler" ;;
esac

EXTENDER_IMAGE="${IMAGE_REPOSITORY}:${IMAGE_VERSION}"
LEASE_CONTROLLER_IMAGE="${IMAGE_REPOSITORY}:lease-controller-${IMAGE_VERSION}"
LEASE_GATE_CONTROLLER_IMAGE="${IMAGE_REPOSITORY}:lease-gate-controller-${IMAGE_VERSION}"
COLLECTOR_IMAGE="${IMAGE_REPOSITORY}:collector-${IMAGE_VERSION}"

mkdir -p "$OUT_DIR"
transcript="$OUT_DIR/transcript.txt"
summary_json="$OUT_DIR/summary.json"
: >"$transcript"

tmp=""
node_container=""
node_name=""
created_cluster=0
sampler_pid=0
owner_token=""
observer_token=""
reader_token=""
baseline_used=0
baseline_free=0
baseline_total=0
release_baseline=0
telemetry_max_used=0
oversized_request=0
declare -A check_results=()

record() {
  printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" | tee -a "$transcript"
}

die() {
  record "wsl2-gpu: $*"
  exit 1
}

# sanitize removes GPU identifiers, addresses, and the run tokens from
# anything copied into the transcript. Data arrives on stdin.
sanitize() {
  python3 -c '
import re
import sys

text = sys.stdin.read()
for token in sys.argv[1:]:
    if token:
        text = text.replace(token, "TOKEN-REDACTED")
text = re.sub(r"GPU-[0-9A-Za-z-]{8,}", "GPU-REDACTED", text)
text = re.sub(r"\b[0-9A-Fa-f]{4}:[0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}\.[0-9A-Fa-f]\b", "PCI-REDACTED", text)
text = re.sub(r"(?<![\w.])(?:\d{1,3}\.){3}\d{1,3}(?![\w.])", "ADDRESS-REDACTED", text)
quote = chr(34)
text = re.sub(quote + "(uuid|pci_address|serial|hostname)" + quote + r":\s*" + quote + "[^" + quote + "]*" + quote,
              lambda match: quote + match.group(1) + quote + ": " + quote + "REDACTED" + quote, text)
sys.stdout.write(text)
' "${owner_token:-}" "${observer_token:-}" "${reader_token:-}"
}

node_exec() {
  docker exec -i "$node_container" "$@"
}

read_snapshot() {
  node_exec cat "$TELEMETRY_HOST_PATH/$SNAPSHOT_FILE" 2>/dev/null | sanitize
}

# snapshot_summary prints one line of key=value fields from a snapshot on stdin.
snapshot_summary() {
  python3 -c '
import json
import sys
import time

try:
    snapshot = json.load(sys.stdin)
except Exception as error:
    print(f"unreadable snapshot: {error}")
    raise SystemExit(1)
cards = snapshot.get("cards") or []
if len(cards) != 1:
    print(f"expected one card, found {len(cards)}")
    raise SystemExit(1)
card = cards[0]
now_millis = int(time.time() * 1000)
age = now_millis - int(card.get("sampled_at_millis") or snapshot.get("sampled_at_millis") or 0)
fields = [
    ("card", card.get("id")),
    ("form", card.get("form")),
    ("slice_count", card.get("slice_count")),
    ("memory_mib", card.get("memory_mib")),
    ("used_mib", card.get("used_mib")),
    ("free_mib", card.get("free_mib")),
    ("declared_free_mib", card.get("declared_free_mib")),
    ("declared_source", card.get("declared_source")),
    ("age_millis", age),
]
print(" ".join(f"{key}={value}" for key, value in fields))
'
}

# snapshot_field reads one key=value pair out of a summary line on stdin.
snapshot_field() {
  python3 -c '
import sys
key = sys.argv[1]
pairs = dict(part.split("=", 1) for part in sys.stdin.read().split() if "=" in part)
print(pairs.get(key, ""))
' "$1"
}

# wait_for_fresh_snapshot prints the first fresh collector snapshot.
wait_for_fresh_snapshot() {
  local deadline=$((SECONDS + 120)) summary age
  while [ "$SECONDS" -lt "$deadline" ]; do
    if summary="$(read_snapshot | snapshot_summary 2>/dev/null)"; then
      age="$(printf '%s\n' "$summary" | snapshot_field age_millis)"
      if [[ "$age" =~ ^[0-9]+$ ]] && [ "$age" -lt 30000 ]; then
        printf '%s' "$summary"
        return 0
      fi
    fi
    sleep 2
  done
  return 1
}

# install_kubectl_shim puts a kubectl on PATH that runs the kind node's own
# kubectl when the host has none.
install_kubectl_shim() {
  mkdir -p "$tmp/bin"
  cat >"$tmp/bin/kubectl" <<EOF
#!/usr/bin/env bash
if [ -n "\${KUBECTL_BIN:-}" ]; then
  exec "\$KUBECTL_BIN" "\$@"
fi
exec docker exec -i "$node_container" kubectl --kubeconfig /etc/kubernetes/admin.conf "\$@"
EOF
  chmod 0755 "$tmp/bin/kubectl"
  export PATH="$tmp/bin:$PATH"
}

admission_get() {
  local path="$1" token="$2"
  node_exec curl -fsS --max-time 10 -H "Authorization: Bearer $token" \
    "http://127.0.0.1:$ADMISSION_FORWARDED_PORT$path" 2>/dev/null | sanitize
}

observer_metric_value() {
  { kubectl get --raw "/api/v1/namespaces/$NAMESPACE/services/${full_name}-observer:metrics/proxy/metrics" 2>/dev/null || true; } |
    python3 -c '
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
' "$1"
}

# lease_state_of prints the current admission state of one lease, or nothing.
lease_state_of() {
  local status
  status="$(admission_get /status "$owner_token" 2>/dev/null || true)"
  printf '%s' "$status" | python3 -c '
import json
import sys
try:
    status = json.loads(sys.stdin.read())
except Exception:
    raise SystemExit(0)
matches = [lease for lease in status.get("leases", []) if lease.get("id") == sys.argv[1]]
if len(matches) == 1:
    print(matches[0].get("state", ""))
' "$1" 2>/dev/null || true
}

# wait_for_lease_terminal waits for released, failed, or expired and prints it.
wait_for_lease_terminal() {
  local lease_id="$1" timeout_seconds="$2"
  local deadline=$((SECONDS + timeout_seconds)) state
  while [ "$SECONDS" -lt "$deadline" ]; do
    state="$(lease_state_of "$lease_id")"
    case "$state" in
      released | failed | expired)
        printf '%s' "$state"
        return 0
        ;;
    esac
    sleep 2
  done
  return 1
}

begin_check() {
  check_results["$1"]="running"
  record "== check $1: $2 =="
}

pass_check() {
  check_results["$1"]="pass"
  record "check $1: pass"
}

fail_check() {
  check_results["$1"]="fail"
  record "check $1: fail: $2"
}

gpu_used_on_host() {
  LD_LIBRARY_PATH="$GPU_LIBRARY_PATH" "$GPU_LIBRARY_PATH/nvidia-smi" \
    --query-gpu=memory.used --format=csv,noheader,nounits 2>/dev/null | tr -d ' ' | head -1
}

image_digest() {
  local image="$1" reference
  reference="$(docker image inspect --format '{{index .RepoDigests 0}}' "$image")"
  case "$reference" in
    *@sha256:*) printf '%s' "${reference##*@}" ;;
    *) die "image $image has no repository digest" ;;
  esac
}

# image_reference pins a tagged image to the digest the host resolved, so kubelet
# pulls the same content into the kind node.
image_reference() {
  local image="$1"
  printf '%s@%s' "${image%%@*}" "$(image_digest "$image")"
}

ensure_image() {
  local image="$1"
  if ! docker image inspect "$image" >/dev/null 2>&1; then
    record "pulling $image"
    docker pull -q "$image" >/dev/null
  fi
}

# load_image copies a host image into the kind node with containerd import.
# Docker 29 saves an OCI layout whose index lists other platforms, so the
# import takes only the current platform and the digest reference is tagged
# explicitly. kind load docker-image fails on this host. The archive is saved
# from the tag base because Docker omits the image name annotation for a
# tag@digest reference, so containerd would import it without a tag.
load_image() {
  local image="$1" base reference
  base="${image%%@*}"
  reference="$(image_reference "$image")"
  docker save "$base" | node_exec ctr --namespace=k8s.io images import - >/dev/null
  node_exec ctr --namespace=k8s.io images tag --force "$base" "$reference" >/dev/null 2>&1 || true
  node_exec ctr --namespace=k8s.io images ls -q | grep -qx "$reference" ||
    die "image $reference was not imported into the kind node"
}

cleanup() {
  local status=$? leftover containers
  if [ "$sampler_pid" != "0" ]; then
    kill "$sampler_pid" 2>/dev/null || true
  fi
  if [ "$created_cluster" = "1" ] && [ "$KEEP_CLUSTER" != "1" ]; then
    record "cleanup: deleting kind cluster $CLUSTER_NAME"
    "$KIND_BIN" delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
    leftover="$("$KIND_BIN" get clusters 2>/dev/null | grep -cx "$CLUSTER_NAME" || true)"
    containers="$(docker ps -a --format '{{.Names}}' | grep -cx "${CLUSTER_NAME}-control-plane" || true)"
    record "cleanup: kind clusters still listing $CLUSTER_NAME: $leftover; node containers remaining: $containers"
  elif [ "$created_cluster" = "1" ]; then
    record "cleanup: KEEP_CLUSTER=1; kind cluster $CLUSTER_NAME kept"
  fi
  record "cleanup: docker daemon configuration unchanged; no CDI spec written; no root privilege used"
  record "cleanup: GPU used MiB after cleanup: $(gpu_used_on_host)"
  if [ -n "$tmp" ] && [ -d "$tmp" ]; then
    rm -rf "$tmp"
    record "cleanup: temporary directory removed"
  fi
  exit "$status"
}
trap cleanup EXIT

# ---- preflight ---------------------------------------------------------------

[[ "$(uname -s)" == "Linux" ]] || die "this check runs only inside a WSL2 Linux distribution"
grep -qi microsoft /proc/sys/kernel/osrelease || die "the running kernel is not WSL2"
[ -n "$KIND_BIN" ] || die "kind is not on PATH; set KIND_BIN"
[ -n "$HELM_BIN" ] || die "helm is not on PATH; set HELM_BIN"
for tool in docker python3 openssl base64; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is required"
done
docker info >/dev/null 2>&1 || die "the Docker daemon is not reachable"
[ -c "$GPU_DEVICE_PATH" ] || die "$GPU_DEVICE_PATH is not a character device"
[ -x "$GPU_LIBRARY_PATH/nvidia-smi" ] || die "$GPU_LIBRARY_PATH/nvidia-smi is missing"
[ -d "$GPU_DRIVER_PATH" ] || die "$GPU_DRIVER_PATH is missing"
if "$KIND_BIN" get clusters 2>/dev/null | grep -qx "$CLUSTER_NAME"; then
  die "kind cluster $CLUSTER_NAME already exists; choose another CLUSTER_NAME"
fi
tmp="$(mktemp -d)"

record "platform: WSL2 kernel $(uname -r | sed -E 's/[^A-Za-z0-9.+~-]/_/g'); docker $(docker version --format '{{.Server.Version}}'); $("$KIND_BIN" version); $("$HELM_BIN" version --short)"
record "GPU: $("$GPU_LIBRARY_PATH/nvidia-smi" --query-gpu=name,memory.total --format=csv,noheader | tr -d '\r'); $GPU_DEVICE_PATH mode $(stat -c '%a' "$GPU_DEVICE_PATH")"
record "claim_grade=false; scope: WSL2 platform-limited functional check of the active loop on one real GPU"

# ---- cluster -----------------------------------------------------------------

record "creating kind cluster $CLUSTER_NAME with GPU mounts"
cat >"$tmp/kind-config.yaml" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
name: $CLUSTER_NAME
nodes:
  - role: control-plane
    image: $NODE_IMAGE
    extraMounts:
      - hostPath: $GPU_LIBRARY_PATH
        containerPath: $GPU_LIBRARY_PATH
        readOnly: true
      - hostPath: $GPU_DRIVER_PATH
        containerPath: $GPU_DRIVER_PATH
        readOnly: true
      - hostPath: $GPU_DEVICE_PATH
        containerPath: $GPU_DEVICE_PATH
EOF
"$KIND_BIN" create cluster --config "$tmp/kind-config.yaml" --wait 240s >/dev/null 2>"$tmp/kind-create.log" || {
  tail -5 "$tmp/kind-create.log" >&2
  die "kind create cluster failed"
}
created_cluster=1
export KUBECONFIG="$tmp/kubeconfig"
"$KIND_BIN" export kubeconfig --name "$CLUSTER_NAME" --kubeconfig "$KUBECONFIG" >/dev/null
node_container="$("$KIND_BIN" get nodes --name "$CLUSTER_NAME" | head -1)"
[ -n "$node_container" ] || die "kind reported no node container"
install_kubectl_shim
kubectl wait --for=condition=Ready node --all --timeout=180s >/dev/null
node_count="$(kubectl get nodes --no-headers | wc -l | tr -d ' ')"
[ "$node_count" = "1" ] || die "single-GPU scope requires exactly one node, found $node_count"
node_name="$(kubectl get nodes -o jsonpath='{.items[0].metadata.name}')"
card_id="$node_name/card-0"
record "kind cluster ready: node $node_name card $card_id"

record "loading component images into the kind node"
for image in "$EXTENDER_IMAGE" "$LEASE_CONTROLLER_IMAGE" "$LEASE_GATE_CONTROLLER_IMAGE" "$COLLECTOR_IMAGE" "$WORKLOAD_IMAGE"; do
  ensure_image "$image"
  load_image "$image"
done
EXTENDER_IMAGE_REFERENCE="$(image_reference "$EXTENDER_IMAGE")"
WORKLOAD_IMAGE_REFERENCE="$(image_reference "$WORKLOAD_IMAGE")"
node_exec mkdir -p "$JOURNAL_HOST_PATH" "$TELEMETRY_HOST_PATH"
node_exec chmod 0777 "$JOURNAL_HOST_PATH" "$TELEMETRY_HOST_PATH"

# ---- namespace, journal volume, credentials, webhook TLS ---------------------

kubectl create namespace "$NAMESPACE" >/dev/null
journal_pv_name="${NAMESPACE}-journal-pv"
kubectl apply -f - >/dev/null <<EOF
apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: PersistentVolume
    metadata:
      name: ${journal_pv_name}
    spec:
      capacity:
        storage: 1Gi
      accessModes:
        - ReadWriteOnce
      persistentVolumeReclaimPolicy: Retain
      storageClassName: ""
      hostPath:
        path: ${JOURNAL_HOST_PATH}
        type: DirectoryOrCreate
  - apiVersion: v1
    kind: PersistentVolumeClaim
    metadata:
      name: active-loop-journal
      namespace: ${NAMESPACE}
    spec:
      accessModes:
        - ReadWriteOnce
      resources:
        requests:
          storage: 1Gi
      storageClassName: ""
      volumeName: ${journal_pv_name}
EOF

owner_token="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
observer_token="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
reader_token="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
[ "$owner_token" != "$observer_token" ] && [ "$owner_token" != "$reader_token" ] && [ "$observer_token" != "$reader_token" ] ||
  die "could not generate distinct owner, observer, and reader tokens"
umask 077
cat >"$tmp/callers.json" <<EOF
{"callers":[
  {"name":"owner","token":"$owner_token"},
  {"name":"observer","token":"$observer_token","evidence_observer":true},
  {"name":"reader","token":"$reader_token","read_only":true}
]}
EOF
kubectl apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: active-loop-credentials
  namespace: $NAMESPACE
type: Opaque
data:
  callers.json: $(base64 -w0 "$tmp/callers.json")
  owner-token: $(printf '%s' "$owner_token" | base64 -w0)
  observer-token: $(printf '%s' "$observer_token" | base64 -w0)
  reader-token: $(printf '%s' "$reader_token" | base64 -w0)
EOF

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
subjectAltName = DNS:${webhook_dns},DNS:lease-gate-controller.${NAMESPACE}.svc.cluster.local,DNS:*.${NAMESPACE}.svc,DNS:*.${NAMESPACE}.svc.cluster.local
EOF
openssl req -x509 -newkey rsa:2048 -nodes -sha256 -days 2 \
  -config "$tmp/webhook-openssl.cnf" \
  -keyout "$tmp/webhook.key" -out "$tmp/webhook.crt" >/dev/null 2>&1
webhook_ca_bundle="$(base64 -w0 "$tmp/webhook.crt")"
kubectl apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: active-loop-webhook-tls
  namespace: $NAMESPACE
type: kubernetes.io/tls
data:
  tls.crt: $webhook_ca_bundle
  tls.key: $(base64 -w0 "$tmp/webhook.key")
EOF

# ---- declared view and chart -------------------------------------------------

# The published images pair with the chart at their release tag: newer charts
# may probe endpoints the released binaries do not serve.
if [ -z "$CHART_DIR" ]; then
  if git -C "$root" rev-parse -q --verify "refs/tags/v$IMAGE_VERSION" >/dev/null 2>&1; then
    mkdir -p "$tmp/chart"
    git -C "$root" archive "v$IMAGE_VERSION" deploy/helm/gpu-reconcile-scheduler | tar -x -C "$tmp/chart"
    CHART_DIR="$tmp/chart/deploy/helm/gpu-reconcile-scheduler"
    record "chart source: tag v$IMAGE_VERSION"
  else
    CHART_DIR="$root/deploy/helm/gpu-reconcile-scheduler"
    record "chart source: working tree"
  fi
fi
[ -f "$CHART_DIR/Chart.yaml" ] || die "chart not found at $CHART_DIR"

baseline_total="$(node_exec env LD_LIBRARY_PATH="$GPU_LIBRARY_PATH" "$GPU_LIBRARY_PATH/nvidia-smi" --query-gpu=memory.total --format=csv,noheader,nounits | tr -d ' \r')"
[[ "$baseline_total" =~ ^[0-9]+$ ]] || die "nvidia-smi did not report the card memory inside the kind node"
# The card is declared as one whole card: the declared free memory equals the
# card memory and the slice count is one, which is the strict whole-card form.
cat >"$tmp/declared.json" <<EOF
{"cards":{"$card_id":{"declared_free_mib":$baseline_total,"used_slices":0}}}
EOF
node_exec tee "$TELEMETRY_HOST_PATH/declared.json" >/dev/null <"$tmp/declared.json"
record "declared view: card $card_id whole, declared free $baseline_total MiB"

record "installing packaged chart release $RELEASE_NAME"
"$HELM_BIN" upgrade --install "$RELEASE_NAME" "$CHART_DIR" \
  --namespace "$NAMESPACE" \
  --values - \
  --wait --timeout "$HELM_TIMEOUT" >/dev/null <<EOF
registry: ghcr.io
image:
  repository: xingchenmengguichu/gpu-reconcile-scheduler
  tag: ""
  digest: $(image_digest "$EXTENDER_IMAGE")
  pullPolicy: IfNotPresent
leaseController:
  image:
    repository: xingchenmengguichu/gpu-reconcile-scheduler
    tag: ""
    digest: $(image_digest "$LEASE_CONTROLLER_IMAGE")
    pullPolicy: IfNotPresent
leaseGateController:
  image:
    repository: xingchenmengguichu/gpu-reconcile-scheduler
    tag: ""
    digest: $(image_digest "$LEASE_GATE_CONTROLLER_IMAGE")
    pullPolicy: IfNotPresent
collector:
  image:
    repository: $IMAGE_REPOSITORY
    tag: ""
    digest: $(image_digest "$COLLECTOR_IMAGE")
    pullPolicy: IfNotPresent
  declaredFile: $DECLARED_FILE
  securityContext:
    privileged: true
    allowPrivilegeEscalation: true
    runAsNonRoot: true
    readOnlyRootFilesystem: true
    capabilities:
      drop: ["ALL"]
  extraVolumeMounts:
    - name: gpu-device
      mountPath: $GPU_DEVICE_PATH
    - name: gpu-library
      mountPath: /usr/local/nvidia/lib64
      readOnly: true
    - name: gpu-nvidia-smi
      mountPath: /usr/local/nvidia/bin/nvidia-smi
      readOnly: true
    - name: gpu-drivers
      mountPath: $GPU_DRIVER_PATH
      readOnly: true
    - name: declared
      mountPath: $DECLARED_FILE
      readOnly: true
  extraVolumes:
    - name: gpu-device
      hostPath:
        path: $GPU_DEVICE_PATH
        type: CharDevice
    - name: gpu-library
      hostPath:
        path: $GPU_LIBRARY_PATH
        type: Directory
    - name: gpu-nvidia-smi
      hostPath:
        path: $GPU_LIBRARY_PATH/nvidia-smi
        type: File
    - name: gpu-drivers
      hostPath:
        path: $GPU_DRIVER_PATH
        type: Directory
    - name: declared
      hostPath:
        path: $TELEMETRY_HOST_PATH/declared.json
        type: File
activeLoop:
  enabled: true
  namespace: $NAMESPACE
  node: $node_name
  card: $card_id
  schedulerName: gpu-reconcile-scheduler
  credentials:
    existingSecret: active-loop-credentials
    callersKey: callers.json
    ownerTokenKey: owner-token
    observerTokenKey: observer-token
    readerTokenKey: reader-token
    callersMountPath: /etc/gpu-reconcile/auth
  telemetry:
    hostPath: $TELEMETRY_HOST_PATH
    existingClaim: ""
    mountPath: $TELEMETRY_MOUNT_PATH
    snapshotFile: $SNAPSHOT_FILE
    declaredSource: static-capacity
    maxAge: 30m
    declaredMaxAgeMillis: 1800000
    evidenceMaxAge: 10m
  admission:
    marginMiB: 0
    formPolicy: strict
    requireSliceAccounting: false
    maxLiveLeasesPerCard: 1
    idleAfter: 5m
    retention: 24h
    interval: 1s
    operationTimeout: 5s
    persistence:
      existingClaim: active-loop-journal
      mountPath: /var/lib/gpu-reconcile/journal
      journalPath: /var/lib/gpu-reconcile/journal/leases.json
      auditLog: /var/lib/gpu-reconcile/journal/events.jsonl
      auditMaxBytes: 104857600
      auditBackups: 5
      auditCompress: false
      size: 1Gi
      storageClassName: ""
      keepOnUninstall: true
  extender:
    marginMiB: 0
    maxAge: 30m
    declaredMaxAgeMillis: 1800000
    formPolicy: strict
    requireSliceAccounting: false
  leaseGateController:
    unscheduledTimeout: 5m
    interval: 1s
    resync: 10s
    retryBase: 250ms
    retryMax: 2s
    webhook:
      port: 9443
      path: /mutate
      failurePolicy: Fail
      timeoutSeconds: 10
      caBundle: $webhook_ca_bundle
      tls:
        existingSecret: active-loop-webhook-tls
        certKey: tls.crt
        keyKey: tls.key
        mountPath: /etc/webhook-tls
      namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: $NAMESPACE
      objectSelector:
        matchLabels:
          gpu-reconcile/webhook-inject: "true"
      enforceSchedulerName: true
  observer:
    deviceReleaseSnapshot: $TELEMETRY_MOUNT_PATH/$SNAPSHOT_FILE
    deviceReleaseMaxAge: 30m
    deviceReleaseBaselineUsedMiB: 0
    deviceReleaseBaselineUsedSlices: 0
    interval: 1s
    resync: 10s
    missingGrace: 5s
  collector:
    source: nvidia-smi
    interval: 1s
    form: whole
    sliceCount: 1
EOF
record "chart release installed"

# ---- second kube-scheduler ---------------------------------------------------

sed -e "s/NAMESPACE_PLACEHOLDER/$NAMESPACE/g" test/e2e/active-loop/manifests/scheduler-rbac.yaml | kubectl apply -f - >/dev/null
kubectl -n "$NAMESPACE" apply -f - >/dev/null <<'EOF'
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
  [ -n "$scheduler_token" ] && break
  sleep 1
done
[ -n "$scheduler_token" ] || die "the scheduler service account token was not populated"
scheduler_ca="$(kubectl -n "$NAMESPACE" get secret active-loop-scheduler-token -o jsonpath='{.data.ca\.crt}')"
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
kubectl apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: active-loop-scheduler-kubeconfig
  namespace: $NAMESPACE
type: Opaque
data:
  kubeconfig: $(base64 -w0 "$tmp/kubeconfig")
EOF
sed \
  -e "s/NAMESPACE/$NAMESPACE/g" \
  -e "s|gpu-reconcile-scheduler\\.${NAMESPACE}\\.svc\\.cluster\\.local|${full_name}.${NAMESPACE}.svc.cluster.local|g" \
  test/e2e/kind/scheduler-config.yaml >"$tmp/scheduler-config.yaml"
kubectl apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: active-loop-scheduler-config
  namespace: $NAMESPACE
data:
  config.yaml: |
$(sed 's/^/    /' "$tmp/scheduler-config.yaml")
EOF
sed \
  -e "s|NAMESPACE_PLACEHOLDER|$NAMESPACE|g" \
  -e "s|SCHEDULER_IMAGE_PLACEHOLDER|${SCHEDULER_IMAGE%%@*}|g" \
  test/e2e/active-loop/manifests/scheduler.yaml | kubectl apply -f - >/dev/null

for workload in "deployment/$full_name" "deployment/${full_name}-admission" "deployment/${full_name}-lease-gate-controller" "deployment/${full_name}-observer" "daemonset/${full_name}-collector" deployment/active-loop-scheduler; do
  kubectl -n "$NAMESPACE" rollout status "$workload" --timeout=240s >/dev/null ||
    die "workload $workload did not become ready"
done
record "active loop, collector, and second scheduler are ready"

docker exec -d "$node_container" kubectl --kubeconfig /etc/kubernetes/admin.conf --namespace "$NAMESPACE" port-forward "svc/${full_name}-admission" "$ADMISSION_FORWARDED_PORT:8080"
forward_ready=0
for _ in $(seq 1 30); do
  if admission_get /readyz "$reader_token" >/dev/null 2>&1; then
    forward_ready=1
    break
  fi
  sleep 1
done
[ "$forward_ready" = "1" ] || die "the admission port-forward inside the node did not become ready"

# ---- check a: baseline stability and freshness -------------------------------

begin_check a "baseline stability and snapshot freshness from real telemetry"
baseline_stable=1
baseline_min=""
baseline_max=""
summary=""
for sample in 1 2 3 4 5; do
  if ! summary="$(wait_for_fresh_snapshot)"; then
    baseline_stable=0
    record "no fresh collector snapshot within 120s"
    break
  fi
  record "baseline sample $sample: $summary"
  used="$(printf '%s\n' "$summary" | snapshot_field used_mib)"
  if [[ ! "$used" =~ ^[0-9]+$ ]]; then
    baseline_stable=0
    continue
  fi
  if [ -z "$baseline_min" ] || [ "$used" -lt "$baseline_min" ]; then baseline_min="$used"; fi
  if [ -z "$baseline_max" ] || [ "$used" -gt "$baseline_max" ]; then baseline_max="$used"; fi
  if [ "$sample" != "5" ]; then sleep 1; fi
done
if [ "$baseline_stable" = "1" ]; then
  baseline_used="$(printf '%s\n' "$summary" | snapshot_field used_mib)"
  baseline_free="$(printf '%s\n' "$summary" | snapshot_field free_mib)"
  sampled_total="$(printf '%s\n' "$summary" | snapshot_field memory_mib)"
  baseline_spread=$((baseline_max - baseline_min))
  record "baseline: used $baseline_used MiB (spread $baseline_spread MiB over 5 samples), free $baseline_free MiB, card $sampled_total MiB, node nvidia-smi $baseline_total MiB"
  if [ "$sampled_total" != "$baseline_total" ]; then
    baseline_stable=0
    record "snapshot card memory differs from the node nvidia-smi card memory"
  elif [ "$(printf '%s\n' "$summary" | snapshot_field declared_source)" != "static-capacity" ] ||
    [ "$(printf '%s\n' "$summary" | snapshot_field form)" != "whole" ]; then
    baseline_stable=0
    record "snapshot provenance or form is not the configured whole static-capacity view"
  elif [ "$baseline_spread" -gt "$DEVICE_RELEASE_SLACK_MIB" ]; then
    baseline_stable=0
    record "background occupancy moved more than $DEVICE_RELEASE_SLACK_MIB MiB during the baseline window"
  elif [ "$baseline_free" -lt $((REQUEST_MIB + 512)) ]; then
    baseline_stable=0
    record "less than the request plus 512 MiB is free on the card"
  fi
fi
if [ "$baseline_stable" = "1" ]; then
  pass_check a
else
  fail_check a "baseline snapshots were not stable, fresh, and consistent"
fi

# The observer baseline is the measured start-of-run occupancy plus the
# configured slack; background desktop use may rise during the run.
release_baseline=$((baseline_used + DEVICE_RELEASE_SLACK_MIB))
if [ "$baseline_stable" = "1" ]; then
  observer_patch="$(kubectl -n "$NAMESPACE" get deployment "${full_name}-observer" -o jsonpath='{.spec.template.spec.containers[0].args}' |
    python3 -c '
import json
import sys
flag = "-device-release-baseline-used-mib="
args = json.load(sys.stdin)
for index, arg in enumerate(args):
    if arg.startswith(flag):
        args[index] = flag + sys.argv[1]
        break
else:
    args.append(flag + sys.argv[1])
patch = [{"op": "replace", "path": "/spec/template/spec/containers/0/args", "value": args}]
print(json.dumps(patch))
' "$release_baseline")"
  kubectl -n "$NAMESPACE" patch deployment "${full_name}-observer" --type=json -p "$observer_patch" >/dev/null
  record "observer device-release baseline set to $release_baseline MiB ($baseline_used measured + $DEVICE_RELEASE_SLACK_MIB slack)"
  kubectl -n "$NAMESPACE" rollout status "deployment/${full_name}-observer" --timeout=120s >/dev/null
fi

# ---- checks b and c: gated CUDA Pod, real allocation, device release ---------

read -r -d '' CUDA_PROBE_PROGRAM <<'PY' || true
import ctypes
import os
import subprocess
import sys
import time

cuda = ctypes.CDLL("libcuda.so.1")


def check(return_code, step):
    if return_code != 0:
        print(f"{step} failed with {return_code}", flush=True)
        sys.exit(1)


def report_memory(label):
    result = subprocess.run(
        ["/usr/lib/wsl/lib/nvidia-smi", "--query-gpu=memory.used,memory.total,memory.free",
         "--format=csv,noheader,nounits"],
        capture_output=True, text=True)
    print(f"{label}: {result.stdout.strip()}", flush=True)


report_memory("before")
check(cuda.cuInit(0), "cuInit")
count = ctypes.c_int()
check(cuda.cuDeviceGetCount(ctypes.byref(count)), "cuDeviceGetCount")
print(f"devices {count.value}", flush=True)
device = ctypes.c_int()
check(cuda.cuDeviceGet(ctypes.byref(device), 0), "cuDeviceGet")
context = ctypes.c_void_p()
check(cuda.cuCtxCreate_v2(ctypes.byref(context), 0, device), "cuCtxCreate")
pointer = ctypes.c_void_p()
check(cuda.cuMemAlloc_v2(ctypes.byref(pointer), 1 << 30), "cuMemAlloc 1 GiB")
check(cuda.cuMemsetD8_v2(pointer, 1, 1 << 30), "cuMemset 1 GiB")
check(cuda.cuCtxSynchronize(), "cuCtxSynchronize")
report_memory("holding 1 GiB")
time.sleep(int(os.environ.get("HOLD_SECONDS", "20")))
check(cuda.cuMemFree_v2(pointer), "cuMemFree")
check(cuda.cuCtxDestroy_v2(context), "cuCtxDestroy")
report_memory("after free")
print("CUDA_PROBE_OK", flush=True)
PY
indented_program="$(printf '%s\n' "$CUDA_PROBE_PROGRAM" | sed 's/^/          /')"

begin_check b "a lease-gated CUDA Pod allocates, touches, holds, and frees 1 GiB"
begin_check c "the observer confirms device release from real telemetry"
complete_before="$(observer_metric_value 'lease_controller_actions_total{action="complete",outcome="ok"}')"
sampler_log="$tmp/snapshots-during-run.txt"
: >"$sampler_log"
(
  while true; do
    read_snapshot 2>/dev/null | snapshot_summary >>"$sampler_log" 2>/dev/null || true
    sleep 2
  done
) &
sampler_pid=$!

kubectl -n "$NAMESPACE" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-cuda
  namespace: $NAMESPACE
  annotations:
    gpu-reconcile/memory-mib: "$REQUEST_MIB"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  schedulingGates:
    - name: gpu-reconcile/lease-bound
  containers:
    - name: probe
      image: $WORKLOAD_IMAGE_REFERENCE
      imagePullPolicy: IfNotPresent
      command: ["python3", "-c"]
      args:
        - |
$indented_program
      env:
        - name: LD_LIBRARY_PATH
          value: $GPU_LIBRARY_PATH
        - name: HOLD_SECONDS
          value: "$HOLD_SECONDS"
      securityContext:
        privileged: true
        runAsNonRoot: true
        runAsUser: 1000
      resources:
        requests:
          nvidia.com/gpu: "1"
        limits:
          nvidia.com/gpu: "1"
      volumeMounts:
        - name: gpu-device
          mountPath: $GPU_DEVICE_PATH
        - name: gpu-library
          mountPath: $GPU_LIBRARY_PATH
          readOnly: true
        - name: gpu-drivers
          mountPath: $GPU_DRIVER_PATH
          readOnly: true
  volumes:
    - name: gpu-device
      hostPath:
        path: $GPU_DEVICE_PATH
        type: CharDevice
    - name: gpu-library
      hostPath:
        path: $GPU_LIBRARY_PATH
        type: Directory
    - name: gpu-drivers
      hostPath:
        path: $GPU_DRIVER_PATH
        type: Directory
EOF
record "applied gated Pod gpu-cuda requesting $REQUEST_MIB MiB"
scheduled=1
kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-cuda --timeout=120s >/dev/null 2>&1 || scheduled=0
lease_id=""
gates=""
for _ in $(seq 1 60); do
  gates="$(kubectl -n "$NAMESPACE" get pod gpu-cuda -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
  lease_id="$(kubectl -n "$NAMESPACE" get pod gpu-cuda -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
  [ -z "$gates" ] && [ -n "$lease_id" ] && break
  sleep 1
done
lease_card="$(kubectl -n "$NAMESPACE" get pod gpu-cuda -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-card-id']}" 2>/dev/null || true)"
lease_node="$(kubectl -n "$NAMESPACE" get pod gpu-cuda -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-node']}" 2>/dev/null || true)"
record "gpu-cuda scheduled=$scheduled lease=$lease_id card=$lease_card node=$lease_node"
if [ "$scheduled" != "1" ] || [ -n "$gates" ] || [ -z "$lease_id" ] || [ "$lease_card" != "$card_id" ] || [ "$lease_node" != "$node_name" ]; then
  fail_check b "gpu-cuda did not bind a lease on $card_id"
  fail_check c "no bound lease to release"
  kill "$sampler_pid" 2>/dev/null || true
  sampler_pid=0
  kubectl -n "$NAMESPACE" delete pod gpu-cuda --wait=false >/dev/null 2>&1 || true
else
  phase=""
  for _ in $(seq 1 150); do
    phase="$(kubectl -n "$NAMESPACE" get pod gpu-cuda -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    case "$phase" in
      Succeeded | Failed)
        break
        ;;
    esac
    sleep 2
  done
  kill "$sampler_pid" 2>/dev/null || true
  sampler_pid=0
  probe_log="$(kubectl -n "$NAMESPACE" logs gpu-cuda 2>&1 | sanitize || true)"
  record "gpu-cuda phase=$phase; probe log:"
  printf '%s\n' "$probe_log" | tee -a "$transcript"
  holding_used="$(printf '%s\n' "$probe_log" | sed -nE 's/^holding 1 GiB: ([0-9]+),.*/\1/p' | head -1)"
  after_used="$(printf '%s\n' "$probe_log" | sed -nE 's/^after free: ([0-9]+),.*/\1/p' | head -1)"
  telemetry_max_used="$(sed -nE 's/.*[[:space:]]used_mib=([0-9]+).*/\1/p' "$sampler_log" | sort -n | tail -1)"
  record "probe holding used $holding_used MiB, after free $after_used MiB; collector maximum used during the run $telemetry_max_used MiB (baseline $baseline_used MiB)"
  if [ "$phase" = "Succeeded" ] && printf '%s\n' "$probe_log" | grep -q '^CUDA_PROBE_OK$' &&
    [[ "$holding_used" =~ ^[0-9]+$ ]] && [ "$holding_used" -ge $((baseline_used + ALLOCATION_MIB - 128)) ] &&
    [[ "$telemetry_max_used" =~ ^[0-9]+$ ]] && [ "$telemetry_max_used" -ge $((baseline_used + ALLOCATION_MIB - 256)) ]; then
    pass_check b
  else
    fail_check b "the Pod did not complete the 1 GiB hold or the collector did not observe it"
  fi
  lease_final="$(wait_for_lease_terminal "$lease_id" 240 || true)"
  complete_after="$(observer_metric_value 'lease_controller_actions_total{action="complete",outcome="ok"}')"
  post_summary="$(read_snapshot | snapshot_summary 2>/dev/null || true)"
  post_used="$(printf '%s\n' "$post_summary" | snapshot_field used_mib)"
  live="$(admission_get /live-leases "$reader_token" 2>/dev/null || true)"
  record "lease $lease_id final state: ${lease_final:-none}; observer complete actions $complete_before -> $complete_after; post-run $post_summary"
  if [ "$lease_final" = "released" ] && [ "$((complete_after - complete_before))" = "1" ] &&
    printf '%s' "$live" | grep -Eq '"leases": *\[\]' &&
    [[ "$post_used" =~ ^[0-9]+$ ]] && [ "$post_used" -le "$release_baseline" ]; then
    if [ "$post_used" -le "$baseline_used" ]; then
      record "post-run occupancy $post_used MiB is at or below the measured baseline $baseline_used MiB"
    else
      record "post-run occupancy $post_used MiB is above the measured baseline $baseline_used MiB and within the configured $DEVICE_RELEASE_SLACK_MIB MiB slack"
    fi
    pass_check c
  else
    fail_check c "the lease did not reach released from real telemetry within 240s"
  fi
  kubectl -n "$NAMESPACE" delete pod gpu-cuda --wait=true --timeout=60s >/dev/null 2>&1 || true
fi

# ---- check d: declared over measured request ---------------------------------

begin_check d "a request above the measured free memory is rejected by admission"
oversized_request=$((baseline_free + OVERSIZE_MIB))
kubectl -n "$NAMESPACE" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-oversized
  namespace: $NAMESPACE
  annotations:
    gpu-reconcile/memory-mib: "$oversized_request"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  schedulingGates:
    - name: gpu-reconcile/lease-bound
  containers:
    - name: waiting
      image: $EXTENDER_IMAGE_REFERENCE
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
record "applied gated Pod gpu-oversized requesting $oversized_request MiB against a measured free $baseline_free MiB and a declared free $baseline_total MiB"
sleep 30
oversized_gates="$(kubectl -n "$NAMESPACE" get pod gpu-oversized -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
oversized_lease="$(kubectl -n "$NAMESPACE" get pod gpu-oversized -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
admission_rejections="$(node_exec cat "$JOURNAL_HOST_PATH/events.jsonl" 2>/dev/null | sanitize | python3 -c '
import json
import sys
for line in sys.stdin:
    try:
        event = json.loads(line)
    except Exception:
        continue
    if event.get("kind") == "reject" and "gpu-oversized" in (event.get("pod_id") or ""):
        print("%s: %s" % (event.get("method", ""), event.get("reason", "")))
' | tail -3 || true)"
record "gpu-oversized gates='$oversized_gates' lease='$oversized_lease'"
if [ -n "$admission_rejections" ]; then
  record "admission audit rejection for gpu-oversized:"
  printf '%s\n' "$admission_rejections" | tee -a "$transcript"
else
  record "admission audit log has no rejection record for gpu-oversized"
fi
if [ -n "$oversized_gates" ] && [ -z "$oversized_lease" ] && [ -n "$admission_rejections" ]; then
  pass_check d
else
  fail_check d "admission accepted a request above the measured free memory"
fi
kubectl -n "$NAMESPACE" delete pod gpu-oversized --wait=true --timeout=60s >/dev/null 2>&1 || true

# ---- summary -----------------------------------------------------------------

failed_checks=0
for check in a b c d; do
  [ "${check_results[$check]}" = "pass" ] || failed_checks=$((failed_checks + 1))
done
python3 - "$summary_json" "$IMAGE_VERSION" "$NODE_IMAGE" "$baseline_used" "$baseline_free" "$baseline_total" \
  "$REQUEST_MIB" "$release_baseline" "${telemetry_max_used:-0}" "$oversized_request" \
  "${check_results[a]}" "${check_results[b]}" "${check_results[c]}" "${check_results[d]}" <<'PY'
import json
import sys

(
    path, image_version, node_image, baseline_used, baseline_free, card_total,
    request_mib, release_baseline, telemetry_max_used, oversized_request,
    check_a, check_b, check_c, check_d,
) = sys.argv[1:15]
summary = {
    "platform": "wsl2",
    "claim_grade": False,
    "image_version": image_version,
    "node_image": node_image,
    "checks": {"a": check_a, "b": check_b, "c": check_c, "d": check_d},
    "baseline": {"used_mib": int(baseline_used), "free_mib": int(baseline_free), "card_mib": int(card_total)},
    "request_mib": int(request_mib),
    "release_baseline_mib": int(release_baseline),
    "telemetry_max_used_mib": int(telemetry_max_used),
    "oversized_request_mib": int(oversized_request),
}
with open(path, "w", encoding="utf-8") as handle:
    json.dump(summary, handle, indent=2, sort_keys=True)
    handle.write("\n")
print(json.dumps(summary, sort_keys=True))
PY
record "summary: $failed_checks of 4 checks failed; transcript $transcript"
exit "$failed_checks"
