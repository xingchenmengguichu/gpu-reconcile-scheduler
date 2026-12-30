# Platform-limited lease checks

This directory holds non-active evidence from platform-limited functional
checks. It does not hold claim-grade results.

## Scope

- Platform: WSL2 with a single time-sliced GPU.
- Command: `harness.py lease --output-dir ...`.
- Phase: only the 10 paired lease trials (`timer_only` and `evidence_gated`,
  five repeats each).
- Checks: lease reserve, bind-before-activate scheduling gate, terminal
  evidence enforcement, and capacity return on the shipped admission path.
- `claim_grade` is `false` for WSL2, Windows/WDDM, and other non-native hosts.
  Only a native Linux run records `claim_grade: true`.

The lease check does not run the 54-trial cluster gate grid and does not
measure out-of-memory behavior. WSL2 can overcommit GPU memory, so these runs
do not support any out-of-memory prevention claim.

## Evidence boundary

Public `README.md`, `RESULTS.md`, `docs/`, and `paper/` treat only active,
native Linux evidence as claim-grade. Platform-limited outputs follow these
rules:

- Do not place outputs under `experiments/single-node/results/`.
- Do not add outputs to active `manifest_pins` in
  `hack/verify-active-evidence.sh`, to active paper numbers, or to generated
  LaTeX.
- Do not describe the runs as claim-grade or as out-of-memory prevention
  evidence.
- A frozen archive may have separate external pins in
  `hack/verify-active-evidence.sh`; those pins verify its bytes and full file
  set without registering it as active evidence.

Write command output under this directory, for example
`experiments/single-node/platform-limited/lease-only/`. The active renderer
rejects lease-only and platform-limited metadata instead of rendering it.

## Metadata

`harness.py lease` writes `lease_trials.csv`, `lease_summary.json`, and
`metadata.json`. Metadata records:

| Field | Value |
|---|---|
| `schema` | `single-node-lease-only-metadata/v1` |
| `kind` | `lease-only` |
| `mode` | `lease-only` |
| `platform_class` | Detected platform class |
| `claim_grade` | `false` for `wsl2`, `windows-wddm`, and `other`; `true` only for `native-linux` |
| `evidence_scope` | `platform-limited-wsl2` for WSL2; `platform-limited-windows-wddm`, `platform-limited-other`, or `native-linux` for the other classes |
| `provenance` | Commit, tracked-tree state, and script digests (new runs record both runner scripts) |
| `status` | `complete` or `error` |

No gate grid artifacts (`cluster_gate_trials.csv`, `cluster_gate_summary.json`)
are written by the lease command.

## Recorded WSL2 functional run (2026-12-29)

Run directory: `wsl2-20261229/` (with `manifest.json` and `SHA256SUMS`).
Environment: WSL2 Ubuntu, kernel `6.6.87.2-microsoft-standard-WSL2`,
RTX 4060 Laptop GPU, driver 566.24, k3s `v1.37.4+k3s1`, NVIDIA runtime 1.20.3.
Source commit recorded in `manifest.json`: `faff02c8cd8305f417fda7af3151fe27425d49f1`.

The runner records three platform-limited stages:

1. read-only preflight passed (manifest stage status);
2. k3s GPU smoke stage passed in the manifest. The frozen 2026-12-29 run did
   not archive raw preflight or k3s smoke console logs, so per-step smoke
   details are not independently verifiable from this archive; future WSL and
   native runners archive sanitized transcripts;
3. lease-only passed: 10 paired trials (5 `timer_only`, 5 `evidence_gated`).

Archive boundary and evidence gaps:

- Archived files: `environment.json`, `manifest.json`,
  `lease/lease_summary.json`, `lease/lease_trials.csv`,
  `lease/metadata.json`, and `SHA256SUMS`. Raw k3s smoke and preflight logs are
  absent; do not fabricate or cite per-step smoke results from this archive.
- `hack/verify-active-evidence.sh` verifies this archive against external pins
  for `SHA256SUMS` and `manifest.json` and checks the complete file set and
  every listed digest. It is not in active `manifest_pins` or `results/`.
- Provenance erratum: the frozen `lease/metadata.json` `provenance.scripts`
  lists `experiments/single-node/env/run_native_linux.sh` instead of
  `experiments/single-node/env/run_wsl_platform_limited.sh`, while
  `environment.json` and `manifest.json` list
  `run_wsl_platform_limited.sh`. Future runs record the shared provenance list
  containing all three runner scripts, including
  `run_native_closed_loop.sh`. The frozen archive is unchanged.
- Transcript archival boundary: the frozen archive is non-auditable for
  preflight and k3s smoke because raw logs were not kept. Future WSL and native
  runs archive sanitized stage transcripts under `transcripts/`; that does not
  retroactively change this archive.

Lease summary from `lease/lease_summary.json`:

| Criterion | Observed |
|---|---|
| `timer_only_reuses_capacity_before_device_release` | 5/5 premature reuse and premature release |
| `evidence_gated_has_no_premature_reuse_or_release` | 0/5 premature reuse or release |
| `evidence_gated_blocks_missing_and_partial_evidence` | 5/5 missing and 5/5 partial blocked |
| `capacity_returned_uniquely_after_release` | 10/10 trials |
| `evidence_release_waits_for_pod_and_device` | 5/5 evidence trials |
| `timer_release_precedes_device_release` | 5/5 timer trials |
| `probe_occurs_while_device_is_held` | 10/10 trials |

This is a platform-limited functional check only: `claim_grade=false`,
`evidence_scope=platform-limited-wsl2`, `oom_prevention_claimed=false`,
`active_results_allowed=false`, and `paper_evidence_allowed=false`. WSL2 uses
the Windows WDDM driver and still overcommits memory (the 2026-12-28 touch
probe failed platform validity), so this run does not support an
out-of-memory prevention claim and is not active evidence or paper input.
Verify the archived files with the external pins and complete file-set check:

```bash
bash hack/verify-active-evidence.sh
```

The archive's internal checksum file can also be checked directly, but that
alone is not the external pin:

```bash
(cd experiments/single-node/platform-limited/wsl2-20261229 && sha256sum -c SHA256SUMS)
```
