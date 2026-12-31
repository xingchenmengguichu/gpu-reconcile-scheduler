#!/usr/bin/env bash
# Read-only first-install preflight for the activeLoop Helm profile.
# Calls kubectl only with read verbs (get), validates the generated credentials
# and webhook TLS material, and reports manual checks that require node access.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CHART_NAME="gpu-reconcile-scheduler"
KUBECTL="${KUBECTL:-kubectl}"

die() {
  echo "preflight: $*" >&2
  exit 1
}

warn() {
  echo "preflight: warning: $*" >&2
}

manual_check() {
  echo "preflight: manual check required: $*"
}

usage() {
  cat <<'EOF'
Usage:
  preflight.sh --release REL [options]

Options:
  --namespace NS                 namespace (default: values activeLoop.namespace)
  --release REL                  Helm release name (required to derive Service names)
  --node NODE                    node name (default: values activeLoop.node)
  --output-dir DIR               bootstrap output directory; reads callers.json,
                                 tokens, ca.crt, webhook.crt, and values-active-loop.yaml
  --values FILE                  values file (default: OUTPUT_DIR/values-active-loop.yaml)
  --callers-json FILE            local callers.json for comparison (default: OUTPUT_DIR/callers.json)
  --ca-file FILE                 expected CA certificate for the webhook TLS Secret
  --credentials-secret NAME      credentials Secret name (default from values or <fullname>-credentials)
  --webhook-tls-secret NAME      webhook TLS Secret name (default from values or <fullname>-webhook-tls)
  --scheduler-deployment NAME    scheduler Deployment to check (default: active-loop-scheduler)
  --skip-scheduler-check         reuse an existing scheduler; do not require a Deployment
  --telemetry-host-path PATH     shared telemetry hostPath (default from values)
  --telemetry-pvc CLAIM          shared telemetry PersistentVolumeClaim (default from values)
  --journal-pvc CLAIM            existing journal PersistentVolumeClaim (default from values)
  --multi-card                   check multi-card DRA prerequisites (default: values activeLoop.multiCard.enabled)
  --device-class CLASS           multi-card DeviceClass override (default from values or gpu-reconcile)
  --dra-driver-name DRIVER       multi-card DRA driver override (default from values or dra.gpu-reconcile.io)
  --help                         show this help

The command is read-only: it never applies, creates, patches, or deletes
resources. A hostPath is checked manually because kubectl cannot inspect node
filesystem permissions. Multi-card checks verify discovery of DRA CRDs, the
DeviceClass, ResourceSlices, observer baselines, and generated scheduler RBAC;
they do not validate real NVIDIA DRA, real GPU hardware, or claim-grade
behavior.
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
  die "python is required for JSON and certificate checks"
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

encode_certificate_digest() {
  openssl x509 -in "$1" -outform DER 2>/dev/null | openssl dgst -sha256 2>/dev/null | awk '{print $NF}'
}

namespace=""
release=""
node=""
output_dir=""
values_file=""
callers_json_file=""
ca_file=""
cli_credentials_secret=""
cli_webhook_tls_secret=""
scheduler_deployment="active-loop-scheduler"
skip_scheduler_check=0
cli_telemetry_host_path=""
cli_telemetry_pvc=""
cli_journal_pvc=""
multi_card_override=0
cli_device_class=""
cli_driver_name=""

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
    --output-dir)
      [ "$#" -ge 2 ] || die "missing value for --output-dir"
      output_dir="$2"; shift 2 ;;
    --output-dir=*) output_dir="${1#*=}"; shift ;;
    --values)
      [ "$#" -ge 2 ] || die "missing value for --values"
      values_file="$2"; shift 2 ;;
    --values=*) values_file="${1#*=}"; shift ;;
    --callers-json)
      [ "$#" -ge 2 ] || die "missing value for --callers-json"
      callers_json_file="$2"; shift 2 ;;
    --callers-json=*) callers_json_file="${1#*=}"; shift ;;
    --ca-file)
      [ "$#" -ge 2 ] || die "missing value for --ca-file"
      ca_file="$2"; shift 2 ;;
    --ca-file=*) ca_file="${1#*=}"; shift ;;
    --credentials-secret)
      [ "$#" -ge 2 ] || die "missing value for --credentials-secret"
      cli_credentials_secret="$2"; shift 2 ;;
    --credentials-secret=*) cli_credentials_secret="${1#*=}"; shift ;;
    --webhook-tls-secret)
      [ "$#" -ge 2 ] || die "missing value for --webhook-tls-secret"
      cli_webhook_tls_secret="$2"; shift 2 ;;
    --webhook-tls-secret=*) cli_webhook_tls_secret="${1#*=}"; shift ;;
    --scheduler-deployment)
      [ "$#" -ge 2 ] || die "missing value for --scheduler-deployment"
      scheduler_deployment="$2"; shift 2 ;;
    --scheduler-deployment=*) scheduler_deployment="${1#*=}"; shift ;;
    --skip-scheduler-check) skip_scheduler_check=1; shift ;;
    --telemetry-host-path)
      [ "$#" -ge 2 ] || die "missing value for --telemetry-host-path"
      cli_telemetry_host_path="$2"; shift 2 ;;
    --telemetry-host-path=*) cli_telemetry_host_path="${1#*=}"; shift ;;
    --telemetry-pvc)
      [ "$#" -ge 2 ] || die "missing value for --telemetry-pvc"
      cli_telemetry_pvc="$2"; shift 2 ;;
    --telemetry-pvc=*) cli_telemetry_pvc="${1#*=}"; shift ;;
    --journal-pvc)
      [ "$#" -ge 2 ] || die "missing value for --journal-pvc"
      cli_journal_pvc="$2"; shift 2 ;;
    --journal-pvc=*) cli_journal_pvc="${1#*=}"; shift ;;
    --multi-card) multi_card_override=1; shift ;;
    --device-class)
      [ "$#" -ge 2 ] || die "missing value for --device-class"
      cli_device_class="$2"; shift 2 ;;
    --device-class=*) cli_device_class="${1#*=}"; shift ;;
    --dra-driver-name)
      [ "$#" -ge 2 ] || die "missing value for --dra-driver-name"
      cli_driver_name="$2"; shift 2 ;;
    --dra-driver-name=*) cli_driver_name="${1#*=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1 (run preflight.sh --help)" ;;
  esac
done

[ -n "$release" ] || die "--release is required"
[[ "$release" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || die "invalid release name: $release"
[ "${#release}" -le 53 ] || die "release name must be at most 53 characters: $release"
command -v "$KUBECTL" >/dev/null 2>&1 || die "kubectl command not found (KUBECTL=$KUBECTL)"
command -v openssl >/dev/null 2>&1 || die "openssl is required"
PYTHON="$(pick_python)"

if [ -n "$output_dir" ]; then
  [ -d "$output_dir" ] || die "--output-dir does not exist: $output_dir; run bootstrap.sh generate first"
  [ -n "$values_file" ] || values_file="$output_dir/values-active-loop.yaml"
  [ -n "$callers_json_file" ] || callers_json_file="$output_dir/callers.json"
  [ -n "$ca_file" ] || if [ -f "$output_dir/ca.crt" ]; then ca_file="$output_dir/ca.crt"; fi
fi
if [ -n "$values_file" ] && [ ! -f "$values_file" ]; then
  die "values file not found: $values_file"
fi

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "$WORK_DIR"' EXIT
umask 077

values_credentials_secret=""
values_webhook_tls_secret=""
values_ca_bundle=""
values_host_path=""
values_telemetry_pvc=""
values_journal_pvc=""
values_multi_card_enabled="false"
values_device_class=""
values_driver_name=""
values_claim_prefix=""
values_scheduler_name=""

if [ -n "$values_file" ]; then
  "$PYTHON" - "$values_file" "$WORK_DIR/values.tsv" <<'PY'
import pathlib
import sys

source = pathlib.Path(sys.argv[1])
target = pathlib.Path(sys.argv[2])
stack = []
rows = []
for raw in source.read_text(encoding="utf-8").splitlines():
    line = raw.rstrip("\r\n")
    stripped = line.strip()
    if not stripped or stripped.startswith("#"):
        continue
    indent = len(line) - len(line.lstrip(" "))
    if ":" not in stripped:
        continue
    key, _, rest = stripped.partition(":")
    key = key.strip().strip('"').strip("'")
    rest = rest.strip()
    while stack and stack[-1][0] >= indent:
        stack.pop()
    path = ".".join([item[1] for item in stack] + [key])
    if rest == "" or rest in ("|", ">"):
        stack.append((indent, key))
        continue
    if rest.startswith('"') and rest.endswith('"'):
        value = rest[1:-1]
    elif rest.startswith("'") and rest.endswith("'"):
        value = rest[1:-1]
    else:
        value = rest
    rows.append((path, value))
target.write_bytes("".join(f"{key}\t{value}\n" for key, value in rows).encode("utf-8"))
PY
  while IFS=$'\t' read -r key value; do
    value="${value%$'\r'}"
    [ -n "$key" ] || continue
    case "$key" in
      activeLoop.namespace) [ -n "$namespace" ] || namespace="$value" ;;
      activeLoop.node) [ -n "$node" ] || node="$value" ;;
      activeLoop.credentials.existingSecret) values_credentials_secret="$value" ;;
      activeLoop.leaseGateController.webhook.tls.existingSecret) values_webhook_tls_secret="$value" ;;
      activeLoop.leaseGateController.webhook.caBundle) values_ca_bundle="$value" ;;
      activeLoop.telemetry.hostPath) values_host_path="$value" ;;
      activeLoop.telemetry.existingClaim) values_telemetry_pvc="$value" ;;
      activeLoop.admission.persistence.existingClaim) values_journal_pvc="$value" ;;
      activeLoop.multiCard.enabled) values_multi_card_enabled="$value" ;;
      activeLoop.multiCard.deviceClass) values_device_class="$value" ;;
      activeLoop.multiCard.driverName) values_driver_name="$value" ;;
      activeLoop.multiCard.claimPrefix) values_claim_prefix="$value" ;;
      activeLoop.schedulerName) values_scheduler_name="$value" ;;
    esac
  done <"$WORK_DIR/values.tsv"
fi

multi_card=0
case "$values_multi_card_enabled" in
  true|True|TRUE) multi_card=1 ;;
  false|False|FALSE|"") ;;
  *) die "activeLoop.multiCard.enabled must be true or false in values" ;;
esac
if [ "$multi_card_override" = 1 ]; then
  multi_card=1
fi
device_class="${cli_device_class:-${values_device_class:-gpu-reconcile}}"
driver_name="${cli_driver_name:-${values_driver_name:-dra.gpu-reconcile.io}}"
claim_prefix="${values_claim_prefix:-gpu-reconcile}"

[ -n "$namespace" ] || die "--namespace is required when no values file provides activeLoop.namespace"
[ -n "$node" ] || die "--node is required when no values file provides activeLoop.node"
[[ "$namespace" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || die "invalid namespace: $namespace"
[[ "$node" =~ ^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$ ]] || die "invalid node: $node"

if [ -n "$output_dir" ] && [ -z "$callers_json_file" ]; then
  callers_json_file="$output_dir/callers.json"
fi
if [ -n "$output_dir" ] && [ ! -f "$callers_json_file" ]; then
  die "local callers.json not found in $output_dir; run bootstrap.sh generate first"
fi

fullname="$release"
if [[ "$release" != *"$CHART_NAME"* ]]; then
  fullname="${release}-${CHART_NAME}"
fi
fullname="${fullname:0:63}"
while [[ "$fullname" == *- ]]; do
  fullname="${fullname%-}"
done
[ -n "$fullname" ] || die "could not derive a Helm fullname from release $release"

credentials_secret="${cli_credentials_secret:-${values_credentials_secret:-${fullname}-credentials}}"
webhook_tls_secret="${cli_webhook_tls_secret:-${values_webhook_tls_secret:-${fullname}-webhook-tls}}"
webhook_service="${fullname}-lease-gate-controller"
webhook_host_short="${webhook_service}.${namespace}.svc"
webhook_host_full="${webhook_service}.${namespace}.svc.cluster.local"

echo "preflight: checking namespace $namespace (read-only)"
if ! "$KUBECTL" get namespace "$namespace" -o json >"$WORK_DIR/namespace.json" 2>"$WORK_DIR/kubectl.err"; then
  die "namespace $namespace not found; create it with: kubectl create namespace $namespace"
fi
"$PYTHON" - "$WORK_DIR/namespace.json" "$namespace" <<'PY' || die "namespace $namespace returned an invalid object"
import json, pathlib, sys
payload = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
name = (payload.get("metadata") or {}).get("name", "")
if name != sys.argv[2]:
    raise SystemExit(1)
PY
echo "preflight: namespace $namespace exists"

echo "preflight: checking node $node"
if ! "$KUBECTL" get node "$node" -o json >"$WORK_DIR/node.json" 2>"$WORK_DIR/kubectl.err"; then
  die "node $node not found; verify --node matches an existing cluster node"
fi
"$PYTHON" - "$WORK_DIR/node.json" "$node" <<'PY' || die "node $node returned an invalid object"
import json, pathlib, sys
payload = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
name = (payload.get("metadata") or {}).get("name", "")
if name != sys.argv[2]:
    raise SystemExit(1)
PY
echo "preflight: node $node exists"

echo "preflight: checking credentials Secret $credentials_secret"
if ! "$KUBECTL" -n "$namespace" get secret "$credentials_secret" -o json >"$WORK_DIR/credentials.json" 2>"$WORK_DIR/kubectl.err"; then
  die "credentials Secret $credentials_secret not found in namespace $namespace; apply credentials-secret.yaml with kubectl -n $namespace apply -f"
fi
SECRET_JSON="$WORK_DIR/credentials.json" \
LOCAL_DIR="$output_dir" \
CALLERS_JSON_FILE="$callers_json_file" \
    "$PYTHON" - <<'PY' || exit 1
import base64
import json
import os
import pathlib
import sys

secret = json.loads(pathlib.Path(os.environ["SECRET_JSON"]).read_text(encoding="utf-8"))
data = secret.get("data") or {}
required = ("callers.json", "owner-token", "observer-token", "reader-token")
missing = [key for key in required if key not in data]
if missing:
    raise SystemExit(f"preflight: credentials Secret is missing data keys: {', '.join(missing)}")


def decode(key):
    try:
        return base64.b64decode(data[key]).decode("utf-8")
    except Exception as error:
        raise SystemExit(f"preflight: credentials Secret key {key} is not valid base64 text: {error}")


try:
    callers_text = decode("callers.json")
    callers_document = json.loads(callers_text)
except json.JSONDecodeError as error:
    raise SystemExit(f"preflight: credentials Secret callers.json is not valid JSON: {error}")

callers = callers_document.get("callers")
if not isinstance(callers, list) or not callers:
    raise SystemExit("preflight: credentials Secret callers.json has no callers list")

owner_token = decode("owner-token").strip()
observer_token = decode("observer-token").strip()
reader_token = decode("reader-token").strip()
if not owner_token or not observer_token or not reader_token:
    raise SystemExit("preflight: credentials Secret has an empty owner, observer, or reader token")
if len({owner_token, observer_token, reader_token}) != 3:
    raise SystemExit("preflight: credentials Secret owner, observer, and reader tokens must be distinct")

tokens = []
for caller in callers:
    if not isinstance(caller, dict) or not caller.get("name") or not caller.get("token"):
        raise SystemExit("preflight: callers.json contains a caller without name or token")
    tokens.append(caller.get("token"))
if len(set(tokens)) != len(tokens):
    raise SystemExit("preflight: callers.json contains duplicate caller tokens")

if not any(c.get("token") == owner_token and not c.get("evidence_observer") and not c.get("read_only") for c in callers):
    raise SystemExit("preflight: owner-token does not belong to a non-observer creator caller in callers.json")
if not any(c.get("token") == observer_token and c.get("evidence_observer") is True for c in callers):
    raise SystemExit("preflight: observer-token does not belong to an evidence_observer caller in callers.json")
if not any(c.get("token") == reader_token and c.get("read_only") is True for c in callers):
    raise SystemExit("preflight: reader-token does not belong to a read_only caller in callers.json")

local_callers = os.environ.get("CALLERS_JSON_FILE", "")
if local_callers:
    local_path = pathlib.Path(local_callers)
    if not local_path.is_file():
        raise SystemExit(f"preflight: local callers.json not found: {local_callers}")
    try:
        local_document = json.loads(local_path.read_text(encoding="utf-8"))
    except json.JSONDecodeError as error:
        raise SystemExit(f"preflight: local callers.json is not valid JSON: {error}")
    if local_document != callers_document:
        raise SystemExit("preflight: credentials Secret callers.json differs from local callers.json")
    local_dir = os.environ.get("LOCAL_DIR", "")
    if local_dir:
        for key, expected in (("owner-token", owner_token), ("observer-token", observer_token), ("reader-token", reader_token)):
            token_path = pathlib.Path(local_dir) / key
            if not token_path.is_file():
                raise SystemExit(f"preflight: local token file is missing: {token_path}")
            local_value = token_path.read_text(encoding="utf-8").strip()
            if local_value != expected:
                raise SystemExit(f"preflight: credentials Secret {key} differs from local {token_path.name}")
PY
echo "preflight: credentials Secret keys and caller roles are consistent"

echo "preflight: checking webhook TLS Secret $webhook_tls_secret"
if ! "$KUBECTL" -n "$namespace" get secret "$webhook_tls_secret" -o json >"$WORK_DIR/webhook-tls.json" 2>"$WORK_DIR/kubectl.err"; then
  die "webhook TLS Secret $webhook_tls_secret not found in namespace $namespace; apply webhook-tls-secret.yaml with kubectl -n $namespace apply -f"
fi
WEBHOOK_JSON="$WORK_DIR/webhook-tls.json" CERT_OUT="$WORK_DIR/webhook.crt" KEY_OUT="$WORK_DIR/webhook.key" \
  "$PYTHON" - <<'PY' || exit 1
import base64
import json
import os
import pathlib

secret = json.loads(pathlib.Path(os.environ["WEBHOOK_JSON"]).read_text(encoding="utf-8"))
data = secret.get("data") or {}
for key, target in (("tls.crt", os.environ["CERT_OUT"]), ("tls.key", os.environ["KEY_OUT"])):
    if key not in data or not data[key]:
        raise SystemExit(f"preflight: webhook TLS Secret is missing data key {key}")
    try:
        decoded = base64.b64decode(data[key])
    except Exception as error:
        raise SystemExit(f"preflight: webhook TLS Secret key {key} is not valid base64: {error}")
    if b"-----BEGIN " not in decoded:
        raise SystemExit(f"preflight: webhook TLS Secret key {key} is not PEM data")
    pathlib.Path(target).write_bytes(decoded)
PY
chmod 600 "$WORK_DIR/webhook.crt" "$WORK_DIR/webhook.key"

openssl x509 -in "$WORK_DIR/webhook.crt" -noout >/dev/null 2>"$WORK_DIR/openssl.err" ||
  die "webhook TLS Secret tls.crt is not a valid certificate"
openssl pkey -in "$WORK_DIR/webhook.key" -noout >/dev/null 2>"$WORK_DIR/openssl.err" ||
  die "webhook TLS Secret tls.key is not a valid private key"
openssl x509 -in "$WORK_DIR/webhook.crt" -noout -checkend 0 >/dev/null 2>&1 ||
  die "webhook TLS Secret certificate is expired; regenerate the certificate and update caBundle"

webhook_cert_digest="$(openssl x509 -in "$WORK_DIR/webhook.crt" -noout -pubkey 2>/dev/null | openssl dgst -sha256 2>/dev/null || true)"
webhook_key_digest="$(openssl pkey -in "$WORK_DIR/webhook.key" -pubout 2>/dev/null | openssl dgst -sha256 2>/dev/null || true)"
[ -n "$webhook_cert_digest" ] && [ "$webhook_cert_digest" = "$webhook_key_digest" ] ||
  die "webhook TLS Secret tls.key does not match tls.crt"

certificate_host_matches "$WORK_DIR/webhook.crt" "$webhook_host_short" ||
  die "webhook certificate does not cover $webhook_host_short; issue a certificate with SANs for $webhook_host_short and $webhook_host_full"
certificate_host_matches "$WORK_DIR/webhook.crt" "$webhook_host_full" ||
  die "webhook certificate does not cover $webhook_host_full; issue a certificate with SANs for $webhook_host_short and $webhook_host_full"
echo "preflight: webhook certificate covers $webhook_host_short and $webhook_host_full and matches tls.key"

expected_ca="$WORK_DIR/expected-ca.crt"
if [ -n "$ca_file" ]; then
  [ -f "$ca_file" ] || die "CA file not found: $ca_file"
  cp "$ca_file" "$expected_ca"
elif [ -n "$values_ca_bundle" ]; then
  CA_BUNDLE="$values_ca_bundle" CA_OUT="$expected_ca" "$PYTHON" - <<'PY' || die "values caBundle is not valid base64"
import base64
import os
import pathlib
try:
    decoded = base64.b64decode(os.environ["CA_BUNDLE"], validate=True)
except Exception as error:
    raise SystemExit(f"preflight: invalid base64 caBundle: {error}")
pathlib.Path(os.environ["CA_OUT"]).write_bytes(decoded)
PY
fi

if [ -n "$ca_file" ] && [ -n "$values_ca_bundle" ]; then
  VALUES_CA_BUNDLE="$values_ca_bundle" VALUES_CA_OUT="$WORK_DIR/values-ca.crt" "$PYTHON" - <<'PY' || die "values caBundle is not valid base64"
import base64
import os
import pathlib
pathlib.Path(os.environ["VALUES_CA_OUT"]).write_bytes(base64.b64decode(os.environ["VALUES_CA_BUNDLE"]))
PY
  ca_digest="$(encode_certificate_digest "$ca_file")"
  values_ca_digest="$(encode_certificate_digest "$WORK_DIR/values-ca.crt")"
  [ -n "$ca_digest" ] && [ "$ca_digest" = "$values_ca_digest" ] ||
    die "values caBundle does not match $ca_file; update values-active-loop.yaml with base64 of the CA certificate"
fi

if [ -f "$expected_ca" ]; then
  openssl verify -CAfile "$expected_ca" "$WORK_DIR/webhook.crt" >/dev/null 2>"$WORK_DIR/openssl.err" ||
    die "webhook TLS Secret certificate is not signed by the expected CA (caBundle or ca.crt)"
  echo "preflight: webhook certificate is signed by the expected CA"
else
  warn "no CA source (--output-dir ca.crt, --ca-file, or values caBundle); skipped CA signature check"
fi

if [ "$skip_scheduler_check" = 1 ]; then
  echo "preflight: scheduler Deployment check skipped (--skip-scheduler-check)"
else
  echo "preflight: checking scheduler Deployment $scheduler_deployment"
  if ! "$KUBECTL" -n "$namespace" get deployment "$scheduler_deployment" -o json >"$WORK_DIR/scheduler.json" 2>"$WORK_DIR/kubectl.err"; then
    die "scheduler Deployment $scheduler_deployment not found in namespace $namespace; apply the scheduler manifests or pass --scheduler-deployment NAME, or --skip-scheduler-check when reusing an existing scheduler"
  fi
  NAMESPACE="$namespace" "$PYTHON" - "$WORK_DIR/scheduler.json" "$scheduler_deployment" <<'PY' || exit 1
import json
import os
import pathlib
import sys

deployment = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
name = (deployment.get("metadata") or {}).get("name", "")
if name != sys.argv[2]:
    raise SystemExit(f"preflight: Deployment {sys.argv[2]} returned an invalid object")
spec = deployment.get("spec") or {}
status = deployment.get("status") or {}
replicas = spec.get("replicas", 1)
if replicas is None:
    replicas = 1
available = status.get("availableReplicas", 0) or 0
conditions = status.get("conditions") or []
condition_available = any(
    item.get("type") == "Available" and item.get("status") == "True" for item in conditions
)
if replicas < 1 or (available < 1 and not condition_available):
    raise SystemExit(
        f"preflight: scheduler Deployment {sys.argv[2]} is not available "
        f"(availableReplicas={available}); wait with kubectl -n {os.environ.get('NAMESPACE', '')} rollout status deployment/{sys.argv[2]}"
    )
PY
  echo "preflight: scheduler Deployment $scheduler_deployment is available"
fi

telemetry_host_path=""
telemetry_pvc=""
if [ -n "$cli_telemetry_host_path" ]; then
  telemetry_host_path="$cli_telemetry_host_path"
elif [ -n "$cli_telemetry_pvc" ]; then
  telemetry_pvc="$cli_telemetry_pvc"
else
  telemetry_host_path="$values_host_path"
  telemetry_pvc="$values_telemetry_pvc"
fi
journal_pvc="${cli_journal_pvc:-$values_journal_pvc}"

check_pvc_bound() {
  local claim="$1" description="$2"
  if ! "$KUBECTL" -n "$namespace" get pvc "$claim" -o json >"$WORK_DIR/pvc.json" 2>"$WORK_DIR/kubectl.err"; then
    die "$description PersistentVolumeClaim $claim not found in namespace $namespace; create it or set an existing claim"
  fi
  "$PYTHON" - "$WORK_DIR/pvc.json" "$claim" <<'PY' || die "$description PersistentVolumeClaim $claim is not Bound"
import json
import pathlib
import sys

claim = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
name = (claim.get("metadata") or {}).get("name", "")
phase = (claim.get("status") or {}).get("phase", "")
if name != sys.argv[2] or phase != "Bound":
    raise SystemExit(1)
PY
  echo "preflight: $description PersistentVolumeClaim $claim is Bound"
}

if [ -n "$telemetry_pvc" ]; then
  check_pvc_bound "$telemetry_pvc" "telemetry"
elif [ -n "$telemetry_host_path" ]; then
  manual_check "ensure hostPath $telemetry_host_path on node $node exists and is writable by UID/GID 65532 (the collector runs as 65532); kubectl cannot verify node filesystem permissions"
else
  manual_check "no telemetry hostPath or existingClaim is set; set --telemetry-host-path or --telemetry-pvc (and activeLoop.telemetry.hostPath or existingClaim in values) explicitly"
fi

if [ -n "$journal_pvc" ]; then
  check_pvc_bound "$journal_pvc" "journal"
else
  echo "preflight: journal PersistentVolumeClaim is chart-managed as ${fullname}-admission; pass --journal-pvc when reusing a retained claim"
fi

if [ "$multi_card" = 1 ]; then
  if [ -z "$values_file" ]; then
    die "multi-card preflight requires --values or --output-dir values-active-loop.yaml so observer baselines can be checked"
  fi
  if ! baselines_output="$("$PYTHON" - "$WORK_DIR/values.tsv" 2>&1 <<'PY'
import sys

rows = {}
with open(sys.argv[1], encoding="utf-8") as handle:
    for line in handle:
        line = line.rstrip("\n")
        if "\t" not in line:
            continue
        key, value = line.split("\t", 1)
        rows[key.rstrip("\r")] = value.rstrip("\r")
prefix = "activeLoop.observer.deviceReleaseBaselines."
cards = {}
errors = []
for key, value in rows.items():
    if key == "activeLoop.observer.deviceReleaseBaselines":
        if value.strip() not in ("", "{}"):
            errors.append("activeLoop.observer.deviceReleaseBaselines must be a map of card ID to baseline fields")
        continue
    if not key.startswith(prefix):
        continue
    remainder = key[len(prefix):]
    if "." not in remainder:
        errors.append(f"unexpected baseline path {key}")
        continue
    card, field = remainder.rsplit(".", 1)
    if not card or card != card.strip():
        errors.append(f"invalid baseline card ID in {key}")
        continue
    if field not in ("used_mib", "used_slices", "uuid", "pci_address"):
        errors.append(f"unsupported baseline field {field} for card {card}")
        continue
    if field in ("used_mib", "used_slices"):
        if not value.strip().isdigit():
            errors.append(f"{key} must be a non-negative integer")
            continue
        cards.setdefault(card, {})[field] = int(value)
    else:
        cards.setdefault(card, {})[field] = value
if errors:
    raise SystemExit("; ".join(errors))
if not cards:
    raise SystemExit("activeLoop.observer.deviceReleaseBaselines is empty; set per-card baselines for multi-card mode (for example bootstrap --baseline-card or --baseline-file)")
print(f"preflight: observer baselines cover {len(cards)} card(s): {', '.join(sorted(cards))}")
PY
  )"; then
    die "multi-card observer baselines check failed: $baselines_output"
  fi
  echo "$baselines_output"

  for required_crd in resourceclaims.resource.k8s.io resourceslices.resource.k8s.io deviceclasses.resource.k8s.io; do
    echo "preflight: checking DRA CRD $required_crd"
    if ! "$KUBECTL" get crd "$required_crd" -o json >"$WORK_DIR/crd-$required_crd.json" 2>"$WORK_DIR/kubectl.err"; then
      die "multi-card DRA requires CRD $required_crd; install Kubernetes 1.35 DRA CRDs and an external DRA driver (the chart does not install or bundle a DRA driver)"
    fi
  done
  echo "preflight: DRA CRDs are present"

  echo "preflight: checking DRA DeviceClass $device_class"
  if ! "$KUBECTL" get deviceclass "$device_class" -o json >"$WORK_DIR/deviceclass.json" 2>"$WORK_DIR/kubectl.err"; then
    die "DeviceClass $device_class not found; install the external DRA driver and create the DeviceClass (real NVIDIA DRA is owner-gated and external to this chart)"
  fi
  echo "preflight: DeviceClass $device_class exists"

  echo "preflight: checking DRA driver $driver_name on node $node"
  if ! "$KUBECTL" get resourceslices -o json >"$WORK_DIR/resourceslices.json" 2>"$WORK_DIR/kubectl.err"; then
    die "cannot list ResourceSlices; verify DRA CRDs and kubeconfig read access (external DRA driver is required)"
  fi
  if ! DRIVER_NAME="$driver_name" NODE_NAME="$node" "$PYTHON" - "$WORK_DIR/resourceslices.json" <<'PY'
import json
import os
import pathlib
import sys

payload = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
items = payload.get("items") if isinstance(payload, dict) else None
if not isinstance(items, list):
    raise SystemExit("preflight: ResourceSlices list returned an invalid object")
driver = os.environ["DRIVER_NAME"]
node = os.environ["NODE_NAME"]
matching = [
    item
    for item in items
    if isinstance(item, dict) and (item.get("spec") or {}).get("driver") == driver
]
if not matching:
    raise SystemExit(
        f"preflight: no ResourceSlice advertises DRA driver {driver}; "
        "install the external DRA driver that publishes ResourceSlices for Kubernetes 1.35"
    )
node_matching = [
    item for item in matching if (item.get("spec") or {}).get("nodeName") == node
]
if not node_matching:
    raise SystemExit(
        f"preflight: no ResourceSlice for node {node} advertises DRA driver {driver}; "
        "check the external DRA driver on the node"
    )
devices = sum(
    len((item.get("spec") or {}).get("devices") or []) for item in node_matching
)
print(
    f"preflight: DRA driver {driver} publishes {len(node_matching)} ResourceSlice(s) "
    f"with {devices} device(s) for node {node}"
)
print(
    "preflight: manual check required: node "
    f"{node} must have multiple physical cards and a matching DeviceClass; "
    "preflight verifies only discovery and does not validate real NVIDIA DRA, "
    "real GPU hardware, or claim-grade behavior"
)
if devices < 2:
    print(
        f"preflight: warning: node {node} ResourceSlices advertise {devices} device(s); "
        "multi-card mode expects more than one card"
    )
PY
  then
    exit 1
  fi

  if [ -n "$output_dir" ] && [ -f "$output_dir/scheduler/scheduler-rbac.yaml" ]; then
    if ! grep -Fq 'resourceclaims/status' "$output_dir/scheduler/scheduler-rbac.yaml" || ! grep -Fq 'verbs: ["update", "patch"]' "$output_dir/scheduler/scheduler-rbac.yaml"; then
      die "generated scheduler RBAC $output_dir/scheduler/scheduler-rbac.yaml lacks resourceclaims/status update/patch; regenerate with deploy/active-loop/bootstrap.sh generate"
    fi
    if [ -n "$values_scheduler_name" ] && [ -f "$output_dir/scheduler/scheduler-config.yaml" ]; then
      if ! grep -Fq "schedulerName: $values_scheduler_name" "$output_dir/scheduler/scheduler-config.yaml"; then
        die "generated scheduler profile does not define schedulerName: $values_scheduler_name"
      fi
    fi
    echo "preflight: generated scheduler RBAC includes resourceclaims/status update/patch"
  else
    manual_check "existing scheduler profile/RBAC: confirm schedulerName ${values_scheduler_name:-gpu-reconcile-scheduler} is served by a Kubernetes 1.35 scheduler with the DynamicResources plugin and resource.k8s.io resourceclaims/status update+patch RBAC; preflight cannot verify an external scheduler configuration"
  fi
  if [ -z "$claim_prefix" ]; then
    die "activeLoop.multiCard.claimPrefix must not be empty"
  fi
  echo "preflight: multi-card checks passed (discovery only; real NVIDIA DRA and multi-card hardware are not validated)"
fi

echo "preflight: all read-only checks passed for namespace $namespace release $release"
