# Eviction API smoke probe

Status: local harness ｜ last updated: 2026-12-19.

`experiments/eviction-smoke` is a small local probe over `pkg/preempt`'s
standard-library `policy/v1` Eviction client and `NewEvictionHook` bridge. It
takes an explicit API server URL, bearer token (or token file), and optional CA
file; it never reads kubeconfig or implicit service-account credentials. It is
fixture/smoke evidence for a local kind or test API server, not a real-cluster
conformance run and not a GPU or device-enforcement test.

## Actions

| Action | Behavior |
|---|---|
| `evict` | POST one `policy/v1` Eviction to `/api/v1/namespaces/{namespace}/pods/{name}/eviction`. `-expect accepted` requires a 2xx response; `-expect throttled` requires the 429 classification; `-expect pdb` additionally requires the 429 message to report a disruption-budget denial. |
| `hook` | Build a local in-memory executor with one active victim lease whose PodID is `namespace/pod`, then call `preempt.ExecuteWithHooks` with `NewEvictionHook`. A successful remote eviction must move the local victim lease to `failed` and bind a local incoming lease as `active`. |

Every mode validates the action, target DNS names, token source, timeout, and
expectation before any HTTP request. Tokens are read only from `-token` or the
named token file and are redacted from errors and output.

```bash
go run ./experiments/eviction-smoke \
  -action evict \
  -api-url https://127.0.0.1:6443 \
  -namespace gpu-reconcile-eviction \
  -pod eviction-smoke-allowed \
  -token-file /path/to/token \
  -ca-file /path/to/ca.crt \
  -expect accepted
```

## Kind smoke

`test/e2e/kind/eviction.sh` runs this probe against a kind kube-apiserver using
a least-privilege ServiceAccount token and CA file extracted from the cluster.
It creates a PDB-protected pod that must stay running after a 429 PDB rejection,
an unprotected pod that must be evicted and disappear, and a pod evicted through
`NewEvictionHook`. When Docker or kind is unavailable the script prints SKIP and
exits 0.

The `e2e` workflow wraps this step with a full transcript and metadata
(`commit`, `run_id`, `cluster`, `started_at`) and uploads the
`kind-eviction-transcript` artifact on success or failure. On 2026-12-19 the
GitHub-hosted kind CI run 50430233947 passed this step and uploaded the
artifact; see [evidence/eviction-kind.md](../../evidence/eviction-kind.md).
The local host had no running Docker daemon and no `kind`, so local repeats
were skipped; that CI result is a synthetic kind smoke only.

```bash
bash test/e2e/kind/eviction.sh
go test ./experiments/eviction-smoke
```

The harness does not make the kube-scheduler adapter a standalone scheduler
binary and does not change the PreFilter boundary. G-100 remains open, and real
kube-scheduler cluster conformance remains owner-gated G-30.
