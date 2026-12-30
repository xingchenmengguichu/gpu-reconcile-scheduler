# Single-node real-GPU gate and evidence-gated lease protocol

> Status: V1 protocol pre-registered 2026-12-28; V2 touch amendment registered
> 2026-12-28 before the touch probes; cluster startup-failure criteria
> registered 2026-12-29 before the cluster run; named-caller and
> bind-before-activate lease amendment registered 2026-12-29 before the
> cluster run; native closed-loop deployment phase registered 2026-12-30
> before any run and remains owner-gated and unrun. V1 `collect` (finished 15:04Z)
> and the touched-page platform probes (15:45Z and 15:47Z) ran on 2026-12-28;
> results are in [RESULTS.md](RESULTS.md). Windows/WDDM and WSL2 both still
> overcommitted memory after page commit, so the claim-grade failure experiment
> requires a native Linux single-GPU host. No native-Linux V2 run has happened
> and the cluster phase is not run.
>
> Registration history: the V1 grids, criteria, harness, and tests were written
> before the first run. After the V1 result exposed overcommit, the V2
> amendment added page commit (`--touch`), the page-touched `H=0` control cell,
> and the `--require-actual-failure` platform validity gate; it was registered
> before the two touch probes. The current harness and renderer evaluate the
> collect validity criteria `actual_failure_observed`,
> `actual_out_of_memory_failure_observed`, and
> `attributable_out_of_memory_failure_observed` (with `h0_control_failures`
> reported); the frozen touch-probe summaries predate those extended fields and
> remain unchanged. The cluster startup-failure criteria and the cluster
> `--require-actual-failure` exit gate were registered on 2026-12-29 before any
> cluster run. The lease amendment registered on 2026-12-29 before the cluster
> run adds named owner/observer callers and a bind-before-activate Pod
> scheduling-gate flow to the lease phase; it changes no hypothesis, grid,
> margin, metric definition, or criterion. A change to a phase after that phase
> has data is a new pre-registration.

## Question

On one physical 8 GiB NVIDIA GPU with time-slicing and no memory isolation:

1. **Pre-bind gate.** When an undeclared process holds `H` MiB and a workload
   requests `R` MiB, what do declared-only admission and the measured-memory
   gate do? Measure real allocation failure, admission rejection, and wait
   under a pre-registered margin grid.
2. **Evidence-gated lease.** After a Pod is deleted, does requiring both
   `pod_gone` and `device_released` evidence before returning lease capacity
   prevent the premature reuse that a timer-only idle reclaim permits? Check
   that capacity is returned once, not duplicated on replay or retry.

## Claims not made

- One node, one physical card, one driver state, time-slicing. The result does
  not generalize to another GPU, driver, node count, MIG, vGPU, or fleet.
- Time-slicing is soft sharing. The device plugin does not enforce memory
  isolation, and the gate is an admission decision, not a device barrier.
- The declared-only arm is an experimental baseline: it uses the stock
  kube-scheduler, which sees only declared `nvidia.com/gpu` capacity on this
  node and ignores memory annotations. It does not change production defaults.
- The evidence-gated lease arm exercises the shipped admission HTTP service
  active path with `-auth-config` named callers: a non-observer owner and an
  `evidence_observer` observer. It checks release-evidence enforcement with
  the observer as the authenticated evidence caller and the owner forbidden to
  submit terminal evidence. The timer-only baseline runs the experiment-only
  `timer-baseline` program in this directory, which links the production
  admission and lease packages with terminal evidence disabled. The existing
  `timer-baseline` image has no `-auth-config` flag, so its arm uses the
  open compatibility path without Bearer auth. Neither arm changes production
  defaults, and neither arm claims production lease-controller or DRA-driver
  integration.
- Windows WDDM and WSL2 can overcommit GPU memory, even after pages are
  written. The host tests on 2026-12-28 still succeeded from the allocator
  while measured free memory was below the request. The collect phase records
  measured shortfall, allocation outcome, and commit outcome separately; it
  never merges them. A native Linux single-GPU host is required for the
  claim-grade out-of-memory experiment.

## Working assumptions

- The hidden holder is an undeclared process: the declared allocator sees the
  card as free, while `nvidia-smi` sees the real used memory.
- A CUDA allocation is visible in `nvidia-smi` once the holder is ready, and
  the memory returns when the holder process exits or is terminated.
- The admission reclaim loop runs at its configured interval, so the timer
  expires within one poll interval after `idle-after`.
- WDDM/WSL2 can overcommit, so allocation success is not equivalent to fitting
  within measured free memory. That is a measured outcome, not an assumption
  that overcommit is absent.

## Platform target

| Item | Target |
|---|---|
| Node | Single-node k3s on native Linux, one GPU (WSL2 is only a preflight path; its touch canary failed) |
| GPU | NVIDIA GeForce RTX 4060 Laptop GPU class, 8 GiB, driver 566.24 |
| Device plugin | NVIDIA device plugin with time-slicing replicas 4; `nvidia.com/gpu: 4` |
| Extender | Built from the repository at the run commit; gate-only for the cluster gate phase, lease-aware strict mode for the native closed-loop phase |
| Timer baseline | `experiments/single-node/Dockerfile.baseline`; experiment-only binary linking production packages |
| Probe image | `experiments/single-node/Dockerfile.probe`; CUDA base image pinned in the k3s smoke |
| Host tools | `nvidia-smi`, Python 3 standard library; cluster phase also needs `kubectl`, `docker`, `k3s` |

The collect phase runs on a host with the NVIDIA driver and free GPU memory
for the largest hidden hold plus the reserve. The cluster phase requires the
hidden holder, k3s, and the Pod to share one GPU memory domain. A native Linux
GPU host is the claim-grade target; WSL2 is not accepted after its touch
canary still overcommitted to success. The native closed-loop phase uses the
extender, controller, gate-controller, and collector images built from the
root and `deploy/images/Dockerfile.lease-controller`,
`deploy/images/Dockerfile.lease-gate-controller`, and
`deploy/images/Dockerfile.collector` at the run commit.

## Platform validity gate (touch)

Before any claim-grade grid, the touch canary must show that measured
shortfall can produce an attributable allocation or commit failure:

```bash
python3 experiments/single-node/harness.py collect \
  --output-dir /tmp/single-node-touch-canary \
  --hidden-mib 0,4096 --request-mib 6144 --margins 512 \
  --repeats 3 --touch --require-actual-failure
```

Every cell in the V2 grid runs with page touching enabled, including the
`H=0` control cell. The pre-registered expectation is that the touched
`H=0, R=6144` control succeeds and `H=4096, R=6144` fails with CUDA error code
2. The collect summary reports three related validity criteria:

- `actual_failure_observed`: at least one grid trial fails at the allocation
  or commit stage with any CUDA error code;
- `actual_out_of_memory_failure_observed`: at least one grid trial fails with
  CUDA error code 2;
- `attributable_out_of_memory_failure_observed`: at least one code-2 grid
  failure has `H > 0`, `measured_free_mib < R`, and a successful `H=0` control
  trial for the same request `R`. `h0_control_failures` counts failed `H=0`
  trials and is reported with this criterion.

A failure with a code other than 2 is recorded raw but does not satisfy the
out-of-memory criteria. `--require-actual-failure` on `collect` exits 4 when
`attributable_out_of_memory_failure_observed` is false, including when a code-2
failure has no matching successful `H=0` control trial; do not run the full
grid after that result. Without `--require-actual-failure`, a failed
pre-registered criterion exits 3.

The two recorded probes (`results/wddm-touch-probe-2026-12-28`,
`results/wsl-touch-probe-2026-12-28`) ran the single failure cell
`--hidden-mib 4096 --request-mib 6144 --margins 512 --repeats 1`. The cell
succeeded below measured free memory on both platforms, so the gate stopped
without running the page-touched `H=0` control cell or the three-repeat canary
grid; both probes exited 4 with no actual failure, and the attribution required
for the canary was not available. See `RESULTS.md`.

The cluster phase applies the same rule to the real scheduler path. Its
pre-registered criterion is
`declared_only_exposes_startup_failure_at_measured_shortfall`; the cluster
summary mirrors its boolean in `validity.actual_startup_failure_observed` and
the top-level `actual_startup_failure_observed` field. The criterion fails
when no declared-only Pod fails with CUDA error code 2 at a measured-shortfall
cell, and `--require-actual-failure` turns that summary flag being false into
exit 4 (platform invalid) instead of exit 3. Run the cluster phase only after
this canary passes and pass `--require-actual-failure` for a claim-grade run.

## Amendment 2026-12-29: named callers and bind-before-activate lease flow

Registered 2026-12-29 before any cluster or lease trial. This amendment does
not change hypotheses, grids, margins, metric definitions, or criteria. It
states the authenticated active-path setup and the Pod-identity ordering that
the cluster lease phase uses.

- The evidence-gated admission Deployment gets a Namespace-local Secret
  `admission-callers` with key `callers.json`, mounted read-only at
  `/etc/gpu-reconcile/auth/callers.json` and passed as `-auth-config`. The file
  defines two callers with fresh per-run random tokens: `owner` (non-observer)
  and `observer` (`evidence_observer: true`). The harness sends
  `Authorization: Bearer <token>` on admission requests, uses the owner token
  for create/bind/activate/heartbeat/reuse probes, and uses the observer token
  for terminal evidence and duplicate/replay checks. Tokens are never logged
  or written to raw rows, summaries, or metadata.
- No active lease is created with an empty Pod UID. Each lease trial sends
  `POST /reserve` to create a pending lease, creates the Pod with scheduling
  gate `gpu-reconcile/lease-bound` so the API server assigns a real UID without
  scheduling it, `POST /bind`s that real Pod UID to the pending lease, sends
  `POST /activate` while measured memory is still free, and then patches the
  Pod to remove the scheduling gate so it can allocate. The harness rejects a
  Pod scheduled before activation, a missing gate, or a lease response whose
  Pod UID differs from the real Pod UID. Heartbeats keep the pending lease
  alive through Pod creation and binding.
- For the evidence-gated arm, the owner's attempt to complete with full
  terminal evidence must return 403 and must not release capacity. Missing and
  partial observer evidence must return 409; the observer then completes with
  `pod_gone=true`, `device_released=true`, a matching non-empty `pod_uid`, and
  a non-future timestamp, and the server records `observed_by=observer`. The
  harness records `owner_evidence_status`, `owner_evidence_blocked`,
  `complete_evidence_status`, `evidence_pod_uid_matched`, `observed_by`,
  `pod_uid_bound`, `activated_before_allocation`, and the reserve/bind/
  activate/gate timestamps in `lease_trials.csv`. These are supporting
  validity fields for the existing metrics, not new hypotheses or metrics.
- The timer-only baseline image supports `-addr`, `-journal`,
  `-telemetry-snapshot`, `-margin-mib`, `-max-age`, `-idle-after`, `-interval`,
  and `-operation-timeout`; it has no `-auth-config` flag. The timer arm
  therefore keeps the open compatibility path with no Bearer headers and no
  named-caller/evidence-observer check. It uses the same reserve, scheduling
  gate, real-UID bind, activation, gate release, and heartbeat flow. It also
  does not revalidate activation freshness (the active `serve` path does).
  These are the only unavoidable arm differences; the paired timer and
  evidence behavior under test is unchanged.

## Fixed protocol

```bash
python experiments/single-node/harness.py plan
```

The command prints the exact grids below and is the reproducibility source for
the counts in this page.

| Block | Values |
|---|---|
| Hidden occupancy `H` (collect) | 0, 1024, 2048, 3072, 4096 MiB |
| Request `R` (collect) | 1024, 2048, 4096, 6144 MiB |
| Gate margins `M` (collect) | 0, 256, 512, 1024, 2048 MiB |
| Chunk size / reserve | 256 MiB / 512 MiB |
| Collect repeats / seed | 3 per `(H, R)` cell / 20261228 |
| Collect physical trials / decision rows | 60 / 360 |
| Failure probe | 999999 MiB single allocation before and after the grid; 2 probes |
| Cluster gate hidden `H` | 0, 2048, 4096 MiB |
| Cluster gate request `R` | 1024, 4096, 6144 MiB |
| Cluster gate repeats / seed / primary margin | 3 per cell / 20261229 / 512 MiB |
| Cluster gate snapshot max age | 30 s; snapshot pushed before each gate trial |
| Cluster gate trials per arm | 27 |
| Lease request / margin / snapshot max age | 4096 MiB / 512 MiB / 10 m |
| Lease timer | `idle-after=3000 ms`, poll interval `1 s` |
| Lease repeats / seed | 5 paired trials per arm / 20261230 |
| Lease Pod hold / release delay / termination grace | 120 s / 10 s / 25 s |
| Lease probe offset after delete | 5000 ms |
| Device-release tolerance | 256 MiB above the pre-trial baseline used value |
| Lease heartbeat interval while running | 0.8 s; stopped at delete request |

The failure probe is a validity check. It must return
`CUDA_ERROR_OUT_OF_MEMORY` (code 2) or the collect phase exits nonzero. Actual
grid requests may fail with any CUDA error; the error code and name are recorded
per row, and only code 2 satisfies the out-of-memory platform-validity
criterion.

## Experiment 1: pre-bind measured gate

### Arms

| Arm | Admission configuration | Decision rule |
|---|---|---|
| `declared_only` | Stock kube-scheduler, no extender and no memory admission; the Pod still carries the `gpu-reconcile/memory-mib` annotation, which the stock scheduler ignores | Bind when a declared `nvidia.com/gpu` slot is free |
| `gate` | Production extender active path, gate enabled, `-margin-mib=M`, `-max-age=30s`, fresh snapshot pushed immediately before the Pod; snapshot has `declared_free_mib = memory.total` and real measured free | Admit when `measured_free_mib - M >= R`, else `measured_shortfall` |

Both arms use the same real `nvidia-smi` capture and the same hidden holder;
the gate arm pushes that capture through the production collector and extender.
The stock kube-scheduler is the experimental declared-only baseline; it is not
a production configuration change.

### Collect phase

`collect` runs on the workstation host with the physical GPU. Each physical
trial is one randomized `(H, R, repeat)` cell. The order is shuffled with the
fixed seed and written to the raw CSV.

For each trial:

- Query the idle card. Check that idle free memory fits `H + reserve`; stop
  nonzero if it does not.
- Start a separate Python CUDA holder process that allocates `H` MiB in 256
  MiB chunks and publishes a ready file after `cuMemAlloc` succeeds. The
  holder is not declared to any allocator.
- Wait until `nvidia-smi` shows the hidden hold visible, then capture
  `total`, `used`, and `free`. Compute `declared_only` and every-margin gate
  decisions from those values.
- Run a separate requester process that attempts to allocate `R` MiB through
  the CUDA driver (`cuMemAlloc`) in 256 MiB chunks and records
  `cuMemGetInfo` before allocation. Attempt the requester even when an arm
  would reject, so every physical trial has a counterfactual allocation
  outcome.
- Release the requester, terminate the holder, and wait until `nvidia-smi`
  used memory returns to the pre-trial baseline within 256 MiB. Record the
  release latency.
- Write one raw row and derive one declared-only decision row plus five gate
  decision rows for the trial.

The collect phase does not run Kubernetes and does not bind a Pod. It measures
the accounting channel the collector consumes and the real CUDA allocation
outcome behind each decision. `cuMemGetInfo` is recorded from the requester
process for validation; on WDDM it can report a per-process budget that does
not include another process's hold. Every gate decision therefore uses the
`nvidia-smi` value, and the requester result is the real allocation test.

### Cluster phase

The cluster gate uses the real scheduling path: secondary kube-scheduler,
standard extender protocol, real `nvidia-smi` snapshots, and real Pods.

For each arm and each randomized `(H, R, repeat)` cell:

- Start the hidden holder on the node host (skip when `H=0`) and capture
  `nvidia-smi` while it is held.
- For the gate arm, push a snapshot through `telemetry collect` and the
  extender admin endpoint. The snapshot keeps the real measured free value and
  sets `declared_free_mib` to the card total. The push happens immediately
  before Pod creation and must remain within the 30-second maximum sample age.
  The declared-only arm uses the same capture for its raw row but does not
  call an extender.
- Create a Pod with annotation `gpu-reconcile/memory-mib: "R"`, one
  `nvidia.com/gpu` request, and the CUDA probe. Gate Pods set
  `schedulerName: gpu-reconcile-scheduler`; declared-only Pods leave the
  default scheduler. The probe allocates, writes (touches), and commits `R` MiB
  before reporting `ALLOCATED`; an allocation or commit failure is
  `ALLOCATION_FAILED` or `COMMIT_FAILED`. This records a Pod CUDA
  allocation/commit failure, not a kubelet container-creation failure.
- Record whether the Pod bound, the scheduler reason from Pod events, and the
  real startup result from the probe log (`ALLOCATED` or
  `ALLOCATION_FAILED`). A gate rejection is expected to stay unbound Pending
  with `measured_shortfall`.
- Delete the Pod, stop the holder, and wait for device memory to return to the
  baseline before the next trial.

The cluster phase tests the primary pre-registered margin 512 MiB on the real
scheduler path. The full margin sensitivity is pre-registered in the collect
phase, where every margin gets a real decision and real allocation probe.

### Metrics

| Metric | Definition |
|---|---|
| `admitted` / `rejected` | Decision rows by arm and margin |
| `startup_failures` | Admitted trials whose requester allocation/commit failed (collect) or whose Pod probe reported `ALLOCATION_FAILED`/`COMMIT_FAILED` (cluster) |
| `measured_shortfall_admits` | Admitted trials where `measured_free_mib < R` |
| `margin_band_rejects` | Gate rejections where `R <= measured_free_mib < R + M` |
| `reject_while_alloc_succeeded` | Gate rejections whose counterfactual requester allocation succeeded |
| `actual_overcommit_successes` | Collect trials where `R > measured_free_mib` and allocation still succeeded |
| `binding` | Cluster `bound` or `unbound` |
| `scheduler_reason` | Reason token extracted from the Pod event; expected `measured_shortfall` for a gate rejection |

### Pre-registered predictions and criteria

The summary JSON reports each criterion by name with its observed counts.

| Criterion | Pre-registered expectation |
|---|---|
| `gate_never_admits_below_measured_free` | No gate row admits when `measured_free_mib < R + M` |
| `declared_only_exposes_measured_shortfall_admits` | At least one collect trial is admitted by declared-only while `measured_free_mib < R <= declared_free_mib` |
| `gate_default_margin_startup_failures_not_above_declared_only` | Gate startup failures at 512 MiB are less than or equal to declared-only startup failures |
| `gate_admissions_non_increasing_with_margin` | For every physical trial, gate admission is non-increasing as the margin rises |
| `failure_probe_returns_out_of_memory` | Both failure probes fail with CUDA error code 2 |
| `actual_failure_observed` | At least one collect grid trial fails allocation or commit with any CUDA error code |
| `actual_out_of_memory_failure_observed` | At least one collect grid trial fails with CUDA error code 2 |
| `attributable_out_of_memory_failure_observed` | At least one collect code-2 failure has `H > 0`, `measured_free_mib < R`, and a successful `H=0` control trial for the same `R`; `h0_control_failures` is reported separately |
| `declared_only_binds_every_grantable_request` | Every cluster declared-only trial binds |
| `gate_matches_measured_margin_decision` | Every cluster gate trial matches `measured_free_mib - 512 >= R` |
| `gate_rejects_below_margin_with_measured_shortfall` | At least one gate trial is below the margin and every such rejection reports `measured_shortfall` |
| `gate_has_no_measured_shortfall_admits` | No cluster gate trial is admitted below the margin |
| `declared_only_exposes_startup_failure_at_measured_shortfall` | At least one declared-only Pod fails allocation/commit with CUDA error code 2 at a cell where `measured_free_mib < R` |
| `gate_admitted_trials_start_successfully` | Every gate Pod admitted by the margin decision starts successfully |

The collect V2 criteria are `actual_failure_observed`,
`actual_out_of_memory_failure_observed`, and
`attributable_out_of_memory_failure_observed`; the summary also reports the
allocation/commit failure breakdown and `h0_control_failures`. The cluster
pre-registered criterion is
`declared_only_exposes_startup_failure_at_measured_shortfall` (declared-only
failures with CUDA error code 2 at measured shortfall), mirrored by the
summary's `actual_startup_failure_observed` validity and top-level boolean. A
CUDA failure with a code other than 2 is recorded raw but does not satisfy the
out-of-memory criteria. If no grid trial fails allocation (for example because
WDDM overcommits), the result is a negative result on actual OOM: report the
exact allocation outcomes, the control-cell outcomes, and the
measured-shortfall exposure, and do not claim OOM prevention. For `collect`,
`--require-actual-failure` exits 4 when
`attributable_out_of_memory_failure_observed` is false; for `cluster`, it exits
4 when the `actual_startup_failure_observed` summary flag is false. Without
the flag, a failed pre-registered criterion exits 3. Exit 1 is a precondition
or measurement error. The startup failure comparison is exact counts, not an
estimate.

## Experiment 2: evidence-gated lease release

### Arms

| Arm | Admission configuration |
|---|---|
| `timer_only` | Experiment-only `timer-baseline` image; it links the production admission and lease packages with `RequireTerminalEvidence=false` and timer reclaim active. Flags: `-margin-mib=512`, `-max-age=10m`, `-idle-after=3s`, `-interval=1s`; open compatibility path (the image has no `-auth-config` flag) |
| `evidence_gated` | Production `serve` active path with `-require-terminal-evidence`, `-auth-config=/etc/gpu-reconcile/auth/callers.json` (named `owner` and `observer` callers from a Secret; observer has `evidence_observer: true`), `-margin-mib=512`, `-max-age=10m`, `-idle-after=3s`, `-interval=1s` |

Both arms receive the same telemetry snapshot: one card with
`declared_free_mib = memory.total`, idle measured free and used values captured
immediately before the lease phase, and a fresh timestamp. The configured
maximum sample age is 10 minutes, which covers the bounded lease phase; a run
that exceeds it fails on stale telemetry instead of continuing. The snapshot
is identical across arms; only terminal-evidence enforcement differs. Admission
overlays live leases on that card, so a live lease reduces free capacity
without changing the snapshot file.

The workload Pod uses the default scheduler and the CUDA probe with
`--mib 4096 --hold-seconds 120 --release-delay 10`. On `SIGTERM` the probe
keeps its allocation for 10 seconds before freeing it. Pod termination grace
is 25 seconds.

Definitions used by the harness:

- **PodGone** is observed when `kubectl get pod` no longer finds the Pod.
- **DeviceReleased** is observed when two consecutive `nvidia-smi` samples show
  used memory at or below the pre-trial baseline plus 256 MiB, after the Pod
  was observed holding the allocation.

### Trial sequence

Each randomized paired trial runs one arm for one repeat:

- Require the arm's admission service to have zero live leases.
- Create a pending lease through `POST /reserve` for 4096 MiB on the single
  card. Create the Pod with scheduling gate `gpu-reconcile/lease-bound`, read
  its real Pod UID while it is still unscheduled, bind that UID with
  `POST /bind`, and send `POST /activate` while measured device memory is still
  free. Then patch the Pod to remove the scheduling gate and send heartbeats
  while the Pod is starting. The harness fails if the Pod is scheduled before
  activation, the gate is missing, or the bound Pod UID does not match.
- Wait for the probe log line `ALLOCATED` and verify that `nvidia-smi` shows the
  held allocation. Send one final heartbeat, then stop heartbeating and issue
  `kubectl delete pod --grace-period=25 --wait=false`.
- At 5 seconds after the delete request, record whether the Pod object is still
  present, whether device memory is still held, and the current lease state.
  The timer arm is expected to have expired the lease because `idle-after` is
  3 seconds and the container still holds memory for 10 seconds.
- For the evidence-gated arm, send `/complete` without evidence and `/complete`
  with partial evidence (`pod_gone=true`, `device_released=false`) using the
  observer token. Both must be rejected and must not release capacity. Also
  send `/complete` with full evidence as the owner; it must return 403 and must
  not release capacity.
- Submit a second `/admit` for 4096 MiB as the reuse probe. In the timer arm it
  must be admitted prematurely; the harness cleans that probe up. In the
  evidence-gated arm it must be rejected because the first lease still holds
  capacity.
- Wait for both `PodGone` and `DeviceReleased` observations. In the
  evidence-gated arm, only then send `/complete` as the observer with
  `pod_gone=true`, `device_released=true`, matching non-empty `pod_uid`, and
  the observation timestamp; the server records `observed_by=observer`. The
  timer arm never sends release evidence.
- Replay the evidence-gated completion with the same request ID and evidence
  (must replay without a new revision), then submit `/complete` with a new
  request ID (must be rejected as a terminal transition). Check the journal
  revision before and after the duplicate attempt.
- After release, reserve 4096 MiB twice through `/reserve`: the first must
  succeed and the second must be rejected, proving capacity was returned once.
  Unreserve the pending probe.

The harness is the independent observer and evidence caller (authenticated as
the named `observer` caller for the evidence-gated arm); it does not use a
lease-controller image. This tests the admission service's evidence gate and
capacity accounting directly.

### Metrics

| Metric | Definition |
|---|---|
| `premature_reuse` | Second admission request accepted while the original Pod/device still held memory |
| `premature_release` | Original lease became terminal before `DeviceReleased` was observed |
| `premature_release_ms` | `device_released_ms - lease_release_ms` when positive, else 0 |
| `device_release_to_capacity_return_ms` | Signed `lease_release_ms - device_released_ms` |
| `missing_evidence_blocked` | `/complete` without evidence returned 409 and mentioned terminal evidence |
| `partial_evidence_blocked` | `/complete` with partial evidence returned 409 and mentioned terminal evidence |
| `post_release_reserve_ok` / `post_release_second_reserve_rejected` | First post-release reserve succeeds; the second is rejected |
| `duplicate_complete_rejected` | Terminal lease rejects a new completion request ID |
| `revision_before_duplicate` / `revision_after_duplicate` | Journal revision is unchanged by the rejected duplicate |
| `probe_occurs_while_device_is_held` | At the probe offset, the Pod is present, device memory is not released, and measured used memory is at least baseline plus half the request |

### Pre-registered predictions and criteria

| Criterion | Pre-registered expectation |
|---|---|
| `timer_only_reuses_capacity_before_device_release` | Every timer trial shows both `premature_reuse` and `premature_release` |
| `evidence_gated_has_no_premature_reuse_or_release` | Every evidence trial has both false |
| `evidence_gated_blocks_missing_and_partial_evidence` | Every evidence trial blocks both probes with 409 |
| `capacity_returned_uniquely_after_release` | Every trial passes the post-release reserve pair, duplicate completion rejection, unchanged revision, and (evidence arm) a replayed completion |
| `evidence_release_waits_for_pod_and_device` | In every evidence trial, lease release is at or after both `PodGone` and `DeviceReleased` |
| `timer_release_precedes_device_release` | In every timer trial, lease release is strictly before `DeviceReleased` |
| `probe_occurs_while_device_is_held` | Every trial reaches the probe while the Pod/device hold is still real |

All criteria are exact counts over pre-registered trials. A failing criterion
makes the harness exit nonzero after writing the raw rows and summary; it is
never converted into a pass.

## Experiment 3: native closed-loop deployment (owner-gated, unrun)

Registration: pre-registered 2026-12-30 before any run. This phase is
owner-gated and has not run. It is separate from the harness-driven lease
phase above and does not change the collect, cluster, lease, or paper results.

### Question

On a native Linux single-GPU node, does the production closed loop hold
capacity until the production lease-gate controller reserves, binds, and
activates the lease, the lease-aware extender admits only the leased Pod, and
the independent observer confirms both Pod-gone and real device release from
node telemetry? Does a still-held device block terminal evidence and capacity
reuse without any harness lease mutation?

### Production deployment

The phase deploys the production components instead of using the harness as
driver or observer. The harness only applies manifests, runs the production
telemetry collection loop, reads admission status and observer metrics with
read-only access, measures `nvidia-smi`, records rows, and cleans up.

| Component | Configuration and role |
|---|---|
| Admission | Production `serve` active path with `-require-terminal-evidence`, `-auth-config` named `owner`, `observer` (`evidence_observer`), and `reader` (`read_only`) callers, `-margin-mib=512`, `-max-age=30s`, `-declared-max-age-millis=30000`, `-max-live-leases-per-card=1`, `-idle-after=3s`, `-interval=1s`, and a file journal under the persistent host journal directory |
| Node telemetry | Production `telemetry collect` in a collector Deployment samples real `nvidia-smi` every second with the six-column query (`index,memory.total,memory.used,memory.free,uuid,pci.bus_id`), reads the immutable `declared.json` view (`declared_free_mib = memory.total`, `used_slices = 0`, `declared_source = static-capacity`), and atomically writes a shared snapshot file mounted read-only into the admission, extender, and observer Pods. `static-capacity` is an explicit immutable declaration with no allocator identity and no synthesized declared timestamp; an `allocator` source requires `allocator_id`, `allocator_epoch`, `allocator_sequence`, and a fresh nonzero `declared_sampled_at_millis` and is not used by this prepared phase. Missing, stale, or future measured samples fail closed |
| Extender | Production lease-aware `extender` with `-margin-mib=512`, `-max-age=30s`, `-declared-max-age-millis=30000`, `-telemetry-snapshot` on the shared real snapshot, `-lease-admission-url=http://admission:8080`, `-lease-token-env=ADMISSION_LEASE_TOKEN`, and `-require-lease`; the token is the `read_only` reader credential. Standard secondary kube-scheduler uses this extender |
| Lease-gate controller | Production `lease-gate-controller` with the owner credential, `-node`, `-card`, `-namespace`, `-unscheduled-timeout=30s`, and the mutating webhook listener with the webhook TLS Secret (`-webhook-listen=:9443`, `-webhook-cert`, `-webhook-key`, `-webhook-scheduler-name=gpu-reconcile-scheduler`, `-webhook-enforce-scheduler=true`); it reserves a pending lease, binds the real Pod UID, activates the lease, writes the lease annotations, and removes the `gpu-reconcile/lease-bound` scheduling gate |
| Mutating webhook | `MutatingWebhookConfiguration` for Pod `CREATE` in the run namespace with `failurePolicy: Fail`, `reinvocationPolicy: Never`, the webhook TLS CA bundle, and the Service targeting port 9443. It injects the lease scheduling gate and sets `schedulerName: gpu-reconcile-scheduler` on matching GPU Pods and rejects GPU Pods that request another scheduler |
| Observer | Production `lease-controller -role=observer` with the `evidence_observer` credential for `/complete` and `/abort` and a separate `read_only` credential for `GET /live-leases` hydration as defined by ADR 0028; `-device-release-source=static-capacity` reads the shared collector snapshot, `-device-release-max-age=30s`, and `-device-release-baseline-used-mib` set to the preflight baseline used value plus 256 MiB. Pod state alone never synthesizes `device_released`; release evidence requires the bound Pod UID gone, no competing live lease on the card, and a fresh card-baseline sample |
| Harness | Orchestrates deployment and reads `GET /status` with the `read_only` reader caller and observer `/metrics`, plus real `nvidia-smi`; sends zero lease mutation requests (`/reserve`, `/bind`, `/activate`, `/heartbeat`, `/complete`, `/abort`, `/unreserve`) and submits no terminal evidence. `harness_lease_mutation_requests` must be 0 in every row |

The run commit must include the ADR 0028 ordered evidence v2 and observer
recovery behavior plus the ADR 0029 declared-source, one-live-lease,
persistent-journal, webhook-enrollment, and collector-snapshot contracts. The
prepared deployment manifests must be checked against that commit's component
flags before the first owner-gated run; no manifest is executed in the
repository.

### Fixed parameters

| Parameter | Value |
|---|---|
| Host | Native Linux single node, one GPU, time-slicing replicas 4, non-DRA |
| Request | 4096 MiB, 1 `nvidia.com/gpu` slice, `-margin-mib=512` |
| Snapshot freshness | maximum sample age 30 s; refresh interval 1 s |
| Declared source | `static-capacity` with no allocator identity or timestamp; `allocator` requires explicit allocator identity and a fresh sample |
| Live leases per card | 1 pending or active lease |
| Admission journal | Persistent host directory mounted at `/var/lib/gpu-reconcile` |
| Baseline | 10 `nvidia-smi` samples at 1 s intervals; baseline used is the median; drift tolerance 256 MiB |
| Repeats / seed / order | 3 trials / 20261230 / shuffled and recorded per trial |
| Scheduling gate | `gpu-reconcile/lease-bound`, injected by the webhook together with `schedulerName: gpu-reconcile-scheduler` |
| Probe Pod | CUDA probe `--mib 4096 --hold-seconds 120 --release-delay 10 --touch`; termination grace 25 s |
| Delete probe offset | 5000 ms after the delete request |
| Device release | A fresh real node telemetry sample with used memory at or below preflight baseline used plus 256 MiB; the observer baseline argument is preflight median used plus 256 MiB |
| Capacity reuse probe | After release, a new gated Pod requests 4096 MiB, holds 10 s, releases after 2 s, and has termination grace 10 s |

### Trial sequence

- Sample the idle baseline and require the preflight stability criterion before
  deploying or running any trial.
- Create the probe Pod without `schedulerName` or a scheduling gate; the
  mutating webhook adds the `gpu-reconcile/lease-bound` gate and sets
  `schedulerName: gpu-reconcile-scheduler`. Wait for the production gate
  controller to create the lease, bind the real Pod UID, activate the lease,
  annotate the Pod, and remove the scheduling gate; verify the lease is active
  with matching Pod UID, card, and node, and that the Pod starts only through
  the extender path.
- Wait for the probe log line `ALLOCATED` and verify measured used memory shows
  the held allocation.
- Delete the Pod with the pre-registered grace period and wait for both
  Pod-gone and real device release. The observer, not the harness, submits the
  terminal evidence and the lease terminalizes only after both observations.
- After release, create the reuse probe Pod through the same gated production
  path, verify a distinct lease is created, bound, and released after deletion,
  and then clean up all Pods.
- Record every row in `closed_loop_trials.csv`; no trial is retried to replace
  a result.

### No-premature-release negative control and timer-arm asymmetry

At the pre-registered 5 s offset after the delete request, while the device is
still held, the negative control records whether the Pod object is present,
device memory is still above baseline plus tolerance, the lease is still
active, and the observer reported
`lease_controller_evidence_blocked_total{action="abort" or "complete",
reason="device_release_unconfirmed"}`. It also creates a second gated Pod with
the same 4096 MiB request; the production gate controller must leave that Pod
unbound with its scheduling gate and without a lease because capacity is still
held. The second Pod is deleted after the probe. A device release before the
probe, a terminal lease, an admitted second Pod, or missing observer blocking
fails the criterion rather than being accepted as a pass.

The existing Experiment 2 timer-only arm is not run inside this phase. The
production `serve` active path cannot disable terminal evidence, the
`lease-controller` observer always requires a device-release observation, and
the gate controller always uses admission's active HTTP path. The timer
baseline therefore remains the experiment-only image driven directly by the
harness in Experiment 2. The paired parameters are the request, margin,
maximum sample age, idle timer, hold, release delay, termination grace, probe
offset, and memory tolerance. The asymmetries are the driver and observer
(production gate controller and observer versus harness), authentication
(named `owner`, `observer`, and `read_only` callers versus the timer baseline's
open compatibility path), activation freshness revalidation (active `serve`
path versus the timer baseline), live telemetry refresh (versus the frozen
pre-trial snapshot), and terminal state (observer terminal action versus timer
expiry). Timer and evidence-gated counts from Experiment 2 remain separate and
are never pooled with this phase.

### Pre-registered criteria

| Criterion | Pre-registered expectation |
|---|---|
| `preflight_components_ready` | Every production Deployment is Ready and the real telemetry snapshot is fresh before the trials |
| `baseline_stable_within_tolerance` | The 10 baseline samples have a used-memory drift at or below 256 MiB; failure stops before trials as a precondition failure |
| `production_path_owns_lease_lifecycle` | Every trial has a controller-created lease, a real bound Pod UID, activation before gate release, gate removal, successful Pod startup, observer-owned evidence, and zero harness lease mutation requests |
| `no_premature_release_while_device_held` | Every trial's negative control observes a present Pod, held device, active untransitioned lease, blocked observer evidence, and a second gated Pod that stays unbound |
| `evidence_release_after_pod_and_device_observed` | Every trial's lease release is at or after both Pod-gone and real device release, the terminal state is `released` or `failed`, and the observer terminal action succeeded |
| `capacity_returned_uniquely_after_release` | Every trial's post-release reuse probe creates a distinct lease, binds, starts, and terminalizes after deletion |

Criteria are exact counts over the pre-registered trials. A failed criterion
exits 3 after writing raw rows and summary; a precondition or measurement
error exits 1. No failed criterion is converted into a pass.

### Commands, handoff, and boundary

```bash
export APPROVED_BY=<owner> APPROVAL_REFERENCE=<approval-id>
export APPROVAL_SCOPE=native-linux-closed-loop
export REVIEWER=<reviewer> REVIEWER_HANDOFF_REFERENCE=<review-id>
python3 experiments/single-node/harness.py closed-loop \
  --output-dir <dir> --owner-approved --approved-by <owner> \
  --approval-reference <approval-id> --approval-scope native-linux-closed-loop \
  --reviewer <reviewer> --reviewer-handoff-reference <review-id> \
  --require-native-linux
python3 experiments/single-node/render_results.py --closed-loop-handoff <dir>
bash experiments/single-node/env/run_native_closed_loop.sh --owner-approved \
  --approved-by <owner> --approval-reference <approval-id> \
  --approval-scope native-linux-closed-loop --reviewer <reviewer> \
  --reviewer-handoff-reference <review-id>
```

`harness.py closed-loop` refuses to run without `--owner-approved`, a complete
`approved_by`/`approval_reference`/`approval_scope` record for
`native-linux-closed-loop`, a separate reviewer handoff (`self_attestation:
false`, reviewer different from `approved_by`), a clean source tree with no
untracked non-ignored files, and the source commit/tree/archive hash. It
writes `closed_loop_trials.csv`, `closed_loop_summary.json`, and
`metadata.json` with schema `single-node-closed-loop-metadata/v1`, kind
`closed-loop`, mode `native-closed-loop`, `claim_grade: true` only after all
criteria complete, baseline and telemetry counts, the timer-arm asymmetry,
the ADR 0029 deployment contract (`static-capacity`, persistent journal, one
live lease per card, webhook scheduler enrollment, shared collector snapshot),
approval, reviewer handoff, source provenance, and provenance.
`render_results.py --closed-loop-handoff` validates the pre-registered grid,
recomputes the summary from raw rows, requires native Linux, complete
provenance, approval and reviewer records, source commit/tree/archive hash,
the deployment contract, claim-grade scope, stable baseline, and all criteria;
it does not render paper numbers. The owner-gated runner archives sanitized
`transcripts/preflight.log`, `transcripts/closed-loop.log`, and
`transcripts/handoff.log`, and writes `manifest.json` and `SHA256SUMS` only
after preflight, the closed-loop phase, and the handoff check all pass.

This phase is unrun and not active evidence. It supplies no paper numbers and
no out-of-memory claim; only a completed owner-gated native run registered with
pinned checksums can enter the native Linux evidence class in
[`docs/scope.md`](../../docs/scope.md#evidence-boundary).

## Repetition, randomization, and analysis

- Order within the collect grid is shuffled with seed 20261228; order within
  the cluster gate grid uses seed 20261229 and the same order for both arms;
  lease arm order is shuffled with seed 20261230.
- Repeats are fixed before the run. Seeds are inputs, not retries of a failed
  trial. A failed trial is reported as raw data, not silently repeated.
- Report all cells, including contradictory and empty cells. Rates use exact
  counts; no p-values or significance claims are made.
- No threshold, margin, timing, or grid value is tuned after seeing a result.
- Run on an idle card in a quiet window. Record any background GPU activity and
  baseline drift in `metadata.json` and the raw rows.

## Validity and explicit failure

The harness never turns a missing prerequisite into a pass:

- `collect` fails nonzero when `nvidia-smi`, the CUDA driver library, or the
  pre-registered hidden-hold reserve check is unavailable. It also fails
  nonzero when a failure probe does not return `CUDA_ERROR_OUT_OF_MEMORY`, or
  when the holder's memory is not visible, is not released after a trial, or is
  not released to the baseline within tolerance; the harness aborts the
  remaining grid instead of continuing with contaminated memory.
- `cluster` fails nonzero unless it runs on Linux/WSL2 with `kubectl`,
  `nvidia-smi`, and (unless `SKIP_IMAGE_BUILD=1` with a supplied binary)
  `docker` and `k3s`. It checks one k3s node, Ready state, `nvidia.com/gpu`
  allocatable at least 4, a device plugin, no other active GPU pods outside
  `kube-system`, and enough free memory for the hidden grid, lease request,
  and reserve.
- Unexpected Pod image, scheduling, or container errors abort the cluster run
  as validity failures. An expected gate rejection is accepted only with the
  `measured_shortfall` scheduler reason.
- On an error, the harness writes any completed raw rows and metadata with
  `"status":"error"` before exiting nonzero.
- A run that completes with valid rows but a failed pre-registered criterion
  exits 3 after writing CSV, JSON summary, and metadata. With
  `--require-actual-failure`, `collect` exits 4 when
  `attributable_out_of_memory_failure_observed` is false, and `cluster` exits 4
  when the `actual_startup_failure_observed` summary flag (mirroring the
  `declared_only_exposes_startup_failure_at_measured_shortfall` criterion) is
  false; the platform-validity fields and criteria are still written.

## Output files

`collect` writes into its output directory:

| File | Content |
|---|---|
| `raw_measurements.csv` | One row per physical trial plus two failure-probe rows; schema `RAW_COLUMNS` in `single_node.py` |
| `decisions.csv` | Derived declared-only rows and gate rows per margin |
| `summary.json` | Validity, aggregates, cells, and named criteria |
| `metadata.json` | Platform, GPU model/driver, grid, expected counts, timestamps, status, and provenance |

Metadata `provenance` in collect, cluster, lease-only, and closed-loop runs
contains exactly `git_commit`, `tracked_tree` (`clean` or `dirty`, where
tracked changes and untracked non-ignored files are dirty), and `scripts`,
which maps relative paths of the harness, `single_node.py`, `preflight.sh`,
`experiments/k3s-gpu-smoke/run.sh`, `run_native_linux.sh`,
`run_wsl_platform_limited.sh`, and `run_native_closed_loop.sh` to their SHA-256
digests. Closed-loop metadata also records `approval`, `reviewer_handoff`,
`source` (commit/tree/archive SHA-256), and `deployment_contract`. Grid metadata
`margins_mib` and `expected.decision_rows` are generated
from the same ordered, deduplicated margin list that `derive_decision_rows` and
`summarize_collect` use, so future runs cannot record margins or expected row
counts that differ from the written decisions and summary.

`cluster` writes `cluster_gate_trials.csv`, `cluster_gate_summary.json`,
`lease_trials.csv`, `lease_summary.json`, `summary.json`, and `metadata.json`
in its output directory. `lease_trials.csv` keeps all existing columns and
appends supporting strict-flow columns (`lease_reserved_ms`, `lease_bound_ms`,
`lease_activated_ms`, `scheduling_gate_released_ms`, `pod_uid_bound`,
`activated_before_allocation`, `complete_evidence_status`,
`owner_evidence_status`, `owner_evidence_blocked`,
`evidence_pod_uid_matched`, `observed_by`). Raw rows contain logical
identifiers only; node names, Pod UIDs, tokens, and GPU UUIDs are not written.

`closed-loop` writes `closed_loop_trials.csv`, `closed_loop_summary.json`, and
`metadata.json` as described in Experiment 3. The owner-gated runner also
archives sanitized transcripts under `transcripts/`. `summarize` recomputes
`summary.json` from an existing raw CSV without touching the GPU:

```bash
python experiments/single-node/harness.py summarize \
  --input results/collect/raw_measurements.csv \
  --output results/collect/summary-recomputed.json \
  --decision-csv results/collect/decisions-recomputed.csv
```

## Commands and preconditions

```bash
python experiments/single-node/test_single_node.py
python experiments/single-node/harness.py plan
python experiments/single-node/harness.py collect --output-dir results/collect
python3 experiments/single-node/harness.py cluster --output-dir results/cluster
```

A claim-grade run adds `--touch --require-actual-failure` to `collect` and
`--require-actual-failure` to `cluster`; collect exits 4 rather than 0 or 3
when no attributable out-of-memory failure was observed, and cluster exits 4
when its `actual_startup_failure_observed` summary flag is false. The
owner-gated claim-grade entry point is the native Linux runner:

```bash
export APPROVED_BY=<owner> APPROVAL_REFERENCE=<approval-id>
export APPROVAL_SCOPE=native-linux-claim-grade
export REVIEWER=<reviewer> REVIEWER_HANDOFF_REFERENCE=<review-id>
bash experiments/single-node/env/run_native_linux.sh
```

It refuses WSL2, a dirty tracked tree or untracked non-ignored source files,
missing approval fields, a wrong approval scope, or a reviewer handoff that is
missing or equals `approved_by`, requires a fresh output root, runs
read-only preflight, the touch canary, the k3s GPU smoke, collect, and cluster
in fixed order, and writes `manifest.json` and `SHA256SUMS` only when every
stage passes; any failure retains partial output without a manifest or
checksum file. It archives sanitized preflight, touch-canary, k3s GPU smoke, collect, and
cluster transcripts at `transcripts/preflight.log`,
`transcripts/touch-canary.log`, `transcripts/k3s-gpu-smoke.log`,
`transcripts/collect.log`, and `transcripts/cluster.log` with node names,
hostnames, UUIDs, IP addresses, and token-shaped values redacted. The separate
owner-gated closed-loop runner archives `transcripts/preflight.log`,
`transcripts/closed-loop.log`, and `transcripts/handoff.log`; see Experiment 3.
No native Linux claim-grade run has been executed; see
`experiments/single-node/env/README.md` for the runbook and boundaries.

### Native Linux claim-grade pre-run checklist

This checklist applies to an owner-gated native Linux single-GPU run through
`env/run_native_linux.sh` or `env/run_native_closed_loop.sh`. No native Linux
claim-grade run has been executed in this repository, no claim-grade archive
is checked in, and running this checklist does not generate an archive. WSL2,
kind, and synthetic results cannot substitute for the native run or satisfy
the evidence boundary in [`docs/scope.md`](../../docs/scope.md#evidence-boundary).

- **Approval record.** Record non-empty `approved_by`, `approval_reference`,
  and the matching `approval_scope`: `native-linux-claim-grade` for the
  collect and cluster runner, `native-linux-closed-loop` for the closed-loop
  runner.
- **Independent reviewer handoff.** Record non-empty `reviewer` and
  `handoff_reference`; `self_attestation` must be `false`, and `reviewer` must
  differ from `approved_by` case-insensitively.
- **Clean source.** Confirm `git status --porcelain --untracked-files=all` is
  empty, the commit and tree hashes resolve, and the source archive SHA-256 is
  recorded; `tracked_tree` must be `clean`.
- **Sanitized stage transcripts.** Confirm every preflight, canary, k3s GPU
  smoke, collect, cluster, closed-loop, and handoff stage writes its transcript
  under `transcripts/` with hostnames, node names, UUIDs, IPv4 addresses, and
  token-shaped values redacted.
- **Checksums and external pin.** Confirm `SHA256SUMS` covers every output file
  except `manifest.json` and `SHA256SUMS`, and register the archive digest as an
  external pin before citing it; an unpinned archive is not active evidence.
- **Packaged activeLoop on the real node.** Confirm the collector runs
  `nvidia-smi` against the real card, the extender and observer use a real
  `runtimeClass`, `nodeSelector`, and `tolerations` for the GPU node, and the
  observer records a real device-release observation from the shared collector
  snapshot rather than a synthetic or fixture snapshot.

The pure tests use Python standard library only. The collect command needs an
idle card with at least the largest hidden hold (4096 MiB) plus 512 MiB reserve
free. The cluster command needs an existing disposable single-node k3s Linux
or WSL2 environment with NVIDIA runtime, time-slicing replicas 4, Docker,
`kubectl`, `nvidia-smi`, and Python 3.

Cluster preconditions checked before any resource is changed:

- Linux/WSL2 host; `kubectl` points at a disposable single-node k3s cluster.
- One `Ready` node whose kubelet version contains `+k3s`.
- `nvidia.com/gpu` allocatable at least 4; an NVIDIA device plugin Pod present;
  no other active Pod requesting `nvidia.com/gpu`.
- `nvidia-smi` works on the host; idle free memory covers the hidden grid,
  lease request, margin, and reserve (at least 5120 MiB for the fixed grid).
- `docker`, `k3s`, and `nvidia-smi` available unless `SKIP_IMAGE_BUILD=1`
  with preloaded images and `GPU_RECONCILE_BIN`; the kube-scheduler image is
  pullable or preloaded.

The script builds the extender, timer-baseline, and probe images, imports them
into k3s containerd, creates a unique namespace and cluster-scoped scheduler
RBAC objects, deploys a secondary scheduler, the gate extender, and two
admission services, and removes them on exit unless `KEEP_RESOURCES=1` is set.

Environment overrides for `cluster`: `NAMESPACE`, `NODE_NAME`,
`EXTENDER_IMAGE`, `BASELINE_IMAGE`, `PROBE_IMAGE`, `SCHEDULER_IMAGE`,
`SKIP_IMAGE_BUILD=1`, `GPU_RECONCILE_BIN`, `KEEP_RESOURCES=1`.

### Lease-only command (platform-limited WSL2)

```bash
python3 experiments/single-node/harness.py lease \
  --output-dir experiments/single-node/platform-limited/lease-only
```

`lease` reuses cluster preflight and setup and runs only the 10 paired lease
trials through `run_lease`; it does not run the 54-trial cluster gate grid. It
accepts the cluster arguments for output, namespace, node, kubeconfig, images,
binary, resource retention, and `--require-native-linux`; the native Linux
requirement still rejects WSL2. `cluster` keeps its gate plus lease flow and
summary schema.

`lease` writes `lease_trials.csv`, `lease_summary.json`, and `metadata.json`
with no gate grid artifacts. The metadata records `mode: "lease-only"`,
`platform_class`, `claim_grade`, `evidence_scope`, provenance, and status.
WSL2 records `claim_grade: false` and `evidence_scope: "platform-limited-wsl2"`;
Windows/WDDM and other non-native hosts also record `claim_grade: false`, and
only native Linux records `claim_grade: true`.

A WSL2 lease run is a platform-limited functional check of lease reserve,
bind-before-activate, evidence-gated release, and capacity return. It does not
show out-of-memory prevention and is not claim-grade evidence. Keep its output
out of `results/`, do not add it to active `manifest_pins`, and do not use it
for active paper numbers. The frozen `platform-limited/wsl2-20261229` archive
has separate external pins in `hack/verify-active-evidence.sh` and did not
archive its raw preflight or k3s smoke logs, so those stages are not
independently auditable; future WSL and native runs archive sanitized
transcripts. See [platform-limited/README.md](platform-limited/README.md).

## Boundaries

- The result is a single-node, single-card, time-sliced engineering
  measurement. It is not a fleet result, not a multi-node result, not a real
  cluster HA result, and not a MIG or vGPU result.
- Time-slicing provides no memory enforcement; the gate decides admission and
  does not isolate device memory. The lease service governs capacity records
  and evidence; it does not itself free device memory.
- WDDM/WSL2 overcommit can make `cuMemAlloc` succeed past measured free.
  Actual startup failure and measured-shortfall admission are different
  outcomes and are reported separately.
- The collect phase uses an independent holder process on the host. In the
  cluster phase the holder must run in the same GPU memory domain as k3s; a
  Windows host process is not guaranteed to be visible from a WSL2 node.
- The lease phase uses the shipped admission HTTP service active path for the
  evidence-gated arm and the experiment-only timer baseline for the timer arm,
  with the harness as evidence observer. It does not run a production
  lease-controller Pod or a DRA driver. The separate pre-registered native
  closed-loop deployment phase (Experiment 3) uses the production
  lease-gate controller with webhook scheduler enrollment, observer,
  lease-aware extender, admission service, and collector-owned real node
  telemetry/device-release observation; it remains owner-gated and unrun.
- Baseline occupancy, display usage, driver state, and another process on the
  laptop shift measured free memory. Compare paired cells within one run and
  record the baseline; do not compare absolute values across runs.
