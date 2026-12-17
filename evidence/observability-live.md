# Live observability stack smoke

## Claim

On 2026-12-17 the Docker Compose observability stack ran on a GitHub-hosted
`ubuntu-latest` runner (workflow run
[50001436649](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/runs/50001436649),
`dev` commit `d8cd064`). The admission service, Prometheus, Alertmanager, and
Grafana became ready; Prometheus scraped the admission, exporter, and extender
targets; all five recording rules loaded; 13 synthetic admission requests were
observed; Grafana provisioned both datasources and the operations dashboard;
and Alertmanager delivered a test alert to the local alert sink. This is a
synthetic single-runner smoke, not a production or SLA result.

## Setup

- Workflow: `.github/workflows/observability-live.yml`, triggered on changes to
  the observability stack or manual dispatch, running
  `REQUIRE_DOCKER=1 bash hack/observability-smoke.sh` on `ubuntu-latest`.
- Stack: `deploy/observability/docker-compose.yaml` with the admission service
  (`serve` on a static snapshot plus synthetic traffic), extender, exporter,
  alert sink, Prometheus `v2.55.1`, Alertmanager `v0.27.0`, and Grafana
  `11.4.0`. Images are built from the repository Dockerfile and are not pushed.
- Rules and dashboards: `deploy/prometheus/{rules,rules-core,recording}.yaml`
  mounted read-only and provisioned into Prometheus; the operations dashboard
  is provisioned into Grafana.
- The named volume for the non-root admission process is prepared by a one-shot
  `admission-data-init` container; the alert sink accepts both the legacy JSON
  array and the Alertmanager webhook envelope.

## Result

The green run printed:

```text
observability-smoke: admission ready
observability-smoke: prometheus ready
observability-smoke: alertmanager ready
observability-smoke: grafana ready
observability-smoke: prometheus targets up: admission, exporter, extender
observability-smoke: all recording rules loaded
observability-smoke: admission traffic observed (13 requests)
observability-smoke: grafana datasources and operations dashboard provisioned
observability-smoke: Alertmanager delivered test alert to alert-sink
observability-smoke: passed
```

The script exits non-zero if a service is not ready, a scrape target is down, a
recording rule is missing, admission traffic or a recorded sample is absent,
the Grafana dashboard is not provisioned, or the test alert is not delivered.

## Boundary

- Synthetic stack on one GitHub-hosted runner with loopback ports, a static
  admission snapshot, and generated traffic. It does not use a Kubernetes
  cluster, real GPUs, real DCGM telemetry, or external alert delivery.
- The alert sink is a local demo receiver; the run proves routing and delivery
  inside the compose network, not an on-call integration or SLO.
- No production availability, latency, retention, or HA claim is made. G-26
  (owner-cluster etcd two-replica validation) remains in-progress; local etcd
  backend/Helm render/direct adapter tests do not validate this stack.
- The workflow is not part of `ci gate`; the static guards in `ci gate` remain
  separate from this live run.
- Raw log provenance: `.github/workflows/observability-live.yml` uploads the
  full `observability-smoke.log` as the `observability-live-logs` artifact; this
  repository does not store that raw log. The Result block above is the summary
  printed by `hack/observability-smoke.sh`, not a full transcript. Keeping a
  durable raw-log snapshot or explicit artifact-retention policy remains open
  under G-101 (see [ADR 0005](../docs/adr/0005-local-gap-scope.md), Proposed).

## Reproduce

```bash
# Locally, with Docker available:
REQUIRE_DOCKER=1 bash hack/observability-smoke.sh
# Static guards and compose/config checks:
go test ./test/observability
# Or trigger the CI workflow on dev:
gh workflow run observability-live.yml --ref dev
```

Expected: the script prints `observability-smoke: passed` and exits 0; the CI
workflow uploads `observability-smoke.log`.
