# Two-phase eviction local flow adapter (opt-in)

> Module: C3/C5 local preemption wiring evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-22.
>
> Mechanism: `pkg/preempt.TwoPhaseEviction`, `SaveTwoPhaseSnapshot`/`LoadTwoPhaseSnapshot`, evidence-gated `pkg/execute`/`pkg/lease`, exposed through the opt-in local `pkg/flow` adapter and CLI flag `flow -two-phase-eviction`.

## Claim

`pkg/preempt.TwoPhaseEviction` and its snapshot persistence are no longer
reachable only from package tests and experiments: the local `flow` runner has
an explicit opt-in path (`flow.RunWithOptions` with `Options{TwoPhaseEviction:
true}`, or CLI `flow -two-phase-eviction`) that really calls the coordinator
and snapshot store end to end over the in-memory executor. Default `flow.Run`
and `flow.RunWithOptions(ctx, Options{})` produce the same transcript as before
and contain no eviction lines. The opt-in scenario submits two victim
evictions, rejects early and partial rebinds, saves/loads/restores a
mid-drain snapshot file, records PodGone and DeviceReleased evidence in mixed
order, terminalizes each victim only through the evidence-gated transition
(returning each victim's capacity exactly once even on replayed observation),
and finally rebinds the incoming pod. This is a library plus local flow
adapter/CLI opt-in only: there is no production/deployed controller and no
real-cluster Eviction conformance claim.

## Setup

- In-memory `directory.Directory` with card `card-evict` on `node-a`, four
  slices, 4,096 MiB, measured/declared free 4,096 MiB; `execute.Executor`
  with `RequireTerminalEvidence=true` and `lease.Manager`.
- Two bound victims (`victim-1`, `victim-2`), each 1 slice and 2,048 MiB,
  priority 1; incoming pod `evict-incoming` needs 1 slice and 4,096 MiB at
  priority 5; gate margin 0 MiB.
- Local `SubmitEviction` hook only counts accepted submissions (2); it calls
  no Kubernetes API and performs no remote eviction.
- Snapshot file stored under the flow run's temporary directory:
  `SaveTwoPhaseSnapshot` writes the mid-drain snapshot, `LoadTwoPhaseSnapshot`
  reopens it, a rebuilt executor restores the live leases/directory occupancy,
  and a fresh `TwoPhaseEviction` adopts the loaded snapshot.
- Evidence observations (all local, deterministic timestamps):
  `PodGone` for victim 1; snapshot save/load/restore and early-rebind rejection;
  `DeviceReleased` for victim 1 releases victim 1; replay of victim 1's
  `PodGone` is a no-op; `DeviceReleased` for victim 2 alone keeps it draining
  and partial rebind is rejected; `PodGone` for victim 2 releases the second
  victim; `Rebind` binds the incoming pod.

## Baseline

[lifecycle-evidence.md](lifecycle-evidence.md) and
[contract-refinement-v3.md](contract-refinement-v3.md) exercised two-phase
eviction through experiment and package-test runners. This change keeps that
model unchanged and adds an explicit local flow adapter/CLI entry so the
library path is reachable from the shipped `flow` command without altering
the default flow transcript. It is not a new controller or deployment.

## Result

- `TestRunDeterministicClosure` and the new
  `TestRunWithOptionsTwoPhaseEvictionOptIn` pass under `pkg/flow`.
  `flow.Run(ctx)` and `flow.RunWithOptions(ctx, flow.Options{})` are
  byte-identical, and their transcript has zero `flow step=eviction` lines.
- Removing only the opt-in `flow step=eviction` lines from the opt-in
  transcript recovers the default transcript byte-for-byte; the opt-in run is
  deterministic across two invocations.
- Observed opt-in transcript highlights:
  - `start` with status `draining`, 2 victims, 2 submissions, card used slices
    2 and declared free 0 MiB (capacity still committed);
  - `early_rebind=rejected` with attempt still `draining`;
  - `snapshot saved=true loaded=true restored=true` with status `draining` and
    card used slices 2 / free 0 MiB (no early capacity return);
  - victim 1 `release` with state `failed`, `evidence=complete`,
    `capacity_returned=1`, status `draining`, card used slices 1 / free
    2,048 MiB;
  - `replay kind=pod_gone` on victim 1 with `capacity_unchanged=true`;
  - victim 2 `device_released` alone keeps `victim_phase=draining` and
    `partial_rebind=rejected`;
  - victim 2 `release` with state `failed`, `evidence=complete`,
    `capacity_returned=1`, status `released`, card used slices 0 / free
    4,096 MiB;
  - `rebind` binds incoming lease `lease-3`, status `rebound`, evicted 2,
    card used slices 1 / free 0 MiB.
- Existing `internal/cli` tests pass; `go run ./cmd/gpu-reconcile-scheduler
  flow` emits no eviction lines while adding `-two-phase-eviction` emits the
  opt-in lines above.

## Boundary

- Library plus local flow adapter/CLI opt-in only; no production or deployed
  controller and no real Kubernetes Eviction API, kubelet, scheduler, DRA/CDI,
  GPU, or cluster conformance is exercised. The eviction submission hook is a
  local counting stub.
- In-memory directory/lease manager and a temporary snapshot file only; the
  evidence-gated lease transition is the local `pkg/execute`/
  `pkg/lease.Manager` path, not persisted cluster state.
- Snapshot recovery is a same-process reopen/restore on the same host, not an
  OS process kill, power-loss durability proof, or HA failover.
- Default `flow.Run` behavior and existing test transcripts are unchanged; the
  scenario runs only under explicit opt-in.

## Reproduce

```bash
go test -count=1 -run '^TestRunDeterministicClosure$|^TestRunWithOptionsTwoPhaseEvictionOptIn$' ./pkg/flow
go test -count=1 ./internal/cli
go run ./cmd/gpu-reconcile-scheduler flow | grep -c 'flow step=eviction' || true
go run ./cmd/gpu-reconcile-scheduler flow -two-phase-eviction | grep 'flow step=eviction'
```
