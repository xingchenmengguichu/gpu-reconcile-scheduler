# Local GPU and Feishu validation

Status: local validation record and cleanup checklist; last updated: 2027-01-02.
This page records platform-limited local checks. Neither result is native Linux
claim-grade evidence, a real-cluster validation, or a production Feishu
deployment claim.

## Local GPU smoke

Script: `hack/local-gpu-smoke.py`. Run from the
repository root with Go available:

```bash
python hack/local-gpu-smoke.py
```

The script performs three bounded steps:

1. Reads GPU memory through `nvidia-smi` without recording UUID, serial, or
   hostname.
2. Builds the CLI in a temporary directory and runs `telemetry collect` on the
   real `nvidia-smi` CSV rows into a temporary snapshot, then verifies the
   snapshot matches the observed total, used, and free MiB values.
3. If the CUDA driver API is available, creates a temporary CUDA context,
   allocates and frees 1 MiB, destroys the context, and checks used memory
   returns near baseline. All objects live in the short-lived process.

Safety: no driver install or update, no system or network configuration change,
no `.env` modification, no persistent process or listener, and no repository
files written. The temporary directory is removed when the process exits.

### Recorded local result (2027-01-02)

| Step | Observed result |
|---|---|
| Host GPU query | NVIDIA GeForce RTX 4060 Laptop GPU; total 8188 MiB, used 1606 MiB, free 6352 MiB before probe |
| Telemetry collect | `cards=1`, card `local-gpu-smoke/card-0`, memory 8188 MiB, used 1606 MiB, free 6352 MiB; matched input |
| CUDA allocation probe | `status=passed`, 1 MiB allocated, freed, context destroyed |
| After probe | used 1589 MiB, free 6369 MiB, used delta `-17` MiB (within normal GPU background variation) |
| Cleanup | Script exited; temporary directory removed; no server or listener started; no lingering process. Follow-up check: no `local-gpu-smoke-*` temporary directory, no listening demo ports (18081/18090), no leftover demo process; GPU used 1609 MiB/free 6349 MiB near the 1606/6352 baseline |
| Evidence class | `platform-limited` local functional verification (`claim_grade=false`) |

This proves the local GPU was readable and a bounded CUDA allocation could be
created, freed, and released on this host. It does not prove native Linux
claim-grade out-of-memory behavior, real multi-card/DRA/MIG support, or
cluster readiness.

## Real Feishu controlled test

Script: `hack/feishu-live-test.sh`. Go test:
`TestFeishuLiveOwnerGated` in `pkg/notify/feishu_live_test.go`.

The test reads the webhook only from an owner-injected input:

- environment variable `FEISHU_TEST_WEBHOOK_URL`, or
- restricted file `FEISHU_TEST_WEBHOOK_FILE` (absolute path, regular file, no
  symlink or `..`, mode `0600` on POSIX; file value takes precedence).

Do not put the webhook value in chat, source, examples, tests, logs, or the
repository. Optional `FEISHU_TEST_ALLOWED_HOSTS` overrides the default host
allowlist (`open.feishu.cn`, `open.larksuite.com`).

Behavior:

- With neither input set, the script prints an explicit `SKIP` and performs no
  network call. The Go test skips with the same message.
- With an input set, it validates the URL through `FeishuSender` (HTTPS,
  allowlist, public-address resolution, no redirects, port 443, bounded
  timeout and response size) and sends exactly one credential-free verification
  card using local rate limits. Success requires Feishu to answer `code` `0`;
  a keyword, address allowlist, or signature rejection is reported as failure.
  It records only success/failure and elapsed milliseconds; it never prints the
  webhook URL, response body, or secret.
- Failure is reported as failure; it is never converted to a pass.

### Recorded result (2027-01-02)

```text
feishu live test: SKIP (no owner-injected FEISHU_TEST_WEBHOOK_URL or FEISHU_TEST_WEBHOOK_FILE)
```

No secret was injected in the environment or a restricted file for this run,
so no real Feishu request was made and no delivery success is claimed. The
owner can run `bash hack/feishu-live-test.sh` after injecting the secret into
the environment or a restricted file; send count is one. Real Feishu delivery
remains owner-gated and unrun in this record.

## Cleanup checklist

- Confirm `hack/local-gpu-smoke.py` exited and its temporary directory is gone.
- Confirm no GPU-holding test process or panel listener remains
  (`nvidia-smi`, `Get-Process`/`ps` as appropriate; do not kill unrelated user
  processes).
- Confirm no temporary files or webhook values were written to the repository
  or logs; `bash hack/verify-sensitive.sh` remains clean.
- If a real Feishu test is later run, record only pass/fail, time, allowlist
  validation result, and elapsed time; never record the webhook URL or message
  response body.
