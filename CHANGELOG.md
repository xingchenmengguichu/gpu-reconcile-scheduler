# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.0.3] - 2026-12-12

### Added

- A scheduler-agnostic plugin lifecycle (`pkg/plugin`): Filter, Score, Reserve, PreBind, Unreserve, and a bind callback.
- Pending lease reservations with `Executor.Reserve`/`Activate`/`Unreserve` and pending-lease reclaim.
- `LeaseManager.Snapshot`/`Restore` for a persistence adapter.
- A single-platform image archive so the release can attach a real image SBOM alongside the multi-arch archive.
- A main-branch ruleset definition, an apply script, and a `main-guard` workflow that flags direct pushes.
- Per-card extender gauges reset on each filter request, so a card that leaves the request disappears from the metric set.
- A fixed same-workload comparison protocol for HAMi and Volcano; results remain unrun.
- A README scorecard with baseline, with-loop, and meaning columns, plus a separate controlled-results table.

### Changed

- The paper author line uses `shallowdream`.
- `LeaseManager.Release` rejects a lease that is already terminal; a late release returns `false` and leaves the terminal state unchanged.
- The e2e workflow triggers on `plugins/extender/**` instead of the old `cmd/extender/**`.
- The dashboard stat panels use value colors instead of full-panel backgrounds, and the line fill is lighter.

## [0.0.2] - 2026-12-12

### Added

- The extender can serve TLS with `-tls-cert` and `-tls-key`; the Helm chart switches probes and the scrape annotation to HTTPS when TLS is enabled.
- The extender accepts an optional bearer token (`-auth-token` or `EXTENDER_AUTH_TOKEN`) for the API paths.
- A reference core exporter (`cmd/exporter`) that publishes bind, completion, lease, and fairness metrics for the Governance dashboard.
- A `/metrics` endpoint on the extender with a dependency-free Prometheus text registry (`pkg/metrics`).
- A cumulative fairness allocator (`pkg/ledger`) with tests, used by the ledger demo.
- The release workflow signs the checksums file and attaches the SBOM and signature bundles to the release.
- Redesigned Grafana dashboards with shared navigation, node/card/tenant variables, thresholds, descriptions, and drill-down links.
- Metrics contract, dashboard guide, and a split between extender-backed and core-exporter alerts.
- A reclaim scenario: an idle lease expires and returns its capacity in one operation.
- `Executor.Reclaim`, which expires idle leases and releases their capacity to the directory.
- `make docs-check`, which ties the demo lines in the README and evidence pages to the simulator.
- Review guide, ADRs, RFC process, and maintenance policy.
- SVG diagrams for the loop, the card gap, and the lease lifecycle.
- Design review page with the claim ladder, failure modes, and open questions.

### Changed

- The gate enforces telemetry sample age through `MeasuredAtMillis` and `telemetry.max_age`; a card without a timestamp is stale when the check is on.
- The extender accepts `-max-age` and the wire `Card` carries `measured_at_millis`.
- Removed the unused `feature_gates` map and its three entries; a mechanism that is not implemented does not get a switch.
- Renamed `api/v1alpha1` to `api/protocol`.
- Renamed time fields from `...MS` to `...Millis` and the config schema version to `v1`.
- Scoring is normalized to 0..100 and clamped at both ends.
- Directory snapshots are sorted by card ID for deterministic scenarios.
- The reconcile demo prints `stock_placed` and `reconcile_placed` instead of the ambiguous `startup_failures` line.

## [0.0.1] - 2026-12-11

### Added

- Reference core with seven stage interfaces: directory, reconcile,
  feasibility, scoring, execute, lease, evaluate.
- Deterministic demos for reconciliation, interference placement, cumulative
  fairness, and the real single-GPU accounting anchor.
- HTTP extender with filter, prioritize, and preempt endpoints.
- kube-scheduler plugin scaffold, isolated behind a build tag.
- Evidence pages, skills, documentation site, and deployment skeletons.
