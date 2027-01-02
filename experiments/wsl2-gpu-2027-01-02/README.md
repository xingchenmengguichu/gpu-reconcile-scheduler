# WSL2 real-GPU active-loop check, 2027-01-02

Platform-limited, non-claim-grade archive of one run of
`test/e2e/wsl2-gpu/run.sh` on a single WSL2 GPU host. The design, result table,
and cleanup record are in
[docs/operations/wsl2-gpu-validation.md](../../docs/operations/wsl2-gpu-validation.md).

- `claim_grade` is `false`; `evidence_scope` is `platform-limited-wsl2`.
- This archive is not active evidence, is not under
  `experiments/single-node/results/`, and must not supply paper numbers.
- The transcript removes GPU identifiers, addresses, and run tokens.

## Reproduce

Run inside WSL2 Ubuntu with GPU passthrough and `kind`, `helm`, `docker`,
`python3`, `openssl`, and `base64` available:

```bash
bash test/e2e/wsl2-gpu/run.sh
```

The run creates a uniquely named kind cluster, deletes it on exit, and
writes `transcript.txt` and `summary.json` to `artifacts/e2e/wsl2-gpu` by
default.

## Files

| File | Content |
|---|---|
| `transcript.txt` | Timestamped, sanitized run transcript with the four checks, probe log, audit rejection line, and cleanup record |
| `summary.json` | Machine-readable check results and measured memory values |
| `environment.json` | Host, tool, chart, image, configuration, and cleanup facts |
| `SHA256SUMS` | SHA-256 digests of the three files above |
| `README.md` | This description |

## Result

All four checks passed. The collected telemetry reported 1968 MiB used at
baseline and a collector maximum of 3143 MiB while the CUDA probe held 1 GiB
(`before: 2016`, `holding: 3129`, `after free: 1986` MiB); the observer
released the lease after the probe exited; a 7014 MiB request against 5990 MiB
measured free was rejected with `measured_shortfall`.

## Limits

WSL2 uses the Windows WDDM driver and can overcommit GPU memory. The
collector and the CUDA probe Pod run privileged because a non-privileged Pod
cannot open the hostPath device node in its device cgroup. The check is a
functional test, not device enforcement, a native Linux result, a real
multi-card result, or a deployment recommendation.
