# WSL2 real-GPU functional check

This directory holds the platform-limited check that runs the packaged
activeLoop chart on a kind node inside WSL2 with the real GPU and the real
`nvidia-smi` collector. The design, recorded result, and cleanup checklist are
in [docs/operations/wsl2-gpu-validation.md](../../../docs/operations/wsl2-gpu-validation.md).
The evidence-class boundary is in
[docs/scope.md](../../../docs/scope.md#evidence-boundary).

```bash
bash test/e2e/wsl2-gpu/run.sh
```

## Scope and evidence boundary

- `claim_grade` is `false`. WSL2 uses the Windows WDDM driver and can
  overcommit GPU memory; a pass is a functional check, not device
  enforcement, real multi-card, native Linux, or claim-grade evidence.
- No NVIDIA container toolkit, CDI spec, root privilege, or Docker
  configuration change is used. The kind node bind-mounts `/dev/dxg`,
  `/usr/lib/wsl/lib`, and `/usr/lib/wsl/drivers`; the collector and the CUDA
  Pod reach them through hostPath volumes.
- A non-privileged Pod cannot open the hostPath device node because its
  device cgroup does not allow it, so the collector and the CUDA Pod run
  privileged. That is a functional-check configuration, not a deployment
  recommendation.
- The transcript removes GPU identifiers, addresses, and run tokens. The
  output directory defaults to `artifacts/e2e/wsl2-gpu` and is not tracked.

## What the run checks

| Check | Statement |
|---|---|
| a | Five consecutive real collector snapshots are fresh and stable and match the card memory reported by `nvidia-smi` |
| b | A lease-gated CUDA Pod allocates, touches, holds, and frees 1 GiB, and the real collector observes the allocation |
| c | The observer completes the lease only after the real telemetry reports occupancy at or below the configured baseline |
| d | Admission rejects a request above the measured free memory even though the declared view offers the whole card |

The run creates a uniquely named kind cluster, a namespace, a journal volume,
credentials, and webhook TLS secrets, and deletes the cluster on exit unless
`KEEP_CLUSTER=1` is set. It refuses to start when the cluster name already
exists.
