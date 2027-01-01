# Cluster go-live readiness

Status: active engineering gap assessment; last updated: 2027-01-01.
This page separates what can be validated locally or on kind from what still
requires an owner-approved real cluster. It does not turn synthetic results
into production evidence.

## Current verified surfaces

| Surface | Current evidence | What it proves |
|---|---|---|
| Core libraries and experiments | `go test -race ./pkg/...`, active package suite, `experiments/active-*`, `hack/verify-active.sh` | Deterministic lifecycle, catalog, ledger, role-group, and regional-plan invariants |
| Local active loop | `bash test/e2e/local/run.sh`, `hack/local-ui-demo.sh`, `hack/panel-browser-check.py` | Loopback admission, journal, panel, operations/RBAC, and browser behavior |
| Packaged active loop | `bash hack/verify-chart.sh`, `test/e2e/active-loop/run.sh` in required CI | Synthetic single-node Helm wiring, synthetic telemetry, synthetic device release |
| Multi-node/zone synthetic path | `test/e2e/multinode/run.sh` optional Pack B | Synthetic two-node gate/observer/zone wiring only |
| Image/release audit | `hack/build-images.sh --list`, `hack/verify-chart-version.sh`, `hack/verify-image-pins.sh` | Version `0.0.9` candidate prepared; four active-loop images, frozen `dra-driver`; latest published release/images remain `0.0.8`; publication remains owner-gated |

## Go-live readiness matrix

| Layer | Ready for local/kind | Missing before a real cluster trial | Owner gate or stop condition |
|---|---|---|---|
| Build and image | Root binary builds with `CGO_ENABLED=0`; image matrix and digest pins audited | Final release approval, digest promotion, registry verification, SBOM/signature verification | Owner-approved version decision; no tag/image publication without approval |
| Kubernetes and RBAC | Helm `activeLoop` render checks and kind deployment tests pass | Real cluster version/RBAC review, namespace policy, ServiceAccount/Secret wiring in the target cluster | Owner-approved cluster and target namespace |
| Scheduler integration | Strict extender, admission client, webhook TLS fixtures, and lease-aware tests exist | Real kube-scheduler profile/webhook CA injection, node labels, taints, zone labels, scheduler HA policy | Real cluster integration test with recorded kube-scheduler configuration |
| DRA and GPUs | Synthetic DRA driver/claim tests and multi-node synthetic kind path exist | NVIDIA driver, container toolkit, CDI, DRA driver, DeviceClass, real GPU UUID/PCI identity and claim binding | Real GPU host preflight and owner-approved DRA/MIG protocol; synthetic results are not real DRA evidence |
| Telemetry and collector | Collector snapshot tests; directory merge; stale/future rejection; node-zone mapping | Real telemetry source on each node, clock skew review, sample age/margin calibration, disk/PVC sizing | Owner-approved node telemetry and collector deployment |
| Admission and storage | Single-writer JSON journal, backup/verify/restore, writer lock, compaction and restart tests | Target persistent volume, backup schedule, restore drill, retention/rotation policy, HA/etcd decision if required | Owner-approved storage and HA scope; no database inferred from the local journal |
| Observer and evidence | Evidence ordering, stale/missing evidence rejection, capacity exactly-once in unit/loopback/synthetic tests | Real device-release telemetry or approved baseline procedure per card, observer credential separation, failure drill | Real hardware evidence; do not claim per-allocation release from synthetic fixtures |
| Catalog and operations | Read-only `/catalog`, CLI/API/panel filters, provenance, conflict and orphan differences, browser regression | Target-cluster catalog source adapters, retention of diagnostic operation logs, rate/volume sizing for audit events | Owner-approved read-model access and retention policy |
| Panel and RBAC | Read-only data panel plus narrow authenticated `/alerts/confirm` endpoint (ADR 0041), local Basic RBAC role visibility required by default for confirmation, explicit loopback-dev/proxy modes (ADR 0043), per-actor confirmation POST rate limit, Operations page, optional access audit log (ADR 0042), CSP/security headers, browser/mobile/accessibility/confirmation checks | External TLS/auth proxy if exposed beyond port-forward (example nginx/Kubernetes sketches exist), session/OIDC decision, target Secret wiring, approved network path, access-audit retention policy, single-instance state volume | No public ingress/TLS/OIDC claim; all routes except the narrow alert confirmation remain read-only and no GPU/lease/config write operation exists |
| Alerts and Feishu | Alert templates, outbox/dry-run, fake sender, URL/IP validation, single-use QR confirmation handles, deterministic pure-Go QR SVG/PNG output (`alerts request -qr-out`), authenticated panel preview/confirm with role/CSRF/origin checks, per-actor confirmation request limiting, idempotent outbox flush, configurable sender window/concurrency limits, alert cooldown/silence state, dry-run event dispatch, and audit tests | Owner-approved webhook Secret and host allowlist, egress/NetworkPolicy, delivery retry/alert routing, distributed or multi-replica rate limits, and multi-host shared state decision if exposed beyond one local process | Real Feishu send remains owner-gated and unrun; local test script reports explicit SKIP without owner secret. Do not treat the dry-run panel flow as production delivery |
| Local GPU and Feishu verification | Platform-limited local GPU telemetry + bounded 1 MiB CUDA allocate/free smoke passed with cleanup (2027-01-02); `hack/verify-qr-decode.py` decoded versions 6, 12, 14; `hack/verify-cross-process-locks.py` passed concurrent CLI processes | Owner-injected real Feishu secret and controlled send record; native Linux claim-grade and real multi-card/DRA/MIG runs remain unrun | Local GPU and Feishu records are platform-limited/local functional verification (`claim_grade=false`); see [local validation](local-gpu-and-feishu-validation.md) |
| Observability | Metrics/dashboard/runbook and loopback/kind observability checks | Target Prometheus/Alertmanager retention, dashboard import, alert routing (including Feishu) validation | Owner-approved monitoring stack and retention |
| Upgrade and recovery | Journal backup/restore, restart/compaction tests | Rolling upgrade/rollback, node drain, cluster restart, zone/node loss drill, backup restore on target storage | Owner-approved maintenance window and recorded rollback plan |
| Security | Secret redaction, CSP, no token in HTML/JS/URL, URL allowlist and SSRF rejection tests | External security review, secret manager integration, network policy, egress review, incident runbook | No security certification claimed; Mimosa scanner warnings are not a certification |

## Go-live sequence

1. Complete local and kind gates, including `make verify`, chart render fixtures,
   and synthetic active-loop/multi-node runs.
2. Provision an owner-approved cluster, persistent journal storage, Secrets,
   node labels/zones, real GPU driver/DRA prerequisites, and monitoring.
3. Run a read-only preflight: verify kubeconfig context, namespaces, PVC,
   ServiceAccounts, RBAC, webhook TLS, admission readiness, scheduled component
   rollout, and panel port-forward behavior.
4. Run a single-node controlled trial with real telemetry and observed Pod/device
   release evidence; record failures and restore results.
5. Expand to multi-node/zone only after the single-node evidence and rollback
   plan are accepted; expand to regional or HA only after the relevant ADR/RFC
   and environment are approved.

## Must not claim

- Do not describe kind, loopback, synthetic snapshots, or the deterministic
  experiments as real cluster validation, real NVIDIA DRA, real MIG, or
  claim-grade out-of-memory evidence.
- Do not claim that local RBAC, loopback panel, dry-run alert confirmation, or
  fake Feishu delivery are a production identity or notification service.
- Do not publish an image, tag, or release record without the owner approval gate.
