# 0015: Reservation controller, notification hardening, and read-only flow panel

- Status: Accepted
- Date: 2026-12-19

## Context

After ADRs 0013 and 0014, the reservation model and shared placement kernel were
correct, but no long-running process owned the queue/outbox lifecycle. The
outbox ignored persistence errors, consumed retries on context cancellation,
had no cancellation/pruning path, and lacked secret-file SMTP loading. The
console read static files directly, had stale wait/card/count behavior, and did
not auto-refresh. Reservation/hold/notification metrics and alert rules did not
exist, and viewer visibility of the flow surface was undocumented.

## Decision

1. **Runtime owner for reservations and notifications.**
   `plugins/kube-scheduler/cmd/reservation-controller` reloads the telemetry
   snapshot (with the gate max age), reads admission leases, replans, holds due
   windows, activates due leases, queues pre-start reminders before hold events,
   cancels/replaces reminders on replan or after start, synchronizes terminal
   leases back to `completed`/`cancelled`, and flushes the outbox. It is a
   single-host local binary with `-once`, interval, metrics, and health
   endpoints; the Helm chart does not deploy it yet and documents that boundary.
2. **Single-writer files and outbox hardening.** The controller holds
   non-blocking same-host advisory writer locks for the queue and outbox files
   so a second controller fails fast instead of overwriting state.
   `Outbox.FlushSafe` returns persistence errors, stops on context cancellation
   without consuming retry attempts, and `Prune`/`MaxOutboxMessages` bound
   history. `CancelMatching` marks superseded/late reminders `cancelled` without
   deleting history. Notification IDs for hold failures depend on the reason,
   not tick timestamps, so repeated failures do not spam email.
3. **SMTP configuration stays secret-safe.** `notify.BuildSMTPSender` is
   disabled unless `-smtp-addr` is set. Credentials come from named environment
   variables or a secret file; the password is never logged or placed in error
   text. STARTTLS remains required by default, with optional CA verification.
   Loopback tests cover STARTTLS + AUTH PLAIN and controller integration through
   a loopback SMTP sink; external delivery remains owner-gated.
4. **Metrics, alerts, dashboard, and runbook.** The controller publishes queue
   depth/bookings/max wait/max idle-gap, hold/activation/reminder outcomes,
   lease-terminal sync, outbox state, delivery outcomes, errors, and reconcile
   outcomes through `pkg/metrics/feedback.go`. `deploy/prometheus/rules.yaml`,
   the chart PrometheusRule, and the Operations dashboard include reservation
   queue/hold/outbox panels and four alerts (`ReservationControllerDown`,
   `ReservationHoldFailure`, `ReservationNotificationDeadLetter`,
   `ReservationWaitHigh`) with runbook entries.
5. **Panel correctness and safe auto-refresh.** The flow view computes staleness
   with the gate policy, prioritizes live/active leases, returns total counts
   and truncation flags, computes live wait versus requested lead/scheduled
   wait, shows hold/device/partition/sent/error fields, caps source file sizes,
   redacts full paths, and wires `-flow-admission-timeout` into
   `FlowConfig.Timeout`. The console auto-refreshes `/admin/overview` only
   while connected, enabled, and visible; disconnect/hide/unload/401 cancels the
   timer and in-flight request. The view remains an operator read-only surface:
   viewers can see all flow data from configured sources with no per-tenant
   filtering.

## Alternatives

- Run replan/hold/notify inside the extender: rejected because the extender is
  a read-only decision service and may have multiple replicas; a local
  single-writer controller keeps file ownership explicit.
- Deliver notifications inline without an outbox: rejected because SMTP
  failures would block holds/activation and lose event history.
- Let the UI poll a write endpoint: rejected; auto-refresh is GET
  `/admin/overview` only and cannot mutate config or journals.

## Consequences

- Local queue/notification feedback has a real producer, deterministic tests
  (fake clock + real loopback admission HTTP + loopback SMTP), metrics, alerts,
  dashboard panels, and a runbook.
- External SMTP delivery, operational Alertmanager-to-email routing, and a
  cluster deployment of the controller remain explicit boundaries. Exact
  `ResourceClaim` preallocation, combined kind validation, and Flow v2 remain
  open for the next wave tracked in
  [end-to-end-flow.md](../architecture/end-to-end-flow.md).
