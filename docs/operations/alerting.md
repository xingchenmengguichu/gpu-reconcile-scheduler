# Alerting

The repository ships Prometheus alert rules, an Alertmanager route, and a
webhook sink for local demos. The rules are templates for a real deployment;
the synthetic core exporter cannot exercise the two `rules-core.yaml` alerts
(see [metrics.md](metrics.md)).

## Rules

| File | Alerts | Data source |
|---|---|---|
| `deploy/prometheus/rules.yaml` | `ReconcileGapHigh`, `StaleCardTelemetry`, `ExtenderErrorRateHigh`, `ExtenderLatencyHigh`, `ExtenderDown`, `TelemetrySampleOld`, `ReservationControllerDown`, `ReservationHoldFailure`, `ReservationNotificationDeadLetter`, `ReservationWaitHigh`, `ReservationControllerErrors`, `LeaseGateControllerDown`, `LeaseGateControllerNotReady`, `ObserverDown`, `ObserverNotReady` | Extender, file exporter, reservation controller, active-loop gate-controller and observer |
| `deploy/prometheus/rules-core.yaml` | `LeaseReclaimStalled`, `ShareDeviationHigh` | A real scheduler adapter; the reference exporter cannot fire them |
| `deploy/prometheus/recording.yaml` | request rate, error ratio, reject ratio (extender); admission request rate and error ratio | Extender and admission service |
| Helm chart PrometheusRule recording group | Same five recording rules in every mode so chart-only Operations dashboard queries resolve | Extender and admission service |
| Helm chart PrometheusRule (`admission.enabled` or `activeLoop.enabled`) | `AdmissionDown`, `AdmissionNotReady`, `AdmissionErrorRateHigh` | Admission service (`job="admission"`) |
| Helm chart PrometheusRule (extender mode or `activeLoop.enabled`) | `ReconcileGapHigh`, `StaleCardTelemetry`, `ExtenderDown` | Extender (`job="extender"`) |
| Helm chart active-loop group (`activeLoop.enabled`) | `LeaseGateControllerDown`, `LeaseGateControllerNotReady`, `ObserverDown`, `ObserverNotReady` | Lease-gate controller (`job="lease-gate-controller"`) and observer (`job="observer"`) |
| Helm chart reservation group (`reservationController.enabled`) | `ReservationControllerDown` (uses `absent()`), `ReservationHoldFailure`, `ReservationNotificationDeadLetter`, `ReservationWaitHigh`, `ReservationControllerErrors` | Reservation controller (`job="reservation-controller"`) |

Every alert carries a `severity`, a `component`, and a `runbook_url` that points
at [runbook.md](runbook.md). The chart's ServiceMonitor sets the job label from
`app.kubernetes.io/component`, so admission, extender, lease-gate-controller,
and observer select distinct job names and do not share rule expressions. The
active-loop availability rules query `up{job="lease-gate-controller"}`,
`lease_gate_controller_ready`, `up{job="observer"}`, and
`lease_controller_ready`.

## Rule unit tests

`deploy/prometheus/tests/rules_test.yaml` uses Prometheus rule unit tests to
cover firing and non-firing-threshold, `for`-duration boundary, absent target,
stale telemetry, error-rate, and recording-rule conditions. Run the checks and
unit tests locally with:

```bash
cd deploy/prometheus/tests && promtool test rules rules_test.yaml
bash hack/verify-observability.sh
```

`hack/verify-observability.sh` runs both `promtool check rules` and
`promtool test rules`, using a local `promtool` or the pinned Prometheus
container when Docker is available. Required CI runs the script in the
`build and test` job, so a rule or unit-test regression blocks `ci gate`.
The synthetic core alerts cannot be fired by the reference exporter; the unit
tests exercise their expressions with synthetic series.

## Local delivery test

```bash
docker compose -f deploy/observability/docker-compose.yaml up -d
curl -s -X POST http://127.0.0.1:9093/api/v2/alerts \
  -H 'Content-Type: application/json' \
  -d '[{"labels":{"alertname":"DemoAlert","severity":"warning","component":"demo"},"annotations":{"summary":"demo"}}]'
docker compose -f deploy/observability/docker-compose.yaml logs alert-sink
```

The sink logs `alert received: DemoAlert (firing)`. Stop the stack with
`docker compose -f deploy/observability/docker-compose.yaml down`.

`hack/observability-smoke.sh` also tests the real alert path: it stops the
extender container, waits for `ExtenderDown` to fire in Prometheus, and checks
that Alertmanager delivers `alert received: ExtenderDown (firing)` to
`alert-sink`.

## Receivers

The default route sends to the local `alert-sink`. For a real receiver, replace
the `webhook_configs` block in `deploy/observability/alertmanager/alertmanager.yml`
and keep the URL in an environment-specific file, not in git.

Slack:

```yaml
receivers:
  - name: slack
    slack_configs:
      - api_url: ${SLACK_WEBHOOK_URL}
        channel: "#gpu-scheduler"
        send_resolved: true
```

Feishu or a generic webhook: use a relay that accepts the Alertmanager webhook
payload and signs the request. Do not commit the webhook URL or secret.

## Boundaries

- The reference exporter is synthetic; the core alerts are exercised by
  promtool unit tests with synthetic series, not a live self-test.
- The sink is a demo helper, not a durable notification service.
- Alertmanager clustering, silences, and long-term storage are deployment
  concerns and are not shipped here.
