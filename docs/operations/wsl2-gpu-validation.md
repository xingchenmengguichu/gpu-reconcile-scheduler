# WSL2 real-GPU active-loop validation

Status: local validation record and cleanup checklist; last updated: 2027-01-02.
This page records a platform-limited functional check of the packaged
activeLoop on one WSL2 GPU. The result is `claim_grade=false`; it is not native
Linux claim-grade evidence, a real-cluster deployment, or a production
recommendation.

## Scope

- Command: `bash test/e2e/wsl2-gpu/run.sh` inside a WSL2 Ubuntu distribution
  with GPU passthrough.
- Run: 2027-01-02, chart tag `v0.0.8` with the published 0.0.8 images, kind
  `v0.33.0`, and node image
  `kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0`.
- Archive: [experiments/wsl2-gpu-2027-01-02](../../experiments/wsl2-gpu-2027-01-02/README.md)
  with the sanitized transcript, summary, environment, and `SHA256SUMS`.
- No NVIDIA container toolkit, CDI spec, root privilege, or Docker daemon
  configuration change is used; sudo is not required.

## Design

### GPU mounts without the toolkit

The kind node bind-mounts `/dev/dxg`, `/usr/lib/wsl/lib`, and
`/usr/lib/wsl/drivers` (the last two read-only). Pods reach them through
hostPath volumes. The collector mounts the library directory and the
`nvidia-smi` binary under the image's existing `PATH` entries, so the
collector script runs the real `nvidia-smi` without a custom environment.

### Device access and privileges

A non-privileged Pod cannot open the hostPath device node: the container
device cgroup does not allow the `/dev/dxg` major and CRI does not add
hostPath devices to it. Relaxing seccomp or AppArmor alone did not help; the
kind node has no AppArmor profiles loaded, and Docker bind-mount tests showed
the same block until a device cgroup rule was added. The collector and the
CUDA probe Pod therefore run privileged in this check. This is a
functional-check configuration, not a deployment recommendation; a real GPU
deployment needs a device plugin or CDI.

### Chart and image pairing

The check pairs the chart at the release tag matching `IMAGE_VERSION` with the
published images of that release. The working-tree chart at run time was not
compatible with the 0.0.8 images: the newer observer probe path `/readyz` is
not served by the 0.0.8 binary, while the tag chart probes `/healthz`.

Images are loaded on the host, saved, and imported into the node containerd
with `ctr images import`; the digest reference is then tagged explicitly. The
second scheduler uses the node-preloaded `registry.k8s.io/kube-scheduler`
tag, because the node containerd does not resolve the registry digest pin.

### Declared view and observer baseline

The card is declared as one whole card (`form: whole`, `sliceCount: 1`, and
declared free memory equal to card memory). The observer device-release
baseline is the measured start-of-run occupancy plus `DEVICE_RELEASE_SLACK_MIB`
(default 256 MiB); the transcript records the measured occupancy before and
after the run.

## Recorded result (2027-01-02)

| Check | Statement | Observed |
|---|---|---|
| a | Baseline stability and snapshot freshness | Five fresh snapshots, used 1570 MiB, spread 0 MiB, free 6388 MiB, card 8188 MiB matching node `nvidia-smi` |
| b | A lease-gated CUDA Pod allocates, touches, holds, and frees 1 GiB | Lease `lease-1` bound; probe used 1570 → 2685 → 1569 MiB; collector maximum used 2685 MiB |
| c | The observer confirms device release from real telemetry | Lease `lease-1` reached `released`, observer complete actions 0 → 1, post-run used 1572 MiB within baseline 1570 plus 256 slack |
| d | A request above the measured free memory is rejected | Request 7412 MiB against measured free 6388 MiB; gate stayed, no lease, audit `reserve: gate: measured_shortfall` |

Cleanup after the run:

| Item | State |
|---|---|
| Kind cluster | Deleted; `kind get clusters` count 0; node containers 0 |
| Docker daemon configuration | Unchanged; no CDI spec written |
| Privilege | No root; no sudo |
| GPU used | 1570 MiB after cleanup |
| Temporary directory | Removed |
| Tools | kind `v0.33.0` and helm `v4.3.3+gcd79a89` remain under `~/.local/grs-tools/bin`; the owner decides retention |

## What not to claim

- Not claim-grade, not native Linux, and not device enforcement, real
  multi-card, or a deployed cluster result.
- WSL2 uses the Windows WDDM driver and can overcommit GPU memory; the
  negative rejection check exercises admission policy, not hardware
  enforcement.
- Privileged Pods are a test configuration, not a deployment recommendation.
- The archived run is one functional pass; it says nothing about scheduler
  performance, production readiness, or real multi-node behavior.
