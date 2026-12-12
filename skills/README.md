# Skills

Short procedures for agents and maintainers. Each skill points at the code and the evidence; read those before editing.

| Skill | Use when | Verify |
|---|---|---|
| [reconcile-gate](reconcile-gate/SKILL.md) | Changing the pre-bind gate, margin, or sample age | `go test ./pkg/reconcile`, `go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile` |
| [gang-atomicity](gang-atomicity/SKILL.md) | Changing all-or-nothing gang placement | `go test ./pkg/gang ./pkg/execute ./pkg/lease`, `go run ./cmd/gpu-reconcile-scheduler sim -scenario gang` |
| [lease-lifecycle](lease-lifecycle/SKILL.md) | Changing lease states, reclaim, or eviction | `go test ./pkg/lease ./pkg/execute`, `go run ./cmd/gpu-reconcile-scheduler sim -scenario reclaim` |
| [evidence-discipline](evidence-discipline/SKILL.md) | Adding a number, a result, or a boundary | `make docs-check`, `make verify` |
| [upstream-alignment](upstream-alignment/SKILL.md) | Comparing with Volcano, Kueue, KAI, or HAMi | link check, `make verify` |
| [plugin-integration](plugin-integration/SKILL.md) | Wiring Filter, Score, or Preempt | `go test ./...`, extender smoke |
| [cli-mcp](cli-mcp/SKILL.md) | Adding a CLI command or an MCP tool | `go test ./internal/cli ./internal/mcp` |
| [observability](observability/SKILL.md) | Adding a metric, alert, dashboard, or telemetry source | `go test ./test/dashboards`, `bash hack/verify-observability.sh` |
| [supply-chain](supply-chain/SKILL.md) | Adding a dependency, action, image, or artifact | `go mod verify`, SBOM and signature check |
| [release-engineering](release-engineering/SKILL.md) | Tagging, version bumps, or rollback | `make verify`, release asset check |

Each `SKILL.md` has agent-skill frontmatter and a human-readable procedure. A skill is a checklist, not a substitute for [the review guide](../docs/contributing/review.md) or the evidence page that owns the claim.
