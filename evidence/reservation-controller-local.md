# Reservation controller and notification local evidence

## Claim

The single-host `reservation-controller` drives one deterministic fake-clock
reservation lifecycle across the real admission HTTP handler, the real
reservation queue/shared placement kernel, a real notification outbox, and a
loopback SMTP server: replan → pre-start reminder → hold pending lease →
activate at scheduled start → synchronize completion, with stale-card replan
cancelling old reminders and cancelling late reminders. This is local
loopback/synthetic evidence, not a real cluster, external SMTP, or HA run.

## Setup

- Controller command: `plugins/kube-scheduler/cmd/reservation-controller`
  (`-once` or interval loop, same-host writer locks on queue/outbox, atomic
  replace with directory fsync, optional `-metrics-addr` exposing
  `/metrics`/`/healthz`/`/readyz`, optional metrics/control TLS, and optional
  authenticated `/v1/submit`/`/v1/cancel` control endpoints).
- Test 1 (`TestControllerLoopWithRealAdmissionAndLoopbackSMTP`): fake clock at
  1000/1500/2000/2100 ms, one synthetic `whole` card snapshot, real
  `pkg/admission` HTTP handler over `httptest` with a file journal, queue file
  with one request (earliest 2000, duration 3000, contact string for the local
  SMTP sink), `HoldBeforeMillis=500`, `ReminderLead=1000`, real
  `notify.SMTPSender` using `BuildSMTPSender` over a loopback SMTP listener.
- Test 2 (`TestControllerStaleReplanCancelsReminderAndDedupes`): two-card
  snapshot, failing sender first, card-a sample goes stale, replan moves the
  booking to card-b, new reminder replaces the old queued reminder, repeated
  unchanged tick does not duplicate the changed event, and a queued reminder is
  cancelled rather than sent after the scheduled start.
- Supporting tests: `pkg/notify` STARTTLS+AUTH loopback sender, outbox
  cancellation/retry/prune/persistence tests; `pkg/extender` flow-panel
  staleness/ordering/truncation/live-wait/redaction/read-only-viewer tests;
  `test/dashboards` metric-label/rule/dashboard parity tests; Helm render of
  the chart PrometheusRule.

## Result

The tests assert, rather than print, the following observable outcomes:

- tick 1000 queues and delivers planned + reminder messages before any hold is
  created (reminder identity includes request, start, lead, card/device);
- tick 1500 creates a pending admission lease with
  `scheduled_start_millis=2000`, `scheduled_end_millis=5000`,
  `source=reservation` and delivers the hold notification after the reminder;
- tick 2000 activates the pending lease and transitions the booking to
  `active`;
- tick 2100 synchronizes an externally completed lease to `completed`,
  removes the request, delivers the completion notification, and exposes
  reservation/outbox/delivery metrics;
- stale-card replan produces one `reservation_changed` event, marks the
  card-a reminder `cancelled`, queues a card-b replacement, and does not
  duplicate the event on a repeated tick;
- a queued reminder past the scheduled start is cancelled and never appears in
  sender output;
- outbox context cancellation leaves queued messages with zero consumed retry
  attempts; persistence failure is returned by `FlushSafe`;
- `BuildSMTPSender` stays disabled with no address, reads credentials from
  named env/secret file without leaking them in errors, and the SMTP sender
  completes STARTTLS + AUTH PLAIN against a loopback server with a generated
  test certificate.

## Boundary

- Synthetic single/two-card snapshots, fake clock, loopback admission HTTP, and
  loopback SMTP only. No real GPU/MIG, Kubernetes/kind, multi-host etcd/HA, or
  external email delivery.
- The controller is a single-host single-writer binary protected by same-host
  advisory writer locks; the optional Helm `reservationController` component
  renders the controller, PVC, RBAC, metrics Service and optional ServiceMonitor
  and conditional PrometheusRule alerts, with explicit input ConfigMap or
  state-volume input opt-in, fsGroup/non-root security context, optional
  metrics/control TLS, `/readyz`, node-get RBAC when managing workloads,
  `allowedPodImages`, and NetworkPolicy metrics ingress. Render fixtures in
  `hack/verify-chart.sh` cover those guards. It is not an HA queue and
  real-cluster install/upgrade has not been validated.
- Alertmanager-to-email routing is not configured or tested here; the SMTP
  sender delivers reservation notification outbox messages only.
- The flow panel is an operator read-only view without per-tenant filtering;
  viewer role tests assert read-only access and visibility, not tenant
  isolation.
- Exact `ResourceClaim` preallocation/controller and combined synthetic kind
  validation have since landed in ADR 0016/0017/0018,
  [dra-preallocation-local.md](dra-preallocation-local.md), and
  [reservation-runtime-local.md](reservation-runtime-local.md); synthetic kind
  run 50708508718 (head `88c590b`) passed the reservation path. Real GPU/MIG/DRA,
  HA, and external email remain open (G-106 in-progress; no assessment-score
  change).

## Reproduce

```bash
cd plugins/kube-scheduler && go test ./cmd/reservation-controller
cd ../.. && go test ./pkg/notify ./pkg/extender ./pkg/reservation ./pkg/metrics ./test/dashboards
helm template test deploy/helm/gpu-reconcile-scheduler \
  --set observability.prometheusRule.enabled=true >/dev/null
bash hack/verify-layout.sh
```
