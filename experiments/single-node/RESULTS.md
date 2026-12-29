# Single-node collect run: 2026-12-28

Status: first real collect run, complete. This records the pre-registered
``collect`` phase only; the cluster phase has not run.

## Environment

- Host: Windows 11, Python 3.12.2, NVIDIA driver 566.24.
- GPU: NVIDIA GeForce RTX 4060 Laptop GPU, 8188 MiB total.
- Baseline before the grid: 6471 MiB free, 1487 MiB used.
- Raw artifacts: `results/collect-2026-12-28/` (with `SHA256SUMS`; add them to
  version control before citing this run externally).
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

`actual_startup_failure_observed` is false. On this WDDM host, every grid
request returned `cuMemAlloc` success even when measured free memory was below
the request. The V1 criteria above did not require a positive failure example;
the later touch-aware `actual_failure_observed` criterion is false for V1. The gate therefore had no actual allocation failure to prevent in
this grid, and rejected allocations that succeeded in this test.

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
`cuMemsetD8` plus context synchronization) and a `--require-actual-failure`
exit gate; it was registered on 2026-12-28 before the probes. The two probes
each ran the single failure cell (`H=4096`, `R=6144`, `repeats=1`) once on
Windows/WDDM and once inside WSL2 on the same laptop; that cell already
overcommitted, so the untouched control cell and the three-repeat canary grid
were not run:

| Platform | H MiB | R MiB | Measured free MiB | Result | Committed MiB | Actual failure |
|---|---:|---:|---:|---|---:|---|
| Windows/WDDM | 4096 | 6144 | 2850 | succeeded | 6144 | no |
| WSL2 | 4096 | 6144 | 2876 | succeeded | 6144 | no |

Both runs exited 4 (`actual_failure_observed=false`); the 999999 MiB sanity
probes still returned CUDA error code 2. Raw outputs are in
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
`actual_failure_observed` and allocation/commit failure counts. The archived V1
`summary.json` is frozen and is not byte-identical to current `summarize`
output; `render_results.py` validates it against its frozen decisions. A
platform that cannot produce an actual failure must not report a successful
gate result.
