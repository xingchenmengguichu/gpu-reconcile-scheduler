# Local full-flow closure

## Claim

One deterministic local command runs a single flow across real repository
packages: topology-constrained placement, the admission HTTP service over
loopback with a journal, exact-device lease creation, a DRA allocation for the
same device identity, reservation estimates/hold windows/reminders, lease
heartbeat/completion through `pkg/leaseagent`, a local notification outbox, and
the read-only console overview. The transcript ends with `flow ok`. It is
synthetic-device/loopback evidence, not a real cluster, GPU, external email, or
HA run.

## Setup

- Command: `go run ./cmd/gpu-reconcile-scheduler flow` from the repository
  root; test: `go test ./pkg/flow`.
- Cards: two synthetic `whole` cards (`card-a`, `card-b`) on node `node-a`,
  each 4096 MiB / 1 slice, fresh at `1000` ms. Topology: both endpoints under
  `sw-a/rack-a/domain-a` with an explicit NVLink link. Devices: `gpu-0` on
  `card-a`, `gpu-1` on `card-b`.
- Admission: the real `pkg/admission` HTTP handler with a journal store behind
  a loopback `httptest` server; gate margin 0, max age 3,600,000 ms; fake
  clock. Requests: `immediate` (earliest 1000, 5 s) and `future` (earliest
  11000, 4 s); both carry contact strings used only for the local capture
  sender.
- Reservation planner: delegates to the shared `pkg/placement.PlanWindows`
  time-window kernel with `SearchHorizonMillis=100000`,
  `HoldBeforeMillis=500`, scorer weights interference 1 / gap 1 / packing 0.5.
  Notification outbox uses a local capture sender (not SMTP); the STARTTLS SMTP
  sender is covered by `go test ./pkg/notify`.
- Panel: an `extender` handler configured with the same admission client and
  temporary reservation/outbox/topology files serves `/admin/overview`; the
  flow asserts the returned counts and future lease device identity.

## Result

```text
flow step=placement card=card-a device=gpu-0 pool=node-a score=100.00
flow step=notify kind=reservation_planned delivered=2
flow step=reservation request=immediate card=card-a device=gpu-0 start=1000 end=6000 lead=0 wait=0 gap=0 hold=1000
flow step=reservation request=future card=card-a device=gpu-0 start=11000 end=15000 lead=10000 wait=0 gap=0 hold=10500
flow step=notify kind=reservation_hold_succeeded delivered=1
flow step=lease lease=lease-1 state=active pod_uid=uid-immediate device=node-a/gpu-0
flow step=device allocator=dra claim=claim-immediate device=gpu-0 generation=1
flow step=lifecycle action=heartbeat lease=lease-1 at=2000
flow step=lifecycle action=complete lease=lease-1 at=3000
flow step=reminder request=future lead_ms=1000 at=10000
flow step=notify kind=reservation_hold_succeeded delivered=1
flow step=hold request=future lease=lease-2 state=held at=10500
flow step=lifecycle action=heartbeat lease=lease-2 at=12000
flow step=panel leases=2 active=1 reservations=2 notifications=5
flow step=lifecycle action=complete lease=lease-2 at=13000
flow step=final leases=2 state=ok notifications=5
flow ok
```

The test runs the scenario twice and asserts the transcripts are identical.
The flow also asserts the future booking separates the user-requested 10 s lead
from zero scheduling wait, and that the activated pending lease carries the
planned window `scheduled_start_millis=11000`, `scheduled_end_millis=15000`, and
`source=reservation`. The panel check verifies the future lease appears with
`device_id=node-a/gpu-0`, state `active`, and the reservation/notification
counts shown above.

## Boundary

- Synthetic two-card, two-device fixture on one node; no real GPU, MIG, NVML,
  NVLink discovery, multi-node or kind run.
- Admission is loopback HTTP with a file journal; no multi-host etcd/HA,
  network partition, or concurrent-writer test in this page.
- The DRA part exercises the allocation core, not the kubelet driver or real
  CDI file writer; driver prepare/CDI lease coupling is covered by
  `plugins/dra-driver` unit tests (with a fake admission client and a loopback
  real admission HTTP server), not by a kind run in this page.
- Notifications use an in-process capture sender; the SMTP sender has its own
  loopback fake-server tests. No external email was sent.
- The console reads the same state; it does not prove browser rendering beyond
  the existing UI asset/behavior tests.
- Owner-gated real telemetry, real GPU/MIG, owner-cluster DRA/etcd, and
  registry checks remain open.

## Reproduce

```bash
go run ./cmd/gpu-reconcile-scheduler flow
go test ./pkg/flow
go test ./pkg/notify ./pkg/reservation ./pkg/placement ./pkg/leaseagent
```
