#!/usr/bin/env bash
# Active single-node closed loop on kind (ADR 0027, ADR 0028, ADR 0029).
#
# The closed-loop components are installed with Helm from the packaged chart in
# deploy/helm/gpu-reconcile-scheduler using the activeLoop profile values in
# test/e2e/active-loop/values/active-loop.yaml. The chart renders the active
# admission service with a persistent journal, the strict lease-aware extender,
# the lease-gate controller with its mutating admission webhook, the observer, and the
# collector. The kind test supplies only no-GPU fixtures: a second kube-scheduler
# deployment and a synthetic telemetry fixture feed that writes into the shared
# telemetry volume with the collector image's telemetry command.
#
# Assertions:
#   - Helm installation wires the packaged active-loop chart with named owner,
#     observer, and reader Secrets, webhook TLS and MutatingWebhookConfiguration,
#     a strict extender, a positive unscheduled timeout, and a persistent
#     admission journal.
#   - A gated GPU Pod binds and activates only after the gate controller
#     reserves, binds, and activates a lease; the webhook injects the gate and
#     schedulerName, and rejects a GPU Pod that explicitly requests another
#     scheduler.
#   - Admission restarts preserve bound-pending, active, and terminal leases and
#     their capacity accounting; a gated Pod whose bound lease never schedules is
#     deleted after the unscheduled timeout and released only with fresh
#     evidence before capacity is reused.
#   - Evidence rejections, terminal evidence gating, capacity reuse, idempotent
#     complete retries, gate/observer restarts, admission outage fail-closed
#     behavior, Succeeded Pod completion, observer hydration, direct Pod-gone
#     confirmation with UID comparison, synthetic crash-after-reserve recovery,
#     synthetic bind-time bound-pending timeout, persistent journal retention,
#     the collector/fixture telemetry source, and a finalizer-stuck terminating
#     Pod that keeps its lease occupied until it is confirmed gone are checked.
#   - The gate controller runtime probes answer on its metrics listener:
#     /readyz returns HTTP 200, /metrics reports lease_gate_controller_ready 1,
#     and webhook traffic records lease_gate_controller_webhook_requests_total.
#
# Requirements: docker, kind, kubectl, helm, curl, python3, base64, openssl.
# Images are built locally or, when SKIP_IMAGE_BUILD=1, loaded from references
# produced by hack/build-images.sh. Nothing is pushed.
#
# Environment:
#   CLUSTER_NAME                 kind cluster name (default gpu-reconcile-active-loop-<pid>)
#   NAMESPACE                    test namespace (default gpu-reconcile-active-loop)
#   RELEASE_NAME                 Helm release name (default gpu-reconcile-scheduler)
#   CHART_DIR                    packaged chart directory (default deploy/helm/gpu-reconcile-scheduler)
#   VALUES_TEMPLATE              activeLoop values template (default test/e2e/active-loop/values/active-loop.yaml)
#   EXPECTED_SCENARIOS           strict scenario contract JSON (default test/e2e/active-loop/expected-scenarios.json)
#   EXTENDER_IMAGE               extender/admission image tag
#   LEASE_CONTROLLER_IMAGE       lease-controller/observer image tag
#   LEASE_GATE_CONTROLLER_IMAGE  gate-controller/webhook image tag
#   COLLECTOR_IMAGE              collector/fixture-feed image tag
#   IMAGE_DIGESTS_FILE           build-images digest table (default dist/image-digests.tsv)
#   SCHEDULER_IMAGE              kube-scheduler image (default pinned v1.35.8 digest)
#   NODE_IMAGE                   kind node image (default pinned v1.35.8 digest)
#   WORKLOAD_IMAGE               pause workload image (default pinned pause:3.9 digest)
#   CARD_ID                      configured card ID (default <node>/card-0)
#   TELEMETRY_HOST_PATH          shared telemetry hostPath on the kind node
#   JOURNAL_HOST_PATH            admission journal hostPath on the kind node
#   SCENARIO_MANIFEST            scenario JSON manifest path
#   SKIP_IMAGE_BUILD             set to 1 to load prebuilt images instead of building
#   SKIP_CLUSTER_CREATE          set to 1 when the cluster already exists
#   KEEP_CLUSTER                 set to 1 to keep the cluster after the run
#   KEEP_RESOURCES               set to 1 to keep the namespace and chart release
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
# shellcheck source=test/e2e/active-loop/lifecycle.sh
source "$root/test/e2e/active-loop/lifecycle.sh"
VERSION="${VERSION:-$(tr -d '[:space:]' < "$root/VERSION")}"
REGISTRY="${REGISTRY:-ghcr.io}"
REPOSITORY="${REPOSITORY:-xingchenmengguichu/gpu-reconcile-scheduler}"
IMAGE_PREFIX="${REGISTRY}/${REPOSITORY}"
CLUSTER_NAME="${CLUSTER_NAME:-gpu-reconcile-active-loop-$$}"
NAMESPACE="${NAMESPACE:-gpu-reconcile-active-loop}"
RELEASE_NAME="${RELEASE_NAME:-gpu-reconcile-scheduler}"
CHART_DIR="${CHART_DIR:-deploy/helm/gpu-reconcile-scheduler}"
VALUES_TEMPLATE="${VALUES_TEMPLATE:-test/e2e/active-loop/values/active-loop.yaml}"
EXPECTED_SCENARIOS="${EXPECTED_SCENARIOS:-test/e2e/active-loop/expected-scenarios.json}"
EXTENDER_IMAGE="${EXTENDER_IMAGE:-${IMAGE_PREFIX}:${VERSION}}"
LEASE_CONTROLLER_IMAGE="${LEASE_CONTROLLER_IMAGE:-${IMAGE_PREFIX}:lease-controller-${VERSION}}"
LEASE_GATE_CONTROLLER_IMAGE="${LEASE_GATE_CONTROLLER_IMAGE:-${IMAGE_PREFIX}:lease-gate-controller-${VERSION}}"
COLLECTOR_IMAGE="${COLLECTOR_IMAGE:-${IMAGE_PREFIX}:collector-${VERSION}}"
IMAGE_DIGESTS_FILE="${IMAGE_DIGESTS_FILE:-dist/image-digests.tsv}"
EXTENDER_IMAGE_REF=""
LEASE_CONTROLLER_IMAGE_REF=""
LEASE_GATE_CONTROLLER_IMAGE_REF=""
COLLECTOR_IMAGE_REF=""
SCHEDULER_IMAGE="${SCHEDULER_IMAGE:-registry.k8s.io/kube-scheduler:v1.35.8@sha256:f4334826c53876b700f73cd06a69c405c6f882a4116c5813786e046ee6eca1ac}"
NODE_IMAGE="${NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
WORKLOAD_IMAGE="${WORKLOAD_IMAGE:-registry.k8s.io/pause:3.9@sha256:7031c1b283388d2c2e09b57badb803c05ebed362dc88d84b480cc47f72a21097}"
CARD_ID="${CARD_ID:-}"
TELEMETRY_HOST_PATH="${TELEMETRY_HOST_PATH:-/var/lib/gpu-reconcile-active-loop/telemetry}"
JOURNAL_HOST_PATH="${JOURNAL_HOST_PATH:-/var/lib/gpu-reconcile-active-loop/admission}"
TELEMETRY_MOUNT_PATH="/var/lib/gpu-reconcile/telemetry"
SCENARIO_MANIFEST="${SCENARIO_MANIFEST:-artifacts/e2e/active-loop/scenario-manifest.json}"
SKIP_CLUSTER_CREATE="${SKIP_CLUSTER_CREATE:-0}"
SKIP_IMAGE_BUILD="${SKIP_IMAGE_BUILD:-0}"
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

validate_host_path() {
  case "$2" in
    ""|/*[!A-Za-z0-9._/-]*|*..*)
      echo "e2e: invalid $1: $2" >&2
      exit 1
      ;;
  esac
  case "$2" in
    /*) ;;
    *)
      echo "e2e: $1 must be an absolute path: $2" >&2
      exit 1
      ;;
  esac
}

validate_dns_name CLUSTER_NAME "$CLUSTER_NAME"
validate_dns_name NAMESPACE "$NAMESPACE"
validate_dns_name RELEASE_NAME "$RELEASE_NAME"
validate_image EXTENDER_IMAGE "$EXTENDER_IMAGE"
validate_image LEASE_CONTROLLER_IMAGE "$LEASE_CONTROLLER_IMAGE"
validate_image LEASE_GATE_CONTROLLER_IMAGE "$LEASE_GATE_CONTROLLER_IMAGE"
validate_image COLLECTOR_IMAGE "$COLLECTOR_IMAGE"
validate_image SCHEDULER_IMAGE "$SCHEDULER_IMAGE"
validate_image NODE_IMAGE "$NODE_IMAGE"
validate_image WORKLOAD_IMAGE "$WORKLOAD_IMAGE"
validate_host_path TELEMETRY_HOST_PATH "$TELEMETRY_HOST_PATH"
validate_host_path JOURNAL_HOST_PATH "$JOURNAL_HOST_PATH"

cd "$root"

for tool in docker kind kubectl helm curl python3 base64 openssl; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "e2e: missing required tool: $tool" >&2
    exit 1
  fi
done
for file in \
  "$CHART_DIR/Chart.yaml" \
  "$VALUES_TEMPLATE" \
  "$EXPECTED_SCENARIOS" \
  "test/e2e/active-loop/manifests/telemetry-feed.yaml" \
  "test/e2e/active-loop/manifests/scheduler-rbac.yaml" \
  "test/e2e/active-loop/manifests/scheduler.yaml" \
  "test/e2e/kind/scheduler-config.yaml"; do
  if [ ! -f "$file" ]; then
    echo "e2e: required file is missing: $file" >&2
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
helm_installed=0
scheduler_clusterrole_created=0
scheduler_clusterrolebinding_created=0
scheduler_builtin_clusterrolebinding_created=0
journal_pv_created=0
journal_pvc_created=0
pf_pids=()
PF_PORT=""
debug_dumped=0

ADMISSION_DEPLOYMENT=""
EXTENDER_DEPLOYMENT=""
GATE_DEPLOYMENT=""
OBSERVER_DEPLOYMENT=""
COLLECTOR_WORKLOAD=""
COLLECTOR_KIND=""
ADMISSION_SERVICE=""
ADMISSION_SERVICE_PORT="8080"
EXTENDER_SERVICE=""
EXTENDER_SERVICE_PORT="8080"
GATE_SERVICE=""
GATE_SERVICE_PORT="9443"
GATE_METRICS_SERVICE=""
GATE_METRICS_PORT=""
OBSERVER_SERVICE=""
OBSERVER_SERVICE_PORT="9093"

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
  local extender_digest lease_controller_digest gate_digest collector_digest
  local scheduler_digest node_digest workload_digest
  local extender_ref lease_ref gate_ref collector_ref
  extender_ref="${EXTENDER_IMAGE_REF:-$EXTENDER_IMAGE}"
  lease_ref="${LEASE_CONTROLLER_IMAGE_REF:-$LEASE_CONTROLLER_IMAGE}"
  gate_ref="${LEASE_GATE_CONTROLLER_IMAGE_REF:-$LEASE_GATE_CONTROLLER_IMAGE}"
  collector_ref="${COLLECTOR_IMAGE_REF:-$COLLECTOR_IMAGE}"
  extender_digest="$(resolve_image_digest "$extender_ref")"
  lease_controller_digest="$(resolve_image_digest "$lease_ref")"
  gate_digest="$(resolve_image_digest "$gate_ref")"
  collector_digest="$(resolve_image_digest "$collector_ref")"
  scheduler_digest="$(resolve_image_digest "$SCHEDULER_IMAGE")"
  node_digest="$(resolve_image_digest "$NODE_IMAGE")"
  workload_digest="$(resolve_image_digest "$WORKLOAD_IMAGE")"
  SCENARIO_RESULTS_FILE="$scenario_results_file" \
  SCENARIO_MANIFEST_PATH="$SCENARIO_MANIFEST" \
  SCENARIO_STATUS="$script_status" \
  EXPECTED_SCENARIOS_FILE="$EXPECTED_SCENARIOS" \
  COMMIT_SHA="$commit_sha" \
  CLUSTER_NAME="$CLUSTER_NAME" \
  NAMESPACE="$NAMESPACE" \
  RELEASE_NAME="$RELEASE_NAME" \
  CHART_DIR="$CHART_DIR" \
  VALUES_TEMPLATE="$VALUES_TEMPLATE" \
  EXTENDER_REF="$extender_ref" OPTIONAL_LEASE_REF="$lease_ref" \
  GATE_REF="$gate_ref" COLLECTOR_REF="$collector_ref" \
  SCHEDULER_REF="$SCHEDULER_IMAGE" \
  NODE_REF="$NODE_IMAGE" WORKLOAD_REF="$WORKLOAD_IMAGE" \
  EXTENDER_DIGEST="$extender_digest" OPTIONAL_LEASE_DIGEST="$lease_controller_digest" \
  GATE_DIGEST="$gate_digest" COLLECTOR_DIGEST="$collector_digest" \
  SCHEDULER_DIGEST="$scheduler_digest" \
  NODE_DIGEST="$node_digest" WORKLOAD_DIGEST="$workload_digest" \
  TOTAL_CHECKS="$total_checks" PASSED_CHECKS="$passed_checks" \
  python3 - <<'PY'
import datetime
import json
import os
import pathlib
import re

results_path = pathlib.Path(os.environ["SCENARIO_RESULTS_FILE"])
expected_path = pathlib.Path(os.environ["EXPECTED_SCENARIOS_FILE"])
expected_document = json.loads(expected_path.read_text(encoding="utf-8"))
expected_entries = expected_document.get("scenarios", [])
expected_names = []
expected_minimums = {}
for entry in expected_entries:
    name = entry.get("name", "")
    minimum = entry.get("minimum_checks", 0)
    expected_names.append(name)
    expected_minimums[name] = minimum

scenarios = []
actual_names = []
duplicates = 0
seen = set()
for raw_line in results_path.read_text(encoding="utf-8").splitlines():
    if not raw_line.strip():
        continue
    name, status, passed, checks, note = (raw_line.split("\t", 4) + [""] * 5)[:5]
    if name in seen:
        duplicates += 1
    seen.add(name)
    actual_names.append(name)
    checks_total = int(checks)
    checks_passed = int(passed)
    minimum = expected_minimums.get(name, 0)
    scenarios.append({
        "name": name,
        "status": status,
        "checks_passed": checks_passed,
        "checks_total": checks_total,
        "minimum_checks": minimum,
        "meets_minimum": status == "passed" and checks_total >= minimum and checks_passed == checks_total,
        "note": note,
    })

missing = [name for name in expected_names if name not in seen]
unexpected = [name for name in actual_names if name not in expected_minimums]
scenario_set_complete = (
    duplicates == 0
    and not missing
    and not unexpected
    and actual_names == expected_names
)
minimums_met = all(item["meets_minimum"] for item in scenarios) and len(scenarios) == len(expected_names)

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
    "collector": {
        "reference": os.environ["COLLECTOR_REF"],
        "digest": os.environ["COLLECTOR_DIGEST"],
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
digest_pattern = re.compile(r"^sha256:[0-9a-f]{64}$")
images_ok = True
for item in images.values():
    if not item["reference"] or not digest_pattern.match(item["digest"] or ""):
        images_ok = False

counts = {
    "scenarios_total": len(scenarios),
    "scenarios_expected": len(expected_names),
    "scenarios_passed": sum(1 for item in scenarios if item["status"] == "passed"),
    "scenarios_failed": sum(1 for item in scenarios if item["status"] == "failed"),
    "scenarios_pending_dependency": sum(1 for item in scenarios if item["status"] == "pending_dependency"),
    "scenarios_missing": len(missing),
    "scenarios_unexpected": len(unexpected),
    "scenarios_duplicated": duplicates,
    "checks_total": int(os.environ["TOTAL_CHECKS"]),
    "checks_passed": int(os.environ["PASSED_CHECKS"]),
}
counts["checks_failed"] = counts["checks_total"] - counts["checks_passed"]

chart_version = ""
chart_file = pathlib.Path(os.environ["CHART_DIR"]) / "Chart.yaml"
if chart_file.is_file():
    for line in chart_file.read_text(encoding="utf-8").splitlines():
        if line.startswith("version:"):
            chart_version = line.split(":", 1)[1].strip().strip('"').strip("'")
            break

status = "passed"
if (
    os.environ["SCENARIO_STATUS"] != "passed"
    or not scenario_set_complete
    or not minimums_met
    or not images_ok
    or counts["scenarios_failed"] != 0
    or counts["scenarios_pending_dependency"] != 0
    or counts["checks_failed"] != 0
    or counts["checks_passed"] != counts["checks_total"]
):
    status = "failed"

manifest = {
    "schema": "active-loop-e2e-scenarios/v1",
    "generated_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "status": status,
    "evidence_class": "synthetic_functional",
    "claim_grade": False,
    "commit": os.environ["COMMIT_SHA"],
    "workflow": os.environ.get("GITHUB_WORKFLOW", "local"),
    "run_id": os.environ.get("GITHUB_RUN_ID", "local"),
    "run_attempt": os.environ.get("GITHUB_RUN_ATTEMPT", "local"),
    "event": os.environ.get("GITHUB_EVENT_NAME", "local"),
    "ref": os.environ.get("GITHUB_REF", "local"),
    "cluster": os.environ["CLUSTER_NAME"],
    "namespace": os.environ["NAMESPACE"],
    "chart": {
        "release": os.environ["RELEASE_NAME"],
        "path": os.environ["CHART_DIR"],
        "version": chart_version,
    },
    "values_template": os.environ["VALUES_TEMPLATE"],
    "expected_scenarios": expected_names,
    "scenario_set_complete": scenario_set_complete,
    "minimum_checks_met": minimums_met,
    "images_valid": images_ok,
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
  kubectl -n "$NAMESPACE" get deployments,daemonsets,services,pvc >&2 2>&1
  helm list -n "$NAMESPACE" >&2 2>&1
  local deployment daemonset
  while IFS= read -r deployment; do
    [ -n "$deployment" ] || continue
    echo "=== logs deployment/${deployment} ===" >&2
    kubectl -n "$NAMESPACE" logs "deployment/${deployment}" --all-containers --tail=300 >&2 2>&1
  done < <(kubectl -n "$NAMESPACE" get deployments -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true)
  while IFS= read -r daemonset; do
    [ -n "$daemonset" ] || continue
    echo "=== logs daemonset/${daemonset} ===" >&2
    kubectl -n "$NAMESPACE" logs "daemonset/${daemonset}" --all-containers --tail=300 >&2 2>&1
  done < <(kubectl -n "$NAMESPACE" get daemonsets -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true)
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
    echo "cleanup: writing scenario manifest" >&2
    write_scenario_manifest
    echo "cleanup: scenario manifest written" >&2
  fi
  local pid attempt
  if [ "${#pf_pids[@]}" -gt 0 ]; then
    echo "cleanup: stopping port-forwards" >&2
    for pid in "${pf_pids[@]}"; do
      kill "$pid" >/dev/null 2>&1 || true
    done
    for attempt in $(seq 1 50); do
      local alive=0
      for pid in "${pf_pids[@]}"; do
        if kill -0 "$pid" >/dev/null 2>&1; then
          alive=1
        fi
      done
      [ "$alive" = "0" ] && break
      sleep 0.2
    done
    for pid in "${pf_pids[@]}"; do
      kill -9 "$pid" >/dev/null 2>&1 || true
      wait "$pid" >/dev/null 2>&1 || true
    done
    echo "cleanup: port-forwards stopped" >&2
  fi
  if [ "$KEEP_RESOURCES" != "1" ]; then
    echo "cleanup: removing owned resources" >&2
    cleanup_owned_resources
  fi
  if [ "$created_cluster" = "1" ] && [ "$KEEP_CLUSTER" != "1" ] && [ "$KEEP_RESOURCES" != "1" ]; then
    echo "cleanup: deleting kind cluster $CLUSTER_NAME" >&2
    timeout -k 5 60 kind delete cluster --name "$CLUSTER_NAME" >/dev/null 2>&1 || true
  fi
  rm -rf "$KUBECONFIG_DIR"
  echo "cleanup: done" >&2
}
trap cleanup EXIT

die() {
  script_status="failed"
  echo "e2e: $*" >&2
  exit 1
}

read_image_digest_ref() {
  local component="$1" line
  if [ ! -s "$IMAGE_DIGESTS_FILE" ]; then
    die "image digest table $IMAGE_DIGESTS_FILE is missing; run hack/build-images.sh before the e2e"
  fi
  line="$(awk -F '\t' -v name="$component" '$1 == name { print $4; exit }' "$IMAGE_DIGESTS_FILE")"
  case "$line" in
    *@sha256:*) printf '%s' "$line" ;;
    *)
      die "image digest table $IMAGE_DIGESTS_FILE has no digest reference for $component"
      ;;
  esac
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

gate_metrics() {
  curl -fsS "http://127.0.0.1:$gate_metrics_port/metrics"
}

wait_for_gate_metric() {
  local needle="$1" timeout_seconds="${2:-60}" match_mode="${3:-contains}"
  local deadline=$((SECONDS + timeout_seconds)) metrics
  while [ "$SECONDS" -lt "$deadline" ]; do
    metrics="$(gate_metrics 2>/dev/null || true)"
    if [ "$match_mode" = "line" ]; then
      if grep -Fxq "$needle" <<<"$metrics"; then
        return 0
      fi
    elif grep -Fq "$needle" <<<"$metrics"; then
      return 0
    fi
    sleep 1
  done
  echo "e2e: gate controller metrics did not contain $needle within ${timeout_seconds}s" >&2
  { gate_metrics || true; } >&2 2>&1
  return 1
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
node_name="$(kubectl get nodes -o jsonpath='{.items[0].metadata.name}' | tr -d '\r')"
if [ -z "$node_name" ]; then
  die "cluster has no node"
fi
if [ -z "$CARD_ID" ]; then
  CARD_ID="${node_name}/card-0"
fi
case "$CARD_ID" in
  ""|*[!A-Za-z0-9._/-]*)
    die "invalid CARD_ID: $CARD_ID"
    ;;
esac
echo "== single node: $node_name card: $CARD_ID =="

if [ "$SKIP_IMAGE_BUILD" = "1" ]; then
  echo "== using prebuilt images =="
  for image in "$EXTENDER_IMAGE" "$LEASE_CONTROLLER_IMAGE" "$LEASE_GATE_CONTROLLER_IMAGE" "$COLLECTOR_IMAGE"; do
    if ! docker image inspect "$image" >/dev/null 2>&1; then
      die "prebuilt image $image is not present locally; build it with hack/build-images.sh"
    fi
  done
else
  echo "== building images =="
  REQUIRE_DOCKER=1 OUTPUT=load REGISTRY="$REGISTRY" REPOSITORY="$REPOSITORY" \
    bash hack/build-images.sh
fi

EXTENDER_IMAGE_REF="$(read_image_digest_ref extender)"
LEASE_CONTROLLER_IMAGE_REF="$(read_image_digest_ref lease-controller)"
LEASE_GATE_CONTROLLER_IMAGE_REF="$(read_image_digest_ref lease-gate-controller)"
COLLECTOR_IMAGE_REF="$(read_image_digest_ref collector)"

echo "== loading images into kind =="
for image in "$EXTENDER_IMAGE" "$LEASE_CONTROLLER_IMAGE" "$LEASE_GATE_CONTROLLER_IMAGE" "$COLLECTOR_IMAGE"; do
  load_image "$image"
done
for spec in \
  "${EXTENDER_IMAGE}|${EXTENDER_IMAGE_REF}" \
  "${LEASE_CONTROLLER_IMAGE}|${LEASE_CONTROLLER_IMAGE_REF}" \
  "${LEASE_GATE_CONTROLLER_IMAGE}|${LEASE_GATE_CONTROLLER_IMAGE_REF}" \
  "${COLLECTOR_IMAGE}|${COLLECTOR_IMAGE_REF}"; do
  IFS='|' read -r image ref <<<"$spec"
  docker exec "$node_name" ctr --namespace=k8s.io images tag --force "$image" "$ref" >/dev/null 2>&1 || true
done

echo "== preparing namespace, shared host paths, credentials, and webhook TLS =="
if ! ensure_namespace_owned "$NAMESPACE"; then
  die "could not create namespace $NAMESPACE"
fi
if ! docker exec "$node_name" sh -c "mkdir -p '$JOURNAL_HOST_PATH' '$TELEMETRY_HOST_PATH' && chmod 0777 '$JOURNAL_HOST_PATH' '$TELEMETRY_HOST_PATH'"; then
  die "could not prepare hostPath directories on kind node $node_name"
fi

JOURNAL_PV_NAME="${NAMESPACE}-journal-pv"
python3 - "$tmp/journal-pv.yaml" "$JOURNAL_PV_NAME" "$JOURNAL_HOST_PATH" "$NAMESPACE" <<'PY'
from pathlib import Path
import json
import sys

target, pv_name, host_path, namespace = sys.argv[1:5]
manifest = {
    "apiVersion": "v1",
    "kind": "List",
    "items": [
        {
            "apiVersion": "v1",
            "kind": "PersistentVolume",
            "metadata": {"name": pv_name},
            "spec": {
                "capacity": {"storage": "1Gi"},
                "accessModes": ["ReadWriteOnce"],
                "persistentVolumeReclaimPolicy": "Retain",
                "storageClassName": "",
                "hostPath": {"path": host_path, "type": "DirectoryOrCreate"},
            },
        },
        {
            "apiVersion": "v1",
            "kind": "PersistentVolumeClaim",
            "metadata": {"name": "active-loop-journal", "namespace": namespace},
            "spec": {
                "accessModes": ["ReadWriteOnce"],
                "resources": {"requests": {"storage": "1Gi"}},
                "storageClassName": "",
                "volumeName": pv_name,
            },
        },
    ],
}
Path(target).write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
PY
record_resource_ownership journal_pv_created persistentvolume "$JOURNAL_PV_NAME"
record_resource_ownership journal_pvc_created persistentvolumeclaim active-loop-journal -n "$NAMESPACE"
if ! kubectl apply -f "$tmp/journal-pv.yaml"; then
  die "could not create the persistent journal volume and claim"
fi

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
kubectl -n "$NAMESPACE" create secret generic active-loop-credentials \
  --from-file=callers.json="$tmp/callers.json" \
  --from-literal=owner-token="$owner_token" \
  --from-literal=observer-token="$observer_token" \
  --from-literal=reader-token="$reader_token" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null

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
webhook_ca_bundle="$(python3 -c 'import base64, sys; print(base64.b64encode(open(sys.argv[1], "rb").read()).decode())' "$tmp/webhook.crt")"
kubectl -n "$NAMESPACE" create secret tls active-loop-webhook-tls \
  --cert="$tmp/webhook.crt" --key="$tmp/webhook.key" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null

render_manifest() {
  local source="$1" target="$2"
  sed \
    -e "s|NAMESPACE_PLACEHOLDER|$NAMESPACE|g" \
    -e "s|NODE_NAME_PLACEHOLDER|$node_name|g" \
    -e "s|CARD_ID_PLACEHOLDER|$CARD_ID|g" \
    -e "s|ADMISSION_IMAGE_PLACEHOLDER|$EXTENDER_IMAGE|g" \
    -e "s|EXTENDER_IMAGE_PLACEHOLDER|$EXTENDER_IMAGE|g" \
    -e "s|LEASE_CONTROLLER_IMAGE_PLACEHOLDER|$LEASE_CONTROLLER_IMAGE|g" \
    -e "s|LEASE_GATE_CONTROLLER_IMAGE_PLACEHOLDER|$LEASE_GATE_CONTROLLER_IMAGE|g" \
    -e "s|COLLECTOR_IMAGE_PLACEHOLDER|$COLLECTOR_IMAGE|g" \
    -e "s|SCHEDULER_IMAGE_PLACEHOLDER|$SCHEDULER_IMAGE|g" \
    -e "s|CA_BUNDLE_PLACEHOLDER|$webhook_ca_bundle|g" \
    -e "s|WEBHOOK_CA_BUNDLE_PLACEHOLDER|$webhook_ca_bundle|g" \
    -e "s|TELEMETRY_HOST_PATH_PLACEHOLDER|$TELEMETRY_HOST_PATH|g" \
    -e "s|TELEMETRY_MOUNT_PATH_PLACEHOLDER|$TELEMETRY_MOUNT_PATH|g" \
    -e "s|JOURNAL_HOST_PATH_PLACEHOLDER|$JOURNAL_HOST_PATH|g" \
    "test/e2e/active-loop/manifests/$source" >"$tmp/$target"
  if grep -q 'PLACEHOLDER' "$tmp/$target"; then
    die "unrendered placeholder in rendered manifest $source"
  fi
}

render_active_loop_values() {
  sed \
    -e "s|NAMESPACE_PLACEHOLDER|$NAMESPACE|g" \
    -e "s|NODE_NAME_PLACEHOLDER|$node_name|g" \
    -e "s|CARD_ID_PLACEHOLDER|$CARD_ID|g" \
    -e "s|EXTENDER_DIGEST_PLACEHOLDER|${EXTENDER_IMAGE_REF##*@}|g" \
    -e "s|LEASE_CONTROLLER_DIGEST_PLACEHOLDER|${LEASE_CONTROLLER_IMAGE_REF##*@}|g" \
    -e "s|LEASE_GATE_CONTROLLER_DIGEST_PLACEHOLDER|${LEASE_GATE_CONTROLLER_IMAGE_REF##*@}|g" \
    -e "s|COLLECTOR_DIGEST_PLACEHOLDER|${COLLECTOR_IMAGE_REF##*@}|g" \
    -e "s|WEBHOOK_CA_BUNDLE_PLACEHOLDER|$webhook_ca_bundle|g" \
    -e "s|TELEMETRY_HOST_PATH_PLACEHOLDER|$TELEMETRY_HOST_PATH|g" \
    "$VALUES_TEMPLATE" >"$tmp/active-loop-values.yaml"
  if grep -q 'PLACEHOLDER' "$tmp/active-loop-values.yaml"; then
    die "unrendered placeholder in active-loop values"
  fi
}

write_release_snapshot() {
  local used_slices="$1" measured_used_slices="$2" free_mib="$3" used_mib="$4"
  local snapshot_json
  snapshot_json="$(python3 - "$CARD_ID" "$node_name" "$used_slices" "$measured_used_slices" "$free_mib" "$used_mib" <<'PY'
import json
import sys
import time

card_id, node_name, used_slices, measured_used_slices, free_mib, used_mib = sys.argv[1:7]
now_ms = int(time.time() * 1000)
print(json.dumps({
    "sampled_at_millis": now_ms,
    "cards": [{
        "id": card_id,
        "node": node_name,
        "form": "timeslice",
        "slice_count": 8,
        "used_slices": int(used_slices),
        "measured_used_slices": int(measured_used_slices),
        "measured_slice_known": True,
        "memory_mib": 24576,
        "free_mib": int(free_mib),
        "used_mib": int(used_mib),
        "declared_free_mib":24576,
        "declared_source": "static-capacity",
        "uuid": "GPU-00000000-0000-0000-0000-000000000000",
        "pci_address": "0000:01:00.0",
        "sampled_at_millis": now_ms,
    }],
}, indent=2))
PY
)"
  printf '%s\n' "$snapshot_json" | docker exec -i "$node_name" sh -c \
    "cat > '$TELEMETRY_HOST_PATH/release-snapshot.json.tmp' && mv '$TELEMETRY_HOST_PATH/release-snapshot.json.tmp' '$TELEMETRY_HOST_PATH/release-snapshot.json'"
}

release_blocked_snapshot() {
  write_release_snapshot 1 1 20480 4096
}

release_free_snapshot() {
  write_release_snapshot 0 0 24576 0
}

discover_chart_workloads() {
  local deployments daemonsets services output
  deployments="$(kubectl -n "$NAMESPACE" get deployments -o json 2>/dev/null || printf '{"items":[]}')"
  daemonsets="$(kubectl -n "$NAMESPACE" get daemonsets -o json 2>/dev/null || printf '{"items":[]}')"
  services="$(kubectl -n "$NAMESPACE" get services -o json 2>/dev/null || printf '{"items":[]}')"
  output="$(DEPLOYMENTS_JSON="$deployments" DAEMONSETS_JSON="$daemonsets" SERVICES_JSON="$services" python3 - <<'PY'
import json
import os

deployments = json.loads(os.environ["DEPLOYMENTS_JSON"]).get("items", [])
daemonsets = json.loads(os.environ["DAEMONSETS_JSON"]).get("items", [])
services = json.loads(os.environ["SERVICES_JSON"]).get("items", [])


def container_tokens(workload):
    tokens = []
    spec = workload.get("spec", {}).get("template", {}).get("spec", {})
    for container in spec.get("containers", []) or []:
        for key in ("command", "args"):
            for value in container.get(key) or []:
                tokens.append(str(value))
    return tokens


def has_flag(tokens, name):
    return any(token == name or token.startswith(name + "=") for token in tokens)


def classify(workload):
    tokens = container_tokens(workload)
    if has_flag(tokens, "-journal"):
        return "admission"
    if has_flag(tokens, "-device-release-snapshot") or has_flag(tokens, "-role=observer"):
        return "observer"
    if has_flag(tokens, "-webhook-listen") or has_flag(tokens, "-card"):
        return "gate"
    if has_flag(tokens, "-lease-admission-url") or has_flag(tokens, "-require-lease"):
        return "extender"
    for token in tokens:
        if token == "serve":
            return "admission"
        if token == "observer":
            return "observer"
    return ""


def service_for_labels(labels, preferred):
    for service in sorted(services, key=lambda item: item.get("metadata", {}).get("name", "")):
        selector = service.get("spec", {}).get("selector") or {}
        if not selector:
            continue
        if not all(labels.get(key) == value for key, value in selector.items()):
            continue
        name = service.get("metadata", {}).get("name", "")
        ports = service.get("spec", {}).get("ports") or []
        for wanted in preferred:
            for port in ports:
                if port.get("port") == wanted or port.get("name") == wanted:
                    return name, str(port.get("port", wanted))
        if ports:
            return name, str(ports[0].get("port", ""))
    return "", ""


roles = {}
collector_kind = ""
collector_name = ""
for workload in sorted(deployments, key=lambda item: item.get("metadata", {}).get("name", "")):
    metadata = workload.get("metadata", {})
    name = metadata.get("name", "")
    labels = metadata.get("labels", {}) or {}
    annotations = metadata.get("annotations", {}) or {}
    role = classify(workload)
    if role and role not in roles:
        roles[role] = (name, workload)
    if (
        not collector_name
        and name != "active-loop-telemetry-feed"
        and labels.get("app") != "active-loop-telemetry-feed"
        and (
            labels.get("app.kubernetes.io/component") == "collector"
            or name.endswith("-collector")
            or "collector" in annotations.get("collector", "")
        )
    ):
        collector_kind = "deployment"
        collector_name = name
for workload in sorted(daemonsets, key=lambda item: item.get("metadata", {}).get("name", "")):
    metadata = workload.get("metadata", {})
    name = metadata.get("name", "")
    labels = metadata.get("labels", {}) or {}
    if (
        not collector_name
        and labels.get("app.kubernetes.io/component") == "collector"
        or (not collector_name and name.endswith("-collector"))
    ):
        collector_kind = "daemonset"
        collector_name = name

def emit(key, value):
    print(f"{key}={value}")

for role, key_prefix, preferred_ports in (
    ("admission", "ADMISSION", (8080, "http")),
    ("extender", "EXTENDER", (8080, "http")),
    ("gate", "GATE", (9443, "webhook")),
    ("observer", "OBSERVER", (9093, "metrics")),
):
    entry = roles.get(role)
    if not entry:
        emit(key_prefix + "_DEPLOYMENT", "")
        emit(key_prefix + "_SERVICE", "")
        emit(key_prefix + "_SERVICE_PORT", "")
        if role == "gate":
            emit("GATE_METRICS_SERVICE", "")
            emit("GATE_METRICS_PORT", "")
        continue
    name, workload = entry
    pod_labels = workload.get("spec", {}).get("template", {}).get("metadata", {}).get("labels", {}) or {}
    service_name, service_port = service_for_labels(pod_labels, preferred_ports)
    emit(key_prefix + "_DEPLOYMENT", name)
    emit(key_prefix + "_SERVICE", service_name)
    emit(key_prefix + "_SERVICE_PORT", service_port)
    if role == "gate":
        metrics_service, metrics_port = service_for_labels(pod_labels, ("metrics", 9094))
        emit("GATE_METRICS_SERVICE", metrics_service or service_name)
        emit("GATE_METRICS_PORT", metrics_port)
emit("COLLECTOR_KIND", collector_kind)
emit("COLLECTOR_WORKLOAD", collector_name)
PY
)"
  while IFS='=' read -r key value; do
    case "$key" in
      ADMISSION_DEPLOYMENT) ADMISSION_DEPLOYMENT="$value" ;;
      ADMISSION_SERVICE) ADMISSION_SERVICE="$value" ;;
      ADMISSION_SERVICE_PORT) [ -n "$value" ] && ADMISSION_SERVICE_PORT="$value" ;;
      EXTENDER_DEPLOYMENT) EXTENDER_DEPLOYMENT="$value" ;;
      EXTENDER_SERVICE) EXTENDER_SERVICE="$value" ;;
      EXTENDER_SERVICE_PORT) [ -n "$value" ] && EXTENDER_SERVICE_PORT="$value" ;;
      GATE_DEPLOYMENT) GATE_DEPLOYMENT="$value" ;;
      GATE_SERVICE) GATE_SERVICE="$value" ;;
      GATE_SERVICE_PORT) [ -n "$value" ] && GATE_SERVICE_PORT="$value" ;;
      GATE_METRICS_SERVICE) GATE_METRICS_SERVICE="$value" ;;
      GATE_METRICS_PORT) [ -n "$value" ] && GATE_METRICS_PORT="$value" ;;
      OBSERVER_DEPLOYMENT) OBSERVER_DEPLOYMENT="$value" ;;
      OBSERVER_SERVICE) OBSERVER_SERVICE="$value" ;;
      OBSERVER_SERVICE_PORT) [ -n "$value" ] && OBSERVER_SERVICE_PORT="$value" ;;
      COLLECTOR_KIND) COLLECTOR_KIND="$value" ;;
      COLLECTOR_WORKLOAD) COLLECTOR_WORKLOAD="$value" ;;
    esac
  done <<<"$output"
}

wait_for_chart_workloads() {
  local attempt
  for attempt in $(seq 1 30); do
    discover_chart_workloads
    if [ -n "$ADMISSION_DEPLOYMENT" ] && [ -n "$EXTENDER_DEPLOYMENT" ] &&
       [ -n "$GATE_DEPLOYMENT" ] && [ -n "$OBSERVER_DEPLOYMENT" ] &&
       [ -n "$ADMISSION_SERVICE" ] && [ -n "$EXTENDER_SERVICE" ] &&
       [ -n "$GATE_SERVICE" ] && [ -n "$OBSERVER_SERVICE" ] &&
       [ -n "$GATE_METRICS_SERVICE" ] && [ -n "$GATE_METRICS_PORT" ]; then
      return 0
    fi
    sleep 2
  done
  return 1
}

telemetry_fixture_diagnostics() {
  echo "=== telemetry fixture diagnostics ===" >&2
  kubectl -n "$NAMESPACE" get deployment active-loop-telemetry-feed -o yaml >&2 2>&1 || true
  kubectl -n "$NAMESPACE" describe pods -l app=active-loop-telemetry-feed >&2 2>&1 || true
  kubectl -n "$NAMESPACE" logs deployment/active-loop-telemetry-feed --all-containers --tail=100 >&2 2>&1 || true
  docker exec "$node_name" sh -c "ls -la '$TELEMETRY_HOST_PATH' 2>&1; echo '--- snapshot ---'; head -c 2000 '$TELEMETRY_HOST_PATH/snapshot.json' 2>&1; echo" >&2 2>&1 || true
}

wait_for_telemetry_snapshot() {
  local timeout_seconds="${1:-120}"
  local deadline=$((SECONDS + timeout_seconds)) snapshot
  while [ "$SECONDS" -lt "$deadline" ]; do
    snapshot="$(docker exec "$node_name" cat "$TELEMETRY_HOST_PATH/snapshot.json" 2>/dev/null || true)"
    if [ -n "$snapshot" ] && SNAPSHOT_JSON="$snapshot" CARD_ID="$CARD_ID" NODE_NAME="$node_name" python3 - <<'PY' 2>/dev/null
import json
import os
import time

snapshot = json.loads(os.environ["SNAPSHOT_JSON"])
cards = snapshot.get("cards", [])
if len(cards) != 1:
    raise SystemExit(1)
card = cards[0]
if card.get("id") != os.environ["CARD_ID"] or card.get("node") != os.environ["NODE_NAME"]:
    raise SystemExit(1)
if not card.get("uuid") or not card.get("pci_address"):
    raise SystemExit(1)
if card.get("declared_source") != "static-capacity":
    raise SystemExit(1)
if card.get("declared_free_mib") != 24576 or card.get("free_mib") != 24576:
    raise SystemExit(1)
if int(card.get("declared_sampled_at_millis") or 0) != 0:
    raise SystemExit(1)
sampled = int(card.get("sampled_at_millis") or snapshot.get("sampled_at_millis") or 0)
now_ms = int(time.time() * 1000)
if sampled <= 0 or now_ms - sampled > 60000:
    raise SystemExit(1)
PY
    then
      return 0
    fi
    sleep 1
  done
  echo "e2e: telemetry fixture snapshot was not fresh and valid within ${timeout_seconds}s" >&2
  telemetry_fixture_diagnostics
  return 1
}

deployment_json() {
  kubectl -n "$NAMESPACE" get deployment "$1" -o json
}

gate_unscheduled_timeout_millis() {
  local payload
  payload="$(deployment_json "$GATE_DEPLOYMENT")"
  DEPLOYMENT_JSON="$payload" python3 - <<'PY'
import json
import os
import re

deployment = json.loads(os.environ["DEPLOYMENT_JSON"])
tokens = []
for container in deployment.get("spec", {}).get("template", {}).get("spec", {}).get("containers", []) or []:
    for key in ("command", "args"):
        tokens.extend(str(value) for value in container.get(key) or [])
raw = ""
for index, token in enumerate(tokens):
    if token.startswith("-unscheduled-timeout="):
        raw = token.split("=", 1)[1]
        break
    if token == "-unscheduled-timeout" and index + 1 < len(tokens):
        raw = tokens[index + 1]
        break
if not raw:
    raise SystemExit("gate controller deployment has no -unscheduled-timeout flag")
units = {"ns": 1e-6, "us": 1e-3, "µs": 1e-3, "ms": 1.0, "s": 1000.0, "m": 60000.0, "h": 3600000.0}
total = 0.0
consumed = 0
for match in re.finditer(r"(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)", raw):
    if match.start() != consumed:
        raise SystemExit(f"invalid -unscheduled-timeout duration: {raw!r}")
    consumed = match.end()
    total += float(match.group(1)) * units[match.group(2)]
if consumed != len(raw) or total <= 0:
    raise SystemExit(f"invalid -unscheduled-timeout duration: {raw!r}")
print(int(total))
PY
}

wait_until_epoch_millis() {
  local target_ms="$1" timeout_seconds="${2:-120}"
  local deadline=$((SECONDS + timeout_seconds)) now_ms
  while [ "$SECONDS" -lt "$deadline" ]; do
    now_ms="$(python3 -c 'import time; print(int(time.time() * 1000))')"
    if [ "$now_ms" -ge "$target_ms" ]; then
      return 0
    fi
    sleep 1
  done
  echo "e2e: did not reach epoch millis $target_ms within ${timeout_seconds}s (now=$now_ms)" >&2
  return 1
}

echo "== scenario: packaged_chart_install =="
begin_scenario "packaged_chart_install" "Helm activeLoop install, named secrets, strict extender, webhook, collector, and fixtures"

render_manifest telemetry-feed.yaml telemetry-feed.yaml
kubectl apply -f "$tmp/telemetry-feed.yaml" >/dev/null
if ! kubectl -n "$NAMESPACE" rollout status deployment/active-loop-telemetry-feed --timeout=180s; then
  telemetry_fixture_diagnostics
  die "telemetry fixture feed did not become ready"
fi
if ! wait_for_telemetry_snapshot 120; then
  die "telemetry fixture feed did not write a fresh valid snapshot"
fi
pass_check

render_active_loop_values
echo "== installing packaged chart release $RELEASE_NAME =="
if ! helm upgrade --install "$RELEASE_NAME" "$CHART_DIR" \
  --namespace "$NAMESPACE" \
  --values "$tmp/active-loop-values.yaml" \
  --wait --timeout 300s; then
  die "helm upgrade --install of the packaged activeLoop chart failed"
fi
helm_installed=1
pass_check

if ! wait_for_chart_workloads; then
  die "could not discover packaged active-loop workloads and services (admission=$ADMISSION_DEPLOYMENT extender=$EXTENDER_DEPLOYMENT gate=$GATE_DEPLOYMENT observer=$OBSERVER_DEPLOYMENT admission_service=$ADMISSION_SERVICE extender_service=$EXTENDER_SERVICE gate_service=$GATE_SERVICE gate_metrics_service=$GATE_METRICS_SERVICE gate_metrics_port=$GATE_METRICS_PORT observer_service=$OBSERVER_SERVICE)"
fi
for deployment in "$ADMISSION_DEPLOYMENT" "$EXTENDER_DEPLOYMENT" "$GATE_DEPLOYMENT" "$OBSERVER_DEPLOYMENT"; do
  if ! kubectl -n "$NAMESPACE" rollout status "deployment/$deployment" --timeout=180s >/dev/null; then
    die "deployment $deployment did not become ready"
  fi
done
pass_check

ADMISSION_JSON="$(deployment_json "$ADMISSION_DEPLOYMENT")"
if DEPLOYMENT_JSON="$ADMISSION_JSON" python3 - <<'PY'
import json
import os

deployment = json.loads(os.environ["DEPLOYMENT_JSON"])
containers = deployment["spec"]["template"]["spec"].get("containers", [])
values = {}
env_names = set()
for container in containers:
    for env in container.get("env", []) or []:
        env_names.add(env.get("name", ""))
    tokens = []
    for key in ("command", "args"):
        tokens.extend(str(value) for value in container.get(key) or [])
    index = 0
    while index < len(tokens):
        token = tokens[index]
        if token.startswith("-"):
            if "=" in token:
                name, value = token.split("=", 1)
                values[name] = value
                index += 1
                continue
            if index + 1 < len(tokens) and not tokens[index + 1].startswith("-"):
                values[token] = tokens[index + 1]
                index += 2
                continue
            values[token] = "true"
        index += 1
assert values.get("-max-live-leases-per-card") == "1", values
assert values.get("-journal"), values
assert values.get("-auth-config"), values
assert values.get("-telemetry-snapshot") or values.get("-telemetry-dir"), values
assert not values.get("-auth-token"), values
assert "ADMISSION_AUTH_TOKEN" not in env_names, env_names
PY
then
  pass_check
else
  fail_check "admission deployment is not configured for the active-loop profile"
fi

EXTENDER_JSON="$(deployment_json "$EXTENDER_DEPLOYMENT")"
if DEPLOYMENT_JSON="$EXTENDER_JSON" python3 - <<'PY'
import json
import os

deployment = json.loads(os.environ["DEPLOYMENT_JSON"])
containers = deployment["spec"]["template"]["spec"].get("containers", [])
values = {}
for container in containers:
    tokens = []
    for key in ("command", "args"):
        tokens.extend(str(value) for value in container.get(key) or [])
    index = 0
    while index < len(tokens):
        token = tokens[index]
        if token.startswith("-"):
            if "=" in token:
                name, value = token.split("=", 1)
                values[name] = value
                index += 1
                continue
            if index + 1 < len(tokens) and not tokens[index + 1].startswith("-"):
                values[token] = tokens[index + 1]
                index += 2
                continue
            values[token] = "true"
        index += 1
assert values.get("-require-lease") in ("true", "1"), values
assert values.get("-lease-admission-url"), values
assert values.get("-lease-token-env"), values
assert values.get("-telemetry-snapshot") or values.get("-telemetry-dir"), values
assert not values.get("-auth-token"), values
PY
then
  pass_check
else
  fail_check "extender deployment is not strict lease-aware in the active-loop profile"
fi

GATE_JSON="$(deployment_json "$GATE_DEPLOYMENT")"
if DEPLOYMENT_JSON="$GATE_JSON" NODE_NAME="$node_name" CARD_ID="$CARD_ID" NAMESPACE="$NAMESPACE" python3 - <<'PY'
import json
import os
import re

deployment = json.loads(os.environ["DEPLOYMENT_JSON"])
containers = deployment["spec"]["template"]["spec"].get("containers", [])
values = {}
for container in containers:
    tokens = []
    for key in ("command", "args"):
        tokens.extend(str(value) for value in container.get(key) or [])
    index = 0
    while index < len(tokens):
        token = tokens[index]
        if token.startswith("-"):
            if "=" in token:
                name, value = token.split("=", 1)
                values[name] = value
                index += 1
                continue
            if index + 1 < len(tokens) and not tokens[index + 1].startswith("-"):
                values[token] = tokens[index + 1]
                index += 2
                continue
            values[token] = "true"
        index += 1

def duration_millis(text):
    if not text:
        return 0
    total = 0.0
    consumed = 0
    units = {"ns": 1e-6, "us": 1e-3, "µs": 1e-3, "ms": 1.0, "s": 1000.0, "m": 60000.0, "h": 3600000.0}
    for match in re.finditer(r"(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)", text):
        if match.start() != consumed:
            return 0
        consumed = match.end()
        total += float(match.group(1)) * units[match.group(2)]
    return total if consumed == len(text) else 0

assert values.get("-webhook-listen"), values
assert values.get("-webhook-cert") and values.get("-webhook-key"), values
assert duration_millis(values.get("-unscheduled-timeout", "")) > 0, values
assert values.get("-node") == os.environ["NODE_NAME"], values
assert values.get("-card") == os.environ["CARD_ID"], values
assert values.get("-namespace") == os.environ["NAMESPACE"], values
PY
then
  pass_check
else
  fail_check "lease-gate controller deployment is missing active-loop node/card/webhook/timeout flags"
fi

OBSERVER_JSON="$(deployment_json "$OBSERVER_DEPLOYMENT")"
if DEPLOYMENT_JSON="$OBSERVER_JSON" python3 - <<'PY'
import json
import os
import re

deployment = json.loads(os.environ["DEPLOYMENT_JSON"])
containers = deployment["spec"]["template"]["spec"].get("containers", [])
values = {}
env_names = set()
for container in containers:
    for env in container.get("env", []) or []:
        env_names.add(env.get("name", ""))
    tokens = []
    for key in ("command", "args"):
        tokens.extend(str(value) for value in container.get(key) or [])
    index = 0
    while index < len(tokens):
        token = tokens[index]
        if token.startswith("-"):
            if "=" in token:
                name, value = token.split("=", 1)
                values[name] = value
                index += 1
                continue
            if index + 1 < len(tokens) and not tokens[index + 1].startswith("-"):
                values[token] = tokens[index + 1]
                index += 2
                continue
            values[token] = "true"
        index += 1
assert values.get("-role") == "observer", values
assert values.get("-require-terminal-evidence") in ("true", "1"), values
assert values.get("-admission-url"), values
assert values.get("-admission-token-env"), values
assert values.get("-lease-read-url"), values
assert values.get("-lease-read-token-env"), values
assert values.get("-admission-token-env") != values.get("-lease-read-token-env"), values
assert values.get("-device-release-snapshot"), values
assert values.get("-device-release-snapshot", "").endswith("release-snapshot.json"), values
PY
then
  pass_check
else
  fail_check "observer deployment is missing separate evidence/read credentials or device-release source"
fi

COLLECTOR_JSON=""
if [ "$COLLECTOR_KIND" = "daemonset" ] && [ -n "$COLLECTOR_WORKLOAD" ]; then
  COLLECTOR_JSON="$(kubectl -n "$NAMESPACE" get daemonset "$COLLECTOR_WORKLOAD" -o json)"
elif [ "$COLLECTOR_KIND" = "deployment" ] && [ -n "$COLLECTOR_WORKLOAD" ]; then
  COLLECTOR_JSON="$(kubectl -n "$NAMESPACE" get deployment "$COLLECTOR_WORKLOAD" -o json)"
fi
if [ -z "$COLLECTOR_JSON" ] || ! COLLECTOR_JSON="$COLLECTOR_JSON" COLLECTOR_IMAGE_REF="$COLLECTOR_IMAGE_REF" TELEMETRY_HOST_PATH="$TELEMETRY_HOST_PATH" TELEMETRY_MOUNT_PATH="$TELEMETRY_MOUNT_PATH" python3 - <<'PY'
import json
import os

workload = json.loads(os.environ["COLLECTOR_JSON"])
text = json.dumps(workload)
assert os.environ["COLLECTOR_IMAGE_REF"] in text, "collector image digest reference missing"
spec = workload["spec"]["template"]["spec"]
mount_names = []
for container in spec.get("containers", []):
    for mount in container.get("volumeMounts", []) or []:
        if mount.get("mountPath") == os.environ["TELEMETRY_MOUNT_PATH"]:
            mount_names.append(mount.get("name", ""))
assert mount_names, "shared telemetry mount missing"
volumes = {item.get("name"): item for item in spec.get("volumes", []) or []}
for name in mount_names:
    volume = volumes.get(name, {})
    if "hostPath" in volume:
        assert volume["hostPath"].get("path") == os.environ["TELEMETRY_HOST_PATH"], volume
    elif "persistentVolumeClaim" in volume:
        pass
    else:
        raise SystemExit(f"collector telemetry volume {name} is not shared persistent storage: {volume}")
PY
then
  fail_check "packaged collector workload is missing the collector image or shared telemetry volume"
else
  pass_check
fi

if kubectl -n "$NAMESPACE" get secret active-loop-credentials >/dev/null 2>&1 &&
   kubectl -n "$NAMESPACE" get secret active-loop-webhook-tls >/dev/null 2>&1; then
  pass_check
else
  fail_check "named active-loop credentials or webhook TLS secret are missing"
fi

secret_ok=1
if ! CALLERS_JSON="$(kubectl -n "$NAMESPACE" get secret active-loop-credentials -o jsonpath='{.data.callers\.json}' | base64 -d)" \
     OWNER_TOKEN="$(kubectl -n "$NAMESPACE" get secret active-loop-credentials -o jsonpath='{.data.owner-token}' | base64 -d)" \
     OBSERVER_TOKEN="$(kubectl -n "$NAMESPACE" get secret active-loop-credentials -o jsonpath='{.data.observer-token}' | base64 -d)" \
     READER_TOKEN="$(kubectl -n "$NAMESPACE" get secret active-loop-credentials -o jsonpath='{.data.reader-token}' | base64 -d)" \
     ADMISSION_JSON="$ADMISSION_JSON" EXTENDER_JSON="$EXTENDER_JSON" GATE_JSON="$GATE_JSON" OBSERVER_JSON="$OBSERVER_JSON" \
     python3 - <<'PY'
import json
import os

callers = json.loads(os.environ["CALLERS_JSON"]).get("callers", [])
by_name = {caller.get("name"): caller for caller in callers}
assert set(by_name) == {"owner", "observer", "reader"}, by_name
assert by_name["owner"].get("token") == os.environ["OWNER_TOKEN"]
assert by_name["observer"].get("token") == os.environ["OBSERVER_TOKEN"]
assert by_name["observer"].get("evidence_observer") is True
assert by_name["reader"].get("token") == os.environ["READER_TOKEN"]
assert by_name["reader"].get("read_only") is True
tokens = {os.environ["OWNER_TOKEN"], os.environ["OBSERVER_TOKEN"], os.environ["READER_TOKEN"]}
assert len(tokens) == 3
for key in ("ADMISSION_JSON", "EXTENDER_JSON", "GATE_JSON", "OBSERVER_JSON"):
    assert "active-loop-credentials" in os.environ[key], key
PY
then
  secret_ok=0
fi
if [ "$secret_ok" = "1" ]; then
  pass_check
else
  fail_check "named active-loop credential wiring is inconsistent"
fi

WEBHOOK_CONFIG_NAME="$(kubectl get mutatingwebhookconfigurations -o json | GATE_SERVICE="$GATE_SERVICE" NAMESPACE="$NAMESPACE" GATE_SERVICE_PORT="$GATE_SERVICE_PORT" python3 -c '
import json, os, sys
configs = json.load(sys.stdin).get("items", [])
service = os.environ["GATE_SERVICE"]
namespace = os.environ["NAMESPACE"]
port = int(os.environ["GATE_SERVICE_PORT"] or "9443")
for config in configs:
    for hook in config.get("webhooks", []) or []:
        client = hook.get("clientConfig", {})
        svc = client.get("service", {}) or {}
        if svc.get("namespace") == namespace and svc.get("name") == service:
            print(config["metadata"]["name"])
            raise SystemExit(0)
raise SystemExit(1)
' 2>/dev/null || true)"
if [ -n "$WEBHOOK_CONFIG_NAME" ] && WEBHOOK_CONFIG_NAME="$WEBHOOK_CONFIG_NAME" GATE_SERVICE="$GATE_SERVICE" NAMESPACE="$NAMESPACE" GATE_SERVICE_PORT="$GATE_SERVICE_PORT" GATE_JSON="$GATE_JSON" python3 - <<'PY'
import base64
import json
import os
import subprocess

name = os.environ["WEBHOOK_CONFIG_NAME"]
raw = subprocess.check_output(["kubectl", "get", "mutatingwebhookconfiguration", name, "-o", "json"], text=True)
config = json.loads(raw)
hooks = config.get("webhooks", [])
assert hooks, config
hook = hooks[0]
client = hook.get("clientConfig", {})
service = client.get("service", {})
assert service.get("namespace") == os.environ["NAMESPACE"], service
assert service.get("name") == os.environ["GATE_SERVICE"], service
assert str(service.get("port")) == str(os.environ["GATE_SERVICE_PORT"] or "9443"), service
assert service.get("path") == "/mutate", service
ca_bundle = client.get("caBundle", "")
assert ca_bundle, "caBundle is empty"
pem = base64.b64decode(ca_bundle)
assert b"BEGIN CERTIFICATE" in pem, "caBundle is not a certificate"
assert hook.get("failurePolicy") == "Fail", hook
assert hook.get("sideEffects") == "None", hook
assert "v1" in (hook.get("admissionReviewVersions") or []), hook
assert hook.get("namespaceSelector") == {
    "matchLabels": {"kubernetes.io/metadata.name": os.environ["NAMESPACE"]}
}, "webhook namespace selection must match the watched namespace"
rules = hook.get("rules", [])
assert any("pods" in (rule.get("resources") or []) and "CREATE" in (rule.get("operations") or []) for rule in rules), rules
PY
then
  pass_check
else
  fail_check "MutatingWebhookConfiguration is missing or does not target the packaged gate service with a CA bundle"
fi

echo "== deploying kind-only second kube-scheduler fixture =="
render_manifest scheduler-rbac.yaml scheduler-rbac.yaml
record_resource_ownership scheduler_clusterrole_created clusterrole "${NAMESPACE}-scheduler"
record_resource_ownership scheduler_clusterrolebinding_created clusterrolebinding "${NAMESPACE}-scheduler"
record_resource_ownership scheduler_builtin_clusterrolebinding_created clusterrolebinding "${NAMESPACE}-scheduler-builtin"
kubectl apply -f "$tmp/scheduler-rbac.yaml" >/dev/null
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
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
sed \
  -e "s/NAMESPACE/$NAMESPACE/g" \
  -e "s|gpu-reconcile-scheduler\\.${NAMESPACE}\\.svc\\.cluster\\.local|${EXTENDER_SERVICE}.${NAMESPACE}.svc.cluster.local|g" \
  test/e2e/kind/scheduler-config.yaml >"$tmp/scheduler-config.yaml"
kubectl -n "$NAMESPACE" create configmap active-loop-scheduler-config \
  --from-file=config.yaml="$tmp/scheduler-config.yaml" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
render_manifest scheduler.yaml scheduler.yaml
kubectl apply -f "$tmp/scheduler.yaml" >/dev/null
if ! kubectl -n "$NAMESPACE" rollout status deployment/active-loop-scheduler --timeout=180s >/dev/null; then
  die "second kube-scheduler fixture did not become ready"
fi
pass_check

echo "== opening port-forwards =="
start_port_forward "$ADMISSION_SERVICE" "$ADMISSION_SERVICE_PORT" admission-port-forward.log
admission_port="$PF_PORT"
wait_http "http://127.0.0.1:$admission_port/readyz" "admission port-forward"
start_port_forward "$EXTENDER_SERVICE" "$EXTENDER_SERVICE_PORT" extender-port-forward.log
extender_port="$PF_PORT"
wait_http "http://127.0.0.1:$extender_port/healthz" "extender port-forward"
start_port_forward "$OBSERVER_SERVICE" "$OBSERVER_SERVICE_PORT" observer-port-forward.log
observer_port="$PF_PORT"
wait_http "http://127.0.0.1:$observer_port/healthz" "observer port-forward"
start_port_forward "$GATE_SERVICE" "$GATE_SERVICE_PORT" webhook-port-forward.log
webhook_port="$PF_PORT"
wait_https_health "https://127.0.0.1:$webhook_port/healthz" "webhook port-forward"
start_port_forward "$GATE_METRICS_SERVICE" "$GATE_METRICS_PORT" gate-metrics-port-forward.log
gate_metrics_port="$PF_PORT"
wait_http "http://127.0.0.1:$gate_metrics_port/readyz" "gate controller metrics port-forward"
gate_ready_code="$(curl -sS -o "$tmp/gate-ready.body" -w '%{http_code}' "http://127.0.0.1:$gate_metrics_port/readyz")"
assert_eq "lease-gate-controller /readyz returns HTTP 200" "$gate_ready_code" "200"
if ! wait_for_gate_metric "lease_gate_controller_ready 1" 60 line; then
  fail_check "lease-gate-controller /metrics is missing lease_gate_controller_ready 1"
fi
pass_check
pass_check
end_scenario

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

refresh_admission_port_forward() {
  start_port_forward "$ADMISSION_SERVICE" "$ADMISSION_SERVICE_PORT" admission-port-forward.log
  admission_port="$PF_PORT"
  wait_http "http://127.0.0.1:$admission_port/readyz" "admission port-forward"
}

refresh_observer_port_forward() {
  start_port_forward "$OBSERVER_SERVICE" "$OBSERVER_SERVICE_PORT" observer-port-forward.log
  observer_port="$PF_PORT"
  wait_http "http://127.0.0.1:$observer_port/healthz" "observer port-forward"
}

refresh_extender_port_forward() {
  start_port_forward "$EXTENDER_SERVICE" "$EXTENDER_SERVICE_PORT" extender-port-forward.log
  extender_port="$PF_PORT"
  wait_http "http://127.0.0.1:$extender_port/healthz" "extender port-forward"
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
  echo "e2e: lease $lease_id did not reach state $wanted within ${timeout_seconds}s (last=${lease_state:-none})" >&2
  if [ -n "${status:-}" ]; then
    printf 'last admission status: %s\n' "$status" >&2
  fi
  return 1
}

wait_for_live_lease_absent() {
  local lease_id="$1" timeout_seconds="$2"
  local deadline=$((SECONDS + timeout_seconds)) live
  while [ "$SECONDS" -lt "$deadline" ]; do
    live="$(admission_live_leases 2>/dev/null || true)"
    if python3 - "$live" "$lease_id" <<'PY' 2>/dev/null
import json, sys
try:
    live = json.loads(sys.argv[1])
except Exception:
    raise SystemExit(1)
lease_id = sys.argv[2]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(1)
PY
    then
      return 0
    fi
    sleep 2
  done
  echo "e2e: lease $lease_id is still live after ${timeout_seconds}s" >&2
  if [ -n "${live:-}" ]; then
    printf 'last live-leases response: %s\n' "$live" >&2
  fi
  return 1
}

wait_for_pod_absent() {
  local pod_name="$1" timeout_seconds="$2"
  local deadline=$((SECONDS + timeout_seconds))
  while [ "$SECONDS" -lt "$deadline" ]; do
    if ! kubectl -n "$NAMESPACE" get pod "$pod_name" >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  echo "e2e: pod $pod_name still exists after ${timeout_seconds}s" >&2
  pod_diagnostics "$pod_name"
  return 1
}

pod_diagnostics() {
  local pod_name="$1"
  echo "=== diagnostics for pod/$pod_name ===" >&2
  kubectl -n "$NAMESPACE" get pod "$pod_name" -o yaml >&2 2>&1 || true
  kubectl -n "$NAMESPACE" describe pod "$pod_name" >&2 2>&1 || true
  kubectl -n "$NAMESPACE" get events --field-selector "involvedObject.name=$pod_name" --sort-by=.lastTimestamp >&2 2>&1 || true
}

deployment_diagnostics() {
  local deployment="$1"
  echo "=== diagnostics for deployment/$deployment ===" >&2
  kubectl -n "$NAMESPACE" get deployment "$deployment" -o yaml >&2 2>&1 || true
  kubectl -n "$NAMESPACE" describe deployment "$deployment" >&2 2>&1 || true
  kubectl -n "$NAMESPACE" logs "deployment/$deployment" --all-containers --tail=200 >&2 2>&1 || true
}

wait_for_deployment_rollout() {
  local deployment="$1" timeout_seconds="${2:-180}"
  if ! kubectl -n "$NAMESPACE" rollout status "deployment/$deployment" --timeout="${timeout_seconds}s" >/dev/null; then
    echo "e2e: deployment $deployment did not become ready within ${timeout_seconds}s" >&2
    deployment_diagnostics "$deployment"
    return 1
  fi
}

wait_for_pods_label_absent() {
  local selector="$1" timeout_seconds="${2:-120}"
  local deadline=$((SECONDS + timeout_seconds)) remaining
  while [ "$SECONDS" -lt "$deadline" ]; do
    remaining="$(kubectl -n "$NAMESPACE" get pods -l "$selector" -o jsonpath='{range .items[*]}{.metadata.name}{" "}{end}' 2>/dev/null || true)"
    if [ -z "$remaining" ]; then
      return 0
    fi
    sleep 1
  done
  echo "e2e: pods with selector $selector are still present after ${timeout_seconds}s: $remaining" >&2
  kubectl -n "$NAMESPACE" get pods -l "$selector" -o wide >&2 2>&1 || true
  return 1
}

wait_for_pod_scheduled() {
  local pod_name="$1" timeout_seconds="${2:-120}"
  local deadline=$((SECONDS + timeout_seconds)) snapshot
  while [ "$SECONDS" -lt "$deadline" ]; do
    snapshot="$(kubectl -n "$NAMESPACE" get pod "$pod_name" -o json 2>/dev/null || true)"
    if [ -n "$snapshot" ] && printf '%s' "$snapshot" | python3 -c '
import json
import sys
try:
    pod = json.load(sys.stdin)
except Exception:
    raise SystemExit(1)
conditions = pod.get("status", {}).get("conditions") or []
if any(item.get("type") == "PodScheduled" and item.get("status") == "True" for item in conditions):
    raise SystemExit(0)
raise SystemExit(1)
'; then
      return 0
    fi
    sleep 1
  done
  echo "e2e: pod/$pod_name did not reach PodScheduled=True within ${timeout_seconds}s" >&2
  pod_diagnostics "$pod_name"
  return 1
}

wait_for_pod_uid() {
  local pod_name="$1" timeout_seconds="${2:-60}"
  local deadline=$((SECONDS + timeout_seconds)) uid
  while [ "$SECONDS" -lt "$deadline" ]; do
    uid="$(kubectl -n "$NAMESPACE" get pod "$pod_name" -o jsonpath='{.metadata.uid}' 2>/dev/null || true)"
    if [ -n "$uid" ] && [ "$uid" != "null" ]; then
      printf '%s' "$uid"
      return 0
    fi
    sleep 1
  done
  echo "e2e: pod/$pod_name did not get a UID within ${timeout_seconds}s" >&2
  pod_diagnostics "$pod_name"
  return 1
}

wait_for_replacement_pod_uid() {
  local pod_name="$1" old_uid="$2" timeout_seconds="${3:-60}"
  local deadline=$((SECONDS + timeout_seconds)) uid
  while [ "$SECONDS" -lt "$deadline" ]; do
    uid="$(kubectl -n "$NAMESPACE" get pod "$pod_name" -o jsonpath='{.metadata.uid}' 2>/dev/null || true)"
    if [ -n "$uid" ] && [ "$uid" != "null" ] && [ "$uid" != "$old_uid" ]; then
      printf '%s' "$uid"
      return 0
    fi
    sleep 1
  done
  echo "e2e: pod/$pod_name did not receive a UID distinct from $old_uid within ${timeout_seconds}s" >&2
  pod_diagnostics "$pod_name"
  return 1
}

wait_for_pod_lease_ready() {
  local pod_name="$1" timeout_seconds="${2:-120}"
  local deadline=$((SECONDS + timeout_seconds)) snapshot lease_id
  while [ "$SECONDS" -lt "$deadline" ]; do
    snapshot="$(kubectl -n "$NAMESPACE" get pod "$pod_name" -o json 2>/dev/null || true)"
    lease_id="$(printf '%s' "$snapshot" | python3 -c '
import json
import sys
try:
    pod = json.load(sys.stdin)
except Exception:
    raise SystemExit(1)
annotations = pod.get("metadata", {}).get("annotations") or {}
lease_id = str(annotations.get("gpu-reconcile/lease-id") or "").strip()
gates = pod.get("spec", {}).get("schedulingGates") or []
if lease_id and not gates:
    print(lease_id)
    raise SystemExit(0)
raise SystemExit(1)
' 2>/dev/null || true)"
    if [ -n "$lease_id" ]; then
      printf '%s' "$lease_id"
      return 0
    fi
    sleep 1
  done
  echo "e2e: pod/$pod_name did not receive a lease annotation and clear the scheduling gate within ${timeout_seconds}s" >&2
  pod_diagnostics "$pod_name"
  return 1
}

wait_for_pod_running() {
  local pod_name="$1" timeout_seconds="${2:-120}"
  local deadline=$((SECONDS + timeout_seconds)) phase
  while [ "$SECONDS" -lt "$deadline" ]; do
    phase="$(kubectl -n "$NAMESPACE" get pod "$pod_name" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    if [ "$phase" = "Running" ]; then
      return 0
    fi
    sleep 1
  done
  echo "e2e: pod/$pod_name did not reach Running within ${timeout_seconds}s" >&2
  pod_diagnostics "$pod_name"
  return 1
}

wait_for_pod_deleting() {
  local pod_name="$1" timeout_seconds="${2:-60}"
  local deadline=$((SECONDS + timeout_seconds)) timestamp
  while [ "$SECONDS" -lt "$deadline" ]; do
    timestamp="$(kubectl -n "$NAMESPACE" get pod "$pod_name" -o jsonpath='{.metadata.deletionTimestamp}' 2>/dev/null || true)"
    if [ -n "$timestamp" ]; then
      return 0
    fi
    sleep 1
  done
  echo "e2e: pod/$pod_name did not receive a deletionTimestamp within ${timeout_seconds}s" >&2
  pod_diagnostics "$pod_name"
  return 1
}

finalizer_pod_is_stuck_running() {
  local pod_name="$1" expected_uid="$2" expected_finalizer="$3"
  local snapshot
  snapshot="$(kubectl -n "$NAMESPACE" get pod "$pod_name" -o json 2>/dev/null || true)"
  if [ -z "$snapshot" ]; then
    echo "e2e: pod/$pod_name is missing while its finalizer should keep it present" >&2
    pod_diagnostics "$pod_name"
    return 1
  fi
  SNAPSHOT_JSON="$snapshot" EXPECTED_UID="$expected_uid" EXPECTED_FINALIZER="$expected_finalizer" python3 - <<'PY'
import json
import os

pod = json.loads(os.environ["SNAPSHOT_JSON"])
meta = pod.get("metadata", {})
if meta.get("uid") != os.environ["EXPECTED_UID"]:
    raise SystemExit(f"finalizer Pod UID is {meta.get('uid')!r}, want {os.environ['EXPECTED_UID']!r}")
if not meta.get("deletionTimestamp"):
    raise SystemExit("finalizer Pod has no deletionTimestamp")
if os.environ["EXPECTED_FINALIZER"] not in (meta.get("finalizers") or []):
    raise SystemExit(f"finalizer Pod lost finalizer: {meta.get('finalizers')}")
phase = pod.get("status", {}).get("phase")
if phase != "Running":
    raise SystemExit(f"finalizer Pod phase is {phase!r}, want Running")
PY
}

wait_for_observer_blocked_increase() {
  local action="$1" reason="$2" baseline="$3" timeout_seconds="${4:-120}"
  local selector="lease_controller_evidence_blocked_total{action=\"$action\",reason=\"$reason\"}"
  local deadline=$((SECONDS + timeout_seconds)) current
  while [ "$SECONDS" -lt "$deadline" ]; do
    current="$(observer_metric_value "$selector")"
    if [ "${current:-0}" -gt "$baseline" ]; then
      return 0
    fi
    sleep 1
  done
  echo "e2e: observer metric $selector did not increase above $baseline within ${timeout_seconds}s (last=${current:-unknown})" >&2
  fetch_observer_metrics >&2 2>&1 || true
  kubectl -n "$NAMESPACE" logs "deployment/${OBSERVER_DEPLOYMENT}" --all-containers --tail=200 >&2 2>&1 || true
  return 1
}

delete_pod_wait() {
  local pod_name="$1"
  if ! kubectl -n "$NAMESPACE" delete pod "$pod_name" --wait=true --timeout=90s >/dev/null; then
    die "could not delete pod $pod_name"
  fi
}

release_blocked_snapshot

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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-bound.yaml" >/dev/null
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-bound --timeout=120s >/dev/null; then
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
if [ "$bound_lease_card" != "$CARD_ID" ] || [ "$bound_lease_node" != "$node_name" ]; then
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
if ! python3 - "$status" "$bound_lease_id" "$bound_pod_uid" "$node_name" "$CARD_ID" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid, node_name, card_id = sys.argv[2:6]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "active":
    raise SystemExit(f"lease {lease_id!r} state is {lease.get('state')!r}, want active")
if lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"lease pod UID {lease.get('pod_uid')!r} does not match pod {pod_uid!r}")
if lease.get("card_id") != card_id or lease.get("node") != node_name:
    raise SystemExit(f"unexpected lease placement: {lease}")
if lease.get("slices") != 1 or lease.get("memory_mib") != 24576:
    raise SystemExit(f"unexpected lease commitment: {lease}")
print(f"lease {lease_id} active pod={pod_uid} card={card_id} node={node_name}")
PY
then
  fail_check "active lease status does not match the bound GPU Pod"
fi
pass_check

live="$(admission_live_leases)"
if ! python3 - "$live" "$bound_lease_id" "$bound_pod_uid" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id, pod_uid = sys.argv[2:4]
matches = [lease for lease in live.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1 or matches[0].get("pod_uid") != pod_uid or matches[0].get("state") != "active":
    raise SystemExit(f"read-only live-leases view missing active lease {lease_id!r}: {live}")
print(f"read-only live-leases view reports active lease {lease_id}")
PY
then
  fail_check "read-only live-leases view is missing the active lease"
fi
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
if ! python3 - "$filter_result" "$node_name" <<'PY'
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
then
  fail_check "strict extender did not reject a lease-less GPU Pod with lease_missing"
fi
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-no-lease.yaml" >/dev/null
sleep 8
no_lease_node="$(kubectl -n "$NAMESPACE" get pod gpu-no-lease -o jsonpath='{.spec.nodeName}' 2>/dev/null || true)"
no_lease_phase="$(kubectl -n "$NAMESPACE" get pod gpu-no-lease -o jsonpath='{.status.phase}' 2>/dev/null || true)"
if [ -n "$no_lease_node" ]; then
  die "gpu-no-lease was bound to $no_lease_node"
fi
if [ "$no_lease_phase" != "Pending" ]; then
  die "gpu-no-lease phase is $no_lease_phase, want Pending"
fi
pass_check
delete_pod_wait gpu-no-lease
pass_check
end_scenario

echo "== scenario: evidence_rejections =="
begin_scenario "evidence_rejections" "owner, partial, missing, unauthorized, and wrong-identity evidence rejection"
status_before_rejections="$(admission_status)"
python3 - "$tmp" "$bound_lease_id" "$bound_pod_uid" "$node_name" "$CARD_ID" "$status_before_rejections" <<'PY'
import copy
import json
import pathlib
import sys
import time

out = pathlib.Path(sys.argv[1])
lease_id, pod_uid, node_name, card_id = sys.argv[2:6]
status = json.loads(sys.argv[6])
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
    "card_id": card_id,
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
if ! python3 - "$status_after_rejections" "$bound_lease_id" "$bound_pod_uid" "$(cat "$tmp/evidence-revision.txt")" <<'PY'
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
then
  fail_check "rejected evidence changed the active lease or admission revision"
fi
pass_check
end_scenario

echo "== scenario: terminal_evidence_gate =="
begin_scenario "terminal_evidence_gate" "Pod deletion blocks evidence, keeps the gate, and returns capacity after device release"
blocked_baseline="$(observer_metric_value 'lease_controller_evidence_blocked_total{action="abort",reason="device_release_unconfirmed"}')"
delete_pod_wait gpu-bound
pass_check

if ! wait_for_observer_blocked_increase abort device_release_unconfirmed "$blocked_baseline" 120; then
  die "observer did not report blocked terminal evidence after Pod deletion"
fi
pass_check

status="$(admission_status)"
if ! python3 - "$status" "$bound_lease_id" "$bound_pod_uid" <<'PY'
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
then
  fail_check "lease changed before device release evidence"
fi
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-blocked.yaml" >/dev/null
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
if ! python3 - "$live" "$bound_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
leases = live.get("leases", [])
if len(leases) != 1 or leases[0].get("id") != lease_id or leases[0].get("state") != "active":
    raise SystemExit(f"expected only active lease {lease_id!r}, found {leases}")
print(f"no second live lease was created while lease {lease_id} occupies capacity")
PY
then
  fail_check "a second live lease was created while capacity was held"
fi
pass_check
delete_pod_wait gpu-blocked
pass_check

echo "== updating the observer device-release snapshot =="
release_free_snapshot

terminal_state="$(wait_for_lease_state "$bound_lease_id" terminal 120 || true)"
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
if ! python3 - "$live" "$bound_lease_id" "$terminal_state" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id, terminal_state = sys.argv[2:4]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(f"terminal lease {lease_id!r} is still live: {live}")
print(f"lease {lease_id} terminal state={terminal_state}; capacity returned once")
PY
then
  fail_check "terminal lease is still live after capacity return"
fi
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-after-release.yaml" >/dev/null
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-after-release --timeout=120s >/dev/null; then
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
if ! python3 - "$status" "$new_lease_id" "$new_pod_uid" "$node_name" "$CARD_ID" "$terminal_state" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid, node_name, card_id, old_state = sys.argv[2:7]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "active" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"unexpected new lease: {lease}")
if lease.get("card_id") != card_id or lease.get("node") != node_name:
    raise SystemExit(f"unexpected new lease placement: {lease}")
if lease.get("slices") != 1 or lease.get("memory_mib") != 1024:
    raise SystemExit(f"unexpected new lease commitment: {lease}")
print(f"new lease {lease_id} active pod={pod_uid} after previous terminal state={old_state}")
PY
then
  fail_check "new active lease does not match the reused-capacity Pod"
fi
pass_check
delete_pod_wait gpu-after-release
release_free_snapshot
if ! wait_for_live_lease_absent "$new_lease_id" 120; then
  die "gpu-after-release lease did not terminalize after Pod deletion"
fi
pass_check
end_scenario

echo "== scenario: idempotent_duplicate_retry =="
begin_scenario "idempotent_duplicate_retry" "complete request id replays and a duplicate new request id is rejected"
retry_reserve_request="$tmp/api-retry-reserve.json"
cat >"$retry_reserve_request" <<EOF
{"pod":{"id":"default/api-retry","slices":1,"memory_mib":512},"card_id":"$CARD_ID","node":"$node_name","request_id":"api-retry-reserve"}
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
retry_complete_evidence="$(python3 - "$tmp/api-retry-activate.out" "$retry_lease_id" "$node_name" "$CARD_ID" <<'PY'
import json, pathlib, sys, time
activated = json.loads(pathlib.Path(sys.argv[1]).read_text())
lease_id, node_name, card_id = sys.argv[2:5]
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
    "card_id": card_id,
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
if ! python3 - "$live" "$retry_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(f"terminal retry lease {lease_id!r} is still live: {live}")
PY
then
  fail_check "terminal retry lease is still live"
fi
pass_check
end_scenario

echo "== scenario: webhook_gate_injection =="
begin_scenario "webhook_gate_injection" "mutating admission webhook injects schedulerName and gate, rejects wrong scheduler, and the Pod completes the closed loop"
pass_check
release_blocked_snapshot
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
if ! kubectl -n "$NAMESPACE" apply --dry-run=server -f "$tmp/pod-webhook-dryrun.yaml" -o json >"$tmp/webhook-dryrun.json" 2>"$tmp/webhook-dryrun.err"; then
  die "webhook dry-run failed unexpectedly: $(cat "$tmp/webhook-dryrun.err")"
fi
if ! python3 - "$tmp/webhook-dryrun.json" <<'PY'
import json, pathlib, sys
pod = json.loads(pathlib.Path(sys.argv[1]).read_text())
gates = [gate.get("name") for gate in pod.get("spec", {}).get("schedulingGates", [])]
if "gpu-reconcile/lease-bound" not in gates:
    raise SystemExit(f"webhook did not inject the scheduling gate: {gates}")
scheduler = pod.get("spec", {}).get("schedulerName")
if scheduler != "gpu-reconcile-scheduler":
    raise SystemExit(f"webhook did not set schedulerName=gpu-reconcile-scheduler: {scheduler!r}")
PY
then
  fail_check "webhook did not inject both the scheduling gate and schedulerName"
fi
pass_check
if ! wait_for_gate_metric 'lease_gate_controller_webhook_requests_total{' 60 contains; then
  fail_check "lease-gate-controller /metrics is missing lease_gate_controller_webhook_requests_total after webhook traffic"
fi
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
if ! kubectl -n "$NAMESPACE" apply --dry-run=server -f "$tmp/pod-webhook-cpu.yaml" -o json >"$tmp/webhook-cpu-dryrun.json"; then
  die "CPU Pod dry-run through the webhook failed"
fi
if ! python3 - "$tmp/webhook-cpu-dryrun.json" <<'PY'
import json, pathlib, sys
pod = json.loads(pathlib.Path(sys.argv[1]).read_text())
gates = pod.get("spec", {}).get("schedulingGates") or []
if gates:
    raise SystemExit(f"webhook added a scheduling gate to a CPU Pod: {gates}")
PY
then
  fail_check "webhook modified a CPU Pod"
fi
pass_check

cat >"$tmp/pod-webhook-wrong-scheduler.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-webhook-wrong-scheduler
  labels:
    gpu-reconcile/webhook-inject: "true"
  annotations:
    gpu-reconcile/memory-mib: "1024"
spec:
  schedulerName: custom-scheduler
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
if kubectl -n "$NAMESPACE" apply --dry-run=server -f "$tmp/pod-webhook-wrong-scheduler.yaml" >"$tmp/webhook-wrong.out" 2>&1; then
  die "webhook accepted a GPU Pod that explicitly requested custom-scheduler"
fi
if ! grep -Eqi 'denied|forbidden|scheduler' "$tmp/webhook-wrong.out"; then
  die "wrong-scheduler Pod was rejected without a scheduler denial message: $(cat "$tmp/webhook-wrong.out")"
fi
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-webhook.yaml" >/dev/null
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-webhook --timeout=120s >/dev/null; then
  die "gpu-webhook was not scheduled through the injected schedulerName and gate"
fi
pass_check
webhook_lease_id=""
webhook_gates=""
for _ in $(seq 1 60); do
  webhook_gates="$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
  webhook_lease_id="$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
  webhook_scheduler="$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath='{.spec.schedulerName}' 2>/dev/null || true)"
  if [ -z "$webhook_gates" ] && [ -n "$webhook_lease_id" ]; then
    break
  fi
  sleep 1
done
if [ -n "$webhook_gates" ] || [ -z "$webhook_lease_id" ]; then
  die "gpu-webhook did not clear its injected gate and record a lease annotation"
fi
if [ "$webhook_scheduler" != "gpu-reconcile-scheduler" ]; then
  die "gpu-webhook schedulerName is $webhook_scheduler, want gpu-reconcile-scheduler"
fi
pass_check
webhook_pod_uid="$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath='{.metadata.uid}')"
status="$(admission_status)"
if ! python3 - "$status" "$webhook_lease_id" "$webhook_pod_uid" "$node_name" "$CARD_ID" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid, node_name, card_id = sys.argv[2:6]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "active" or lease.get("pod_uid") != pod_uid or lease.get("node") != node_name or lease.get("card_id") != card_id:
    raise SystemExit(f"unexpected webhook lease: {lease}")
PY
then
  fail_check "webhook-created Pod lease is not active with the expected identity"
fi
pass_check
end_scenario

echo "== scenario: restart_while_pods_exist =="
begin_scenario "restart_while_pods_exist" "gate controller and observer restarts preserve existing Pods and leases"
status="$(admission_status)"
if ! python3 - "$status" "$webhook_lease_id" "$webhook_pod_uid" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid = sys.argv[2:4]
by_id = {lease.get("id"): lease for lease in status.get("leases", [])}
lease = by_id.get(lease_id)
if lease is None or lease.get("state") != "active" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"lease {lease_id} not active before restart: {lease}")
PY
then
  fail_check "active lease missing before gate controller and observer restart"
fi
pass_check
kubectl -n "$NAMESPACE" rollout restart "deployment/${GATE_DEPLOYMENT}" >/dev/null
kubectl -n "$NAMESPACE" rollout restart "deployment/${OBSERVER_DEPLOYMENT}" >/dev/null
for deployment in "$GATE_DEPLOYMENT" "$OBSERVER_DEPLOYMENT"; do
  if ! kubectl -n "$NAMESPACE" rollout status "deployment/$deployment" --timeout=180s >/dev/null; then
    die "deployment $deployment did not recover after restart"
  fi
done
pass_check
refresh_observer_port_forward
pass_check
status="$(admission_status)"
if ! python3 - "$status" "$webhook_lease_id" "$webhook_pod_uid" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid = sys.argv[2:4]
by_id = {lease.get("id"): lease for lease in status.get("leases", [])}
lease = by_id.get(lease_id)
if lease is None or lease.get("state") != "active" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"lease {lease_id} changed during restart: {lease}")
PY
then
  fail_check "active lease changed during gate controller and observer restart"
fi
pass_check
live="$(admission_live_leases)"
if ! python3 - "$live" "$webhook_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
ids = [lease.get("id") for lease in live.get("leases", [])]
if len(ids) != len(set(ids)):
    raise SystemExit(f"duplicate live lease ids after restart: {ids}")
if lease_id not in ids:
    raise SystemExit(f"live lease {lease_id} missing after restart: {live}")
PY
then
  fail_check "live lease view is inconsistent after restart"
fi
pass_check
assert_eq "gpu-webhook kept its Pod UID" "$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath='{.metadata.uid}')" "$webhook_pod_uid"
assert_eq "gpu-webhook kept its lease annotation" "$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}")" "$webhook_lease_id"
assert_eq "gpu-webhook kept its schedulerName" "$(kubectl -n "$NAMESPACE" get pod gpu-webhook -o jsonpath='{.spec.schedulerName}')" "gpu-reconcile-scheduler"
delete_pod_wait gpu-webhook
release_free_snapshot
if ! wait_for_live_lease_absent "$webhook_lease_id" 120; then
  die "gpu-webhook lease did not terminalize after cleanup"
fi
pass_check
end_scenario

echo "== scenario: admission_outage_fail_closed =="
begin_scenario "admission_outage_fail_closed" "lease feed outage fails closed and gated Pod keeps its gate until recovery"
original_admission_selector="$(kubectl -n "$NAMESPACE" get service "$ADMISSION_SERVICE" -o json | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin)["spec"].get("selector") or {}))')"
outage_selector_patch="$(python3 -c 'import json; print(json.dumps([{"op":"replace","path":"/spec/selector","value":{"gpu-reconcile.io/admission-outage":"true"}}]))')"
kubectl -n "$NAMESPACE" patch service "$ADMISSION_SERVICE" --type=json -p "$outage_selector_patch" >/dev/null
for _ in $(seq 1 30); do
  endpoints="$(kubectl -n "$NAMESPACE" get endpoints "$ADMISSION_SERVICE" -o jsonpath='{.subsets[*].addresses[*].ip}' 2>/dev/null || true)"
  if [ -z "$endpoints" ]; then
    break
  fi
  sleep 1
done
# Existing keep-alive connections can stay pinned to the admission Pod after a
# Service selector change. Restart the clients so the outage test exercises a
# real failed connection instead of an old pinned one.
for deployment in "$EXTENDER_DEPLOYMENT" "$GATE_DEPLOYMENT" "$OBSERVER_DEPLOYMENT"; do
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
  filter_outage_result="$(curl -fsS --max-time 20 -H 'Content-Type: application/json' \
    --data-binary @"$tmp/filter-outage.json" \
    "http://127.0.0.1:$extender_port/extender/filter" || true)"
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
if ! python3 - "$filter_outage_result" "$node_name" <<'PY'
import json, sys
result = json.loads(sys.argv[1])
node_name = sys.argv[2]
failed = result.get("FailedNodes") or {}
if failed.get(node_name) != "lease_unavailable":
    raise SystemExit(f"expected FailedNodes[{node_name!r}]=lease_unavailable, got {result}")
if result.get("NodeNames"):
    raise SystemExit(f"expected no admitted nodes during lease feed outage, got {result}")
PY
then
  fail_check "extender outage response is not fail-closed"
fi
pass_check
prioritize_code=""
for _ in $(seq 1 30); do
  prioritize_code="$(curl -sS --max-time 20 -o "$tmp/prioritize-outage.out" -w '%{http_code}' \
    -H 'Content-Type: application/json' --data-binary @"$tmp/filter-outage.json" \
    "http://127.0.0.1:$extender_port/extender/prioritize" || true)"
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-outage.yaml" >/dev/null
sleep 6
outage_node="$(kubectl -n "$NAMESPACE" get pod gpu-outage -o jsonpath='{.spec.nodeName}' 2>/dev/null || true)"
outage_gates="$(kubectl -n "$NAMESPACE" get pod gpu-outage -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
outage_lease="$(kubectl -n "$NAMESPACE" get pod gpu-outage -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
if [ -n "$outage_node" ] || [ -n "$outage_lease" ] || ! grep -Fq 'gpu-reconcile/lease-bound' <<<"$outage_gates"; then
  die "gpu-outage was not blocked by the outage: node=$outage_node lease=$outage_lease gates=$outage_gates"
fi
pass_check
restore_selector_patch="$(python3 -c 'import json,sys; print(json.dumps([{"op":"replace","path":"/spec/selector","value":json.loads(sys.argv[1])}]))' "$original_admission_selector")"
kubectl -n "$NAMESPACE" patch service "$ADMISSION_SERVICE" --type=json -p "$restore_selector_patch" >/dev/null
for _ in $(seq 1 60); do
  endpoints="$(kubectl -n "$NAMESPACE" get endpoints "$ADMISSION_SERVICE" -o jsonpath='{.subsets[*].addresses[*].ip}' 2>/dev/null || true)"
  if [ -n "$endpoints" ]; then
    break
  fi
  sleep 1
done
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-outage --timeout=120s >/dev/null; then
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
if ! python3 - "$status" "$outage_lease" "$outage_pod_uid" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid = sys.argv[2:4]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1 or matches[0].get("state") != "active" or matches[0].get("pod_uid") != pod_uid:
    raise SystemExit(f"unexpected recovered outage lease: {matches}")
PY
then
  fail_check "recovered outage lease is not active for gpu-outage"
fi
pass_check
delete_pod_wait gpu-outage
release_free_snapshot
if ! wait_for_live_lease_absent "$outage_lease" 120; then
  die "gpu-outage lease did not terminalize after cleanup"
fi
pass_check
end_scenario

echo "== scenario: succeeded_pod_complete =="
begin_scenario "succeeded_pod_complete" "terminating Succeeded Pod exercises observer /complete"
release_free_snapshot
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-succeeded.yaml" >/dev/null
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-succeeded --timeout=120s >/dev/null; then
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
release_free_snapshot
succeeded_terminal="$(wait_for_lease_state "$succeeded_lease_id" terminal 240 || true)"
assert_eq "gpu-succeeded lease reached released through observer complete" "$succeeded_terminal" "released"
complete_after="$(observer_metric_value 'lease_controller_actions_total{action="complete",outcome="ok"}')"
assert_eq "observer recorded one complete action" "$((complete_after - complete_before))" "1"
live="$(admission_live_leases)"
if ! python3 - "$live" "$succeeded_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(f"succeeded lease {lease_id!r} is still live: {live}")
PY
then
  fail_check "succeeded Pod lease is still live"
fi
pass_check
kubectl -n "$NAMESPACE" delete pod gpu-succeeded --wait=true --timeout=60s >/dev/null 2>&1 || true
end_scenario

echo "== scenario: observer_hydration_after_pod_gone =="
begin_scenario "observer_hydration_after_pod_gone" "observer restart after Pod-gone hydrates the live lease from admission"
release_blocked_snapshot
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-hydrate.yaml" >/dev/null
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-hydrate --timeout=120s >/dev/null; then
  die "gpu-hydrate was not scheduled"
fi
pass_check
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
delete_pod_wait gpu-hydrate
pass_check
if ! admission_live_leases | python3 -c 'import json, sys
live = json.load(sys.stdin)
lease_id, pod_id = sys.argv[1], sys.argv[2]
matches = [lease for lease in live.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1 or matches[0].get("pod_id") != pod_id or int(matches[0].get("pod_bound_millis") or 0) <= 0:
    raise SystemExit(f"admission GET /live-leases is missing pod_id and pod_bound_millis hydration fields for {lease_id}: {matches}")
' "$hydrate_lease_id" "${NAMESPACE}/gpu-hydrate"; then
  die "admission GET /live-leases is missing pod_id and pod_bound_millis hydration fields required by the observer"
fi
pass_check
kubectl -n "$NAMESPACE" rollout restart "deployment/${OBSERVER_DEPLOYMENT}" >/dev/null
if ! kubectl -n "$NAMESPACE" rollout status "deployment/${OBSERVER_DEPLOYMENT}" --timeout=180s >/dev/null; then
  die "observer did not restart during hydration scenario"
fi
refresh_observer_port_forward
pass_check
release_free_snapshot
hydrate_terminal="$(wait_for_lease_state "$hydrate_lease_id" terminal 240 || true)"
if [ -z "$hydrate_terminal" ]; then
  die "hydrated observer did not terminalize lease $hydrate_lease_id after release observation"
fi
pass_check
live="$(admission_live_leases)"
if ! python3 - "$live" "$hydrate_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(f"hydrated lease {lease_id!r} is still live: {live}")
PY
then
  fail_check "hydrated lease is still live"
fi
pass_check
end_scenario

echo "== scenario: admission_restart_state =="
begin_scenario "admission_restart_state" "admission restart preserves bound-pending, active, and terminal leases and capacity"
release_blocked_snapshot
restart_reserve="$tmp/admission-restart-reserve.json"
cat >"$restart_reserve" <<EOF
{"pod":{"id":"default/admission-restart","slices":1,"memory_mib":1024},"card_id":"$CARD_ID","node":"$node_name","request_id":"admission-restart-create"}
EOF
restart_reserve_code="$(admission_api_post /reserve "$owner_token" "$restart_reserve" "$tmp/admission-restart-reserve.out")"
assert_eq "admission restart reserve accepted" "$restart_reserve_code" "200"
restart_lease_id="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["lease"]["id"])' "$tmp/admission-restart-reserve.out")"
cat >"$tmp/admission-restart-bind.json" <<EOF
{"lease_id":"$restart_lease_id","pod_uid":"uid-admission-restart","request_id":"admission-restart-bind"}
EOF
restart_bind_code="$(admission_api_post /bind "$owner_token" "$tmp/admission-restart-bind.json" "$tmp/admission-restart-bind.out")"
assert_eq "admission restart bind accepted" "$restart_bind_code" "200"
if ! python3 - "$(admission_live_leases)" "$restart_lease_id" "$NAMESPACE" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id, namespace = sys.argv[2:4]
matches = [lease for lease in live.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one bound-pending lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "pending" or lease.get("pod_uid") != "uid-admission-restart":
    raise SystemExit(f"bound-pending lease mismatch: {lease}")
if lease.get("pod_id") != "default/admission-restart":
    raise SystemExit(f"bound-pending pod_id mismatch: {lease}")
if int(lease.get("pod_bound_millis") or 0) <= 0:
    raise SystemExit(f"bound-pending lease has no pod_bound_millis: {lease}")
if "transition_history" in lease:
    raise SystemExit(f"live lease leaked transition_history: {lease}")
PY
then
  fail_check "bound-pending lease is not visible before admission restart"
fi
pass_check

cat >"$tmp/admission-restart-blocked.json" <<EOF
{"pod":{"id":"default/admission-restart-blocked","slices":1,"memory_mib":512},"card_id":"$CARD_ID","node":"$node_name","request_id":"admission-restart-blocked"}
EOF
restart_blocked_code="$(admission_api_post /reserve "$owner_token" "$tmp/admission-restart-blocked.json" "$tmp/admission-restart-blocked.out")"
assert_eq "second live lease rejected by max-live-leases-per-card" "$restart_blocked_code" "409"

kubectl -n "$NAMESPACE" rollout restart "deployment/${ADMISSION_DEPLOYMENT}" >/dev/null
if ! kubectl -n "$NAMESPACE" rollout status "deployment/${ADMISSION_DEPLOYMENT}" --timeout=180s >/dev/null; then
  die "admission did not restart during bound-pending preservation scenario"
fi
refresh_admission_port_forward
pass_check
if ! python3 - "$(admission_live_leases)" "$restart_lease_id" "$NAMESPACE" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id, namespace = sys.argv[2:4]
matches = [lease for lease in live.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"bound-pending lease lost after admission restart: {live}")
lease = matches[0]
if lease.get("state") != "pending" or lease.get("pod_uid") != "uid-admission-restart":
    raise SystemExit(f"bound-pending lease changed after restart: {lease}")
if lease.get("pod_id") != "default/admission-restart" or int(lease.get("pod_bound_millis") or 0) <= 0:
    raise SystemExit(f"bound-pending identity lost after restart: {lease}")
PY
then
  fail_check "bound-pending lease did not survive admission restart"
fi
pass_check

cat >"$tmp/admission-restart-activate.json" <<EOF
{"lease_id":"$restart_lease_id","request_id":"admission-restart-activate"}
EOF
restart_activate_code="$(admission_api_post /activate "$owner_token" "$tmp/admission-restart-activate.json" "$tmp/admission-restart-activate.out")"
assert_eq "admission restart activate accepted" "$restart_activate_code" "200"
python3 - "$tmp/admission-restart-activate.out" "$restart_lease_id" <<'PY'
import json, pathlib, sys
response = json.loads(pathlib.Path(sys.argv[1]).read_text())
lease = response.get("lease", {})
if lease.get("id") != sys.argv[2] or lease.get("state") != "active":
    raise SystemExit(f"activation response = {response}")
PY
pass_check

kubectl -n "$NAMESPACE" rollout restart "deployment/${ADMISSION_DEPLOYMENT}" >/dev/null
if ! kubectl -n "$NAMESPACE" rollout status "deployment/${ADMISSION_DEPLOYMENT}" --timeout=180s >/dev/null; then
  die "admission did not restart during active preservation scenario"
fi
refresh_admission_port_forward
pass_check
if ! python3 - "$(admission_status)" "$restart_lease_id" "$NAMESPACE" "$node_name" "$CARD_ID" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, namespace, node_name, card_id = sys.argv[2:6]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"active lease lost after admission restart: {matches}")
lease = matches[0]
if lease.get("state") != "active" or lease.get("pod_uid") != "uid-admission-restart":
    raise SystemExit(f"active lease changed after restart: {lease}")
if lease.get("node") != node_name or lease.get("card_id") != card_id:
    raise SystemExit(f"active lease placement changed after restart: {lease}")
PY
then
  fail_check "active lease did not survive admission restart"
fi
pass_check
restart_blocked_active_code="$(admission_api_post /reserve "$owner_token" "$tmp/admission-restart-blocked.json" "$tmp/admission-restart-blocked.out")"
assert_eq "active lease still occupies capacity after restart" "$restart_blocked_active_code" "409"

python3 - "$tmp/admission-restart-activate.out" "$restart_lease_id" "$node_name" "$CARD_ID" >"$tmp/admission-restart-complete.json" <<'PY'
import json, pathlib, sys, time
activated = json.loads(pathlib.Path(sys.argv[1]).read_text())
lease_id, node_name, card_id = sys.argv[2:5]
lease = activated.get("lease", {})
activation = int(lease.get("activation_millis") or lease.get("start_millis") or 0)
observed = max(activation, int(time.time() * 1000) - 500)
print(json.dumps({
    "lease_id": lease_id,
    "request_id": "admission-restart-complete",
    "terminal_evidence": {
        "pod_gone": True,
        "device_released": True,
        "observed_at_millis": observed,
        "pod_gone_at_millis": observed,
        "device_released_at_millis": observed,
        "lease_id": lease_id,
        "pod_uid": "uid-admission-restart",
        "card_id": card_id,
        "node": node_name,
    },
}))
PY
restart_complete_code="$(admission_api_post /complete "$observer_token" "$tmp/admission-restart-complete.json" "$tmp/admission-restart-complete.out")"
assert_eq "admission restart complete accepted" "$restart_complete_code" "200"

kubectl -n "$NAMESPACE" rollout restart "deployment/${ADMISSION_DEPLOYMENT}" >/dev/null
if ! kubectl -n "$NAMESPACE" rollout status "deployment/${ADMISSION_DEPLOYMENT}" --timeout=180s >/dev/null; then
  die "admission did not restart during terminal preservation scenario"
fi
refresh_admission_port_forward
pass_check
if ! python3 - "$(admission_status)" "$restart_lease_id" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id = sys.argv[2]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"terminal lease lost after admission restart: {matches}")
lease = matches[0]
if lease.get("state") != "released":
    raise SystemExit(f"terminal lease state changed after restart: {lease}")
PY
then
  fail_check "terminal lease did not survive admission restart"
fi
pass_check
if ! python3 - "$(admission_status)" "$restart_lease_id" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id = sys.argv[2]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"terminal lease lost after admission restart: {matches}")
lease = matches[0]
history = lease.get("transition_history")
expected = [
    (1, None, "pending", "reserve", "admission-restart-create"),
    (2, "pending", "active", "activate", "admission-restart-activate"),
    (3, "active", "released", "complete", "admission-restart-complete"),
]
if not isinstance(history, list) or len(history) != len(expected):
    raise SystemExit(f"terminal lease transition_history is not the complete chain: {lease}")
for index, (sequence, from_state, to_state, operation, request_id) in enumerate(expected):
    entry = history[index]
    if (entry.get("sequence") != sequence or entry.get("from_state") != from_state or
            entry.get("to_state") != to_state or entry.get("operation") != operation or
            entry.get("request_id") != request_id):
        raise SystemExit(
            f"transition_history[{index}] = {entry}, want {sequence}/{from_state}/{to_state}/{operation}/{request_id}"
        )
times = [entry.get("at_millis") for entry in history]
if any(not isinstance(value, int) for value in times) or times != sorted(times) or times[0] < int(lease.get("start_millis", 0)):
    raise SystemExit(f"transition_history timestamps are not monotonic from start_millis: {times}")
PY
then
  fail_check "terminal lease transition history is not the complete reserve-activate-complete chain after restart"
fi
pass_check
live="$(admission_live_leases)"
if ! python3 - "$live" "$restart_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(f"terminal lease {lease_id!r} is still live: {live}")
PY
then
  fail_check "terminal lease is still live after admission restart"
fi
pass_check

cat >"$tmp/admission-restart-capacity.json" <<EOF
{"pod":{"id":"default/admission-restart-capacity","slices":1,"memory_mib":512},"card_id":"$CARD_ID","node":"$node_name","request_id":"admission-restart-capacity"}
EOF
restart_capacity_code="$(admission_api_post /reserve "$owner_token" "$tmp/admission-restart-capacity.json" "$tmp/admission-restart-capacity.out")"
assert_eq "capacity returned after terminal lease survives admission restart" "$restart_capacity_code" "200"
restart_capacity_lease_id="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["lease"]["id"])' "$tmp/admission-restart-capacity.out")"
cat >"$tmp/admission-restart-cleanup.json" <<EOF
{"lease_id":"$restart_capacity_lease_id","request_id":"admission-restart-cleanup"}
EOF
restart_cleanup_code="$(admission_api_post /unreserve "$owner_token" "$tmp/admission-restart-cleanup.json" "$tmp/admission-restart-cleanup.out")"
assert_eq "restart capacity probe lease cleaned up" "$restart_cleanup_code" "200"
end_scenario

echo "== scenario: persistent_journal =="
begin_scenario "persistent_journal" "admission journal uses persistent storage and survives admission restart"
ADMISSION_JSON="$(deployment_json "$ADMISSION_DEPLOYMENT")"
journal_info="$(DEPLOYMENT_JSON="$ADMISSION_JSON" python3 - <<'PY'
import json
import os

deployment = json.loads(os.environ["DEPLOYMENT_JSON"])
pod_spec = deployment["spec"]["template"]["spec"]
containers = pod_spec.get("containers", [])
journal_path = ""
for container in containers:
    for key in ("args",):
        tokens = [str(value) for value in container.get(key) or []]
        for index, token in enumerate(tokens):
            if token.startswith("-journal="):
                journal_path = token.split("=", 1)[1]
            elif token == "-journal" and index + 1 < len(tokens):
                journal_path = tokens[index + 1]
if not journal_path:
    raise SystemExit("admission deployment has no -journal arg")
mount_path = ""
mount_name = ""
for container in containers:
    for mount in container.get("volumeMounts", []) or []:
        path = mount.get("mountPath", "")
        if journal_path == path or journal_path.startswith(path.rstrip("/") + "/"):
            if len(path) > len(mount_path):
                mount_path = path
                mount_name = mount.get("name", "")
if not mount_name:
    raise SystemExit(f"no volume mount covers journal path {journal_path}")
volume = {}
for item in pod_spec.get("volumes", []) or []:
    if item.get("name") == mount_name:
        volume = item
        break
kind = ""
backing = ""
if "persistentVolumeClaim" in volume:
    kind = "persistentVolumeClaim"
    backing = volume["persistentVolumeClaim"].get("claimName", "")
elif "hostPath" in volume:
    kind = "hostPath"
    backing = volume["hostPath"].get("path", "")
else:
    raise SystemExit(f"journal volume {mount_name} is not persistent: {volume}")
relative = journal_path[len(mount_path.rstrip("/")):].lstrip("/")
host_file = ""
if kind == "hostPath":
    host_file = backing.rstrip("/") + "/" + relative
print(f"KIND={kind}")
print(f"BACKING={backing}")
print(f"JOURNAL_PATH={journal_path}")
print(f"MOUNT_PATH={mount_path}")
print(f"HOST_FILE={host_file}")
PY
)"
journal_kind=""
journal_backing=""
journal_path=""
journal_mount=""
journal_host_file=""
while IFS='=' read -r key value; do
  case "$key" in
    KIND) journal_kind="$value" ;;
    BACKING) journal_backing="$value" ;;
    JOURNAL_PATH) journal_path="$value" ;;
    MOUNT_PATH) journal_mount="$value" ;;
    HOST_FILE) journal_host_file="$value" ;;
  esac
done <<<"$journal_info"
if [ -z "$journal_kind" ]; then
  die "could not determine admission journal persistence"
fi
pass_check
if [ "$journal_kind" = "hostPath" ] || [ "$journal_kind" = "persistentVolumeClaim" ]; then
  pass_check
else
  fail_check "journal backing kind is $journal_kind, want hostPath or persistentVolumeClaim"
fi

cat >"$tmp/journal-marker-reserve.json" <<EOF
{"pod":{"id":"default/journal-marker","slices":1,"memory_mib":512},"card_id":"$CARD_ID","node":"$node_name","request_id":"journal-marker-create"}
EOF
journal_reserve_code="$(admission_api_post /reserve "$owner_token" "$tmp/journal-marker-reserve.json" "$tmp/journal-marker-reserve.out")"
assert_eq "journal marker reserve accepted" "$journal_reserve_code" "200"
journal_lease_id="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["lease"]["id"])' "$tmp/journal-marker-reserve.out")"
cat >"$tmp/journal-marker-bind.json" <<EOF
{"lease_id":"$journal_lease_id","pod_uid":"uid-journal-marker","request_id":"journal-marker-bind"}
EOF
journal_bind_code="$(admission_api_post /bind "$owner_token" "$tmp/journal-marker-bind.json" "$tmp/journal-marker-bind.out")"
assert_eq "journal marker bind accepted" "$journal_bind_code" "200"
cat >"$tmp/journal-marker-activate.json" <<EOF
{"lease_id":"$journal_lease_id","request_id":"journal-marker-activate"}
EOF
journal_activate_code="$(admission_api_post /activate "$owner_token" "$tmp/journal-marker-activate.json" "$tmp/journal-marker-activate.out")"
assert_eq "journal marker activate accepted" "$journal_activate_code" "200"
python3 - "$tmp/journal-marker-activate.out" "$journal_lease_id" "$node_name" "$CARD_ID" >"$tmp/journal-marker-complete.json" <<'PY'
import json, pathlib, sys, time
activated = json.loads(pathlib.Path(sys.argv[1]).read_text())
lease_id, node_name, card_id = sys.argv[2:5]
lease = activated.get("lease", {})
activation = int(lease.get("activation_millis") or lease.get("start_millis") or 0)
observed = max(activation, int(time.time() * 1000) - 500)
print(json.dumps({
    "lease_id": lease_id,
    "request_id": "journal-marker-complete",
    "terminal_evidence": {
        "pod_gone": True,
        "device_released": True,
        "observed_at_millis": observed,
        "pod_gone_at_millis": observed,
        "device_released_at_millis": observed,
        "lease_id": lease_id,
        "pod_uid": "uid-journal-marker",
        "card_id": card_id,
        "node": node_name,
    },
}))
PY
journal_complete_code="$(admission_api_post /complete "$observer_token" "$tmp/journal-marker-complete.json" "$tmp/journal-marker-complete.out")"
assert_eq "journal marker complete accepted" "$journal_complete_code" "200"

if [ "$journal_kind" = "hostPath" ]; then
  journal_file="$journal_host_file"
  if [ -z "$journal_file" ]; then
    journal_file="$journal_backing"
  fi
  if docker exec "$node_name" test -s "$journal_file" >/dev/null 2>&1; then
    pass_check
  else
    fail_check "hostPath journal file $journal_file is missing or empty"
  fi
else
  if kubectl -n "$NAMESPACE" get pvc "$journal_backing" >/dev/null 2>&1; then
    pass_check
  else
    fail_check "journal PersistentVolumeClaim $journal_backing is missing"
  fi
fi

kubectl -n "$NAMESPACE" rollout restart "deployment/${ADMISSION_DEPLOYMENT}" >/dev/null
if ! kubectl -n "$NAMESPACE" rollout status "deployment/${ADMISSION_DEPLOYMENT}" --timeout=180s >/dev/null; then
  die "admission did not restart during persistent journal scenario"
fi
refresh_admission_port_forward
pass_check
if ! python3 - "$(admission_status)" "$journal_lease_id" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id = sys.argv[2]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1 or matches[0].get("state") != "released":
    raise SystemExit(f"terminal journal marker lost after restart: {matches}")
PY
then
  fail_check "persistent journal did not retain the terminal lease across restart"
fi
pass_check
live="$(admission_live_leases)"
if ! python3 - "$live" "$journal_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
if any(lease.get("id") == lease_id for lease in live.get("leases", [])):
    raise SystemExit(f"terminal journal marker {lease_id!r} is still live: {live}")
PY
then
  fail_check "terminal journal marker is still live"
fi
pass_check
end_scenario

echo "== scenario: collector_fixture_telemetry =="
begin_scenario "collector_fixture_telemetry" "collector image fixture feed supplies shared telemetry with declared provenance and device identity"
feed_json="$(kubectl -n "$NAMESPACE" get deployment active-loop-telemetry-feed -o json)"
if ! FEED_JSON="$feed_json" COLLECTOR_IMAGE="$COLLECTOR_IMAGE" TELEMETRY_MOUNT_PATH="$TELEMETRY_MOUNT_PATH" python3 - <<'PY'
import json
import os

deployment = json.loads(os.environ["FEED_JSON"])
text = json.dumps(deployment)
assert os.environ["COLLECTOR_IMAGE"] in text, "fixture feed is not using the collector image"
assert os.environ["TELEMETRY_MOUNT_PATH"] in text, "fixture feed does not mount the shared telemetry directory"
PY
then
  fail_check "telemetry fixture feed is not wired to the collector image and shared telemetry mount"
fi
pass_check

if ! wait_for_telemetry_snapshot 60; then
  die "telemetry fixture snapshot is not fresh or valid for the collector fixture scenario"
fi
snapshot_json="$(docker exec "$node_name" cat "$TELEMETRY_HOST_PATH/snapshot.json")"
if ! SNAPSHOT_JSON="$snapshot_json" CARD_ID="$CARD_ID" NODE_NAME="$node_name" python3 - <<'PY'
import json
import os
import time

snapshot = json.loads(os.environ["SNAPSHOT_JSON"])
cards = snapshot.get("cards", [])
if len(cards) != 1:
    raise SystemExit(f"expected one fixture card, found {cards}")
card = cards[0]
if card.get("id") != os.environ["CARD_ID"] or card.get("node") != os.environ["NODE_NAME"]:
    raise SystemExit(f"fixture card identity mismatch: {card}")
if not card.get("uuid") or not card.get("pci_address"):
    raise SystemExit(f"fixture card UUID/PCI identity missing: {card}")
if card.get("declared_source") != "static-capacity":
    raise SystemExit(f"fixture declared_source mismatch: {card}")
if card.get("declared_free_mib") != 24576 or card.get("free_mib") != 24576:
    raise SystemExit(f"fixture free capacity mismatch: {card}")
if int(card.get("declared_sampled_at_millis") or 0) != 0:
    raise SystemExit(f"static-capacity fixture must not carry a declared timestamp: {card}")
sampled = int(card.get("sampled_at_millis") or snapshot.get("sampled_at_millis") or 0)
now_ms = int(time.time() * 1000)
if sampled <= 0 or now_ms - sampled > 60000:
    raise SystemExit(f"fixture snapshot is stale or missing a timestamp: sampled={sampled} now={now_ms}")
PY
then
  fail_check "fixture telemetry snapshot is missing declared provenance, identity, or freshness"
fi
pass_check

if ! curl -fsS "http://127.0.0.1:$admission_port/readyz" >/dev/null 2>&1; then
  die "admission readiness does not accept the fixture telemetry source"
fi
pass_check
if ! curl -fsS "http://127.0.0.1:$extender_port/readyz" >/dev/null 2>&1; then
  die "extender readiness does not accept the fixture telemetry source"
fi
pass_check
release_json="$(docker exec "$node_name" cat "$TELEMETRY_HOST_PATH/release-snapshot.json")"
if ! RELEASE_JSON="$release_json" CARD_ID="$CARD_ID" python3 - <<'PY'
import json
import os

snapshot = json.loads(os.environ["RELEASE_JSON"])
card = snapshot.get("cards", [{}])[0]
if card.get("id") != os.environ["CARD_ID"]:
    raise SystemExit(f"release snapshot card mismatch: {card}")
if card.get("declared_source") != "static-capacity":
    raise SystemExit(f"release snapshot declared_source mismatch: {card}")
PY
then
  fail_check "release snapshot does not carry the declared source on the shared telemetry volume"
fi
pass_check
end_scenario

echo "== scenario: unsatisfiable_unscheduled_timeout =="
begin_scenario "unsatisfiable_unscheduled_timeout" "unsatisfiable Pod triggers unscheduled timeout, evidence-gated release, and capacity reuse"
release_blocked_snapshot
unsat_blocked_baseline="$(observer_metric_value 'lease_controller_evidence_blocked_total{action="abort",reason="device_release_unconfirmed"}')"
cat >"$tmp/pod-unsatisfiable.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-unsatisfiable
  annotations:
    gpu-reconcile/memory-mib: "1024"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  nodeSelector:
    gpu-reconcile.io/unschedulable: "true"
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-unsatisfiable.yaml" >/dev/null
unsat_lease_id=""
for _ in $(seq 1 120); do
  unsat_gates="$(kubectl -n "$NAMESPACE" get pod gpu-unsatisfiable -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
  unsat_lease_id="$(kubectl -n "$NAMESPACE" get pod gpu-unsatisfiable -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
  if [ -z "$unsat_gates" ] && [ -n "$unsat_lease_id" ]; then
    break
  fi
  sleep 1
done
if [ -z "$unsat_lease_id" ]; then
  die "gpu-unsatisfiable did not acquire an active lease before scheduling failed"
fi
pass_check
unsat_node="$(kubectl -n "$NAMESPACE" get pod gpu-unsatisfiable -o jsonpath='{.spec.nodeName}' 2>/dev/null || true)"
if [ -n "$unsat_node" ]; then
  die "gpu-unsatisfiable was bound to $unsat_node despite the unsatisfiable nodeSelector"
fi
pass_check
unsat_state="$(wait_for_lease_state "$unsat_lease_id" active 60 || true)"
assert_eq "gpu-unsatisfiable lease is active while unscheduled" "$unsat_state" "active"

if ! wait_for_pod_absent gpu-unsatisfiable 120; then
  die "gate controller did not delete gpu-unsatisfiable after the unscheduled timeout"
fi
pass_check
if ! python3 - "$(admission_status)" "$unsat_lease_id" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id = sys.argv[2]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1 or matches[0].get("state") != "active":
    raise SystemExit(f"unscheduled timeout released lease before evidence: {matches}")
PY
then
  fail_check "unscheduled timeout leased capacity before evidence-gated release"
fi
pass_check
if ! wait_for_observer_blocked_increase abort device_release_unconfirmed "$unsat_blocked_baseline" 120; then
  die "observer did not block unscheduled-timeout release without device release evidence"
fi
pass_check
cat >"$tmp/unsat-blocked-reserve.json" <<EOF
{"pod":{"id":"default/unsat-blocked","slices":1,"memory_mib":512},"card_id":"$CARD_ID","node":"$node_name","request_id":"unsat-blocked"}
EOF
unsat_blocked_code="$(admission_api_post /reserve "$owner_token" "$tmp/unsat-blocked-reserve.json" "$tmp/unsat-blocked-reserve.out")"
assert_eq "timed-out lease still occupies capacity until release evidence" "$unsat_blocked_code" "409"

release_free_snapshot
unsat_terminal="$(wait_for_lease_state "$unsat_lease_id" terminal 180 || true)"
if [ -z "$unsat_terminal" ]; then
  die "timed-out lease did not reach a terminal state after device release evidence"
fi
pass_check
if ! wait_for_live_lease_absent "$unsat_lease_id" 60; then
  die "timed-out lease is still live after terminal evidence"
fi
pass_check
cat >"$tmp/pod-unsat-reuse.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-unsat-reuse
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-unsat-reuse.yaml" >/dev/null
if ! kubectl -n "$NAMESPACE" wait --for=condition=PodScheduled pod/gpu-unsat-reuse --timeout=120s >/dev/null; then
  die "gpu-unsat-reuse was not scheduled after capacity return"
fi
pass_check
unsat_reuse_lease_id=""
for _ in $(seq 1 60); do
  reuse_gates="$(kubectl -n "$NAMESPACE" get pod gpu-unsat-reuse -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
  unsat_reuse_lease_id="$(kubectl -n "$NAMESPACE" get pod gpu-unsat-reuse -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
  if [ -z "$reuse_gates" ] && [ -n "$unsat_reuse_lease_id" ]; then
    break
  fi
  sleep 1
done
if [ -n "$reuse_gates" ] || [ -z "$unsat_reuse_lease_id" ]; then
  die "gpu-unsat-reuse did not clear its gate and record a lease annotation"
fi
if [ "$unsat_reuse_lease_id" = "$unsat_lease_id" ]; then
  die "gpu-unsat-reuse reused the timed-out lease ID"
fi
pass_check
delete_pod_wait gpu-unsat-reuse
release_free_snapshot
if ! wait_for_live_lease_absent "$unsat_reuse_lease_id" 120; then
  die "gpu-unsat-reuse lease did not terminalize after cleanup"
fi
pass_check
end_scenario

echo "== scenario: observer_direct_pod_gone =="
begin_scenario "observer_direct_pod_gone" "observer confirms Pod-gone by direct API UID comparison after same-name replacement"
release_blocked_snapshot
cat >"$tmp/pod-direct.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-direct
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-direct.yaml" >/dev/null
if ! wait_for_pod_scheduled gpu-direct 120; then
  die "gpu-direct was not scheduled"
fi
pass_check
if ! direct_lease_id="$(wait_for_pod_lease_ready gpu-direct 120)"; then
  die "gpu-direct does not have a lease annotation and cleared scheduling gate"
fi
pass_check
if ! direct_old_uid="$(wait_for_pod_uid gpu-direct 60)"; then
  die "gpu-direct has no original Pod UID"
fi
direct_blocked_baseline="$(observer_metric_value 'lease_controller_evidence_blocked_total{action="abort",reason="device_release_unconfirmed"}')"
delete_pod_wait gpu-direct
pass_check
if ! wait_for_observer_blocked_increase abort device_release_unconfirmed "$direct_blocked_baseline" 120; then
  die "observer did not record blocked release after direct Pod deletion"
fi
pass_check

cat >"$tmp/pod-direct-replacement.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-direct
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-direct-replacement.yaml" >/dev/null
if ! direct_new_uid="$(wait_for_replacement_pod_uid gpu-direct "$direct_old_uid" 60)"; then
  die "replacement gpu-direct Pod did not receive a distinct UID from $direct_old_uid"
fi
pass_check
if [ -n "$(kubectl -n "$NAMESPACE" get pod gpu-direct -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)" ]; then
  die "replacement gpu-direct Pod unexpectedly received a lease annotation"
fi
pass_check

release_free_snapshot
direct_terminal="$(wait_for_lease_state "$direct_lease_id" terminal 180 || true)"
if [ -z "$direct_terminal" ]; then
  die "observer did not terminalize the removed Pod lease after release evidence despite same-name replacement"
fi
pass_check
if ! wait_for_live_lease_absent "$direct_lease_id" 60; then
  die "direct Pod-gone lease is still live after terminal evidence"
fi
pass_check
if [ "$(kubectl -n "$NAMESPACE" get pod gpu-direct -o jsonpath='{.metadata.uid}')" != "$direct_new_uid" ]; then
  die "replacement gpu-direct Pod was changed by observer cleanup"
fi
pass_check
delete_pod_wait gpu-direct
pass_check

observer_sa="$(kubectl -n "$NAMESPACE" get deployment "$OBSERVER_DEPLOYMENT" -o jsonpath='{.spec.template.spec.serviceAccountName}')"
if [ -z "$observer_sa" ]; then
  die "observer deployment has no service account"
fi
can_get="$(kubectl auth can-i get pods -n "$NAMESPACE" --as="system:serviceaccount:${NAMESPACE}:${observer_sa}" 2>/dev/null || true)"
assert_eq "observer service account can GET pods for direct Pod-gone confirmation" "$can_get" "yes"
end_scenario

echo "== scenario: crash_after_reserve_before_bind =="
begin_scenario "crash_after_reserve_before_bind" "synthetic gate controller crash after direct reserve is replayed before bind and scheduling"
release_blocked_snapshot

if ! kubectl -n "$NAMESPACE" scale "deployment/${GATE_DEPLOYMENT}" --replicas=0 >/dev/null; then
  die "could not scale down the gate controller to simulate a crash after reserve"
fi
if ! wait_for_pods_label_absent "app.kubernetes.io/component=lease-gate-controller" 120; then
  die "gate controller Pods did not terminate after scale down"
fi
pass_check

cat >"$tmp/pod-crash-reserve.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-crash-reserve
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-crash-reserve.yaml" >/dev/null
if ! crash_pod_uid="$(wait_for_pod_uid gpu-crash-reserve 60)"; then
  die "gpu-crash-reserve has no Pod UID"
fi
crash_gates="$(kubectl -n "$NAMESPACE" get pod gpu-crash-reserve -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
crash_annotation="$(kubectl -n "$NAMESPACE" get pod gpu-crash-reserve -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
if [ -n "$crash_annotation" ] || ! grep -Fq 'gpu-reconcile/lease-bound' <<<"$crash_gates"; then
  die "gpu-crash-reserve was unexpectedly enrolled while the gate controller was stopped"
fi
pass_check

crash_request_id="$(python3 - "$crash_pod_uid" "$node_name" "$CARD_ID" <<'PY'
import hashlib
import sys

uid, node, card = sys.argv[1:4]
digest = hashlib.sha256(("lease-gate\x00" + uid + "\x00" + node + "\x00" + card).encode()).hexdigest()
print("lease-gate-" + digest[:32])
PY
)"
cat >"$tmp/crash-reserve.json" <<EOF
{"pod":{"id":"$NAMESPACE/gpu-crash-reserve","slices":1,"memory_mib":1024},"card_id":"$CARD_ID","node":"$node_name","request_id":"$crash_request_id"}
EOF
crash_reserve_code="$(admission_api_post /reserve "$owner_token" "$tmp/crash-reserve.json" "$tmp/crash-reserve.out")"
assert_eq "synthetic paused reserve accepted" "$crash_reserve_code" "200"
crash_lease_id="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["lease"]["id"])' "$tmp/crash-reserve.out")"
if ! python3 - "$(admission_status)" "$(admission_live_leases)" "$crash_lease_id" "$crash_pod_uid" <<'PY'
import json
import sys

status = json.loads(sys.argv[1])
live = json.loads(sys.argv[2])
lease_id, pod_uid = sys.argv[3:5]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one reserved lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "pending" or lease.get("pod_uid"):
    raise SystemExit(f"reserved lease is not unbound pending: {lease}")
live_matches = [lease for lease in live.get("leases", []) if lease.get("id") == lease_id]
if len(live_matches) != 1 or live_matches[0].get("state") != "pending" or live_matches[0].get("pod_uid"):
    raise SystemExit(f"live-leases does not show the unbound pending reservation: {live_matches}")
PY
then
  fail_check "reserved lease is not pending and unbound before gate controller recovery"
fi
pass_check

if ! kubectl -n "$NAMESPACE" scale "deployment/${GATE_DEPLOYMENT}" --replicas=1 >/dev/null; then
  die "could not scale the gate controller back up"
fi
if ! wait_for_deployment_rollout "$GATE_DEPLOYMENT" 180; then
  die "gate controller did not become ready after restart"
fi
pass_check

if ! wait_for_pod_scheduled gpu-crash-reserve 180; then
  die "gpu-crash-reserve was not scheduled after gate controller recovery"
fi
pass_check
if ! crash_recovered_lease_id="$(wait_for_pod_lease_ready gpu-crash-reserve 120)"; then
  die "gpu-crash-reserve has no recovered lease annotation and cleared scheduling gate"
fi
assert_eq "recovered gate controller reused the reserved pending lease" "$crash_recovered_lease_id" "$crash_lease_id"
crash_pod_uid_after="$(kubectl -n "$NAMESPACE" get pod gpu-crash-reserve -o jsonpath='{.metadata.uid}')"
assert_eq "gpu-crash-reserve kept its Pod UID across recovery" "$crash_pod_uid_after" "$crash_pod_uid"
if ! python3 - "$(admission_status)" "$crash_lease_id" "$crash_pod_uid" "$NAMESPACE/gpu-crash-reserve" "$node_name" "$CARD_ID" <<'PY'
import json
import sys

status = json.loads(sys.argv[1])
lease_id, pod_uid, pod_id, node_name, card_id = sys.argv[2:7]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one recovered lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "active" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"recovered lease is not active for the Pod: {lease}")
if lease.get("pod_id") != pod_id or lease.get("node") != node_name or lease.get("card_id") != card_id:
    raise SystemExit(f"recovered lease identity changed: {lease}")
if lease.get("slices") != 1 or lease.get("memory_mib") != 1024:
    raise SystemExit(f"recovered lease commitment changed: {lease}")
pod_leases = [item for item in status.get("leases", []) if item.get("pod_id") == pod_id]
if len(pod_leases) != 1:
    raise SystemExit(f"recovery created duplicate leases for {pod_id}: {pod_leases}")
PY
then
  fail_check "recovered lease is not active with a single lease identity for the Pod"
fi
pass_check

crash_blocked_baseline="$(observer_metric_value 'lease_controller_evidence_blocked_total{action="abort",reason="device_release_unconfirmed"}')"
delete_pod_wait gpu-crash-reserve
if ! wait_for_observer_blocked_increase abort device_release_unconfirmed "$crash_blocked_baseline" 120; then
  die "observer did not record blocked evidence after the recovered Pod was deleted"
fi
pass_check
release_free_snapshot
if ! wait_for_live_lease_absent "$crash_lease_id" 120; then
  die "recovered lease did not terminalize after cleanup"
fi
pass_check
end_scenario

echo "== scenario: bound_pending_unscheduled_timeout =="
begin_scenario "bound_pending_unscheduled_timeout" "synthetic bound-pending lease timeout is measured from the Pod bind time, not the reservation start"
release_blocked_snapshot
bound_blocked_baseline="$(observer_metric_value 'lease_controller_evidence_blocked_total{action="abort",reason="device_release_unconfirmed"}')"
if ! bound_timeout_millis="$(gate_unscheduled_timeout_millis)"; then
  die "could not read the gate controller unscheduled timeout"
fi
if ! [[ "$bound_timeout_millis" =~ ^[0-9]+$ ]] || [ "$bound_timeout_millis" -le 0 ]; then
  die "invalid gate controller unscheduled timeout milliseconds: $bound_timeout_millis"
fi
bound_timeout_seconds=$(( (bound_timeout_millis + 999) / 1000 ))

cat >"$tmp/pod-bound-pending-timeout.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-bound-pending-timeout
  annotations:
    gpu-reconcile/memory-mib: "1024"
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  nodeSelector:
    gpu-reconcile.io/unschedulable: "true"
  containers:
    - name: app
      image: $WORKLOAD_IMAGE
      resources:
        requests:
          nvidia.com/gpu: "1"
        limits:
          nvidia.com/gpu: "1"
EOF
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-bound-pending-timeout.yaml" >/dev/null
if ! bound_pending_pod_uid="$(wait_for_pod_uid gpu-bound-pending-timeout 60)"; then
  die "gpu-bound-pending-timeout has no Pod UID"
fi
cat >"$tmp/bound-pending-start.json" <<EOF
{"pod":{"id":"$NAMESPACE/gpu-bound-pending-timeout","slices":1,"memory_mib":1024},"card_id":"$CARD_ID","node":"$node_name","request_id":"bound-pending-start"}
EOF
bound_pending_reserve_code="$(admission_api_post /reserve "$owner_token" "$tmp/bound-pending-start.json" "$tmp/bound-pending-start.out")"
assert_eq "bound-pending reservation accepted" "$bound_pending_reserve_code" "200"
bound_pending_lease_id="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["lease"]["id"])' "$tmp/bound-pending-start.out")"
bound_pending_start_millis="$(python3 -c 'import json,sys; print(int(json.load(open(sys.argv[1]))["lease"]["start_millis"]))' "$tmp/bound-pending-start.out")"

bound_pending_bind_after_ms=$((bound_pending_start_millis + bound_timeout_millis + 2000))
if ! wait_until_epoch_millis "$bound_pending_bind_after_ms" "$((bound_timeout_seconds + 15))"; then
  die "could not wait beyond the reservation-start timeout before binding the lease"
fi
pass_check
if ! kubectl -n "$NAMESPACE" get pod gpu-bound-pending-timeout >/dev/null 2>&1; then
  die "gpu-bound-pending-timeout was deleted before the lease was bound"
fi
pass_check

cat >"$tmp/bound-pending-bind.json" <<EOF
{"lease_id":"$bound_pending_lease_id","pod_uid":"$bound_pending_pod_uid","request_id":"bound-pending-bind"}
EOF
bound_pending_bind_code="$(admission_api_post /bind "$owner_token" "$tmp/bound-pending-bind.json" "$tmp/bound-pending-bind.out")"
assert_eq "bound-pending bind accepted" "$bound_pending_bind_code" "200"
if ! bound_pending_bound_millis="$(python3 - "$tmp/bound-pending-bind.out" "$bound_pending_start_millis" "$bound_timeout_millis" "$bound_pending_pod_uid" <<'PY'
import json
import pathlib
import sys

response = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
start_millis = int(sys.argv[2])
timeout_millis = int(sys.argv[3])
pod_uid = sys.argv[4]
lease = response.get("lease", {})
if lease.get("state") != "pending" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"bind response is not pending for the Pod: {response}")
bound_millis = int(lease.get("pod_bound_millis") or 0)
if bound_millis <= 0 or bound_millis < start_millis + timeout_millis:
    raise SystemExit(
        f"bind time {bound_millis} is not beyond reservation start {start_millis} + timeout {timeout_millis}"
    )
print(bound_millis)
PY
)"; then
  fail_check "bound-pending bind response does not show a bind time beyond the reservation-start timeout"
fi
pass_check

bound_pending_persist_seconds=5
for _ in $(seq 1 "$bound_pending_persist_seconds"); do
  if ! kubectl -n "$NAMESPACE" get pod gpu-bound-pending-timeout >/dev/null 2>&1; then
    die "gpu-bound-pending-timeout was deleted before the bind-time unscheduled timeout elapsed"
  fi
  sleep 1
done
if ! python3 - "$(admission_live_leases)" "$bound_pending_lease_id" "$bound_pending_pod_uid" "$bound_pending_bound_millis" <<'PY'
import json
import sys

live = json.loads(sys.argv[1])
lease_id, pod_uid, bound_millis = sys.argv[2:5]
matches = [lease for lease in live.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one live bound-pending lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "pending" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"bound-pending lease changed before bind-time timeout: {lease}")
if int(lease.get("pod_bound_millis") or 0) != int(bound_millis):
    raise SystemExit(f"live lease lost pod_bound_millis {bound_millis}: {lease}")
PY
then
  fail_check "bound-pending lease is not live with pod_bound_millis after the persistence window"
fi
pass_check

if ! wait_for_pod_absent gpu-bound-pending-timeout "$((bound_timeout_seconds + 30))"; then
  die "gate controller did not delete gpu-bound-pending-timeout after the bind-time unscheduled timeout"
fi
pass_check
bound_pending_deleted_observed_ms="$(python3 -c 'import time; print(int(time.time() * 1000))')"
if ! python3 - "$bound_pending_bound_millis" "$bound_timeout_millis" "$bound_pending_deleted_observed_ms" <<'PY'
import sys

bound_millis = int(sys.argv[1])
timeout_millis = int(sys.argv[2])
observed_millis = int(sys.argv[3])
if observed_millis + 1500 < bound_millis + timeout_millis:
    raise SystemExit(
        f"Pod deletion was observed at {observed_millis}, before bind time {bound_millis} + timeout {timeout_millis}"
    )
PY
then
  fail_check "bound-pending Pod was deleted before pod_bound_millis + unscheduled_timeout"
fi
pass_check
if ! python3 - "$(admission_live_leases)" "$bound_pending_lease_id" "$bound_pending_pod_uid" "$bound_pending_bound_millis" <<'PY'
import json
import sys

live = json.loads(sys.argv[1])
lease_id, pod_uid, bound_millis = sys.argv[2:5]
matches = [lease for lease in live.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected bound-pending lease {lease_id!r} to stay live after timeout: {matches}")
lease = matches[0]
if lease.get("state") != "pending" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"timed-out bound-pending lease changed state: {lease}")
if int(lease.get("pod_bound_millis") or 0) != int(bound_millis):
    raise SystemExit(f"timed-out lease lost pod_bound_millis {bound_millis}: {lease}")
PY
then
  fail_check "timed-out bound-pending lease did not stay live pending until evidence"
fi
pass_check
cat >"$tmp/bound-pending-blocked-reserve.json" <<EOF
{"pod":{"id":"default/bound-pending-blocked","slices":1,"memory_mib":512},"card_id":"$CARD_ID","node":"$node_name","request_id":"bound-pending-blocked"}
EOF
bound_pending_blocked_code="$(admission_api_post /reserve "$owner_token" "$tmp/bound-pending-blocked-reserve.json" "$tmp/bound-pending-blocked-reserve.out")"
assert_eq "timed-out bound-pending lease still occupies capacity" "$bound_pending_blocked_code" "409"
if ! wait_for_observer_blocked_increase abort device_release_unconfirmed "$bound_blocked_baseline" 120; then
  die "observer did not record blocked evidence for the timed-out bound-pending lease"
fi
pass_check
release_free_snapshot
bound_pending_terminal="$(wait_for_lease_state "$bound_pending_lease_id" terminal 180 || true)"
if [ -z "$bound_pending_terminal" ]; then
  die "timed-out bound-pending lease did not terminalize after release evidence"
fi
pass_check
if ! wait_for_live_lease_absent "$bound_pending_lease_id" 60; then
  die "bound-pending lease is still live after terminal evidence"
fi
pass_check
end_scenario

echo "== scenario: finalizer_stuck_pod_keeps_lease =="
begin_scenario "finalizer_stuck_pod_keeps_lease" "finalizer-stuck Running terminating Pod keeps its active lease and capacity until API-confirmed gone"
release_free_snapshot
finalizer_blocked_baseline="$(observer_metric_value 'lease_controller_evidence_blocked_total{action="abort",reason="device_release_unconfirmed"}')"
cat >"$tmp/pod-finalizer.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-finalizer
  annotations:
    gpu-reconcile/memory-mib: "1024"
  finalizers:
    - gpu-reconcile.io/e2e-finalizer-hold
spec:
  schedulerName: gpu-reconcile-scheduler
  restartPolicy: Never
  terminationGracePeriodSeconds: 60
  schedulingGates:
    - name: gpu-reconcile/lease-bound
  containers:
    - name: app
      image: $COLLECTOR_IMAGE
      imagePullPolicy: IfNotPresent
      command:
        - /bin/sh
        - -c
        - "trap '' TERM INT; while true; do sleep 1; done"
      resources:
        requests:
          nvidia.com/gpu: "1"
        limits:
          nvidia.com/gpu: "1"
EOF
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-finalizer.yaml" >/dev/null
if ! wait_for_pod_scheduled gpu-finalizer 120; then
  die "gpu-finalizer was not scheduled"
fi
pass_check
if ! finalizer_lease_id="$(wait_for_pod_lease_ready gpu-finalizer 120)"; then
  die "gpu-finalizer does not have a lease annotation and cleared scheduling gate"
fi
pass_check
if ! wait_for_pod_running gpu-finalizer 120; then
  die "gpu-finalizer did not reach Running"
fi
pass_check
if ! finalizer_pod_uid="$(wait_for_pod_uid gpu-finalizer 60)"; then
  die "gpu-finalizer has no Pod UID"
fi
status="$(admission_status)"
if ! python3 - "$status" "$finalizer_lease_id" "$finalizer_pod_uid" "$node_name" "$CARD_ID" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid, node_name, card_id = sys.argv[2:6]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "active" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"finalizer Pod lease is not active for its Pod UID: {lease}")
if lease.get("node") != node_name or lease.get("card_id") != card_id:
    raise SystemExit(f"finalizer Pod lease placement mismatch: {lease}")
if lease.get("slices") != 1 or lease.get("memory_mib") != 1024:
    raise SystemExit(f"finalizer Pod lease commitment mismatch: {lease}")
PY
then
  fail_check "finalizer Pod did not acquire an active lease before deletion"
fi
pass_check
live="$(admission_live_leases)"
if ! python3 - "$live" "$finalizer_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
matches = [lease for lease in live.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1 or matches[0].get("state") != "active":
    raise SystemExit(f"live-leases is missing the active finalizer lease {lease_id!r}: {live}")
PY
then
  fail_check "live-leases view is missing the active finalizer lease before deletion"
fi
pass_check

kubectl -n "$NAMESPACE" delete pod gpu-finalizer --wait=false >/dev/null
if ! wait_for_pod_deleting gpu-finalizer 60; then
  die "gpu-finalizer did not receive a deletionTimestamp"
fi
pass_check
if ! finalizer_pod_is_stuck_running gpu-finalizer "$finalizer_pod_uid" "gpu-reconcile.io/e2e-finalizer-hold"; then
  fail_check "gpu-finalizer is not Running with a deletionTimestamp and finalizer"
fi
pass_check

# Provide a fresh free release snapshot while the finalizer-stuck Pod is still
# Running and present. A correct observer keeps the lease active because the
# Pod is not Pod-gone; treating deletionTimestamp as gone would release it.
release_free_snapshot
sleep 10
if ! finalizer_pod_is_stuck_running gpu-finalizer "$finalizer_pod_uid" "gpu-reconcile.io/e2e-finalizer-hold"; then
  fail_check "gpu-finalizer did not stay Running with deletionTimestamp across observer passes"
fi
pass_check
status="$(admission_status)"
if ! python3 - "$status" "$finalizer_lease_id" "$finalizer_pod_uid" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid = sys.argv[2:4]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1 or matches[0].get("state") != "active" or matches[0].get("pod_uid") != pod_uid:
    raise SystemExit(f"finalizer-stuck Pod lease was released before API-confirmed Pod-gone: {matches}")
PY
then
  fail_check "finalizer-stuck terminating Pod lease was released"
fi
pass_check
live="$(admission_live_leases)"
if ! python3 - "$live" "$finalizer_lease_id" <<'PY'
import json, sys
live = json.loads(sys.argv[1])
lease_id = sys.argv[2]
leases = live.get("leases", [])
if len(leases) != 1 or leases[0].get("id") != lease_id or leases[0].get("state") != "active":
    raise SystemExit(f"expected only the active finalizer lease {lease_id!r}, found {leases}")
PY
then
  fail_check "live-leases changed while the finalizer-stuck Pod kept its lease"
fi
pass_check

cat >"$tmp/finalizer-blocked-reserve.json" <<EOF
{"pod":{"id":"default/finalizer-blocked","slices":1,"memory_mib":512},"card_id":"$CARD_ID","node":"$node_name","request_id":"finalizer-blocked"}
EOF
finalizer_blocked_code="$(admission_api_post /reserve "$owner_token" "$tmp/finalizer-blocked-reserve.json" "$tmp/finalizer-blocked-reserve.out")"
assert_eq "finalizer-stuck lease still occupies capacity" "$finalizer_blocked_code" "409"

cat >"$tmp/pod-finalizer-blocked.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-finalizer-blocked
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-finalizer-blocked.yaml" >/dev/null
sleep 8
finalizer_blocked_node="$(kubectl -n "$NAMESPACE" get pod gpu-finalizer-blocked -o jsonpath='{.spec.nodeName}' 2>/dev/null || true)"
finalizer_blocked_lease="$(kubectl -n "$NAMESPACE" get pod gpu-finalizer-blocked -o jsonpath="{.metadata.annotations['gpu-reconcile/lease-id']}" 2>/dev/null || true)"
finalizer_blocked_gates="$(kubectl -n "$NAMESPACE" get pod gpu-finalizer-blocked -o jsonpath='{range .spec.schedulingGates[*]}{.name}{"\n"}{end}' 2>/dev/null || true)"
if [ -n "$finalizer_blocked_node" ] || [ -n "$finalizer_blocked_lease" ] || ! grep -Fq 'gpu-reconcile/lease-bound' <<<"$finalizer_blocked_gates"; then
  die "gpu-finalizer-blocked was not blocked by the finalizer-stuck lease: node=$finalizer_blocked_node lease=$finalizer_blocked_lease gates=$finalizer_blocked_gates"
fi
pass_check
delete_pod_wait gpu-finalizer-blocked
pass_check

if ! kubectl -n "$NAMESPACE" patch pod gpu-finalizer --type=merge -p '{"metadata":{"finalizers":null}}' >/dev/null; then
  die "could not remove the finalizer from gpu-finalizer"
fi
pass_check
if ! wait_for_pod_absent gpu-finalizer 60; then
  die "gpu-finalizer did not disappear after its finalizer was removed"
fi
pass_check
if ! wait_for_observer_blocked_increase abort device_release_unconfirmed "$finalizer_blocked_baseline" 120; then
  die "observer did not require fresh device-release evidence after API-confirmed Pod-gone"
fi
pass_check
if ! python3 - "$(admission_status)" "$finalizer_lease_id" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id = sys.argv[2]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1 or matches[0].get("state") != "active":
    raise SystemExit(f"lease changed before fresh release evidence after Pod-gone: {matches}")
PY
then
  fail_check "lease terminalized before fresh release evidence after Pod-gone"
fi
pass_check
release_free_snapshot
finalizer_terminal="$(wait_for_lease_state "$finalizer_lease_id" terminal 180 || true)"
if [ -z "$finalizer_terminal" ]; then
  die "finalizer-stuck lease did not reach a terminal state after fresh release evidence"
fi
pass_check
if ! wait_for_live_lease_absent "$finalizer_lease_id" 60; then
  die "finalizer-stuck lease is still live after terminal evidence"
fi
pass_check

cat >"$tmp/pod-finalizer-reuse.yaml" <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: gpu-finalizer-reuse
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
kubectl -n "$NAMESPACE" apply -f "$tmp/pod-finalizer-reuse.yaml" >/dev/null
if ! wait_for_pod_scheduled gpu-finalizer-reuse 120; then
  die "gpu-finalizer-reuse was not scheduled after finalizer-stuck lease clearance"
fi
pass_check
if ! finalizer_reuse_lease_id="$(wait_for_pod_lease_ready gpu-finalizer-reuse 120)"; then
  die "gpu-finalizer-reuse did not record a lease annotation and clear its gate"
fi
pass_check
if [ "$finalizer_reuse_lease_id" = "$finalizer_lease_id" ]; then
  die "gpu-finalizer-reuse reused the terminal finalizer lease ID"
fi
pass_check
if ! finalizer_reuse_pod_uid="$(wait_for_pod_uid gpu-finalizer-reuse 60)"; then
  die "gpu-finalizer-reuse has no Pod UID"
fi
status="$(admission_status)"
if ! python3 - "$status" "$finalizer_reuse_lease_id" "$finalizer_reuse_pod_uid" "$node_name" "$CARD_ID" <<'PY'
import json, sys
status = json.loads(sys.argv[1])
lease_id, pod_uid, node_name, card_id = sys.argv[2:6]
matches = [lease for lease in status.get("leases", []) if lease.get("id") == lease_id]
if len(matches) != 1:
    raise SystemExit(f"expected one reuse lease {lease_id!r}, found {matches}")
lease = matches[0]
if lease.get("state") != "active" or lease.get("pod_uid") != pod_uid:
    raise SystemExit(f"reuse lease is not active for the new Pod: {lease}")
if lease.get("node") != node_name or lease.get("card_id") != card_id:
    raise SystemExit(f"reuse lease placement mismatch: {lease}")
if lease.get("slices") != 1 or lease.get("memory_mib") != 1024:
    raise SystemExit(f"reuse lease commitment mismatch: {lease}")
PY
then
  fail_check "reused capacity lease does not match the new Pod"
fi
pass_check
delete_pod_wait gpu-finalizer-reuse
pass_check
release_free_snapshot
if ! wait_for_live_lease_absent "$finalizer_reuse_lease_id" 120; then
  die "gpu-finalizer-reuse lease did not terminalize after cleanup"
fi
pass_check
end_scenario

write_scenario_manifest
if ! python3 test/e2e/active-loop/verify_manifest.py \
  --manifest "$SCENARIO_MANIFEST" \
  --expected "$EXPECTED_SCENARIOS" \
  --commit "${GITHUB_SHA:-$(git rev-parse HEAD 2>/dev/null || echo unknown)}" \
  >"$tmp/verify-manifest.out" 2>&1; then
  cat "$tmp/verify-manifest.out" >&2
  die "scenario manifest did not satisfy the strict active-loop contract"
fi
cat "$tmp/verify-manifest.out"
echo "e2e active-loop: passed"
echo "e2e active-loop: synthetic functional evidence only; kind telemetry and device-release snapshots validate plumbing and are not claim-grade out-of-memory or GPU evidence"
