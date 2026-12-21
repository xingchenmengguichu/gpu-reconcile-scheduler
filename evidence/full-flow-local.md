# Local full-flow closure

## Claim

One deterministic local command runs a Flow v2 scenario across real
repository packages: multi-node topology placement with an explicit NVLink
ranking effect, the admission HTTP service over loopback with a journal,
exact-device lease creation, DRA allocation for the same device identity,
reservation estimates/hold windows/reminders, a deterministic no-backfill vs
backfill baseline, stale-telemetry rejection and hold-failure replanning,
lease heartbeat/completion through `pkg/leaseagent`, a loopback SMTP
notification sink (not a capture sender), and the read-only console overview.
The transcript ends with `flow ok`. It is synthetic-device/loopback evidence,
not a real cluster, GPU, external email, or HA run.

## Setup

- Command: `go run ./cmd/gpu-reconcile-scheduler flow` from the repository
  root; test: `go test ./pkg/flow`.
- Cards: four synthetic `whole` cards — `card-a`/`card-b` on `node-a`,
  `card-c`/`card-d` on `node-b` — each 4096 MiB / 1 slice, fresh at `1000` ms.
  Topology: endpoints under `sw-a`/`sw-b`, `rack-a`, `domain-a`; explicit PCIe
  link `card-a`–`card-b` and NVLink link `card-c`–`card-d`. Devices: `gpu-0`
  on `card-a`, `gpu-1` on `card-b` (pool `node-a`); `gpu-2` on `card-c`,
  `gpu-3` on `card-d` (pool `node-b`).
- Placement: baseline planner without link ranking picks `card-a`; the
  link-ranked planner with peer `card-d` and bandwidth weight 1 computes
  `node-b/card-c` (`gpu-2`) with topology score 1000 and a normalized 0..100
  blend score of 100, proving the ranking changes placement across nodes. The
  flow is still a library-level deterministic scenario; the runtime hold →
  claim → Pod → driver path is covered separately in
  [reservation-runtime-local.md](reservation-runtime-local.md).
- Admission: the real `pkg/admission` HTTP handler with a journal store behind
  a loopback `httptest` server; gate margin 0, max age 3,600,000 ms; fake
  clock. Requests: `immediate` (earliest 1000, 5 s) and `future` (earliest
  11000, 4 s); both carry contact strings used only for the loopback SMTP sink.
- Reservation planner: delegates to the shared `pkg/placement.PlanWindows`
  time-window kernel with `SearchHorizonMillis=100000`,
  `HoldBeforeMillis=500`, scorer weights interference 1 / gap 1 / packing 0.5;
  same topology peer/link weight as placement. Notification outbox uses
  `notify.BuildSMTPSender` over a loopback SMTP listener (STARTTLS/auth unit
  tests are in `pkg/notify`; external delivery is not used).
- Backfill baseline: one fresh card with a future commitment
  `[now+1000, now+20000]` and a 900 ms request at `now`; no-backfill baseline
  versus default backfill via `DisableBackfill`.
- Stale/hold-failure scenario: separate queue request `stale` plans on
  `card-c`; `card-c` is marked stale and the first hold call fails, so
  `HoldDueAndReplan` rejects `card-c` via the gate, emits hold-failure and
  changed events, and replans to `card-a`.
- Panel: an `extender` handler configured with the same admission client and
  temporary reservation/outbox/topology files serves `/admin/overview`; the
  flow asserts card/lease/reservation/notification totals, no truncation, the
  future lease device identity, and future reservation live/scheduled wait.

## Result

```text
flow step=placement baseline_card=card-a card=card-c device=gpu-2 pool=node-b link_score=1000 score=100.00
flow step=notify kind=reservation_planned delivered=2
flow step=reservation request=immediate card=card-c device=gpu-2 start=1000 end=6000 lead=0 wait=0 gap=0 hold=1000
flow step=reservation request=future card=card-c device=gpu-2 start=11000 end=15000 lead=10000 wait=0 gap=0 hold=10500
flow step=notify kind=reservation_hold_succeeded delivered=1
flow step=lease lease=lease-1 state=active pod_uid=uid-immediate device=node-b/gpu-2
flow step=device allocator=dra claim=claim-immediate device=gpu-2 generation=1
flow step=lifecycle action=heartbeat lease=lease-1 at=2000
flow step=lifecycle action=complete lease=lease-1 at=3000
flow step=reminder request=future lead_ms=1000 at=10000
flow step=notify kind=reservation_hold_succeeded delivered=1
flow step=hold request=future lease=lease-2 state=held at=10500
flow step=lifecycle action=heartbeat lease=lease-2 at=12000
flow step=panel leases=2 active=1 reservations=2 notifications=5
flow step=lifecycle action=complete lease=lease-2 at=13000
flow step=backfill baseline_wait_ms=20000 baseline_idle_gap_ms=0 backfill_wait_ms=0 backfill_idle_gap_ms=900 wait_saved_ms=20000 idle_gap_used_ms=900
flow step=stale_replan stale_card=card-c rejected=gate:stale_telemetry selected_card=card-a at=13500
flow step=holdfail request=stale failed=true replanned_card=card-a events=reservation_changed,reservation_hold_failed at=13500
flow step=final leases=2 state=ok notifications=5 transport=smtp-loopback
flow ok
```

The test runs the scenario twice and asserts the transcripts are identical.
The flow also asserts the future booking separates the user-requested 10 s lead
from zero scheduling wait, and that the activated pending lease carries the
planned window `scheduled_start_millis=11000`, `scheduled_end_millis=15000`, and
`source=reservation`. The panel check verifies the future lease appears with
`device_id=node-b/gpu-2`, state `active`, total counts 4 cards / 2 leases /
1 active / 2 reservations / 5 notifications, no truncation flags, and future
reservation wait fields zero. All flow notification deliveries went through
the loopback SMTP listener.

## Boundary

- Synthetic four-card, four-device fixture across two logical nodes inside one
  process; no real GPU, MIG, NVML, NVLink/PCIe discovery, or kind run.
- Admission is loopback HTTP with a file journal; no multi-host etcd/HA,
  network partition, or concurrent-writer test in this page.
- The DRA part exercises the allocation core with pinned devices; the claim
  preallocation controller/selector tests and driver preallocated-lease/CDI
  tests are in `plugins/kube-scheduler/claim` and
  `plugins/dra-driver/internal/driver`; the combined synthetic-device kind
  script (`test/e2e/dra/combined.sh`) passed GitHub-hosted runs 50467158988
  (one-shot), 50479995937 with final rerun 50481319134, and the expanded
  reservation-path run 50708508718 (head `88c590b`).
- Notifications use a loopback SMTP listener; the STARTTLS/auth sender test is
  in `pkg/notify`. No external email was sent.
- The console reads the same state; it does not prove browser rendering beyond
  the existing UI asset/behavior tests.
- Owner-gated real telemetry, real GPU/MIG, owner-cluster DRA/etcd, and
  registry checks remain open.

## Reproduce

```bash
go run ./cmd/gpu-reconcile-scheduler flow
go test ./pkg/flow
go test ./pkg/notify ./pkg/reservation ./pkg/placement ./pkg/leaseagent
cd plugins/kube-scheduler && go test ./...
cd ../dra-driver && go test ./...
```
