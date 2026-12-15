# Gap register

> Status: living document ｜ last updated: 2026-12-15.
>
> This register is the authoritative list of gaps for the active repository. A gap closes only when its acceptance evidence exists and is linked. A gap without an owner, a gate, and a test stays open.

## Status values

| Value | Meaning |
|---|---|
| `open` | Confirmed gap; no accepted evidence yet |
| `in-progress` | A branch or PR is actively closing it |
| `blocked (owner)` | Cannot proceed without an owner decision (real cluster, GPU, registry, release, security claim) |
| `done` | Acceptance evidence exists and is linked |

Priorities: **P0** correctness, security, or a blocker for the next milestone; **P1** important for a credible prototype; **P2** useful after the core gaps close.

## Register

| ID | Gap | Evidence | Priority | Gate | Next action | Acceptance | Status |
|---|---|---|---|---|---|---|---|
| G-01 | Framework adapter hooks and conversion are absent; the tagged adapter compiles and passes interface conformance | `plugins/kube-scheduler/plugin.go` TODOs; `go.mod` pins k8s v0.35.12; [CI](../operations/ci.md) runs `go vet/build/test -tags k8s` | P0 | self | Implement `NodeInfo`/pod conversion and the Filter/Score/Reserve/PreBind/Bind hooks; align the adapter version with the supported cluster | Tagged CI green (done); hook conformance tests (open) | `in-progress` |
| G-02 | No persistence, leader election, or multi-replica consistency; restart loses leases | `pkg/lease/journal.go`; [persistence and HA](../architecture/persistence-ha.md); [assessment](../architecture/assessment-2026-12.md) §8 | P0 | self | Done: single-writer JSON journal with atomic replace, sequence continuity, reload-before-admit conflict check, and corrupt-journal rejection; no shipped service consumes it yet; leader election and fencing remain out of scope and documented | Restart preserves leases (`TestJournalRoundTripAndSequence`); a second store cannot re-admit saved capacity (`TestStoreRejectsDoubleAdmitAfterRestart`); concurrent writers are explicitly unsupported | `done` |
| G-03 | No 10k-card p99 or sustained-scale evidence | Four microbenchmarks; dense 5,000/80; [design review](../architecture/design-review.md) open question 4; pre-registration in `experiments/scale-10k/README.md` | P1 | self | Criteria frozen 2026-12-15 before data: 1k/10k cells, 500-sample full-scan latency probe, p50/p99 budgets, determinism and H4 runtime cap. Runner, two runs, evidence page, and pinned test pending | Two byte-identical deterministic CSVs; p50/p99 and memory recorded; every hypothesis reported including negatives | `in-progress` |
| G-04 | No real-cluster validation, even read-only | [Design review](../architecture/design-review.md); only kind fixtures | P0 | blocked (owner) | Prepare read-only RBAC and telemetry plan; do not write to a cluster | Owner-approved read-only run with recorded configuration | `blocked (owner)` |
| G-05 | DRA driver uses synthetic devices; no real GPU, MIG, or pool-collision test | [DRA conformance](../../evidence/dra-conformance.md); `pkg/dra` fake lifecycle | P1 | blocked (owner) | Prepare the real-GPU conformance and MIG-isolation protocol | Real GPU single/multi-node conformance; MIG isolation | `blocked (owner)` |
| G-06 | No same-workload comparison against HAMi, Volcano, Kueue, or KAI | `experiments/upstream-comparison/`; [comparisons](../comparisons/upstream.md) empty result table | P1 | blocked (owner) | Keep the protocol pinned; prepare the result bundle | Result table filled with pinned versions, digests, five runs, raw logs | `blocked (owner)` |
| G-07 | No registry image, digest-pinned deployment, or collector/DRA release path; new releases are paused | `VERSION` 0.0.6; v0.0.6 assets include SBOMs/signatures; release workflow has no registry push | P1 | blocked (owner) | Release-readiness checklist only; no new tag, push, or version bump | Owner-approved registry image and digest-pinned chart deployment; existing release SBOMs/signatures verified | `blocked (owner)` |
| G-08 | Queue/quota admission above the device layer is absent; the Kueue boundary is prose | [ROADMAP](../../ROADMAP.md) | P2 | self | RFC for the quota boundary; one integration design and failure test | Documented boundary plus an integration test | `open` |
| G-09 | Capacity audit has no CLI consumer; weighted ledger is not wired | `pkg/audit`; `pkg/ledger`; [ROADMAP](../../ROADMAP.md) | P2 | self | Add a read-only audit command; wire the ledger into one policy path | Command on a fixture; ledger experiment with a frozen criterion | `open` |
| G-10 | Full external security scan is incomplete | `scanner_enobufs` in this environment; [threat model](../security/threat-model.md) | P0 | self | Re-run the full scan when healthy; otherwise record the limitation | Complete scan report or an explicit limitation page; no certification claim | `open` |
| G-11 | Required CI gate excludes nested DRA module, e2e, CodeQL, dependency review, Scorecard; Dependabot misses DRA | [CI](../operations/ci.md); `.github/workflows/ci.yml`; `.github/dependabot.yml` | P1 | self | Add nested-module race/lint/govulncheck jobs; review required contexts; fix Dependabot coverage | Nested modules green in `ci gate`; Dependabot covers all modules; owner approves ruleset changes | `open` |
| G-12 | Status surfaces can go stale | README/ROADMAP/design-review/collector rows; docs audit found stale release wording, demo scenario counts, config keys, collector node/sensitive claims, CI job map, and claim table | P1 | self | Run the docs-freshness sweep on the audit list; add the monthly review to maintenance | `verify-docs`, link check, and a stale-surface pass; every audit item corrected or explicitly deferred | `in-progress` |
| G-13 | Reclaim controller does not survive a restart | `pkg/lease` journal now restores state; [runbook](../operations/runbook.md) | P1 | self | Reuse the restored journal, reconcile directory occupancy, run reclaim before serving; restart-leak test | No stranded capacity after restart; CI test | `open` |
| G-14 | Preempt has a planner but no eviction API integration or transactional executor | `pkg/preempt`; [design review](../architecture/design-review.md) | P2 | self | Add the Eviction API boundary and failure-injection test | Planner plus eviction test; partial eviction rolls back | `open` |
| G-15 | No current assessment or living gap register | This page and [assessment](../architecture/assessment-2026-12.md) | P0 | self | Publish and refresh after every batch; monthly scorecard refresh | Both pages exist, are linked, and a refresh is scheduled | `done` |
| G-16 | No production telemetry source (DCGM/Prometheus) or real multi-node delivery | `pkg/telemetry`; collector fixture e2e | P1 | blocked (owner) | Prepare an adapter design and multi-node plan | Owner-approved real telemetry run; evidence page | `blocked (owner)` |
| G-17 | `Scorer.Score` can return a positive score for a card with insufficient declared/measured memory, contradicting its contract | `pkg/scoring/scoring.go:32-41`; assessment F-01 | P0 | self | Fixed: memory checks and `TestScoreRejectsInsufficientMemory` | Insufficient-memory card scores 0; exact-fit boundary scores above 0 | `done` |
| G-18 | Gang `Reserve` runs gate/stale/margin/feasibility only when `gate != nil`; the unsafe path can reserve a stale card | `pkg/gang/gang.go:172-203`; assessment F-02 | P0 | self | Fixed: feasibility runs unconditionally; `TestReserveRejectsStaleWithoutGate` | `Reserve` rejects a stale card; `ReserveWithGate` behavior unchanged | `done` |
| G-19 | DRA allocator generation is fixed at 1 while the publisher keeps/bumps another generation; partial prepare has no rollback | `plugins/dra-driver/internal/driver/publisher.go`; `server.go`; assessment F-03 | P0 | self | Done: allocator owns generation; publisher adopts or bumps through `ReplacePool`; prepare rolls back allocations, CDI, and state; unprepare removes CDI before releasing | `TestPublisherBumpsGenerationOnDeviceChange` checks the allocator and slice agree; `TestPrepareRollsBack*` leave no claim or spec; `TestUnprepareKeepsClaimWhenCDIRemovalFails` proves ordering | `done` |
| G-20 | Standard extender swallows inventory errors; source audit flags a catalog-cache race and DRA pods admitted as non-GPU | `pkg/extender/standard.go:382,650-703`; assessment F-06 | P1 | self | Log/emit a reason on inventory failure; test concurrent catalog reloads; handle `ResourceClaims` explicitly | Corrupt inventory fails closed or is counted; race test; DRA pod test | `open` |
| G-21 | Helm hardcodes margin/max-age, has no writable telemetry dir for admin ingestion, and collector defaults are demo-grade | `deploy/helm/.../templates/deployment.yaml:58-61,133-155`; collector template; assessment F-05/F-10 | P1 | self | Remove or expose the hardcoded flags; add a telemetry-dir volume; separate collector image/security defaults; render tests | `helm template` fixtures show config values are honored; admin ingest works; chart tests | `open` |
| G-22 | `test/e2e/kind/run.sh` uses the default kubeconfig; a local run can act on the operator's context | `test/e2e/kind/run.sh:57-78`; assessment F-04 | P0 | self | Fixed: isolated `KUBECONFIG`; existing-cluster export; temp cleanup | Local run passed with a unique cluster; no default-context access | `done` |
| G-23 | Declared telemetry loses `sensitive_used_mib`; CLI `-push-url` does not append the required node query | `pkg/telemetry/declared.go:22-25`; `internal/cli/telemetry.go:100-112`; `pkg/extender/admin.go:143-147`; assessment F-07 | P1 | self | Add the field and validation; append/validate the node query or document the requirement; malformed/overflow tests | Sensitive value round-trips; direct CLI push succeeds without a hand-added node | `open` |
| G-24 | Observability rules/dashboards query metrics only the reference exporter publishes; job label drifts from the chart | `deploy/prometheus/rules.yaml`; `deploy/dashboards/operations.json`; Helm templates; assessment F-09 | P1 | self | Publish the gauges from the extender or deploy the exporter; add a metric-parity test; fix labels | Every rule/dashboard metric exists in a shipped registry; parity test | `open` |

## Batch log

| Batch | Date | PRs | Closed gaps | Notes |
|---|---|---|---|---|
| 2026-12 assessment | 2026-12-14 | assessment + register | G-15 | First current assessment; P0 correctness findings added after the source audit |
| 2026-12 P0 batch | 2026-12-14 | #65, #66, #67 | G-17, G-18, G-22 | Scoring/gang fixes, isolated e2e kubeconfig, tagged adapter compile/test. G-01 remains in-progress for hooks. |
| 2026-12 docs maintenance | 2026-12-14 | this PR | G-12 (in progress) | Assessment/register status sync and docs-freshness sweep |
| 2026-12 P0 batch 2 | 2026-12-15 | local commits, push pending | G-02, G-19 | Single-writer lease journal with restart/double-admit tests and RFC; DRA allocator generation ownership, prepare rollback, unprepare ordering; G-03 pre-registered before data |

## How a gap closes

1. The next action produces a test, evidence page, or owner-approved run.
2. The acceptance column is satisfied and linked from this row.
3. The status becomes `done`; the batch log records the change.
4. A closed gap that later goes stale reopens with a note; it is not deleted.
