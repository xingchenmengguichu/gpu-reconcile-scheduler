# Single-node environment preflight and cluster runbook

Read-only preflight and operator runbook for the cluster phase of the
[single-node protocol](../README.md). The preflight checks an existing host
and k3s cluster; it never installs packages, starts services, or changes
cluster objects. A missing or unverifiable prerequisite exits nonzero. There is
no skip-as-pass path.

## Files

| File | Purpose |
|---|---|
| [preflight.sh](preflight.sh) | Read-only prerequisite checks. Prints `PASS`, `FAIL`, `WARN`, and `INFO` lines; exits 0 only when no check failed |
| [test_preflight.sh](test_preflight.sh) | Pure shell self-test with fake `uname`, `nvidia-smi`, `kubectl`, `k3s`, Docker, NVIDIA runtime, and `ldconfig` commands. Needs no GPU and no cluster |
| [run_native_linux.sh](run_native_linux.sh) | Claim-grade native-Linux stage runner: fails closed on a dirty tracked or untracked non-ignored source tree, missing approval fields, or an invalid reviewer handoff; records approval, reviewer, source commit/tree/archive hash, provenance, and sanitized transcripts for preflight, touch canary, k3s GPU smoke, collect, and cluster, and runs them in fixed order |
| [test_run_native_linux.sh](test_run_native_linux.sh) | Pure shell self-test with fake preflight, harness, smoke, and git commands. Needs no GPU and no cluster |
| [run_native_closed_loop.sh](run_native_closed_loop.sh) | Owner-gated native closed-loop deployment runner: requires explicit owner approval, runs preflight, the production closed-loop harness phase, and the handoff check, and writes a claim-grade manifest only after all stages pass. Unrun in the repository |
| [test_run_native_closed_loop.sh](test_run_native_closed_loop.sh) | Pure shell self-test with fake preflight, closed-loop harness, and handoff commands. Needs no GPU and no cluster |
| [run_wsl_platform_limited.sh](run_wsl_platform_limited.sh) | Platform-limited WSL2 functional runner: runs preflight, k3s GPU smoke with a unique namespace, and lease-only admission flow; archives sanitized transcripts and writes `claim_grade=false` output under `platform-limited/` |
| [test_run_wsl_platform_limited.sh](test_run_wsl_platform_limited.sh) | Pure shell self-test with fake preflight, harness, smoke, kubectl, git, and host commands. Needs no GPU and no cluster |

## Preconditions

Run the preflight and the harness inside the Linux or WSL2 host that owns the
GPU and the k3s node. Do not run them from Windows PowerShell or Git Bash
against a WSL2 node.

| Item | Requirement | Check command or source |
|---|---|---|
| Host | Native Linux or WSL2 kernel. WSL1 and other kernels fail | `uname -s`, `uname -r`; WSL2 kernel contains `microsoft-standard` |
| Python | Python 3.8 or newer; the harness uses the standard library only | `python3 --version` |
| k3s CLI | `k3s` command available on the node host | `k3s --version` |
| kubeconfig | `kubectl` reaches the cluster; one node is selected, or `NODE_NAME` names one | `kubectl get nodes -o wide` |
| Node state | Selected node has `Ready=True` and kubelet version contains `+k3s` | `kubectl get node <node> -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}'`; `kubectl get node <node> -o jsonpath='{.status.nodeInfo.kubeletVersion}'` |
| Device plugin | At least one Pod whose container image contains `k8s-device-plugin` is Running | `kubectl get pods -A -o wide`; `kubectl get pods -A -o jsonpath='{range .items[*]}{range .spec.containers[*]}{.image}{"\n"}{end}{end}' \| grep k8s-device-plugin` |
| Time-slicing | Node allocatable `nvidia.com/gpu` is at least 4 | `kubectl get node <node> -o jsonpath='{.status.allocatable["nvidia.com/gpu"]}'` |
| Idle node | No Pending or Running Pod outside `kube-system` requests or limits `nvidia.com/gpu` | `kubectl get pods -A`; preflight inspects the Pod JSON |
| NVIDIA driver | `nvidia-smi` query for GPU index 0 returns a name, numeric memory values, and a driver version; `libcuda.so.1` is readable (via `ldconfig -p`, a standard driver path, or `CUDA_DRIVER_LIBRARY`) | `nvidia-smi --query-gpu=index,name,memory.total,memory.used,memory.free,driver_version --format=csv,noheader,nounits`; `ldconfig -p \| grep libcuda.so.1` |
| GPU capacity | Idle free memory at least 5120 MiB | `python3 experiments/single-node/harness.py plan` reports `cluster_gate.minimum_idle_free_mib` |
| k3s containerd | Image build path needs `k3s ctr -n k8s.io images ls -q` to succeed so experiment images can be imported | `k3s ctr -n k8s.io images ls -q` |
| Container runtime | `nvidia-container-runtime`, `nvidia-container-cli`, or `nvidia-ctk` exists; k3s or containerd config contains an NVIDIA runtime entry | `command -v nvidia-container-runtime nvidia-container-cli nvidia-ctk`; `grep -E 'nvidia-container-runtime\|runtimes\.nvidia\|nvidia-container-runtime-hook' /var/lib/rancher/k3s/agent/etc/containerd/config.toml /var/lib/rancher/k3s/agent/etc/containerd/config.toml.tmpl 2>/dev/null` |
| Docker | Required only when building images. With `SKIP_IMAGE_BUILD=1`, `GPU_RECONCILE_BIN` must be executable and images must already be loaded | `docker version --format '{{.Server.Version}}'` |
| Images | The kube-scheduler, CUDA probe base, distroless baseline, and Go build images are pullable or preloaded | See [the protocol](../README.md) and the Dockerfiles beside it |
| Disposable cluster | `kubectl` points at a disposable local k3s cluster. The harness creates a unique Namespace, cluster-scoped RBAC objects, a secondary scheduler, an extender, and admission services | `kubectl config current-context`; review [the protocol](../README.md) |

The 5120 MiB minimum is the lease request 4096 MiB plus margin 512 MiB plus
reserve 512 MiB. The hidden-grid maximum 4096 MiB plus reserve 512 MiB is
4608 MiB, so the lease requirement is the binding limit. Both the constants and
the resulting minimum come from `single_node.py` and the plan command.

The preflight also records the GPU baseline (`total`, `used`, `free`, driver)
and warns when `nvidia-smi` reports more than one GPU or any compute process.
Warnings do not replace failures; confirm the card is idle or record the
baseline activity before the run.

### Environment variables

| Variable | Default | Effect |
|---|---|---|
| `NODE_NAME` | unset | Selects a node when the cluster has more than one; preflight fails on multiple nodes without it |
| `SKIP_IMAGE_BUILD` | `0` | Set to `1` when images are preloaded and a telemetry binary is supplied; Docker is then not required |
| `GPU_RECONCILE_BIN` | unset | Executable telemetry binary required by `SKIP_IMAGE_BUILD=1` |
| `PYTHON_BIN` | `python3` | Python 3 interpreter used for JSON parsing and version check |
| `CONTAINERD_CONFIG_PATH` | unset | Explicit k3s or containerd config file to inspect when the defaults are unreadable or live elsewhere |
| `CUDA_DRIVER_LIBRARY` | unset | Explicit readable path to `libcuda.so.1`; required only when `ldconfig -p` and the standard paths do not find it |
| `REQUIRE_NATIVE_LINUX` | `0` | Set to `1` to fail on WSL2 instead of only warning; use when an out-of-memory prevention claim is required |

## Checks and commands

```bash
bash experiments/single-node/env/preflight.sh
bash experiments/single-node/env/test_preflight.sh
```

`preflight.sh` exits 0 only when every required check passes and exits 1 when
any check fails. Run the self-test on a workstation without a GPU or cluster.
The script only executes read-only queries: `uname`, `command -v`, version
commands, `nvidia-smi --query-*`, `kubectl get`, `k3s ctr ... images ls -q`,
`ldconfig -p`, `grep` on config files, and Python JSON parsing. It does not
write files, install packages, start or restart services, or apply or delete
Kubernetes objects.

## Native runner provenance and fail-closed checks

`run_native_linux.sh` requires a clean source repository (`git rev-parse HEAD`
succeeds, `git rev-parse HEAD^{tree}` yields the tree hash, `git archive
--format=tar` yields the source archive hash, and `git status --porcelain
--untracked-files=all` is empty) before it creates the output root or runs any
stage. Tracked changes and untracked non-ignored files both make the source
tree dirty; a dirty or unreadable tree, missing tree/archive hash, or a
source-inspection failure exits 1 with no output directory and no manifest.
The runner also requires `approved_by`, `approval_reference`, and
`approval_scope=native-linux-claim-grade`, plus a separate reviewer handoff
(`reviewer` and `reviewer_handoff_reference`) whose reviewer differs from
`approved_by`; these can be passed as flags or matching environment variables.
The runner records `approval`, `reviewer_handoff`, and `source`
(`commit`, `tree`, `archive_sha256`) with provenance in both `environment.json`
and `manifest.json`. Provenance fields are `git_commit`, `tracked_tree`
(`clean` for a completed claim-grade run), and `scripts`, mapping relative
paths of `harness.py`, `single_node.py`, `preflight.sh`,
`run_native_linux.sh`, `run_wsl_platform_limited.sh`,
`run_native_closed_loop.sh`, and `experiments/k3s-gpu-smoke/run.sh` to their
SHA-256 digests. The harness writes the same provenance fields in
`metadata.json` for collect, cluster, lease-only, and closed-loop runs. Stage
order and exit-code propagation are unchanged: preflight, touch canary, k3s
GPU smoke, collect, cluster, then manifest and checksum verification.

The runner archives sanitized transcripts at `transcripts/preflight.log`,
`transcripts/touch-canary.log`, `transcripts/k3s-gpu-smoke.log`,
`transcripts/collect.log`, and `transcripts/cluster.log`, and records those
paths on the corresponding manifest stages. Hostnames, node names, UUIDs,
IPv4 addresses, bearer/token-shaped values, and long hex secrets are redacted
before writing; raw console logs remain only on the terminal and in the
temporary directory removed on exit. Successful output includes the
transcripts in `SHA256SUMS`. Any failed stage keeps partial output and
sanitized transcripts for inspection but writes no `manifest.json` and no
`SHA256SUMS`. No native Linux claim-grade run has been executed; the native
runner remains owner-gated.

## Native closed-loop runner (owner-gated, unrun)

[run_native_closed_loop.sh](run_native_closed_loop.sh) prepares the
pre-registered native closed-loop deployment phase from
[the protocol](../README.md#experiment-3-native-closed-loop-deployment-owner-gated-unrun).
It requires explicit owner approval, recorded approval fields, a separate
reviewer handoff, and a native Linux host:

```bash
export APPROVED_BY=<owner> APPROVAL_REFERENCE=<approval-id>
export APPROVAL_SCOPE=native-linux-closed-loop
export REVIEWER=<reviewer> REVIEWER_HANDOFF_REFERENCE=<review-id>
OWNER_APPROVED_NATIVE_CLOSED_LOOP=1 \
  bash experiments/single-node/env/run_native_closed_loop.sh
bash experiments/single-node/env/run_native_closed_loop.sh --owner-approved \
  --approved-by <owner> --approval-reference <approval-id> \
  --approval-scope native-linux-closed-loop --reviewer <reviewer> \
  --reviewer-handoff-reference <review-id>
```

| Stage | Command and behavior |
|---|---|
| 1. Preflight | `REQUIRE_NATIVE_LINUX=1 bash experiments/single-node/env/preflight.sh`; archives `transcripts/preflight.log` |
| 2. Closed-loop deployment | `python3 experiments/single-node/harness.py closed-loop --output-dir <output_root>/closed-loop --owner-approved --require-native-linux --approved-by ... --approval-reference ... --approval-scope native-linux-closed-loop --reviewer ... --reviewer-handoff-reference ...`; runs the collector-owned real node telemetry, production admission/extender/scheduler/gate-controller/webhook/observer, baseline stability, the held-device negative control, evidence-gated release, and capacity reuse; archives `transcripts/closed-loop.log` |
| 3. Handoff check | `python3 experiments/single-node/render_results.py --closed-loop-handoff <output_root>/closed-loop`; recomputes criteria from raw rows and validates native scope, provenance, approval, reviewer handoff, source record, deployment contract, baseline, timer-arm asymmetry, and grid; archives `transcripts/handoff.log` |

The default output root is
`experiments/single-node/results/native-closed-loop-<UTC>`. The runner refuses
an existing output directory, a dirty tracked or untracked non-ignored source
tree, missing or mismatched approval fields, a missing or self-attesting
reviewer handoff, missing tree/archive hashes, WSL2, or missing owner approval
before creating output. It writes `environment.json` (schema
`native-closed-loop-environment/v1`), `manifest.json` (schema
`native-closed-loop-run/v1`), and `SHA256SUMS` only after all three stages pass;
any failure retains partial output without a manifest or checksum file. No
native closed-loop run has been executed. The prepared deployment targets the
ADR 0029 contracts: `static-capacity` declared source (allocator state requires
explicit allocator identity and a fresh timestamp), a persistent host journal
directory, one live lease per card, webhook scheduler enrollment with TLS,
a collector sharing one atomic snapshot volume, and observer release evidence
sourced from that collector snapshot. The observer and gate-controller
deployments must be checked against the ADR 0028/0029 flags at the run commit
before the first owner-gated run.

## WSL2 platform-limited runner

WSL2 GPU passthrough still uses the Windows WDDM driver and can overcommit GPU
memory past measured free memory, so the touch canary failed on WSL2. Use
[run_wsl_platform_limited.sh](run_wsl_platform_limited.sh) only for a
functional check inside the WSL2 Linux distribution: it runs the read-only
preflight, the k3s GPU smoke, and the lease-only admission flow. It never runs
the touch canary, the collect grid, or the cluster gate grid, and it never
claims out-of-memory prevention. Run it from the WSL2 shell, not from Windows
PowerShell or Git Bash.

```bash
bash experiments/single-node/env/run_wsl_platform_limited.sh

# optional fresh output directory
OUTPUT_ROOT=experiments/single-node/platform-limited/wsl2-manual \
  bash experiments/single-node/env/run_wsl_platform_limited.sh
```

| Stage | Command and behavior |
|---|---|
| 1. Preflight | `bash experiments/single-node/env/preflight.sh` with `REQUIRE_NATIVE_LINUX` unset; WSL2 prints a WDDM warning and must exit 0 |
| 2. k3s GPU smoke | `REQUIRE_K3S_GPU=1 NAMESPACE=gpu-reconcile-wsl-smoke-<UTC>-<pid> KEEP_RESOURCES=0 KEEP_TEMP=0 bash experiments/k3s-gpu-smoke/run.sh`; requires the `k3s-gpu-smoke: passed` marker; removes the unique namespace after the stage |
| 3. Lease | `python3 experiments/single-node/harness.py lease --output-dir <output_root>/lease`; validates the admission and lease flow only |

The runner requires a WSL2 Linux host (`uname -s` is `Linux` and either
`uname -r` contains `microsoft` or `WSL_DISTRO_NAME` is set). It rejects
Windows and native Linux hosts before creating output. It unsets an inherited
`REQUIRE_NATIVE_LINUX` and never passes `--require-native-linux` to any stage.
The runner stops at the first failed stage and writes no `manifest.json` or
`SHA256SUMS` on failure; `environment.json`, sanitized transcripts, and partial
`lease/` files stay for inspection. It archives redacted transcripts at
`transcripts/preflight.log`, `transcripts/k3s-gpu-smoke.log`, and
`transcripts/lease.log` and records their paths on the manifest stages.

### Output and manifest

The default output root is `experiments/single-node/platform-limited/wsl2-<UTC>`
with a UTC timestamp in `YYYYMMDDTHHMMSSZ` form. The runner refuses an existing
output directory and refuses an `OUTPUT_ROOT` inside
`experiments/single-node/results/`, so platform-limited output cannot be
written as active results evidence.

`manifest.json` is written only after all three stages pass. It records:

- `schema`: `wsl2-platform-limited-run/v1`, `status`: `passed`
- `platform_class`: `wsl2`, `claim_grade`: `false`,
  `evidence_scope`: `platform-limited-wsl2`
- `oom_prevention_claimed`: `false`, `active_results_allowed`: `false`,
  `paper_evidence_allowed`: `false`, and a usage note that this output is not
  active results or paper evidence
- stage order and exit codes: `preflight`, `k3s_gpu_smoke`, `lease`
- `environment.json`, provenance, and `SHA256SUMS` covering every output file
  except `manifest.json` and `SHA256SUMS`

`environment.json` is sanitized: it records `uname -s/-r/-m`, the WSL2 kernel
release, Python and Go version strings, the git commit, clean tracked-tree
state, script SHA-256 digests, and the GPU baseline query
(`index,name,memory.total,memory.used,memory.free,driver_version`). The runner
archives sanitized preflight, k3s smoke, and lease transcripts under
`transcripts/`; hostnames, `NODE_NAME`, UUIDs, IP addresses, bearer/token
values, and long hex secrets are redacted before writing. The runner and
manifest do not store tokens, pod UIDs, node names, GPU UUIDs, hostnames, or IP
addresses. The frozen `wsl2-20261229` archive predates transcript archival and
has external pins in `hack/verify-active-evidence.sh`; it records only stage
status for the k3s smoke, not raw logs, so it remains non-auditable; see
[platform-limited/README.md](../platform-limited/README.md).

### Cleanup

The runner removes the unique smoke namespace with
`kubectl delete namespace <unique-name> --ignore-not-found --timeout=60s` and
removes its temporary directory. The smoke script removes its own objects and
port-forward; the runner starts no port-forward. Cleanup is narrow: it does not
run a broad prune, does not uninstall k3s, Docker, the NVIDIA driver, or the
container runtime, and does not unregister the WSL distribution.

After copying the platform-limited output out of the distribution, terminate
WSL from Windows with `wsl --terminate <distro>`. Do not run `wsl --unregister`
or uninstall components as routine cleanup. Verify the unique namespace is
gone inside the distribution:

```bash
kubectl get namespaces -o name | grep 'gpu-reconcile-wsl-smoke-' || true
```

### Expected precondition failures

| Condition | Result |
|---|---|
| Native Linux kernel without `WSL_DISTRO_NAME`, or Windows/non-Linux shell | Exits 1 before creating output |
| Existing `OUTPUT_ROOT`, or output inside `experiments/single-node/results/` | Exits 1 before creating output |
| Dirty tracked tree or missing git commit | Exits 1 before creating output |
| Preflight exits nonzero (missing `kubectl`, `k3s`, `nvidia-smi`, device plugin, time-slicing slots, idle free memory, or containerd access) | Exits with the preflight code; no smoke or lease stage |
| `k3s-gpu-smoke/run.sh` exits nonzero or omits `k3s-gpu-smoke: passed` | Exits nonzero; unique namespace removed; no lease stage |
| `harness.py lease` exits nonzero (missing lease command or lease precondition) | Exits with the lease code; no manifest or checksums |

Self-test without a GPU or cluster:

```bash
bash experiments/single-node/env/test_run_wsl_platform_limited.sh
```

## WSL2, WDDM, and the canary gate

WSL2 GPU passthrough still runs through the Windows WDDM driver. On
2026-12-28 both Windows/WDDM and WSL2 were tested with a touched
`H=4096, R=6144` cell: both still succeeded with `committed_mib=6144` while
measured free memory was under 2.9 GiB. WSL2 is therefore not valid for the
out-of-memory claim. Use a native Linux single-GPU host and set
`REQUIRE_NATIVE_LINUX=1`; keep WSL2 only for read-only preflight or lease
experiments that do not claim OOM prevention, using the platform-limited
runner above.

Two effects matter for this protocol:

- WDDM can overcommit GPU memory. A `cuMemAlloc` request above measured free
  memory may succeed, even after pages are written. The pre-registered collect
  run on Windows/WDDM and the touch canary recorded allocation successes past
  measured free; see [RESULTS.md](../RESULTS.md) for the recorded counts.
- Windows host processes are not guaranteed to appear in the WSL2 GPU
  accounting context. The hidden holder, the harness, and the k3s node must
  run in the same Linux GPU domain. Run the harness inside the Linux host, not
  from Windows against a WSL2 kubeconfig.

A WSL2 preflight prints a WDDM warning and still checks every prerequisite.
For a claim-grade run, require native Linux and treat the canary gate below as
mandatory.

### Canary 1: GPU memory failure canary

Run inside the same WSL2 or Linux GPU domain and with the card idle:

```bash
python3 experiments/single-node/harness.py collect \
  --output-dir /tmp/single-node-touch-canary \
  --hidden-mib 0,4096 \
  --request-mib 6144 \
  --margins 512 \
  --repeats 3 \
  --touch \
  --require-actual-failure
```

This canary grid forces page commit (`--touch`) and requires at least one
real out-of-memory allocation or commit failure with CUDA error code 2
(`--require-actual-failure`).

| Exit code | Meaning | Action |
|---:|---|---|
| `0` | The canary observed a real out-of-memory allocation or commit failure and its criteria held | Continue to the cluster runtime canary |
| `4` | No out-of-memory failure was observed; WDDM or the host still overcommits | Stop. Do not claim OOM prevention. Move to a native Linux GPU host or obtain explicit approval for a negative-only run |
| `3` | Valid rows were written but a pre-registered criterion failed | Inspect the canary output and stop |
| `1` | A precondition or measurement error occurred | Fix the environment and rerun the canary |

Canary output under `/tmp` is not experiment evidence. For a claim-grade run,
run the preflight with `REQUIRE_NATIVE_LINUX=1` on a native Linux host.

### Canary 2: k3s GPU runtime canary

On the disposable cluster, after the memory canary passes:

```bash
REQUIRE_K3S_GPU=1 bash experiments/k3s-gpu-smoke/run.sh
```

This existing smoke checks the real k3s path: four concurrent time-sliced GPU
Pods, the extender filter, telemetry push, and the optional admission lifecycle.
It must end with `k3s-gpu-smoke: passed`. See
[the k3s GPU smoke](../../k3s-gpu-smoke/README.md) for its environment overrides.
It creates and removes its own objects; it does not delete the namespace, so
remove a dedicated namespace after the run. Both canaries are gates: do not
start the full cluster grid until both pass.

## System changes that need user confirmation

None of these changes is performed by `preflight.sh`, `test_preflight.sh`, or
the canary commands. Each requires explicit user approval before an operator
runs it.

| Change | Why | Restart or re-login |
|---|---|---|
| Enable WSL2, install or update the distribution/kernel (`wsl --install`, `wsl --update`), enable Windows virtualization features | GPU passthrough and the Linux node | Windows reboot and `wsl --shutdown` as required |
| Install or update the NVIDIA Windows driver with WSL support | `nvidia-smi` and CUDA inside WSL2 | Windows reboot |
| Install k3s and start/enable its service | Single-node Kubernetes control plane and containerd | `systemctl start k3s` or a new login; restarting k3s restarts all workloads |
| Install NVIDIA Container Toolkit and configure the nvidia runtime in the k3s containerd config template | GPU containers and device plugin | Restart k3s or containerd |
| Deploy the NVIDIA device plugin and time-slicing configuration with replicas 4 | Advertise `nvidia.com/gpu: 4` and share one card | Device plugin Pods restart; existing GPU Pods are disrupted |
| Install and start Docker Engine; add the user to the docker group | Build and import the experiment images | Start the daemon; group change needs a new login |
| Pull or preload digest-pinned images | kube-scheduler, CUDA probe, baseline, and build stages | No service restart; changes local image stores |
| Copy the k3s kubeconfig to the user and set permissions | `kubectl` access without root | No restart; kubeconfig chmod is local |
| Change WSL memory or CPU settings in `.wslconfig` | Give the VM enough memory for images and the harness | `wsl --shutdown` or Windows reboot |

## Cluster run order

1. Confirm the preconditions and obtain approval for any system change above.
2. Run the preflight and require exit 0:

   ```bash
   bash experiments/single-node/env/preflight.sh
   ```

3. Run the GPU memory canary and require exit 0:

   ```bash
   python3 experiments/single-node/harness.py collect \
     --output-dir /tmp/single-node-touch-canary \
     --hidden-mib 0,4096 \
     --request-mib 6144 \
     --margins 512 \
     --repeats 3 \
     --touch \
     --require-actual-failure
   ```

4. Run the k3s GPU runtime canary and require `k3s-gpu-smoke: passed`:

   ```bash
   REQUIRE_K3S_GPU=1 bash experiments/k3s-gpu-smoke/run.sh
   ```

5. Confirm the card is idle in a quiet window, capture the baseline with the
   query above, and stop other GPU work. Run the plan command, then the
   cluster phase:

   ```bash
   python3 experiments/single-node/harness.py plan
   python3 experiments/single-node/harness.py cluster \
     --output-dir results/cluster --require-actual-failure
   ```

   With preloaded images and a host telemetry binary:

   ```bash
   SKIP_IMAGE_BUILD=1 GPU_RECONCILE_BIN=/path/to/gpu-reconcile-scheduler \
     python3 experiments/single-node/harness.py cluster \
       --output-dir results/cluster --require-actual-failure
   ```

6. Read the exit code and outputs. `cluster` prints the pre-registered grid
   counts: 27 trials per gate arm and 10 paired lease trials. It writes
   `cluster_gate_trials.csv`, `cluster_gate_summary.json`, `lease_trials.csv`,
   `lease_summary.json`, `summary.json`, and `metadata.json` in the output
   directory. Exit `0` means every pre-registered criterion held; exit `4`
   means no declared-only out-of-memory startup failure at measured shortfall
   was observed, so the platform is invalid for the OOM claim; exit `3` means
   valid rows were written but a criterion failed; exit `1` means a precondition
   or harness error. A failed trial is data and is not retried to replace a
   result.

Run one cluster invocation at a time. Use a fresh output directory per run.
The harness deploys a secondary scheduler, the gate extender, and two
admission services, then removes them on exit unless `KEEP_RESOURCES=1` is
set.

## Cleanup

On a normal or error exit, the harness terminates its port-forwards and hidden
holders, deletes the run Namespace and the ClusterRole plus two
ClusterRoleBindings based on `gpu-reconcile-single-node-scheduler-<pid>` unless
`KEEP_RESOURCES=1` is set, and removes its temporary directory. Verify that
nothing remains:

```bash
kubectl get namespaces -o name | grep 'gpu-reconcile-single-node-' || true
kubectl get clusterrole,clusterrolebinding -o name | grep 'gpu-reconcile-single-node-scheduler-' || true
pgrep -af 'harness.py (cuda-holder|cluster)|kubectl.*port-forward' || true
```

If a run was interrupted or `KEEP_RESOURCES=1` was set, remove only the
objects and namespaces created by that run from a disposable cluster:

```bash
kubectl get namespaces -o name | grep 'gpu-reconcile-single-node-'
kubectl delete namespace <namespace>
kubectl delete clusterrolebinding <base> <base>-builtin --ignore-not-found
kubectl delete clusterrole <base> --ignore-not-found
```

`<base>` is `gpu-reconcile-single-node-scheduler-<pid>` and `<namespace>` is
`gpu-reconcile-single-node-<pid>` from the listing above.

Additional local cleanup:

```bash
# k3s GPU smoke leaves its namespace; delete it only if it was dedicated.
kubectl get namespace gpu-reconcile-system
kubectl delete namespace gpu-reconcile-system

# Canary output is temporary.
rm -rf /tmp/single-node-touch-canary

# Leftover harness temp directories are removed automatically; check first.
ls -d /tmp/single-node-cluster-* 2>/dev/null

# Imported local images remain in k3s containerd after the run.
sudo k3s ctr -n k8s.io images ls -q | grep -E 'gpu-reconcile-(scheduler|timer-baseline|probe)' || true
```

Remove imported images only when no later run needs them. Do not uninstall
k3s, Docker, the NVIDIA driver, or the container runtime as routine cleanup;
those are system changes that need explicit user confirmation.
