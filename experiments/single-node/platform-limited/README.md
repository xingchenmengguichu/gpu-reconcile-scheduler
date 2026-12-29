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
- Do not add outputs to `manifest_pins` or `hack/verify-active-evidence.sh`.
- Do not use outputs to compute or update active paper numbers or generated
  LaTeX.
- Do not describe the runs as claim-grade or as out-of-memory prevention
  evidence.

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
| `provenance` | Commit, tracked-tree state, and script digests |
| `status` | `complete` or `error` |

No gate grid artifacts (`cluster_gate_trials.csv`, `cluster_gate_summary.json`)
are written by the lease command.

## Recorded WSL2 functional run (2026-12-29)

Run directory: `wsl2-20261229/` (with `manifest.json` and `SHA256SUMS`).
Environment: WSL2 Ubuntu, kernel `6.6.87.2-microsoft-standard-WSL2`,
RTX 4060 Laptop GPU, driver 566.24, k3s `v1.37.4+k3s1`, NVIDIA runtime 1.20.3.
Source commit recorded in `manifest.json`: `faff02c8cd8305f417fda7af3151fe27425d49f1`.

The runner passed all three platform-limited stages:

1. read-only preflight (WDDM warning only);
2. k3s GPU smoke: four concurrent time-sliced GPU Pods on the same physical
   GPU, collector push, extender gate outcomes, and the named owner/observer
   admission lifecycle (owner self-attest 403, observer release 200);
3. lease-only: 10 paired trials (5 `timer_only`, 5 `evidence_gated`).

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
Verify the archived files with:

```bash
(cd experiments/single-node/platform-limited/wsl2-20261229 && sha256sum -c SHA256SUMS)
```
