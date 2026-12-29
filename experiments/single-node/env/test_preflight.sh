#!/usr/bin/env bash
# Self-test for preflight.sh. It uses fake uname, nvidia-smi, kubectl, k3s,
# Docker, and NVIDIA runtime commands so it needs neither a GPU nor a cluster.
# It checks the script syntax, the success path, WSL2/WDDM warnings, and each
# explicit failure branch. It never touches the host GPU or Kubernetes.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
preflight="$here/preflight.sh"

test_python=""
if command -v python3 >/dev/null 2>&1 && python3 -c 'import sys' >/dev/null 2>&1; then
  test_python="$(command -v python3)"
elif command -v python >/dev/null 2>&1 && python -c 'import sys' >/dev/null 2>&1; then
  test_python="$(command -v python)"
fi
if [ -z "$test_python" ]; then
  echo "test-preflight: Python 3 is required" >&2
  exit 1
fi

tmp="$(mktemp -d)"
cleanup() { rm -rf "$tmp"; }
trap cleanup EXIT

record_pass=0
record_fail=0
ok() { printf 'ok - %s\n' "$1"; record_pass=$((record_pass + 1)); }
bad() { printf 'not ok - %s\n' "$1" >&2; record_fail=$((record_fail + 1)); }

fakebin="$tmp/bin"
runtimebin="$tmp/runtime"
dockerbin="$tmp/docker"
mkdir -p "$fakebin" "$runtimebin" "$dockerbin"

if [ "$(uname -s)" = "Linux" ]; then
  tools="$tmp/tools"
  mkdir -p "$tools"
  for tool in bash cat cut dirname env grep head tr; do
    tool_path="$(command -v "$tool")"
    ln -s "$tool_path" "$tools/$tool"
  done
  test_path="$fakebin:$runtimebin:$dockerbin:$tools"
else
  # MSYS/Git Bash: /usr/bin has the shell tools but no Docker, kubectl, k3s,
  # nvidia-smi, or NVIDIA container runtime.
  test_path="$fakebin:$runtimebin:$dockerbin:/usr/bin:/bin"
fi

cat >"$fakebin/uname" <<'SH'
#!/usr/bin/env bash
case "${1:-}" in
  -s) printf '%s\n' "${FAKE_UNAME_S:-Linux}" ;;
  -r) printf '%s\n' "${FAKE_UNAME_R:-6.8.0-generic}" ;;
  *) printf '%s\n' "${FAKE_UNAME_S:-Linux}" ;;
esac
SH

cat >"$fakebin/nvidia-smi" <<'SH'
#!/usr/bin/env bash
if [ "${FAKE_NVIDIA_FAIL:-0}" = "1" ]; then
  echo "NVIDIA-SMI has failed because it could not communicate with the NVIDIA driver" >&2
  exit 1
fi
case "$*" in
  *query-compute-apps*) printf '%s' "${FAKE_COMPUTE_APPS:-}" ;;
  *query-gpu*) printf '%s\n' "${FAKE_GPU_CSV:-0, Fake GPU, 8188, 1000, 7188, 566.24}" ;;
  *) echo "fake-nvidia-smi: unexpected arguments: $*" >&2; exit 1 ;;
esac
SH

cat >"$fakebin/kubectl" <<'SH'
#!/usr/bin/env bash
if [ "${FAKE_KUBECTL_FAIL:-0}" = "1" ]; then
  echo "fake-kubectl: connection refused" >&2
  exit 1
fi
args="$*"
case "$args" in
  "get nodes -o json --request-timeout=15s") cat "${FAKE_NODES_JSON:?}" ;;
  "get pods -A -o json --request-timeout=20s") cat "${FAKE_PODS_JSON:?}" ;;
  *) echo "fake-kubectl: unexpected arguments: $args" >&2; exit 1 ;;
esac
SH

cat >"$fakebin/k3s" <<'SH'
#!/usr/bin/env bash
if [ "${1:-}" = "ctr" ]; then
  if [ "${FAKE_K3S_CTR_FAIL:-0}" = "1" ]; then
    echo "fake-k3s: cannot connect to containerd" >&2
    exit 1
  fi
  exit 0
fi
printf 'k3s version v1.35.0+k3s1 (fake)\n'
SH

cat >"$fakebin/ldconfig" <<'SH'
#!/usr/bin/env bash
if [ "${FAKE_LDCONFIG_EMPTY:-0}" = "1" ]; then
  exit 0
fi
printf 'libcuda.so.1 (libc6,x86-64) => /usr/lib/x86_64-linux-gnu/libcuda.so.1\n'
SH

cat >"$runtimebin/nvidia-container-runtime" <<'SH'
#!/usr/bin/env bash
if [ "${FAKE_RUNTIME_FAIL:-0}" = "1" ]; then
  echo "fake nvidia-container-runtime failed" >&2
  exit 1
fi
printf 'NVIDIA Container Runtime version 1.17.0 (fake)\n'
SH

cat >"$dockerbin/docker" <<'SH'
#!/usr/bin/env bash
if [ "${FAKE_DOCKER_FAIL:-0}" = "1" ]; then
  echo "Cannot connect to the Docker daemon" >&2
  exit 1
fi
if [ "${1:-}" = "version" ]; then
  printf '27.0.0-fake\n'
  exit 0
fi
echo "fake-docker: unexpected arguments: $*" >&2
exit 1
SH

chmod +x "$fakebin"/* "$runtimebin"/* "$dockerbin"/*

write_nodes_json() {
  local path="$1" ready="$2" version="$3" slots="$4"
  cat >"$path" <<EOF
{"items":[
 {"metadata":{"name":"fake-node"},"status":{"conditions":[{"type":"Ready","status":"$ready"}],"nodeInfo":{"kubeletVersion":"$version"},"allocatable":{"nvidia.com/gpu":"$slots"}}}
]}
EOF
}

write_multi_nodes_json() {
  local path="$1"
  cat >"$path" <<'EOF'
{"items":[
 {"metadata":{"name":"fake-node"},"status":{"conditions":[{"type":"Ready","status":"True"}],"nodeInfo":{"kubeletVersion":"v1.35.0+k3s1"},"allocatable":{"nvidia.com/gpu":"4"}}},
 {"metadata":{"name":"second-node"},"status":{"conditions":[{"type":"Ready","status":"True"}],"nodeInfo":{"kubeletVersion":"v1.35.0+k3s1"},"allocatable":{"nvidia.com/gpu":"4"}}}
]}
EOF
}

write_pods_json() {
  local path="$1" mode="$2" plugin_phase="$3"
  case "$mode" in
    normal)
      cat >"$path" <<EOF
{"items":[
 {"metadata":{"name":"nvidia-device-plugin","namespace":"kube-system"},"status":{"phase":"$plugin_phase"},"spec":{"containers":[{"name":"plugin","image":"nvcr.io/nvidia/k8s-device-plugin:v0.17.4","resources":{}}]}}
]}
EOF
      ;;
    busy)
      cat >"$path" <<EOF
{"items":[
 {"metadata":{"name":"nvidia-device-plugin","namespace":"kube-system"},"status":{"phase":"$plugin_phase"},"spec":{"containers":[{"name":"plugin","image":"nvcr.io/nvidia/k8s-device-plugin:v0.17.4","resources":{}}]}},
 {"metadata":{"name":"busy-pod","namespace":"default"},"status":{"phase":"Running"},"spec":{"containers":[{"name":"app","image":"example/pause","resources":{"requests":{"nvidia.com/gpu":"1"},"limits":{"nvidia.com/gpu":"1"}}}]}}
]}
EOF
      ;;
    no-plugin)
      printf '{"items":[]}\n' >"$path"
      ;;
  esac
}

nodes_ready="$tmp/nodes-ready.json"
nodes_not_ready="$tmp/nodes-not-ready.json"
nodes_not_k3s="$tmp/nodes-not-k3s.json"
nodes_low_slots="$tmp/nodes-low-slots.json"
nodes_multi="$tmp/nodes-multi.json"
write_nodes_json "$nodes_ready" "True" "v1.35.0+k3s1" "4"
write_nodes_json "$nodes_not_ready" "False" "v1.35.0+k3s1" "4"
write_nodes_json "$nodes_not_k3s" "True" "v1.35.8" "4"
write_nodes_json "$nodes_low_slots" "True" "v1.35.0+k3s1" "2"
write_multi_nodes_json "$nodes_multi"

pods_normal="$tmp/pods-normal.json"
pods_pending="$tmp/pods-pending.json"
pods_busy="$tmp/pods-busy.json"
pods_empty="$tmp/pods-empty.json"
write_pods_json "$pods_normal" "normal" "Running"
write_pods_json "$pods_pending" "normal" "Pending"
write_pods_json "$pods_busy" "busy" "Running"
write_pods_json "$pods_empty" "no-plugin" "Running"

runtime_conf="$tmp/containerd.toml"
plain_conf="$tmp/containerd-plain.toml"
cat >"$runtime_conf" <<'EOF'
[plugins."io.containerd.grpc.v1.cri".containerd.runtimes.nvidia]
  runtime_type = "io.containerd.runc.v2"
EOF
printf '[plugins]\n' >"$plain_conf"

env_bin="/usr/bin/env"
if [ ! -x "$env_bin" ]; then
  env_bin="$(command -v env)"
fi

last_output=""
last_status=0
run_preflight() {
  local -a env_args=(
    "PATH=$test_path"
    "PYTHON_BIN=$test_python"
    "NODE_NAME="
    "SKIP_IMAGE_BUILD=0"
    "GPU_RECONCILE_BIN="
    "REQUIRE_NATIVE_LINUX=0"
    "CONTAINERD_CONFIG_PATH=$runtime_conf"
    "WSL_DISTRO_NAME="
    "FAKE_UNAME_S=Linux"
    "FAKE_UNAME_R=6.8.0-generic"
    "FAKE_GPU_CSV=0, Fake GPU, 8188, 1000, 7188, 566.24"
    "FAKE_NODES_JSON=$nodes_ready"
    "FAKE_PODS_JSON=$pods_normal"
    "FAKE_KUBECTL_FAIL=0"
    "FAKE_NVIDIA_FAIL=0"
    "FAKE_DOCKER_FAIL=0"
    "FAKE_RUNTIME_FAIL=0"
    "FAKE_K3S_CTR_FAIL=0"
    "CUDA_DRIVER_LIBRARY="
    "FAKE_COMPUTE_APPS="
  )
  local entry
  for entry in "$@"; do
    env_args+=("$entry")
  done
  set +e
  last_output="$("$env_bin" "${env_args[@]}" bash "$preflight" 2>&1)"
  last_status=$?
  set -e
}

expect_success() {
  local label="$1"
  if [ "$last_status" -eq 0 ]; then
    ok "$label (exit 0)"
  else
    bad "$label: expected exit 0, got $last_status"
    printf '%s\n' "$last_output" >&2
  fi
}

expect_failure() {
  local label="$1"
  if [ "$last_status" -ne 0 ]; then
    ok "$label (exit $last_status)"
  else
    bad "$label: expected a nonzero exit, got 0"
    printf '%s\n' "$last_output" >&2
  fi
}

expect_output() {
  local label="$1" needle="$2"
  case "$last_output" in
    *"$needle"*)
      ok "$label reports: $needle"
      ;;
    *)
      bad "$label is missing: $needle"
      printf '%s\n' "$last_output" >&2
      ;;
  esac
}

if bash -n "$preflight"; then
  ok "preflight.sh syntax"
else
  bad "preflight.sh syntax"
fi

if grep -Eq 'kubectl[[:space:]]+(apply|delete|create|patch|replace|scale|rollout|label|annotate|exec)' "$preflight"; then
  bad "preflight.sh contains a mutating kubectl command"
else
  ok "preflight.sh only reads cluster state"
fi
if grep -Eq 'apt(-get)?[[:space:]]+install|dnf[[:space:]]+install|yum[[:space:]]+install|systemctl[[:space:]]+(start|stop|restart|enable|disable)|k3s[[:space:]]+server' "$preflight"; then
  bad "preflight.sh contains a system install or service command"
else
  ok "preflight.sh contains no system install or service command"
fi

run_preflight
expect_success "native Linux happy path"
expect_output "native Linux happy path" "GPU baseline: total=8188 MiB used=1000 MiB free=7188 MiB"
expect_output "native Linux happy path" "nvidia.com/gpu=4"
expect_output "native Linux happy path" "preflight: PASSED"

run_preflight "FAKE_UNAME_R=6.6.87.2-microsoft-standard-WSL2" "WSL_DISTRO_NAME=Ubuntu"
expect_success "WSL2 happy path"
expect_output "WSL2 happy path" "WSL2 kernel detected"
expect_output "WSL2 happy path" "WDDM"

run_preflight "FAKE_UNAME_R=6.6.87.2-microsoft-standard-WSL2" "WSL_DISTRO_NAME=Ubuntu" "REQUIRE_NATIVE_LINUX=1"
expect_failure "WSL2 rejected by REQUIRE_NATIVE_LINUX=1"
expect_output "WSL2 rejected by REQUIRE_NATIVE_LINUX=1" "REQUIRE_NATIVE_LINUX=1"

run_preflight "FAKE_UNAME_R=4.4.0-19041-Microsoft" "WSL_DISTRO_NAME=Ubuntu"
expect_failure "WSL1 kernel rejected"
expect_output "WSL1 kernel rejected" "WSL2 is required"

run_preflight "FAKE_UNAME_S=MSYS_NT-10.0"
expect_failure "non-Linux kernel rejected"
expect_output "non-Linux kernel rejected" "run preflight inside Linux or WSL2"

run_preflight "PYTHON_BIN=python-absent-xyz"
expect_failure "missing Python rejected"
expect_output "missing Python rejected" "Python 3 interpreter not found"

run_preflight "FAKE_GPU_CSV=0, Fake GPU, 8188, 4096, 4092, 566.24"
expect_failure "insufficient idle free memory rejected"
expect_output "insufficient idle free memory rejected" "below the required 5120 MiB"

run_preflight "FAKE_NVIDIA_FAIL=1"
expect_failure "nvidia-smi failure rejected"
expect_output "nvidia-smi failure rejected" "nvidia-smi query failed"

run_preflight "CUDA_DRIVER_LIBRARY=$tmp/missing-libcuda.so.1"
expect_failure "unreadable explicit CUDA driver library rejected"
expect_output "unreadable explicit CUDA driver library rejected" "CUDA_DRIVER_LIBRARY"

run_preflight "FAKE_K3S_CTR_FAIL=1"
expect_failure "unreachable k3s containerd image store rejected"
expect_output "unreachable k3s containerd image store rejected" "k3s ctr cannot list"

run_preflight "FAKE_KUBECTL_FAIL=1"
expect_failure "unreachable cluster rejected"
expect_output "unreachable cluster rejected" "kubectl cannot reach a cluster"

run_preflight "FAKE_NODES_JSON=$nodes_not_ready"
expect_failure "not-Ready node rejected"
expect_output "not-Ready node rejected" "is not Ready"

run_preflight "FAKE_NODES_JSON=$nodes_not_k3s"
expect_failure "non-k3s node rejected"
expect_output "non-k3s node rejected" "kubelet is not k3s"

run_preflight "FAKE_NODES_JSON=$nodes_low_slots"
expect_failure "low GPU slot count rejected"
expect_output "low GPU slot count rejected" "want at least 4"

run_preflight "FAKE_PODS_JSON=$pods_empty"
expect_failure "missing device plugin rejected"
expect_output "missing device plugin rejected" "no NVIDIA device plugin Pod"

run_preflight "FAKE_PODS_JSON=$pods_pending"
expect_failure "non-Running device plugin rejected"
expect_output "non-Running device plugin rejected" "none is Running"

run_preflight "FAKE_PODS_JSON=$pods_busy"
expect_failure "active GPU Pod rejected"
expect_output "active GPU Pod rejected" "active nvidia.com/gpu Pods"

run_preflight "FAKE_NODES_JSON=$nodes_multi"
expect_failure "multi-node cluster without NODE_NAME rejected"
expect_output "multi-node cluster without NODE_NAME rejected" "expected one node"

run_preflight "FAKE_NODES_JSON=$nodes_multi" "NODE_NAME=fake-node"
expect_success "multi-node cluster with NODE_NAME accepted"
expect_output "multi-node cluster with NODE_NAME accepted" "node fake-node is Ready"

mv "$runtimebin/nvidia-container-runtime" "$tmp/runtime-saved"
run_preflight
expect_failure "missing NVIDIA runtime rejected"
expect_output "missing NVIDIA runtime rejected" "NVIDIA container runtime not found"
mv "$tmp/runtime-saved" "$runtimebin/nvidia-container-runtime"

run_preflight "FAKE_RUNTIME_FAIL=1"
expect_failure "failing NVIDIA runtime rejected"
expect_output "failing NVIDIA runtime rejected" "NVIDIA container runtime command failed"

run_preflight "CONTAINERD_CONFIG_PATH=$plain_conf"
expect_failure "containerd config without NVIDIA runtime rejected"
expect_output "containerd config without NVIDIA runtime rejected" "no NVIDIA runtime entry"

run_preflight "CONTAINERD_CONFIG_PATH=$tmp/does-not-exist.toml"
expect_failure "unreadable containerd config rejected"
expect_output "unreadable containerd config rejected" "no readable containerd or k3s config"

mv "$dockerbin/docker" "$tmp/docker-saved"
run_preflight
expect_failure "missing Docker rejected when building images"
expect_output "missing Docker rejected when building images" "docker not found"

dummy_binary="$tmp/gpu-reconcile-scheduler"
printf '#!/bin/sh\nexit 0\n' >"$dummy_binary"
chmod +x "$dummy_binary"
run_preflight "SKIP_IMAGE_BUILD=1" "GPU_RECONCILE_BIN=$dummy_binary"
expect_success "SKIP_IMAGE_BUILD=1 without Docker accepted"
expect_output "SKIP_IMAGE_BUILD=1 without Docker accepted" "Docker is not required"
mv "$tmp/docker-saved" "$dockerbin/docker"

run_preflight "FAKE_DOCKER_FAIL=1"
expect_failure "unreachable Docker daemon rejected"
expect_output "unreachable Docker daemon rejected" "daemon is not reachable"

run_preflight "SKIP_IMAGE_BUILD=1" "GPU_RECONCILE_BIN="
expect_failure "SKIP_IMAGE_BUILD=1 without binary rejected"
expect_output "SKIP_IMAGE_BUILD=1 without binary rejected" "requires GPU_RECONCILE_BIN"

mv "$fakebin/kubectl" "$tmp/kubectl-saved"
run_preflight
expect_failure "missing kubectl rejected"
expect_output "missing kubectl rejected" "kubectl not found"
mv "$tmp/kubectl-saved" "$fakebin/kubectl"

mv "$fakebin/k3s" "$tmp/k3s-saved"
run_preflight
expect_failure "missing k3s CLI rejected"
expect_output "missing k3s CLI rejected" "k3s CLI not found"
mv "$tmp/k3s-saved" "$fakebin/k3s"

printf '\ntest-preflight: %d passed, %d failed\n' "$record_pass" "$record_fail"
if [ "$record_fail" -gt 0 ]; then
  printf 'test-preflight: FAILED\n' >&2
  exit 1
fi
printf 'test-preflight: PASSED\n'
