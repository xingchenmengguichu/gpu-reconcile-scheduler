# Single-node collect run: 2026-12-28

Status: first real collect run, complete. This records the pre-registered
``collect`` phase only; the cluster phase has not run.

## Environment

- Host: Windows 11, Python 3.12.2, NVIDIA driver 566.24.
- GPU: NVIDIA GeForce RTX 4060 Laptop GPU, 8188 MiB total.
- Baseline before the grid: 6471 MiB free, 1487 MiB used.
- Raw artifacts: `results/collect-2026-12-28/` (with `SHA256SUMS`, version
  controlled and pinned by `hack/verify-active-evidence.sh`).
- Fixed grid and seed: see `README.md` and `metadata.json`.

## Pre-registered criteria

The five V1 criteria held at the time of this allocate-only run:

| Criterion | Observed |
|---|---|
| Gate never admits below measured free plus margin | 0 violations |
| Declared-only exposes measured-shortfall admits | 12 |
| Gate startup failures at 512 MiB not above declared-only | 0 vs 0 |
| Gate admissions non-increasing with margin | 0 violations over 60 axes |
| Failure probe returns out-of-memory | 2 of 2 probes returned code 2 |

## Outcome

| Arm | Admitted | Rejected | Measured-shortfall admits | Rejected while allocation succeeded | Actual allocation failures |
|---|---:|---:|---:|---:|---:|
| Declared only | 60 | 0 | 12 | 0 | 0 |
| Gate, margin 0 MiB | 48 | 12 | 0 | 12 | 0 |
| Gate, margin 256 MiB | 42 | 18 | 0 | 18 | 0 |
| Gate, margin 512 MiB | 39 | 21 | 0 | 21 | 0 |
| Gate, margin 1024 MiB | 38 | 22 | 0 | 22 | 0 |
| Gate, margin 2048 MiB | 29 | 31 | 0 | 31 | 0 |

The frozen V1 summary's top-level `actual_startup_failure_observed` is false
(it mirrors `validity.actual_failure_observed`). For the separate cluster
phase, the criterion name is
`declared_only_exposes_startup_failure_at_measured_shortfall`, mirrored by the
summary `actual_startup_failure_observed` flag. No cluster run has evaluated
that criterion. On this WDDM host, every grid request returned `cuMemAlloc`
success even when measured free memory was below the request. The V1 criteria
above did not require a positive failure example; the later touch-aware
`actual_failure_observed` criterion is false for V1. The gate therefore had no
actual allocation failure to prevent in this grid, and rejected allocations
that succeeded in this test.

## Interpretation and limit

This is a negative platform result, not a negative result about the gate's
contract. The requester allocated memory without writing to it, and WDDM can
overcommit GPU memory. The run demonstrates the measured-shortfall exposure
(12 declared-only admissions) and the gate's decision rule at each margin, but
it does not demonstrate prevention of a real committed-memory failure.

The next experiment must force physical commit (write/touch pages) or run on a
native Linux GPU context where the same allocation fails, then rerun the
pre-registered protocol. Until then the claim is limited to: the gate enforces
the measured-memory rule; it has not yet been shown to prevent an actual
startup failure on this host. The cluster phase is still unrun.

## Platform validity gate after touch

After V1, the V2 touch amendment added an optional page-commit stage (`--touch`,
`cuMemsetD8` plus context synchronization), a touched `H=0` control cell, and a
`--require-actual-failure` exit gate; it was registered on 2026-12-28 before
the probes. The current harness also evaluates the collect criteria
`actual_failure_observed`, `actual_out_of_memory_failure_observed`, and
`attributable_out_of_memory_failure_observed` (with `h0_control_failures`);
attribution requires a code-2 failure at `H > 0` with
`measured_free_mib < R` and a successful `H=0` control trial for the same
request `R`. The frozen probe summaries predate those extended fields and
record only `actual_failure_observed`. The two probes each ran the single
failure cell (`H=4096`, `R=6144`, `repeats=1`) once on Windows/WDDM and once
inside WSL2 on the same laptop; that cell already overcommitted, so the
page-touched `H=0` control cell and the three-repeat canary grid were not run:

| Platform | H MiB | R MiB | Measured free MiB | Result | Committed MiB | Actual failure |
|---|---:|---:|---:|---|---:|---|
| Windows/WDDM | 4096 | 6144 | 2850 | succeeded | 6144 | no |
| WSL2 | 4096 | 6144 | 2876 | succeeded | 6144 | no |

Both runs exited 4 with `actual_failure_observed=false` in the frozen probe
summaries; those summaries predate the extended out-of-memory and attribution
criteria and do not record those fields. The raw rows contain no `H=0` control
trial and no actual failure, so current attribution would also be false. The
999999 MiB sanity probes still returned CUDA error code 2. Raw outputs are in
`results/wddm-touch-probe-2026-12-28/` and `results/wsl-touch-probe-2026-12-28/`.

Therefore Windows and WSL2 are not valid platforms for the out-of-memory
claim: even after pages are written, the runtime overcommits memory. The
claim-grade experiment requires a native Linux single-GPU host; do not expand
the grid on WDDM or WSL2. The cluster phase remains unrun.

## V1 vs V2 boundary

`collect-2026-12-28` remains the V1 allocate-only negative result in the
frozen V1 raw schema (no `touch_pages`, `failure_stage`, or `committed_mib`
columns; five summary criteria). The touch probes and future native-Linux runs
are V2; they do not overwrite V1 and extend the raw schema with `touch_pages`,
`failure_stage`, and `committed_mib`, and the summary with
`actual_failure_observed` and allocation/commit failure counts; current
native runs also record `actual_out_of_memory_failure_observed`,
`attributable_out_of_memory_failure_observed`, and `h0_control_failures`. The archived V1
`summary.json` is frozen and is not byte-identical to current `summarize`
output; `render_results.py` validates it against its frozen decisions and
recomputes decisions, cells, and summary from `raw_measurements.csv`. A
platform that cannot produce an actual failure must not report a successful
gate result.

## Evidence erratum: touch-probe metadata counts

Both frozen touch-probe directories record `expected.decision_rows: 2` and
`grid.margins_mib: [512]` in `metadata.json`. The authoritative raw rows,
decisions, and summary contain one physical grid trial, six decision rows in
`decisions.csv`, five summary margins `[0, 256, 512, 1024, 2048]` in
`summary.json`, and two failure probes in `raw_measurements.csv`. The frozen
metadata was not rewritten; the result directories remain byte-identical.

`render_results.py` treats the raw rows, decisions, and summary as
authoritative. It accepts this metadata mismatch only for the exact frozen
legacy signature (one grid trial, two probes, six decision rows, five summary
margins, metadata margins `[512]`, metadata expected rows `2`, and legacy
collect metadata without `platform_class`) and records
`known_touch_probe_metadata_decision_rows_and_margins`. Any other metadata
mismatch fails validation, and new runs must keep metadata margins, expected
decision rows, raw rows, decisions, and summary consistent.

## Provenance metadata for new runs

New collect, cluster, and closed-loop runs record `metadata.provenance` with
exactly these fields:

| Field | Shape |
|---|---|
| `git_commit` | 7 to 64 hexadecimal commit characters |
| `tracked_tree` | `clean` or `dirty` |
| `scripts` | Non-empty map from a normalized relative POSIX script path to a 64-character lowercase SHA-256 hex digest; new runs include `harness.py`, `single_node.py`, `preflight.sh`, `experiments/k3s-gpu-smoke/run.sh`, `run_native_linux.sh`, `run_wsl_platform_limited.sh`, and `run_native_closed_loop.sh` |

The renderer validates this shape when present and requires it for native Linux
collect, cluster gate, and lease rendering. The frozen V1 and V2 artifacts have
no `provenance` field; the renderer accepts them explicitly as
legacy/unrecorded and never fabricates a commit, tree state, or script hash.

## Evidence integrity pins and registering result directories

`hack/verify-active-evidence.sh` pins the SHA-256 digest of each registered
result directory's `SHA256SUMS` file, verifies that the directory contains
exactly the files listed in `SHA256SUMS` (no extras and no missing files), and
rejects any unregistered directory under `experiments/single-node/results/`.
Rewriting an artifact and its manifest fails because the manifest digest no
longer matches its pin. The frozen platform-limited archive
`platform-limited/wsl2-20261229` is not in `manifest_pins`; it has separate
external pins for `SHA256SUMS` and `manifest.json` in
`hack/verify-active-evidence.sh`, checked with the same full-directory file-set
rule, and remains non-active evidence.

| Result directory | SHA-256 of `SHA256SUMS` |
|---|---|
| `collect-2026-12-28` | `8b99a67bc4da4e2b7e3e3fee2a783fa80b060c541ed6af8af2ab223a75c81d16` |
| `wddm-touch-probe-2026-12-28` | `61858d6498bf50b95d41a19fb920933418334cf6af6b57ce11f1792a64aaa117` |
| `wsl-touch-probe-2026-12-28` | `d833d023f6bcda8eb2fe44a948bb722c5f440c227a453455632f36156d75c496` |

To register a new result directory:

1. Write the raw, decisions, summary, and metadata artifacts into
   `experiments/single-node/results/<name>/`.
2. Build `SHA256SUMS` in that directory with one `<sha256>  <filename>` line for
   every file except `SHA256SUMS`, for example:
   `sha256sum decisions.csv metadata.json raw_measurements.csv summary.json > SHA256SUMS`.
3. Compute the manifest digest with
   `sha256sum experiments/single-node/results/<name>/SHA256SUMS` and add the
   directory name and digest to `manifest_pins` in
   `hack/verify-active-evidence.sh`.
4. Run `bash hack/verify-active-evidence.sh`. Unregistered directories, extra
   files, missing files, and unpinned manifests fail the check.

## Negative-result metrics for V1

These metrics are derived from the frozen V1
`results/collect-2026-12-28/raw_measurements.csv` and the decisions and summary
recomputed from it; `python experiments/single-node/render_results.py`
regenerates all values.

| Metric | Formula | Value |
|---|---|---|
| Prevented startup failures at the default margin | `declared_only.startup_failures - gate[512].startup_failures` | 0 |
| False-reject fraction per margin | `gate.reject_while_alloc_succeeded / gate.rejected`, or 0 when there are no rejections | 1.000 at every margin: 12/12 at 0 MiB, 18/18 at 256 MiB, 21/21 at 512 MiB, 22/22 at 1024 MiB, 31/31 at 2048 MiB |
| Baseline used-memory drift | `max(baseline_used_mib) - min(baseline_used_mib)` across the 60 grid rows | 1487 - 624 = 863 MiB |
| `cuMemGetInfo` blind spot vs measured free | `cu_free_mib - measured_free_mib` across the 60 grid rows | Maximum overstatement 4797 MiB (7099 reported vs 2302 measured); minimum difference -213 MiB; maximum absolute difference 4797 MiB; 50 of 60 rows overstate |

Prevented startup failures are zero at every margin because the V1 grid
recorded no startup failures in either arm. The generated fragments are
`paper/generated/single_node_negative_metrics_numbers.tex`,
`single_node_negative_metrics_table.tex`,
`single_node_negative_metrics_statement.tex`,
`single_node_negative_metrics_plot.tex`, and
`single_node_negative_metrics_plot.dat`.

## Renderer validation

`render_results.py` reads raw measurements for V1 and recomputes decisions,
cells, summary, and grid metadata checks from raw rows. With `--check`, it
fails when raw rows disagree with the frozen decisions or summary or when any
generated fragment drifts.

Native Linux collect, cluster gate, and lease rendering is fail-closed.
Rendering refuses to produce outputs when `platform_class` is not
`native-linux`, provenance is missing for a new run, raw or summary files are
missing, any pre-registered criterion fails, or platform validity and actual
failure evidence are absent. Renderer tests use synthetic temporary fixtures
and run with the Python standard library.

## Platform-limited WSL2 functional run (2026-12-29)

A separate WSL2 functional run exercised the updated k3s smoke and the
lease-only path using the shipped active admission service with named owner and
observer callers, a real Pod UID bound before activation, and observer terminal
evidence. It is archived under
`platform-limited/wsl2-20261229/` with `manifest.json` and `SHA256SUMS`; see
[`platform-limited/README.md`](platform-limited/README.md) for the full record.
The run records `platform_class: "wsl2"`, `claim_grade: false`,
`evidence_scope: "platform-limited-wsl2"`, `oom_prevention_claimed: false`,
`active_results_allowed: false`, and `paper_evidence_allowed: false`.

| Check | Observed |
|---|---|
| k3s GPU smoke | stage passed in `manifest.json`; raw preflight and k3s smoke logs were not archived, so per-step counts are not independently verifiable from this archive |
| Lease-only timer arm | 5/5 premature reuse and premature release |
| Lease-only evidence-gated arm | 0/5 premature reuse, 0/5 premature release, missing/partial evidence blocked 5/5, capacity returned uniquely 5/5 |
| Evidence release ordering | 5/5 evidence trials release only after PodGone and DeviceReleased |
| Probe validity | 10/10 trials held the device at probe time |

This run validates functional plumbing, admission authorization, lease
lifecycle, and capacity accounting only. WSL2 still uses WDDM and overcommits
GPU memory; the 2026-12-28 WSL2 touch probe remains a negative platform-validity
result (measured free 2876 MiB, committed 6144 MiB, no actual failure). The
platform-limited run does not demonstrate out-of-memory prevention, does not
enter active `results/` or `manifest_pins`, and does not supply active paper
numbers. The claim-grade native Linux collect/cluster run and the
pre-registered native closed-loop deployment phase remain unrun.

Archive boundary and evidence gaps:

- The archive contains `environment.json`, `manifest.json`,
  `lease/lease_summary.json`, `lease/lease_trials.csv`, `lease/metadata.json`,
  and `SHA256SUMS`. The frozen WSL2 run kept preflight and k3s smoke console
  logs only in a temporary directory; raw logs for those stages were not
  archived. The manifest records only stage names, status, and exit codes for
  preflight and k3s smoke, so those stages are not independently auditable from
  this archive. Future WSL and native runners archive sanitized transcripts;
  this frozen archive remains non-auditable and unchanged. Do not reconstruct
  or claim per-step smoke results that are absent from the archive.
- `hack/verify-active-evidence.sh` verifies the archive against external pins
  for `SHA256SUMS` and `manifest.json` plus the complete file-set and digest
  check, so the archive's own checksum file is not trusted alone. The archive
  stays `claim_grade=false` and is not active evidence or paper input.
- Provenance erratum: the frozen `lease/metadata.json` records
  `provenance.scripts` with `experiments/single-node/env/run_native_linux.sh`
  (the harness default list at the run commit) and omits
  `experiments/single-node/env/run_wsl_platform_limited.sh`, while
  `environment.json` and `manifest.json` record
  `run_wsl_platform_limited.sh` and omit `run_native_linux.sh`. The frozen
  archive is unchanged and remains pinned as recorded; future runs record both
  runner scripts in harness metadata, wrapper environments, and manifests.
