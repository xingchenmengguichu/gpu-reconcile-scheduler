#!/usr/bin/env bash
# Read-only environment preflight for the single-node cluster experiment.
#
# Checks the host and cluster prerequisites used by
# `experiments/single-node/harness.py cluster`. It only reads command output
# and configuration files: it never installs packages, starts services, or
# changes cluster objects. Any missing or unverifiable prerequisite is a
# nonzero failure; there is no skip-as-pass path.
#
# Environment:
#   NODE_NAME                 select a node when the cluster has more than one
#   SKIP_IMAGE_BUILD=1        do not require Docker; requires GPU_RECONCILE_BIN
#   GPU_RECONCILE_BIN         executable telemetry binary for SKIP_IMAGE_BUILD=1
#   PYTHON_BIN                Python 3 interpreter (default: python3)
#   CONTAINERD_CONFIG_PATH    explicit k3s/containerd config file to inspect
#   REQUIRE_NATIVE_LINUX=1    fail on WSL2 instead of only warning
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
python_bin="${PYTHON_BIN:-python3}"
skip_image_build="${SKIP_IMAGE_BUILD:-0}"
require_native_linux="${REQUIRE_NATIVE_LINUX:-0}"
selected_node="${NODE_NAME:-}"

# From experiments/single-node/single_node.py:
# LEASE_REQUEST_MIB=4096, LEASE_MARGIN_MIB=512, COLLECT_RESERVE_MIB=512.
# `python3 experiments/single-node/harness.py plan` prints this as
# cluster_gate.minimum_idle_free_mib.
minimum_free_mib=5120

pass_count=0
fail_count=0
warn_count=0

pass() { printf '[PASS] %s\n' "$*"; pass_count=$((pass_count + 1)); }
fail() { printf '[FAIL] %s\n' "$*" >&2; fail_count=$((fail_count + 1)); }
warn() { printf '[WARN] %s\n' "$*"; warn_count=$((warn_count + 1)); }
info() { printf '[INFO] %s\n' "$*"; }

have_tool() { command -v "$1" >/dev/null 2>&1; }

first_line() {
  local text="$1"
  printf '%s\n' "${text%%$'\n'*}" | cut -c1-240
}

trim() {
  local value="$1"
  value="${value#"${value%%[![:space:]]*}"}"
  value="${value%"${value##*[![:space:]]}"}"
  printf '%s' "$value"
}

check_host() {
  local os release lower is_linux=0
  if ! os="$(uname -s 2>/dev/null)"; then
    fail "uname is unavailable; cannot confirm Linux or WSL2"
    return
  fi
  case "$os" in
    Linux)
      is_linux=1
      pass "host OS is Linux"
      ;;
    *)
      fail "host OS is $os; run preflight inside Linux or WSL2"
      ;;
  esac
  release="$(uname -r 2>/dev/null || true)"
  lower="$(printf '%s' "$release" | tr '[:upper:]' '[:lower:]')"
  if [ "$is_linux" -ne 1 ]; then
    return
  fi
  if [[ "$lower" == *microsoft-standard* ]]; then
    pass "WSL2 kernel detected ($release)"
    warn "WSL2 uses the Windows WDDM GPU driver: cuMemAlloc can overcommit past measured free memory; pass the canary gate before claiming OOM prevention"
    if [ "$require_native_linux" = "1" ]; then
      fail "REQUIRE_NATIVE_LINUX=1 is set but the host is WSL2; a native Linux GPU domain is required"
    fi
  elif [[ "$lower" == *microsoft* ]] || [ -n "${WSL_DISTRO_NAME:-}" ]; then
    fail "WSL1 or unknown Microsoft kernel detected ($release); WSL2 is required for GPU passthrough"
  else
    pass "native Linux kernel detected ($release)"
  fi
}

check_python() {
  if [[ "$python_bin" == */* ]]; then
    if [ ! -x "$python_bin" ]; then
      fail "Python interpreter is not executable: $python_bin"
      return 1
    fi
  elif ! have_tool "$python_bin"; then
    fail "Python 3 interpreter not found: $python_bin (set PYTHON_BIN to override)"
    return 1
  fi
  if ! "$python_bin" -c 'import sys; raise SystemExit(0 if sys.version_info >= (3, 8) else 1)' >/dev/null 2>&1; then
    fail "Python interpreter $python_bin is below 3.8 or not runnable"
    return 1
  fi
  local version
  version="$("$python_bin" -c 'import platform; print(platform.python_version())' 2>/dev/null || true)"
  pass "Python 3.8 or newer available: $python_bin ${version}"
  return 0
}

check_k3s() {
  local version_output
  if ! have_tool k3s; then
    fail "k3s CLI not found; run preflight on the k3s node host"
    return
  fi
  if version_output="$(k3s --version 2>&1)"; then
    pass "k3s CLI available: $(first_line "$version_output")"
  else
    fail "k3s --version failed: $(first_line "$version_output")"
  fi
  if [ "$skip_image_build" != "1" ]; then
    if k3s ctr -n k8s.io images ls -q >/dev/null 2>&1; then
      pass "k3s containerd image store is reachable through k3s ctr"
    else
      fail "k3s ctr cannot list the k8s.io image store; run with access to the k3s containerd socket to import experiment images"
    fi
  fi
}

check_docker_or_skip() {
  if [ "$skip_image_build" = "1" ]; then
    if [ -n "${GPU_RECONCILE_BIN:-}" ] && [ -x "${GPU_RECONCILE_BIN}" ]; then
      pass "SKIP_IMAGE_BUILD=1: Docker is not required; GPU_RECONCILE_BIN is executable"
    else
      fail "SKIP_IMAGE_BUILD=1 requires GPU_RECONCILE_BIN to point at an executable telemetry binary"
    fi
    return
  fi
  if ! have_tool docker; then
    fail "docker not found; it is needed to build experiment images (preload images and set SKIP_IMAGE_BUILD=1 to skip)"
    return
  fi
  local server_version
  if server_version="$(docker version --format '{{.Server.Version}}' 2>/dev/null)" && [ -n "$server_version" ]; then
    pass "Docker daemon reachable (server $server_version)"
  else
    fail "Docker CLI found but the daemon is not reachable; start Docker before building images"
  fi
}

check_repository_files() {
  local files=(
    experiments/single-node/harness.py
    experiments/single-node/single_node.py
    experiments/single-node/env/preflight.sh
    experiments/single-node/env/run_native_linux.sh
    experiments/k3s-gpu-smoke/run.sh
    experiments/k3s-gpu-smoke/manifests/scheduler.yaml
    experiments/k3s-gpu-smoke/manifests/scheduler-config.yaml
  )
  if [ "$skip_image_build" != "1" ]; then
    files+=(
      deploy/images/Dockerfile.extender
      experiments/single-node/Dockerfile.probe
      experiments/single-node/Dockerfile.baseline
    )
  fi
  local missing=() rel
  for rel in "${files[@]}"; do
    if [ ! -r "$root/$rel" ]; then
      missing+=("$rel")
    fi
  done
  if [ "${#missing[@]}" -gt 0 ]; then
    fail "missing repository files: ${missing[*]}"
  else
    pass "repository files required by the harness are present"
  fi
}

check_nvidia_runtime() {
  local runtime_command="" candidate
  for candidate in nvidia-container-runtime nvidia-container-cli nvidia-ctk; do
    if have_tool "$candidate"; then
      runtime_command="$candidate"
      break
    fi
  done
  if [ -z "$runtime_command" ]; then
    fail "NVIDIA container runtime not found (looked for nvidia-container-runtime, nvidia-container-cli, nvidia-ctk)"
  else
    local runtime_output
    if runtime_output="$("$runtime_command" --version 2>&1)"; then
      pass "NVIDIA container runtime available: $runtime_command ($(first_line "$runtime_output"))"
    else
      fail "NVIDIA container runtime command failed: $runtime_command --version"
    fi
  fi

  local configs=() conf
  if [ -n "${CONTAINERD_CONFIG_PATH:-}" ]; then
    configs=("$CONTAINERD_CONFIG_PATH")
  else
    configs=(
      /var/lib/rancher/k3s/agent/etc/containerd/config.toml
      /var/lib/rancher/k3s/agent/etc/containerd/config.toml.tmpl
      /etc/containerd/config.toml
      /etc/rancher/k3s/config.yaml
    )
  fi
  local matched="" readable=0
  for conf in "${configs[@]}"; do
    if [ -r "$conf" ]; then
      readable=1
      if grep -Eq 'nvidia-container-runtime|runtimes\.nvidia|runtime_type[[:space:]]*=[[:space:]]*"nvidia"|default_runtime_name[[:space:]]*=[[:space:]]*"nvidia"|nvidia-container-runtime-hook' "$conf" 2>/dev/null; then
        matched="$conf"
        break
      fi
    fi
  done
  if [ -n "$matched" ]; then
    pass "NVIDIA runtime configured in $matched"
  elif [ "$readable" -eq 1 ]; then
    fail "no NVIDIA runtime entry found in ${configs[*]}; configure the NVIDIA container runtime for k3s containerd"
  else
    fail "no readable containerd or k3s config (${configs[*]}); run with read access or set CONTAINERD_CONFIG_PATH"
  fi
}

check_cuda_driver() {
  local explicit="${CUDA_DRIVER_LIBRARY:-}" candidate="" found=""
  if [ -n "$explicit" ]; then
    if [ -r "$explicit" ]; then
      pass "CUDA driver library readable at CUDA_DRIVER_LIBRARY=$explicit"
    else
      fail "CUDA_DRIVER_LIBRARY=$explicit is not readable; point it at libcuda.so.1"
    fi
    return
  fi
  if have_tool ldconfig; then
    found="$(ldconfig -p 2>/dev/null | grep -m 1 -E 'libcuda\.so\.1([[:space:]]|$)' || true)"
  fi
  if [ -z "$found" ]; then
    for candidate in \
      /usr/lib/x86_64-linux-gnu/libcuda.so.1 \
      /usr/lib64/libcuda.so.1 \
      /usr/lib/libcuda.so.1 \
      /usr/local/cuda/lib64/libcuda.so.1 \
      /usr/lib/wsl/lib/libcuda.so.1; do
      if [ -r "$candidate" ]; then
        found="$candidate"
        break
      fi
    done
  fi
  if [ -n "$found" ]; then
    pass "CUDA driver library available: $(first_line "$found")"
  else
    fail "libcuda.so.1 not found; the collect harness loads the CUDA driver API directly (check the NVIDIA driver install or set CUDA_DRIVER_LIBRARY)"
  fi
}

check_gpu() {
  if ! have_tool nvidia-smi; then
    fail "nvidia-smi not found; run inside the Linux or WSL2 host with the NVIDIA driver"
    return
  fi
  local csv
  if ! csv="$(nvidia-smi --query-gpu=index,name,memory.total,memory.used,memory.free,driver_version --format=csv,noheader,nounits 2>&1)"; then
    fail "nvidia-smi query failed: $(first_line "$csv")"
    return
  fi
  local current line="" gpu_count=0
  while IFS= read -r current; do
    current="$(printf '%s' "$current" | tr -d '\r')"
    if [[ "$current" =~ ^[[:space:]]*[0-9]+[[:space:]]*, ]]; then
      gpu_count=$((gpu_count + 1))
      if [ -z "$line" ] && [[ "$current" =~ ^[[:space:]]*0[[:space:]]*, ]]; then
        line="$current"
      fi
    fi
  done <<< "$csv"
  if [ -z "$line" ]; then
    fail "nvidia-smi did not report GPU index 0: $(first_line "$csv")"
    return
  fi
  if [ "$gpu_count" -gt 1 ]; then
    warn "nvidia-smi reports $gpu_count NVIDIA GPUs; the protocol uses GPU index 0"
  fi
  local index name total used free driver field
  IFS=',' read -r index name total used free driver <<< "$line"
  index="$(trim "$index")"
  name="$(trim "$name")"
  total="$(trim "$total")"
  used="$(trim "$used")"
  free="$(trim "$free")"
  driver="$(trim "$driver")"
  for field in "$total" "$used" "$free"; do
    if [[ ! "$field" =~ ^[0-9]+$ ]]; then
      fail "nvidia-smi returned non-numeric memory values: total=$total used=$used free=$free"
      return
    fi
  done
  if [ -z "$driver" ]; then
    fail "nvidia-smi did not report a driver version"
    return
  fi
  if [ "$free" -gt "$total" ] || [ "$used" -gt "$total" ]; then
    fail "nvidia-smi memory values are inconsistent: total=$total used=$used free=$free"
    return
  fi
  pass "nvidia-smi available: GPU $index '$name', driver $driver"
  info "GPU baseline: total=${total} MiB used=${used} MiB free=${free} MiB"
  if [ "$free" -lt "$minimum_free_mib" ]; then
    fail "idle free memory ${free} MiB is below the required ${minimum_free_mib} MiB (lease 4096 + margin 512 + reserve 512)"
  else
    pass "idle free memory ${free} MiB covers the required ${minimum_free_mib} MiB"
  fi
  local compute_apps app_lines=0
  compute_apps="$(nvidia-smi --query-compute-apps=pid,process_name,used_memory --format=csv,noheader,nounits 2>/dev/null || true)"
  while IFS= read -r current; do
    current="$(printf '%s' "$current" | tr -d ' \r\t')"
    if [ -n "$current" ]; then
      app_lines=$((app_lines + 1))
    fi
  done <<< "$compute_apps"
  if [ "$app_lines" -gt 0 ]; then
    warn "nvidia-smi reports $app_lines compute process(es); confirm the card is idle or record them as baseline activity"
  else
    pass "nvidia-smi reports no compute processes"
  fi
}

check_cluster() {
  if ! have_tool kubectl; then
    fail "kubectl not found; cannot verify the cluster"
    return
  fi
  local nodes_json nodes_error
  if ! nodes_json="$(kubectl get nodes -o json --request-timeout=15s 2>/dev/null)"; then
    nodes_error="$(kubectl get nodes --request-timeout=5s 2>&1 >/dev/null | head -n 1 || true)"
    fail "kubectl cannot reach a cluster: ${nodes_error:-command failed}"
    return
  fi
  pass "kubectl reaches the cluster"
  if [ "$python_ok" -ne 1 ]; then
    fail "cannot verify node and Pod state without Python 3"
    return
  fi

  local node_script node_output
  node_script='
import json, sys
try:
    data = json.load(sys.stdin)
except Exception as error:
    print("ERROR\t%s" % error)
    raise SystemExit(2)
for item in data.get("items") or []:
    meta = item.get("metadata") or {}
    name = meta.get("name") or ""
    if not name:
        continue
    status = item.get("status") or {}
    ready = ""
    for condition in status.get("conditions") or []:
        if condition.get("type") == "Ready":
            ready = condition.get("status") or ""
            break
    version = (status.get("nodeInfo") or {}).get("kubeletVersion") or ""
    allocatable = status.get("allocatable") or {}
    slots = allocatable.get("nvidia.com/gpu", "")
    print("NODE\t%s\t%s\t%s\t%s" % (name, ready, version, slots))
'
  if ! node_output="$(printf '%s' "$nodes_json" | "$python_bin" -c "$node_script" 2>&1)"; then
    fail "kubectl returned nodes JSON that could not be parsed: $(first_line "$node_output")"
    return
  fi
  local -a node_names=() node_ready=() node_versions=() node_slots=()
  local kind node_name ready version slots raw_line
  while IFS= read -r raw_line; do
    raw_line="${raw_line%$'\r'}"
    IFS=$'\t' read -r kind node_name ready version slots <<< "$raw_line"
    if [ "$kind" != "NODE" ]; then
      continue
    fi
    node_names+=("$node_name")
    node_ready+=("$ready")
    node_versions+=("$version")
    node_slots+=("$slots")
  done <<< "$node_output"
  if [ "${#node_names[@]}" -eq 0 ]; then
    fail "the cluster has no nodes"
    return
  fi

  local selected_index=-1 index
  if [ -n "$selected_node" ]; then
    for index in "${!node_names[@]}"; do
      if [ "${node_names[$index]}" = "$selected_node" ]; then
        selected_index=$index
      fi
    done
    if [ "$selected_index" -lt 0 ]; then
      fail "NODE_NAME=$selected_node is not present in the cluster"
      return
    fi
  else
    if [ "${#node_names[@]}" -ne 1 ]; then
      fail "expected one node for this protocol; found ${#node_names[@]} (set NODE_NAME to select one)"
      return
    fi
    selected_index=0
  fi

  node_name="${node_names[$selected_index]}"
  ready="${node_ready[$selected_index]}"
  version="${node_versions[$selected_index]}"
  slots="${node_slots[$selected_index]}"
  if [ "$ready" = "True" ]; then
    pass "node $node_name is Ready"
  else
    fail "node $node_name is not Ready (Ready=${ready:-missing})"
  fi
  case "$version" in
    *+k3s*)
      pass "node $node_name runs k3s ($version)"
      ;;
    *)
      fail "node $node_name kubelet is not k3s (${version:-missing})"
      ;;
  esac
  if [[ "$slots" =~ ^[0-9]+$ ]] && [ "$slots" -ge 4 ]; then
    pass "node $node_name advertises nvidia.com/gpu=$slots"
  else
    fail "node $node_name advertises nvidia.com/gpu=${slots:-missing}, want at least 4"
  fi

  local pods_json pods_output
  if ! pods_json="$(kubectl get pods -A -o json --request-timeout=20s 2>/dev/null)"; then
    fail "kubectl cannot list Pods"
    return
  fi
  local pods_script
  pods_script='
import json, sys
try:
    data = json.load(sys.stdin)
except Exception as error:
    print("ERROR\t%s" % error)
    raise SystemExit(2)
busy = set()
for pod in data.get("items") or []:
    meta = pod.get("metadata") or {}
    namespace = meta.get("namespace") or ""
    name = meta.get("name") or ""
    phase = (pod.get("status") or {}).get("phase") or ""
    plugin = False
    for container in ((pod.get("spec") or {}).get("containers") or []):
        image = container.get("image") or ""
        if "k8s-device-plugin" in image:
            plugin = True
        resources = container.get("resources") or {}
        for section in ("requests", "limits"):
            values = resources.get(section) or {}
            if "nvidia.com/gpu" in values and phase in ("Pending", "Running") and namespace != "kube-system":
                busy.add("%s/%s|%s" % (namespace, name, phase))
    if plugin:
        running = "1" if phase == "Running" else "0"
        print("DEVICE_PLUGIN\t%s\t%s/%s" % (running, namespace, name))
for item in sorted(busy):
    location, phase = item.split("|", 1)
    print("BUSY\t%s\t%s" % (location, phase))
'
  if ! pods_output="$(printf '%s' "$pods_json" | "$python_bin" -c "$pods_script" 2>&1)"; then
    fail "kubectl returned Pods JSON that could not be parsed: $(first_line "$pods_output")"
    return
  fi
  local device_plugin=0 device_running=0 busy=""
  local first second
  while IFS= read -r raw_line; do
    raw_line="${raw_line%$'\r'}"
    IFS=$'\t' read -r kind first second <<< "$raw_line"
    case "$kind" in
      DEVICE_PLUGIN)
        device_plugin=$((device_plugin + 1))
        if [ "$first" = "1" ]; then
          device_running=$((device_running + 1))
        fi
        ;;
      BUSY)
        if [ -n "$busy" ]; then
          busy="$busy, $first ($second)"
        else
          busy="$first ($second)"
        fi
        ;;
    esac
  done <<< "$pods_output"
  if [ "$device_plugin" -eq 0 ]; then
    fail "no NVIDIA device plugin Pod (image containing k8s-device-plugin) found"
  elif [ "$device_running" -eq 0 ]; then
    fail "NVIDIA device plugin Pod(s) present but none is Running"
  else
    pass "NVIDIA device plugin present ($device_plugin Pod(s), $device_running Running)"
  fi
  if [ -n "$busy" ]; then
    fail "active nvidia.com/gpu Pods outside kube-system: $busy"
  else
    pass "no active nvidia.com/gpu Pods outside kube-system"
  fi
}

python_ok=0
check_host
if check_python; then
  python_ok=1
fi

kubectl_ok=0
if have_tool kubectl; then
  pass "kubectl available"
  kubectl_ok=1
else
  fail "kubectl not found"
fi
nvidia_smi_ok=0
if have_tool nvidia-smi; then
  pass "nvidia-smi available"
  nvidia_smi_ok=1
else
  fail "nvidia-smi not found"
fi
check_k3s
check_docker_or_skip
check_repository_files
check_nvidia_runtime
check_cuda_driver
if [ "$nvidia_smi_ok" -eq 1 ]; then
  check_gpu
else
  fail "cannot verify GPU baseline without nvidia-smi"
fi
if [ "$kubectl_ok" -eq 1 ]; then
  check_cluster
else
  fail "cannot verify cluster state without kubectl"
fi

printf '\npreflight: %d passed, %d failed, %d warning(s)\n' "$pass_count" "$fail_count" "$warn_count"
if [ "$fail_count" -gt 0 ]; then
  printf 'preflight: FAILED\n' >&2
  exit 1
fi
printf 'preflight: PASSED\n'
