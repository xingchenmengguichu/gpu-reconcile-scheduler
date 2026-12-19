# Eviction API kind smoke

## Claim

On a GitHub-hosted single-node kind cluster pinned to Kubernetes 1.35.8, the
local `policy/v1` Eviction probe and `NewEvictionHook` bridge passed: a
PDB-protected pod's eviction attempt returned a 429 PDB denial and the pod
stayed `Running` without a deletion timestamp, an unprotected pod was accepted
and disappeared, and a pod evicted through `NewEvictionHook` disappeared after
the local victim lease moved to `failed` and the incoming lease moved to
`active`. This is a synthetic single-node kind smoke, not real-cluster
conformance, GPU/device enforcement, or a security certification.

## Setup

- Workflow: `.github/workflows/e2e.yml` job `kind extender smoke`, run
  [50430233947](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/runs/50430233947)
  job
  [155601619252](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/runs/50430233947/job/155601619252),
  CI merge-ref commit `cce75c1c89bbc7073624b672ac0bc1617f7a72bc` (PR #253 head
  `ade7e63857269cd737c75049ad0f91becccb9f14`), started
  `2026-12-19T02:17:19Z`.
- Cluster: kind v0.33.0 cluster `gpu-reconcile`, one `kindest/node:v1.35.8`
  node (digest pinned in the workflow), no GPU.
- Harness: `test/e2e/kind/eviction.sh` and `experiments/eviction-smoke`; test
  namespace `gpu-reconcile-eviction-26128`; a least-privilege ServiceAccount
  token and CA are extracted into temporary files and never printed; RBAC,
  PDB, and workload fixtures come from the repository.
- Capture: the workflow wrote `artifacts/e2e/eviction/transcript.log` and
  `metadata.txt` (`workflow=eviction-api-smoke`, `cluster=gpu-reconcile`,
  `run_id=50430233947`, `commit=cce75c1c…`, `started_at=2026-12-19T02:17:19Z`)
  and uploaded the `kind-eviction-transcript` artifact. For the downloaded
  artifact files: metadata SHA-256
  `c5c18d760b511eab8ea3895fe1cffe1f853dd187c2a487cf667e577afeaa6c1b`,
  transcript SHA-256
  `c2d0e75c70e9d8a645c28a57378d44a393420d8140b21f7a1f8dbb3579c3ed13`.
  Artifacts have 14-day retention; the excerpt below is from that run.

## Result

The `Run Eviction API smoke` and `Upload Eviction transcript` steps succeeded.
The script's assertions passed: the PDB-protected eviction returned
`outcome=pdb status=429` and its pod remained `Running:` with no deletion
timestamp; the allowed eviction was accepted and its pod disappeared; the
`NewEvictionHook` probe reported `outcome=accepted`, `victim_state=failed`,
`incoming_state=active`, and its pod disappeared. Transcript excerpt:

```text
Set kubectl context to "kind-gpu-reconcile"
namespace/gpu-reconcile-eviction-26128 created
node/gpu-reconcile-control-plane condition met
...
poddisruptionbudget.policy/eviction-smoke-pdb created
pod/eviction-smoke-protected created
pod/eviction-smoke-allowed created
pod/eviction-smoke-hook created
...
e2e: eviction smoke passed: protected pod rejected with 429 PDB; allowed pod evicted; NewEvictionHook verified
```

## Boundary

- Synthetic single-node kind smoke only: no real cluster, GPU/MIG/CUDA,
  standalone kube-scheduler adapter binary, HA, or scale/soak run.
- The probe covers one eviction per role (PDB-protected, allowed, hook) and
  reuses the harness's local API client; it does not prove that a real
  kube-scheduler custom adapter or device plugin enforces the outcome.
- ServiceAccount token and CA stayed in temporary files and were removed with
  the test resources; no credentials or kubeconfig are committed.
- G-100 remains open for real-cluster Eviction conformance, tamper-evident
  audit, distributed/cross-replica rate limits, and full RBAC; owner-cluster
  conformance remains G-30.

## Reproduce

With Docker and kind available, from the repository root:

```bash
bash test/e2e/kind/eviction.sh
go test ./experiments/eviction-smoke
```

The workflow step is `Run Eviction API smoke` in the `e2e` workflow; it needs
Docker plus kind and uploads the transcript artifact on success or failure.
