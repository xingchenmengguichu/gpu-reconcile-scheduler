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
