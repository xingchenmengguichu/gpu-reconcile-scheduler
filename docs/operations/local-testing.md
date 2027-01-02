# Local testing packs

> Status: active operations guide ｜ last updated: 2027-01-02.

This page separates local checks into three packs by what they can prove.
Pack A needs no GPU and no Docker. Pack B needs Docker and kind and creates
disposable local clusters. Pack C needs an owner, a GPU host, or both. Only
every pack at its highest applicable level gives the stated boundary; none of
Packs A and B is claim-grade evidence.

| Pack | Needs | Creates or changes | What a pass proves |
|---|---|---|---|
| A | Go, bash, Python 3 | Temporary files and loopback processes only | Deterministic model, package, demo, loopback, and fake-preflight behavior |
| B | Docker, kind, kubectl, helm, curl, python3, base64, openssl, network for first image pulls | Local Docker images, kind clusters, namespaces, Helm releases, and local output files | Synthetic functional wiring on kind only |
| C | Owner approval, GPU, Linux or WSL2 host, and real packages | Owner-approved output archives and cluster resources | Platform-limited or native claim-grade runs only at their recorded scope |

## Pack A: no GPU, no Docker

Run these from the repository root. They do not touch a cluster, a GPU, or an
operator kubeconfig.

```bash
go test -count=1 ./experiments/active-multicard
go test -count=1 ./experiments/active-loop ./experiments/active-faults ./experiments/active-lifecycle
go test -count=1 ./experiments/active-catalog ./experiments/active-capacity-ledger ./experiments/active-regional-plan ./experiments/active-role-placement ./experiments/active-optimization
bash hack/verify-active-experiments.sh
go test -count=1 ./pkg/... ./internal/operations ./internal/panel ./internal/cli
make demo
bash test/e2e/local/run.sh
bash experiments/single-node/env/test_preflight.sh
```

- The package tests replay the deterministic experiments and check their
  frozen digests; `hack/verify-active-experiments.sh` validates runner/README
  pins, summary accounting, CSV columns, negative arms, and evidence classes.
  The active-multicard test is a deterministic model only; it is not a DRA or
  real multi-card result. The active-catalog, active-capacity-ledger,
  active-regional-plan, active-role-placement, and active-optimization
  experiments are fixed-hash model checks over the corresponding packages;
  active-optimization counts deterministic work units and makes no wall-clock
  speedup claim.
- `pkg/capacityledger` is a deterministic capacity/quota ledger model only and
  does not prove a deployed regional or multi-cluster planner;
  `pkg/roleplacement` is a deterministic placement/lifecycle model only and
  does not prove an inference runtime, KV router, or PD performance result.
- `pkg/regionalplan` is a deterministic regional plan delivery model only and
  does not prove a deployed global controller, transport, storage backend, or
  multi-cluster deployment; `pkg/catalog` is a deterministic declared/measured
  catalog reconciliation model only and does not read telemetry or change
  admission.
- `make demo` runs the small deterministic simulator scenarios and the
  hardware-anchor arithmetic replay.
- `test/e2e/local/run.sh` builds the CLI, starts loopback extender and
  admission processes with temporary files, and cleans them up on exit.
- `test_preflight.sh` uses fake `uname`, `nvidia-smi`, `kubectl`, `k3s`,
  Docker, and NVIDIA runtime commands. It checks the preflight branches and
  never reads the host GPU or a live cluster.
- `python hack/panel-browser-check.py` runs the optional read-only panel
  browser regression over loopback synthetic processes, including desktop and
  mobile pages, semantic accessibility, CSP, token non-disclosure, empty,
  degraded, unauthorized, Operations, catalog filters, stale-response, alert
  confirmation, and ADR 0044 session login, phone QR code redemption, replay
  rejection, direct rebind, and logout checks. It needs local Python Playwright with Chromium and prints a skip when
  Playwright is absent; it is not a required CI context.
- `go test -race ./pkg/notify ./pkg/qr` checks alert templates, outbox
  dry-run/fake delivery, Feishu URL/host validation, single-use QR
  confirmation handles, deterministic QR matrix/SVG/PNG pins, file locks, and
  alert event dispatch without real network calls. `hack/verify-qr-decode.py`
  decodes generated PNG QR files with OpenCV when available;
  `hack/verify-cross-process-locks.py` starts independent CLI processes over
  shared confirmation/outbox/audit/suppression files. Both are optional local
  helpers, not required CI dependencies, and are local deterministic evidence
  only.

Experiment runners write their default CSV and summary paths inside the
repository. Use a temporary directory when you do not want to modify the
tree:

```bash
tmp="$(mktemp -d)"
go run ./experiments/active-multicard \
  -out="$tmp/active-multicard.csv" \
  -summary="$tmp/summary.txt"
go run ./experiments/active-loop \
  -out="$tmp/active-loop.csv" \
  -summary="$tmp/active-loop-summary.txt"
go run ./experiments/active-faults \
  -out="$tmp/active-faults.csv" \
  -summary="$tmp/active-faults-summary.txt"
rm -rf "$tmp"
```

These commands are deterministic-model or loopback checks. They do not prove
scheduler, kubelet, DRA, GPU, or out-of-memory behavior.

## Pack B: Docker and kind

Pack B builds or loads local Docker images and creates disposable kind
clusters. It never pushes images and never uses the operator's default
kubeconfig. Run one cluster-producing script at a time, use a unique
`CLUSTER_NAME`, and let each script clean up.

| Script | Scope | Cluster and cleanup behavior |
|---|---|---|
| `bash test/e2e/multicard-spike/run.sh` | L1 synthetic DRA exact-binding spike: gated Pod, exact claim, synthetic `gpu-0`/`gpu-1`, wrong-selector negatives, and driver cleanup | Creates a uniquely named kind cluster and deletes it on exit; no admission service or lease activation; no `KEEP_CLUSTER` option |
| `bash test/e2e/multicard/run.sh` | Multi-card gate integration on one kind node with the synthetic DRA driver and a fake admission fixture: webhook enrollment, exact claims, one card per Pod, occupied third Pod staying gated, and cleanup | Builds local images, creates a uniquely named kind cluster, and deletes it on exit; fake admission is not the production authority; no real multi-card, NVIDIA DRA, or claim-grade result |
| `bash test/e2e/multinode/run.sh` | Two-node multi-zone synthetic gate integration with the production admission service, real multi-card gate controller, synthetic DRA driver, and evidence observer: zone-filtered selection, cross-node cards, zone saturation, unzoned placement, and evidence-gated capacity return | Builds local images, creates a uniquely named two-node kind cluster, and deletes it on exit; synthetic devices and static snapshots only; no real multi-node hardware, NVIDIA DRA, or claim-grade result |
| `bash test/e2e/active-loop/run.sh` | Packaged Helm `activeLoop` closed-loop wiring with synthetic telemetry and device-release fixtures | Creates a uniquely named single-node kind cluster by default; uninstalls the release, removes owned resources, and deletes the cluster on exit unless `KEEP_CLUSTER=1` or `KEEP_RESOURCES=1` is set |
| `bash test/e2e/kind/run.sh` | Optional historical extender smoke | Defaults to the fixed `gpu-reconcile-e2e` cluster name; set a unique `CLUSTER_NAME`; cleans up on exit unless `KEEP_CLUSTER=1` |
| `bash test/e2e/dra/run.sh`, `run-multi.sh`, `combined.sh` | Optional historical synthetic DRA conformance and combined wiring | These are not required contexts; check each script's header for its defaults and cleanup before running |

Prerequisites for the active-loop script are Docker with a reachable daemon,
`kind`, `kubectl`, `helm`, `curl`, `python3`, `base64`, and `openssl`. The
multicard spike needs Docker, `kind`, and `kubectl`; set `KIND_BIN` when kind
is not on `PATH`. On Windows Git Bash, keep `MSYS_NO_PATHCONV=1` as the
scripts set it, and expect the `kind load docker-image` failure to use the
`ctr import` fallback on some Docker Desktop setups.

Risks and cleanup:

- kind clusters consume Docker containers, volumes, and disk. Check
  `kind get clusters` and `docker ps` before and after a run.
- A first run pulls pinned node, scheduler, and workload images from the
  network. Local images built by the scripts stay on the Docker host.
- A failed or interrupted run may leave a cluster if `KEEP_CLUSTER=1` or the
  process was killed. Delete only the disposable cluster with
  `kind delete cluster --name <unique-cluster-name>`; do not run broad Docker
  prune commands on a shared workstation.
- `KEEP_CLUSTER=1`, `KEEP_RESOURCES=1`, and `SKIP_CLUSTER_CREATE=1` are
  debugging options. Use them only on a disposable cluster you created; never
  point them at a shared or production Kubernetes context.
- `test/e2e/active-loop/run.sh` writes local artifacts under
  `artifacts/e2e/active-loop/` and image digests under `dist/`. These are
  runtime outputs, not tracked evidence.

Pack B results are synthetic functional wiring only. The active-loop kind job
is required CI (`kind active-loop chart`); the multicard spike, multicard gate,
multinode script, and other DRA kind scripts are optional checks, not required
contexts. A Pack B pass does not claim real multi-card or multi-node hardware,
NVIDIA DRA, real device release, or claim-grade behavior.

## Pack C: owner, GPU, or platform-limited

Pack C commands must not be reported as passed from an unapproved or
unsupported host. Local platform-limited GPU and Feishu validation results,
commands, and cleanup checks are in
[local GPU and Feishu validation](local-gpu-and-feishu-validation.md).

### Local GPU smoke (platform-limited)

Safe local functional verification uses `nvidia-smi`, the production
`telemetry collect` parser, and an optional 1 MiB CUDA allocate/free probe in a
short-lived process:

```bash
python hack/local-gpu-smoke.py
```

The script changes no driver or system configuration, writes only a temporary
directory, and records no UUID, serial, hostname, or secret. Its result is
`platform-limited` (`claim_grade=false`), not native Linux claim-grade or
real-cluster evidence.

### Real Feishu controlled test (owner-gated)

Run only when the owner injects `FEISHU_TEST_WEBHOOK_URL` or a restricted
`FEISHU_TEST_WEBHOOK_FILE` (absolute path, mode `0600` on POSIX, no symlink or
parent traversal). With neither input the script prints an explicit `SKIP` and
makes no network request:

```bash
bash hack/feishu-live-test.sh
```

The test sends at most one credential-free verification card through
`FeishuSender` with URL/allowlist/public-address/timeout/rate-limit checks and
never prints the webhook value or response body.

### WSL2 platform-limited

Run only inside the WSL2 Linux distribution with GPU passthrough and its
dependencies prepared:

```bash
bash experiments/single-node/env/run_wsl_platform_limited.sh
```

The runner writes to
`experiments/single-node/platform-limited/wsl2-<UTC-timestamp>` by default,
runs a read-only preflight, a k3s GPU smoke, and the lease-only admission
flow, and records `claim_grade=false`. WSL2 uses the Windows WDDM driver and
can overcommit GPU memory past measured free memory. Its output is not active
evidence, must not be added to `experiments/single-node/results/` or
`manifest_pins`, and never supports a claim-grade or real-multi-card statement.

The WSL2 real-GPU active-loop check runs the packaged activeLoop chart on one
kind node with the WSL GPU paths mounted and the real `nvidia-smi` collector:

```bash
bash test/e2e/wsl2-gpu/run.sh
```

Its design, recorded result, and cleanup record are in
[WSL2 real-GPU active-loop validation](wsl2-gpu-validation.md), and its archive
is `experiments/wsl2-gpu-2027-01-02/`. It needs no NVIDIA container toolkit,
CDI spec, or root privilege; the collector and the CUDA probe Pod run
privileged because a non-privileged Pod cannot open the hostPath device node.
The result is `claim_grade=false` and stays out of `results/` and
`manifest_pins`.

### Native Linux single-GPU claim-grade

The real preflight is read-only and fails closed when a prerequisite is
missing:

```bash
bash experiments/single-node/env/preflight.sh
```

Claim-grade runs require a clean tracked tree, owner approval, and a separate
reviewer handoff. The native Linux runner rejects WSL2 and Windows:

```bash
bash experiments/single-node/env/run_native_linux.sh \
  --approved-by <owner> \
  --approval-reference <reference> \
  --approval-scope native-linux-claim-grade \
  --reviewer <reviewer> \
  --reviewer-handoff-reference <reference>
```

The native closed-loop deployment phase uses the same approval and
independent-review fields with scope `native-linux-closed-loop`:

```bash
bash experiments/single-node/env/run_native_closed_loop.sh \
  --owner-approved \
  --approved-by <owner> \
  --approval-reference <reference> \
  --approval-scope native-linux-closed-loop \
  --reviewer <reviewer> \
  --reviewer-handoff-reference <reference>
```

No native Linux claim-grade run has completed. A WSL2 result, Windows/WDDM
result, kind run, synthetic experiment, or unit test must never be described
as a claim-grade result; see
[open-boundaries](../architecture/open-boundaries.md) and the
[single-node protocol](../../experiments/single-node/README.md).

### Real multi-card and real NVIDIA DRA

Real multi-card validation needs a node with multiple physical GPUs, an
owner-approved environment, real driver/container-toolkit identity, and a
recorded run. The repository has no archived real multi-card or real NVIDIA
DRA result. The ADR 0031 multi-card experiment is default off; its
deterministic model and synthetic kind spike (`test/e2e/multicard-spike/run.sh`)
are not hardware validation. The real-GPU DRA and MIG protocol is
[owner-gated preparation](real-gpu-dra-mig.md) and is unrun.

## What not to claim

- Do not claim real multi-card, NVIDIA DRA, MIG, or claim-grade behavior from
  the deterministic model, synthetic kind spike, active-loop kind smoke,
  loopback smoke, fake preflight, or WSL2 output.
- Do not claim a native Linux run passed unless the approved archive has the
  required provenance, approval, reviewer handoff, transcripts, and checksums.
- Do not describe the read-only panel as evidence for device enforcement,
  lease correctness, or real multi-card validation.
- Do not commit raw kubeconfigs, tokens, hostnames, GPU UUIDs, or private
  addresses from a local run. Keep host-specific output outside the repository
  until it is sanitized and approved for the correct evidence class.
