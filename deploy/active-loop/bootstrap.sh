#!/usr/bin/env bash
# Generate first-install inputs for the activeLoop Helm profile: named caller
# credentials, webhook CA and TLS material, values, and optional scheduler
# manifests. This script only writes files under --output-dir; it never talks
# to a cluster and never prints token or private key material.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
SCHEDULER_TEMPLATES="$REPO_ROOT/deploy/scheduler/active-loop/templates"
CHART_NAME="gpu-reconcile-scheduler"

die() {
  echo "bootstrap: $*" >&2
  exit 1
}

usage() {
  cat <<'EOF'
Usage:
  bootstrap.sh generate --namespace NS --release REL --node NODE --card CARD \
    --scheduler-image IMAGE --output-dir DIR [options]
  bootstrap.sh generate --namespace NS --release REL --node NODE --multi-card \
    --scheduler-image IMAGE --output-dir DIR [options]
  bootstrap.sh preflight [options]
  bootstrap.sh --help

generate options:
  --namespace NS                  release and watched namespace (required)
  --release REL                   Helm release name (required)
  --node NODE                     single node name (required)
  --card CARD                     single card ID, for example NODE/card-0 (required
                                  in single-card mode; rejected with --multi-card)
  --multi-card                    enable the experimental multi-card DRA values
                                  (activeLoop.multiCard.enabled=true); requires --node
  --device-class CLASS            multi-card DeviceClass (default: gpu-reconcile; requires --multi-card)
  --dra-driver-name DRIVER        multi-card external DRA driver name (default:
                                  dra.gpu-reconcile.io; requires --multi-card)
  --claim-prefix PREFIX           multi-card ResourceClaim name prefix (default:
                                  gpu-reconcile; requires --multi-card)
  --baseline-card CARD            per-card observer release baseline; repeatable
                                  (used_mib/used_slices default to 0; requires --multi-card)
  --baseline-used-mib N           used_mib for --baseline-card entries (default: 0)
  --baseline-used-slices N        used_slices for --baseline-card entries (default: 0)
  --baseline-file FILE            JSON object mapping card IDs to baseline fields
                                  {"<card>":{"used_mib":0,"used_slices":0,"uuid":"...","pci_address":"..."}}
                                  (requires --multi-card; mutually exclusive with --baseline-card)
  --scheduler-name NAME           scheduler profile name (default: gpu-reconcile-scheduler)
  --scheduler-image IMAGE         digest-pinned kube-scheduler image (required unless --skip-scheduler)
  --output-dir DIR                empty or new directory for generated files (required)
  --telemetry-host-path PATH      shared telemetry hostPath; default /var/lib/gpu-reconcile/telemetry
  --telemetry-pvc CLAIM           shared telemetry PersistentVolumeClaim; mutually exclusive with hostPath
  --journal-pvc CLAIM             existing ReadWriteOnce journal claim; empty lets the chart create one
  --webhook-object-selector-label K=V
                                  webhook objectSelector label (default: gpu-reconcile/webhook-inject=true)
  --image-repository REPOSITORY   image repository for all four active-loop images
                                  (default: ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler)
  --extender-digest DIGEST        sha256:<64 lowercase hex> for image
  --lease-controller-digest DIGEST
  --lease-gate-controller-digest DIGEST
  --collector-digest DIGEST
  --scheduler                     generate deploy/scheduler/active-loop manifests (default)
  --skip-scheduler                do not generate scheduler manifests; reuse an existing scheduler
  --help                          show this help

preflight forwards to deploy/active-loop/preflight.sh. Run
`bootstrap.sh preflight --help` for its options.

The generated directory is mode 0700 and all files are mode 0600. Tokens and
private keys are written only to files, never to stdout. Digest flags are
optional; when omitted, values-active-loop.yaml carries a clearly marked
placeholder that must be replaced before `helm upgrade --install`.
EOF
}

pick_python() {
  if [ -n "${PYTHON:-}" ]; then
    command -v "$PYTHON" >/dev/null 2>&1 || die "PYTHON=$PYTHON is not executable"
    "$PYTHON" -c 'import sys' >/dev/null 2>&1 || die "PYTHON=$PYTHON cannot run Python"
    printf '%s' "$PYTHON"
    return 0
  fi
  if command -v python >/dev/null 2>&1 && python -c 'import sys' >/dev/null 2>&1; then
    printf 'python'
    return 0
  fi
  if command -v python3 >/dev/null 2>&1 && python3 -c 'import sys' >/dev/null 2>&1; then
    printf 'python3'
    return 0
  fi
  die "python is required for JSON, base64, and template rendering"
}

validate_namespace() {
  [[ "$1" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || die "invalid namespace: $1"
  [ "${#1}" -le 63 ] || die "namespace must be at most 63 characters: $1"
}

validate_release() {
  [[ "$1" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || die "invalid release name: $1"
  [ "${#1}" -le 53 ] || die "release name must be at most 53 characters: $1"
}

validate_node() {
  [[ "$1" =~ ^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$ ]] || die "invalid node name: $1"
  [ "${#1}" -le 253 ] || die "node name must be at most 253 characters: $1"
}

validate_card() {
  [[ "$1" =~ ^[A-Za-z0-9._/-]+$ ]] || die "card must match [A-Za-z0-9._/-]+: $1"
  case "$1" in
    *..*) die "card must not contain '..': $1" ;;
  esac
}

validate_device_class() {
  [[ "$1" =~ ^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$ ]] || die "invalid --device-class: $1"
}

validate_driver_name() {
  [[ "$1" =~ ^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$ ]] || die "invalid --dra-driver-name: $1"
}

validate_claim_prefix() {
  [[ "$1" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || die "invalid --claim-prefix: $1"
  [ "${#1}" -le 40 ] || die "--claim-prefix must be at most 40 characters: $1"
}

validate_nonnegative_integer() {
  local label="$1" value="$2"
  [[ "$value" =~ ^[0-9]+$ ]] || die "$label must be a non-negative integer: $value"
}

validate_scheduler_name() {
  [[ "$1" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || die "invalid scheduler name: $1"
  [ "${#1}" -le 63 ] || die "scheduler name must be at most 63 characters: $1"
}

validate_absolute_path() {
  local label="$1" value="$2"
  [[ "$value" =~ ^/[A-Za-z0-9._/-]+$ ]] || die "$label must be an absolute path using [A-Za-z0-9._/-]: $value"
  case "$value" in
    *..*) die "$label must not contain '..': $value" ;;
  esac
}

validate_claim() {
  local label="$1" value="$2"
  [[ "$value" =~ ^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$ ]] || die "invalid $label: $value"
  [ "${#value}" -le 253 ] || die "$label must be at most 253 characters: $value"
}

validate_digest() {
  local label="$1" value="$2"
  [[ "$value" =~ ^sha256:[0-9a-f]{64}$ ]] || die "$label must match sha256:<64 lowercase hex>: $value"
}

validate_image_reference() {
  local label="$1" value="$2"
  [ -n "$value" ] || die "$label is required"
  case "$value" in
    *[[:space:]]*) die "$label must not contain whitespace: $value" ;;
  esac
  [[ "$value" =~ ^[^@]+@sha256:[0-9a-f]{64}$ ]] || die "$label must be digest-pinned as repository:tag@sha256:<64 lowercase hex>: $value"
}

validate_repository() {
  local value="$1"
  [ -n "$value" ] || die "--image-repository is required"
  [[ "$value" =~ ^[A-Za-z0-9._/:@-]+$ ]] || die "invalid image repository: $value"
}

validate_selector_label() {
  local value="$1" key name
  case "$value" in
    *=*) ;;
    *) die "--webhook-object-selector-label must be key=value: $value" ;;
  esac
  key="${value%%=*}"
  name="${value#*=}"
  [ -n "$key" ] && [ -n "$name" ] || die "--webhook-object-selector-label must be key=value: $value"
  [[ "$key" =~ ^[A-Za-z0-9]([-A-Za-z0-9._/]*[A-Za-z0-9])?$ ]] || die "invalid label key: $key"
  [[ "$name" =~ ^[A-Za-z0-9]([-A-Za-z0-9._]*[A-Za-z0-9])?$ ]] || die "invalid label value: $name"
}

render_template() {
  local template="$1" target="$2"
  shift 2
  "$PYTHON" - "$template" "$target" "$@" <<'PY'
import pathlib
import sys

source = pathlib.Path(sys.argv[1])
target = pathlib.Path(sys.argv[2])
text = source.read_text(encoding="utf-8")
for item in sys.argv[3:]:
    key, value = item.split("=", 1)
    text = text.replace(key, value)
if "@@" in text:
    raise SystemExit(f"bootstrap: unrendered placeholder remains in {source.name}")
target.write_bytes(text.encode("utf-8"))
PY
}

base64_file() {
  "$PYTHON" -c 'import base64, sys; print(base64.b64encode(open(sys.argv[1], "rb").read()).decode())' "$1"
}

openssl_run() {
  local description="$1"
  shift
  if ! openssl "$@" >/dev/null 2>"$WORK_DIR/openssl.err"; then
    echo "bootstrap: openssl failed while $description" >&2
    sed -n '1,20p' "$WORK_DIR/openssl.err" >&2
    exit 1
  fi
}

certificate_host_matches() {
  local certificate="$1" host="$2" output
  if output="$(openssl x509 -in "$certificate" -noout -checkhost "$host" 2>&1)"; then
    return 0
  fi
  case "$output" in
    *"does match"*) return 0 ;;
  esac
  openssl x509 -in "$certificate" -noout -text 2>/dev/null | grep -Fq "DNS:$host"
}

generate() {
  local namespace="" release="" node="" card=""
  local scheduler_name="gpu-reconcile-scheduler" scheduler_image=""
  local output_dir="" telemetry_host_path="" telemetry_pvc=""
  local journal_pvc="" object_selector="gpu-reconcile/webhook-inject=true"
  local image_repository="ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler"
  local extender_digest="" lease_controller_digest=""
  local lease_gate_controller_digest="" collector_digest=""
  local scheduler_enabled=1 scheduler_requested=0 scheduler_skipped=0
  local multi_card=0 device_class="gpu-reconcile" driver_name="dra.gpu-reconcile.io"
  local claim_prefix="gpu-reconcile" device_class_set=0 driver_name_set=0 claim_prefix_set=0
  local baseline_used_mib=0 baseline_used_slices=0 baseline_used_mib_set=0 baseline_used_slices_set=0
  local baseline_file="" baseline_cards=()

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --namespace)
        [ "$#" -ge 2 ] || die "missing value for --namespace"
        namespace="$2"; shift 2 ;;
      --namespace=*) namespace="${1#*=}"; shift ;;
      --release)
        [ "$#" -ge 2 ] || die "missing value for --release"
        release="$2"; shift 2 ;;
      --release=*) release="${1#*=}"; shift ;;
      --node)
        [ "$#" -ge 2 ] || die "missing value for --node"
        node="$2"; shift 2 ;;
      --node=*) node="${1#*=}"; shift ;;
      --card)
        [ "$#" -ge 2 ] || die "missing value for --card"
        card="$2"; shift 2 ;;
      --card=*) card="${1#*=}"; shift ;;
      --multi-card) multi_card=1; shift ;;
      --device-class)
        [ "$#" -ge 2 ] || die "missing value for --device-class"
        device_class="$2"; device_class_set=1; shift 2 ;;
      --device-class=*) device_class="${1#*=}"; device_class_set=1; shift ;;
      --dra-driver-name)
        [ "$#" -ge 2 ] || die "missing value for --dra-driver-name"
        driver_name="$2"; driver_name_set=1; shift 2 ;;
      --dra-driver-name=*) driver_name="${1#*=}"; driver_name_set=1; shift ;;
      --claim-prefix)
        [ "$#" -ge 2 ] || die "missing value for --claim-prefix"
        claim_prefix="$2"; claim_prefix_set=1; shift 2 ;;
      --claim-prefix=*) claim_prefix="${1#*=}"; claim_prefix_set=1; shift ;;
      --baseline-card)
        [ "$#" -ge 2 ] || die "missing value for --baseline-card"
        baseline_cards+=("$2"); shift 2 ;;
      --baseline-card=*) baseline_cards+=("${1#*=}"); shift ;;
      --baseline-used-mib)
        [ "$#" -ge 2 ] || die "missing value for --baseline-used-mib"
        baseline_used_mib="$2"; baseline_used_mib_set=1; shift 2 ;;
      --baseline-used-mib=*) baseline_used_mib="${1#*=}"; baseline_used_mib_set=1; shift ;;
      --baseline-used-slices)
        [ "$#" -ge 2 ] || die "missing value for --baseline-used-slices"
        baseline_used_slices="$2"; baseline_used_slices_set=1; shift 2 ;;
      --baseline-used-slices=*) baseline_used_slices="${1#*=}"; baseline_used_slices_set=1; shift ;;
      --baseline-file)
        [ "$#" -ge 2 ] || die "missing value for --baseline-file"
        baseline_file="$2"; shift 2 ;;
      --baseline-file=*) baseline_file="${1#*=}"; shift ;;
      --scheduler-name)
        [ "$#" -ge 2 ] || die "missing value for --scheduler-name"
        scheduler_name="$2"; shift 2 ;;
      --scheduler-name=*) scheduler_name="${1#*=}"; shift ;;
      --scheduler-image)
        [ "$#" -ge 2 ] || die "missing value for --scheduler-image"
        scheduler_image="$2"; shift 2 ;;
      --scheduler-image=*) scheduler_image="${1#*=}"; shift ;;
      --output-dir)
        [ "$#" -ge 2 ] || die "missing value for --output-dir"
        output_dir="$2"; shift 2 ;;
      --output-dir=*) output_dir="${1#*=}"; shift ;;
      --telemetry-host-path)
        [ "$#" -ge 2 ] || die "missing value for --telemetry-host-path"
        telemetry_host_path="$2"; shift 2 ;;
      --telemetry-host-path=*) telemetry_host_path="${1#*=}"; shift ;;
      --telemetry-pvc)
        [ "$#" -ge 2 ] || die "missing value for --telemetry-pvc"
        telemetry_pvc="$2"; shift 2 ;;
      --telemetry-pvc=*) telemetry_pvc="${1#*=}"; shift ;;
      --journal-pvc)
        [ "$#" -ge 2 ] || die "missing value for --journal-pvc"
        journal_pvc="$2"; shift 2 ;;
      --journal-pvc=*) journal_pvc="${1#*=}"; shift ;;
      --webhook-object-selector-label)
        [ "$#" -ge 2 ] || die "missing value for --webhook-object-selector-label"
        object_selector="$2"; shift 2 ;;
      --webhook-object-selector-label=*) object_selector="${1#*=}"; shift ;;
      --image-repository)
        [ "$#" -ge 2 ] || die "missing value for --image-repository"
        image_repository="$2"; shift 2 ;;
      --image-repository=*) image_repository="${1#*=}"; shift ;;
      --extender-digest)
        [ "$#" -ge 2 ] || die "missing value for --extender-digest"
        extender_digest="$2"; shift 2 ;;
      --extender-digest=*) extender_digest="${1#*=}"; shift ;;
      --lease-controller-digest)
        [ "$#" -ge 2 ] || die "missing value for --lease-controller-digest"
        lease_controller_digest="$2"; shift 2 ;;
      --lease-controller-digest=*) lease_controller_digest="${1#*=}"; shift ;;
      --lease-gate-controller-digest)
        [ "$#" -ge 2 ] || die "missing value for --lease-gate-controller-digest"
        lease_gate_controller_digest="$2"; shift 2 ;;
      --lease-gate-controller-digest=*) lease_gate_controller_digest="${1#*=}"; shift ;;
      --collector-digest)
        [ "$#" -ge 2 ] || die "missing value for --collector-digest"
        collector_digest="$2"; shift 2 ;;
      --collector-digest=*) collector_digest="${1#*=}"; shift ;;
      --scheduler) scheduler_requested=1; shift ;;
      --skip-scheduler) scheduler_skipped=1; shift ;;
      -h|--help) usage; exit 0 ;;
      *) die "unknown generate option: $1 (run bootstrap.sh --help)" ;;
    esac
  done

  [ -n "$namespace" ] || die "--namespace is required"
  [ -n "$release" ] || die "--release is required"
  [ -n "$node" ] || die "--node is required"
  [ -n "$output_dir" ] || die "--output-dir is required; choose a new directory outside the repository"
  validate_namespace "$namespace"
  validate_release "$release"
  validate_node "$node"
  if [ "$multi_card" = 1 ]; then
    [ -z "$card" ] || die "--card is only valid for single-card mode; omit it with --multi-card"
    validate_device_class "$device_class"
    validate_driver_name "$driver_name"
    validate_claim_prefix "$claim_prefix"
    validate_nonnegative_integer "--baseline-used-mib" "$baseline_used_mib"
    validate_nonnegative_integer "--baseline-used-slices" "$baseline_used_slices"
    if [ -n "$baseline_file" ] && [ "${#baseline_cards[@]}" -gt 0 ]; then
      die "--baseline-file and --baseline-card are mutually exclusive"
    fi
    local seen_card
    for seen_card in "${baseline_cards[@]}"; do
      validate_card "$seen_card"
    done
  else
    [ -n "$card" ] || die "--card is required unless --multi-card is set"
    validate_card "$card"
    if [ "$device_class_set" = 1 ] || [ "$driver_name_set" = 1 ] || [ "$claim_prefix_set" = 1 ] ||
       [ "$baseline_used_mib_set" = 1 ] || [ "$baseline_used_slices_set" = 1 ] ||
       [ -n "$baseline_file" ] || [ "${#baseline_cards[@]}" -gt 0 ]; then
      die "--multi-card is required for multi-card options"
    fi
  fi
  validate_scheduler_name "$scheduler_name"
  validate_repository "$image_repository"
  validate_selector_label "$object_selector"

  if [ "$scheduler_requested" = 1 ] && [ "$scheduler_skipped" = 1 ]; then
    die "--scheduler and --skip-scheduler are mutually exclusive"
  fi
  if [ "$scheduler_skipped" = 1 ]; then
    scheduler_enabled=0
  fi
  if [ "$scheduler_enabled" = 1 ]; then
    [ -n "$scheduler_image" ] || die "--scheduler-image is required unless --skip-scheduler is set; pass a digest-pinned kube-scheduler reference"
    validate_image_reference "--scheduler-image" "$scheduler_image"
  fi

  if [ -n "$telemetry_host_path" ] && [ -n "$telemetry_pvc" ]; then
    die "--telemetry-host-path and --telemetry-pvc are mutually exclusive"
  fi
  if [ -z "$telemetry_host_path" ] && [ -z "$telemetry_pvc" ]; then
    telemetry_host_path="/var/lib/gpu-reconcile/telemetry"
  fi
  if [ -n "$telemetry_host_path" ]; then
    validate_absolute_path "--telemetry-host-path" "$telemetry_host_path"
  fi
  if [ -n "$telemetry_pvc" ]; then
    validate_claim "--telemetry-pvc" "$telemetry_pvc"
  fi
  if [ -n "$journal_pvc" ]; then
    validate_claim "--journal-pvc" "$journal_pvc"
  fi
  if [ -n "$extender_digest" ]; then validate_digest "--extender-digest" "$extender_digest"; fi
  if [ -n "$lease_controller_digest" ]; then validate_digest "--lease-controller-digest" "$lease_controller_digest"; fi
  if [ -n "$lease_gate_controller_digest" ]; then validate_digest "--lease-gate-controller-digest" "$lease_gate_controller_digest"; fi
  if [ -n "$collector_digest" ]; then validate_digest "--collector-digest" "$collector_digest"; fi

  command -v openssl >/dev/null 2>&1 || die "openssl is required"
  PYTHON="$(pick_python)"

  if [ -e "$output_dir" ] && [ ! -d "$output_dir" ]; then
    die "--output-dir exists and is not a directory: $output_dir"
  fi
  if [ -d "$output_dir" ] && [ -n "$(find "$output_dir" -mindepth 1 -maxdepth 1 -print -quit 2>/dev/null)" ]; then
    die "--output-dir is not empty: $output_dir; choose a new directory so existing secrets are not overwritten"
  fi
  mkdir -p "$output_dir"
  chmod 700 "$output_dir"
  umask 077

  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  local fullname
  if [[ "$release" == *"$CHART_NAME"* ]]; then
    fullname="$release"
  else
    fullname="${release}-${CHART_NAME}"
  fi
  fullname="${fullname:0:63}"
  while [[ "$fullname" == *- ]]; do
    fullname="${fullname%-}"
  done
  [ -n "$fullname" ] || die "could not derive a Helm fullname from release $release"

  local credentials_secret="${fullname}-credentials"
  local webhook_tls_secret="${fullname}-webhook-tls"
  local scheduler_cluster_role="${namespace}-active-loop-scheduler"
  local scheduler_builtin_binding="${scheduler_cluster_role}-builtin"
  local webhook_service="${fullname}-lease-gate-controller"
  local webhook_host_short="${webhook_service}.${namespace}.svc"
  local webhook_host_full="${webhook_service}.${namespace}.svc.cluster.local"

  # Random named-caller and role tokens. Tokens are written only to files.
  local owner_token observer_token reader_token attempt
  for attempt in 1 2 3 4 5; do
    owner_token="$(openssl rand -hex 24)"
    observer_token="$(openssl rand -hex 24)"
    reader_token="$(openssl rand -hex 24)"
    if [ -n "$owner_token" ] && [ -n "$observer_token" ] && [ -n "$reader_token" ] &&
       [ "$owner_token" != "$observer_token" ] && [ "$owner_token" != "$reader_token" ] &&
       [ "$observer_token" != "$reader_token" ]; then
      break
    fi
    owner_token=""
  done
  [ -n "$owner_token" ] || die "could not generate three distinct random tokens"

  printf '%s' "$owner_token" >"$output_dir/owner-token"
  printf '%s' "$observer_token" >"$output_dir/observer-token"
  printf '%s' "$reader_token" >"$output_dir/reader-token"
  chmod 600 "$output_dir/owner-token" "$output_dir/observer-token" "$output_dir/reader-token"

  CALLERS_PATH="$output_dir/callers.json" OWNER_TOKEN="$owner_token" OBSERVER_TOKEN="$observer_token" READER_TOKEN="$reader_token" \
    "$PYTHON" - <<'PY'
import json
import os
import pathlib

document = {
    "callers": [
        {"name": "owner", "token": os.environ["OWNER_TOKEN"]},
        {"name": "observer", "token": os.environ["OBSERVER_TOKEN"], "evidence_observer": True},
        {"name": "reader", "token": os.environ["READER_TOKEN"], "read_only": True},
    ]
}
target = pathlib.Path(os.environ["CALLERS_PATH"])
target.write_bytes((json.dumps(document, indent=2) + "\n").encode("utf-8"))
PY
  chmod 600 "$output_dir/callers.json"

  # Separate webhook CA and server certificate with explicit SANs for both
  # Service DNS forms. The CA private key stays in the temporary directory.
  cat >"$WORK_DIR/ca.cnf" <<EOF
[req]
distinguished_name = dn
x509_extensions = v3_ca
prompt = no
[dn]
CN = gpu-reconcile-webhook-ca
[v3_ca]
basicConstraints = critical,CA:TRUE
keyUsage = critical,keyCertSign,cRLSign
subjectKeyIdentifier = hash
EOF
  cat >"$WORK_DIR/server.cnf" <<EOF
[req]
distinguished_name = dn
req_extensions = v3_server
prompt = no
[dn]
CN = gpu-reconcile-webhook
[v3_server]
basicConstraints = critical,CA:FALSE
keyUsage = critical,digitalSignature,keyEncipherment
extendedKeyUsage = serverAuth
subjectAltName = @alt_names
[alt_names]
DNS.1 = ${webhook_host_short}
DNS.2 = ${webhook_host_full}
EOF
  openssl_run "generating the webhook CA" req -x509 -newkey rsa:2048 -nodes -sha256 -days 3650 \
    -config "$WORK_DIR/ca.cnf" -extensions v3_ca \
    -keyout "$WORK_DIR/ca.key" -out "$WORK_DIR/ca.crt"
  openssl_run "generating the webhook server key and CSR" req -new -newkey rsa:2048 -nodes -sha256 \
    -config "$WORK_DIR/server.cnf" \
    -keyout "$WORK_DIR/webhook.key" -out "$WORK_DIR/webhook.csr"
  openssl_run "signing the webhook server certificate" x509 -req \
    -in "$WORK_DIR/webhook.csr" -CA "$WORK_DIR/ca.crt" -CAkey "$WORK_DIR/ca.key" \
    -CAcreateserial -out "$WORK_DIR/webhook.crt" -days 825 -sha256 \
    -extfile "$WORK_DIR/server.cnf" -extensions v3_server
  openssl_run "verifying the webhook certificate chain" verify -CAfile "$WORK_DIR/ca.crt" "$WORK_DIR/webhook.crt"
  certificate_host_matches "$WORK_DIR/webhook.crt" "$webhook_host_short" ||
    die "generated webhook certificate does not cover $webhook_host_short"
  certificate_host_matches "$WORK_DIR/webhook.crt" "$webhook_host_full" ||
    die "generated webhook certificate does not cover $webhook_host_full"

  cp "$WORK_DIR/ca.crt" "$output_dir/ca.crt"
  cp "$WORK_DIR/webhook.crt" "$output_dir/webhook.crt"
  cp "$WORK_DIR/webhook.key" "$output_dir/webhook.key"
  chmod 600 "$output_dir/ca.crt" "$output_dir/webhook.crt" "$output_dir/webhook.key"

  local webhook_ca_bundle
  webhook_ca_bundle="$(base64_file "$output_dir/ca.crt")"

  SECRET_OUTPUT_DIR="$output_dir" \
  CREDENTIALS_SECRET="$credentials_secret" \
  WEBHOOK_TLS_SECRET="$webhook_tls_secret" \
  NAMESPACE="$namespace" \
    "$PYTHON" - <<'PY'
import base64
import os
import pathlib

out = pathlib.Path(os.environ["SECRET_OUTPUT_DIR"])
namespace = os.environ["NAMESPACE"]


def encoded(name):
    return base64.b64encode(out.joinpath(name).read_bytes()).decode()


credentials = f"""apiVersion: v1
kind: Secret
metadata:
  name: {os.environ["CREDENTIALS_SECRET"]}
  namespace: {namespace}
type: Opaque
data:
  callers.json: {encoded("callers.json")}
  owner-token: {encoded("owner-token")}
  observer-token: {encoded("observer-token")}
  reader-token: {encoded("reader-token")}
"""
webhook_tls = f"""apiVersion: v1
kind: Secret
metadata:
  name: {os.environ["WEBHOOK_TLS_SECRET"]}
  namespace: {namespace}
type: kubernetes.io/tls
data:
  tls.crt: {encoded("webhook.crt")}
  tls.key: {encoded("webhook.key")}
"""
out.joinpath("credentials-secret.yaml").write_bytes(credentials.encode("utf-8"))
out.joinpath("webhook-tls-secret.yaml").write_bytes(webhook_tls.encode("utf-8"))
PY
  chmod 600 "$output_dir/credentials-secret.yaml" "$output_dir/webhook-tls-secret.yaml"

  local extender_value="${extender_digest:-REPLACE_ME_EXTENDER_DIGEST}"
  local lease_controller_value="${lease_controller_digest:-REPLACE_ME_LEASE_CONTROLLER_DIGEST}"
  local lease_gate_controller_value="${lease_gate_controller_digest:-REPLACE_ME_LEASE_GATE_CONTROLLER_DIGEST}"
  local collector_value="${collector_digest:-REPLACE_ME_COLLECTOR_DIGEST}"
  if [ -z "$extender_digest" ]; then
    echo "bootstrap: warning: --extender-digest not set; replace REPLACE_ME_EXTENDER_DIGEST in values-active-loop.yaml before helm upgrade" >&2
  fi
  if [ -z "$lease_controller_digest" ]; then
    echo "bootstrap: warning: --lease-controller-digest not set; replace REPLACE_ME_LEASE_CONTROLLER_DIGEST in values-active-loop.yaml before helm upgrade" >&2
  fi
  if [ -z "$lease_gate_controller_digest" ]; then
    echo "bootstrap: warning: --lease-gate-controller-digest not set; replace REPLACE_ME_LEASE_GATE_CONTROLLER_DIGEST in values-active-loop.yaml before helm upgrade" >&2
  fi
  if [ -z "$collector_digest" ]; then
    echo "bootstrap: warning: --collector-digest not set; replace REPLACE_ME_COLLECTOR_DIGEST in values-active-loop.yaml before helm upgrade" >&2
  fi
  local telemetry_host_value="" telemetry_claim_value=""
  if [ -n "$telemetry_pvc" ]; then
    telemetry_claim_value="$telemetry_pvc"
  else
    telemetry_host_value="$telemetry_host_path"
  fi
  local selector_key="${object_selector%%=*}"
  local selector_value="${object_selector#*=}"

  local multi_card_block="" observer_baselines_block=""
  if [ "$multi_card" = 1 ]; then
    multi_card_block=$'\n'"  multiCard:"$'\n'"    enabled: true"$'\n'"    deviceClass: \"${device_class}\""$'\n'"    driverName: \"${driver_name}\""$'\n'"    claimPrefix: \"${claim_prefix}\""
    if [ -n "$baseline_file" ]; then
      [ -f "$baseline_file" ] || die "--baseline-file not found: $baseline_file"
      if ! observer_baselines_block="$(BASELINE_FILE="$baseline_file" "$PYTHON" - <<'PY'
import json
import os
import pathlib

data = json.loads(pathlib.Path(os.environ["BASELINE_FILE"]).read_text(encoding="utf-8"))
if isinstance(data, dict) and set(data) == {"cards"} and isinstance(data["cards"], dict):
    data = data["cards"]
if not isinstance(data, dict) or not data:
    raise SystemExit("--baseline-file must be a non-empty JSON object mapping card IDs to baseline fields")
lines = ["", "    deviceReleaseBaselines:"]
for card in sorted(data):
    if not isinstance(card, str) or not card.strip() or card != card.strip():
        raise SystemExit("--baseline-file card IDs must be non-empty strings without surrounding whitespace")
    entry = data[card]
    if not isinstance(entry, dict):
        raise SystemExit(f"--baseline-file card {card!r} must map to an object")
    unknown = set(entry) - {"used_mib", "used_slices", "uuid", "pci_address"}
    if unknown:
        raise SystemExit(f"--baseline-file card {card!r} has unsupported fields: {', '.join(sorted(unknown))}")
    normalized = {}
    for field in ("used_mib", "used_slices"):
        value = entry.get(field, 0)
        if isinstance(value, bool) or not isinstance(value, int) or value < 0:
            raise SystemExit(f"--baseline-file {card}.{field} must be a non-negative integer")
        normalized[field] = value
    for field in ("uuid", "pci_address"):
        if field in entry:
            value = entry[field]
            if not isinstance(value, str):
                raise SystemExit(f"--baseline-file {card}.{field} must be a string")
            value = value.strip()
            if value:
                normalized[field] = value
    lines.append(f"      {json.dumps(card)}:")
    for field in ("used_mib", "used_slices", "uuid", "pci_address"):
        if field in normalized:
            value = normalized[field]
            if isinstance(value, str):
                lines.append(f"        {field}: {json.dumps(value)}")
            else:
                lines.append(f"        {field}: {value}")
print("\n".join(lines))
PY
)"; then
        die "invalid --baseline-file: $baseline_file"
      fi
    elif [ "${#baseline_cards[@]}" -gt 0 ]; then
      if ! observer_baselines_block="$(BASELINE_CARDS="$(printf '%s\n' "${baseline_cards[@]}")" BASELINE_USED_MIB="$baseline_used_mib" BASELINE_USED_SLICES="$baseline_used_slices" "$PYTHON" - <<'PY'
import json
import os

cards = sorted({line for line in os.environ["BASELINE_CARDS"].splitlines() if line})
if not cards:
    raise SystemExit("--baseline-card requires at least one card")
used_mib = int(os.environ["BASELINE_USED_MIB"])
used_slices = int(os.environ["BASELINE_USED_SLICES"])
lines = ["", "    deviceReleaseBaselines:"]
for card in cards:
    lines.append(f"      {json.dumps(card)}:")
    lines.append(f"        used_mib: {used_mib}")
    lines.append(f"        used_slices: {used_slices}")
print("\n".join(lines))
PY
)"; then
        die "invalid --baseline-card entries"
      fi
    else
      observer_baselines_block=$'\n'"    deviceReleaseBaselines: {}"
    fi
  fi

  cat >"$output_dir/values-active-loop.yaml" <<EOF
# Generated by deploy/active-loop/bootstrap.sh for release ${release} in
# namespace ${namespace}. Secrets are referenced by name and no bearer token or
# private key is stored in this file.
# Replace any placeholder image digest before running helm upgrade --install.
registry: ""
image:
  repository: ${image_repository}
  tag: ""
  digest: "${extender_value}"
  pullPolicy: IfNotPresent
leaseController:
  image:
    repository: ${image_repository}
    tag: ""
    digest: "${lease_controller_value}"
    pullPolicy: IfNotPresent
leaseGateController:
  image:
    repository: ${image_repository}
    tag: ""
    digest: "${lease_gate_controller_value}"
    pullPolicy: IfNotPresent
collector:
  image:
    repository: ${image_repository}
    tag: ""
    digest: "${collector_value}"
    pullPolicy: IfNotPresent
activeLoop:
  enabled: true
  namespace: "${namespace}"
  node: "${node}"
  card: "${card}"${multi_card_block}
  schedulerName: "${scheduler_name}"
  credentials:
    existingSecret: "${credentials_secret}"
    callersKey: callers.json
    ownerTokenKey: owner-token
    observerTokenKey: observer-token
    readerTokenKey: reader-token
    callersMountPath: /etc/gpu-reconcile/auth
  telemetry:
    hostPath: "${telemetry_host_value}"
    existingClaim: "${telemetry_claim_value}"
    mountPath: /var/lib/gpu-reconcile/telemetry
    snapshotFile: snapshot.json
    declaredSource: static-capacity
    maxAge: 30s
    declaredMaxAgeMillis: 30000
    evidenceMaxAge: 30s
  admission:
    marginMiB: 512
    formPolicy: strict
    requireSliceAccounting: false
    maxLiveLeasesPerCard: 1
    idleAfter: 5m
    retention: 24h
    interval: 30s
    operationTimeout: 5s
    persistence:
      existingClaim: "${journal_pvc}"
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
    marginMiB: 512
    maxAge: 30s
    declaredMaxAgeMillis: 30000
    formPolicy: strict
    requireSliceAccounting: false
  leaseGateController:
    unscheduledTimeout: 5m
    interval: 5s
    resync: 30s
    retryBase: 250ms
    retryMax: 2s
    webhook:
      port: 9443
      path: /mutate
      failurePolicy: Fail
      timeoutSeconds: 10
      caBundle: "${webhook_ca_bundle}"
      tls:
        existingSecret: "${webhook_tls_secret}"
        certKey: tls.crt
        keyKey: tls.key
        mountPath: /etc/webhook-tls
      namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: "${namespace}"
      objectSelector:
        matchLabels:
          "${selector_key}": "${selector_value}"
      enforceSchedulerName: true
  observer:
    deviceReleaseSnapshot: ""
    deviceReleaseSource: ""
    deviceReleaseMaxAge: 30s
    deviceReleaseBaselineUsedMiB: 0
    deviceReleaseBaselineUsedSlices: 0
    interval: 5s
    resync: 30s
    missingGrace: 5s${observer_baselines_block}
  collector:
    source: nvidia-smi
    interval: 5s
    form: timeslice
    sliceCount: 4
EOF
  chmod 600 "$output_dir/values-active-loop.yaml"

  if [ "$scheduler_enabled" = 1 ]; then
    mkdir -p "$output_dir/scheduler"
    chmod 700 "$output_dir/scheduler"
    render_template "$SCHEDULER_TEMPLATES/scheduler-config.yaml" "$output_dir/scheduler/scheduler-config.yaml" \
      "@@NAMESPACE@@=$namespace" "@@EXTENDER_SERVICE@@=$fullname"
    if [ "$scheduler_name" != "gpu-reconcile-scheduler" ]; then
      "$PYTHON" - "$output_dir/scheduler/scheduler-config.yaml" "$scheduler_name" <<'PY'
import pathlib
import sys

target = pathlib.Path(sys.argv[1])
scheduler_name = sys.argv[2]
text = target.read_text(encoding="utf-8")
old = "      - schedulerName: gpu-reconcile-scheduler\n"
new = f"      - schedulerName: {scheduler_name}\n"
if old not in text:
    raise SystemExit("bootstrap: default scheduler profile line not found in scheduler-config.yaml")
target.write_bytes(text.replace(old, new, 1).encode("utf-8"))
PY
    fi
    render_template "$SCHEDULER_TEMPLATES/scheduler-rbac.yaml" "$output_dir/scheduler/scheduler-rbac.yaml" \
      "@@NAMESPACE@@=$namespace" \
      "@@SCHEDULER_CLUSTER_ROLE@@=$scheduler_cluster_role" \
      "@@SCHEDULER_BUILTIN_BINDING@@=$scheduler_builtin_binding"
    render_template "$SCHEDULER_TEMPLATES/scheduler-deployment.yaml" "$output_dir/scheduler/scheduler-deployment.yaml" \
      "@@NAMESPACE@@=$namespace" "@@SCHEDULER_IMAGE@@=$scheduler_image"
    chmod 600 "$output_dir/scheduler/scheduler-config.yaml" "$output_dir/scheduler/scheduler-rbac.yaml" "$output_dir/scheduler/scheduler-deployment.yaml"
  fi

  echo "bootstrap: generated activeLoop deployment inputs in $output_dir (mode 0700, files mode 0600)"
  echo "  namespace: $namespace"
  echo "  release: $release (Helm fullname: $fullname)"
  echo "  credentials secret: $credentials_secret (from credentials-secret.yaml)"
  echo "  webhook TLS secret: $webhook_tls_secret (from webhook-tls-secret.yaml)"
  echo "  webhook DNS: $webhook_host_short, $webhook_host_full"
  echo "  values: $output_dir/values-active-loop.yaml"
  if [ "$multi_card" = 1 ]; then
    echo "  multi-card: enabled (deviceClass=$device_class driverName=$driver_name claimPrefix=$claim_prefix)"
    echo "  observer baselines: per-card map rendered when --baseline-card or --baseline-file is supplied"
  fi
  if [ "$scheduler_enabled" = 1 ]; then
    echo "  scheduler manifests: $output_dir/scheduler (deployment active-loop-scheduler)"
  else
    echo "  scheduler manifests: skipped (reuse an existing scheduler profile)"
  fi
  if [ -n "$telemetry_pvc" ]; then
    echo "  telemetry: PersistentVolumeClaim $telemetry_pvc"
  else
    echo "  telemetry: hostPath $telemetry_host_path (must be writable by UID/GID 65532)"
  fi
  echo "next steps:"
  echo "  1. fill any REPLACE_ME_* image digests in values-active-loop.yaml, or regenerate with --*-digest flags"
  echo "  2. kubectl create namespace $namespace (or reuse an existing namespace)"
  echo "  3. kubectl -n $namespace apply -f $output_dir/credentials-secret.yaml -f $output_dir/webhook-tls-secret.yaml"
  if [ "$scheduler_enabled" = 1 ]; then
    echo "  4. kubectl apply -f $output_dir/scheduler/"
  fi
  echo "  5. bash deploy/active-loop/preflight.sh --namespace $namespace --release $release --node $node --output-dir $output_dir"
  echo "  6. helm upgrade --install $release deploy/helm/gpu-reconcile-scheduler --namespace $namespace -f $output_dir/values-active-loop.yaml"
}

case "${1:-}" in
  generate)
    shift
    generate "$@"
    ;;
  preflight)
    shift
    exec bash "$SCRIPT_DIR/preflight.sh" "$@"
    ;;
  -h|--help|help|"")
    usage
    ;;
  *)
    die "unknown command: $1 (run bootstrap.sh --help)"
    ;;
esac
