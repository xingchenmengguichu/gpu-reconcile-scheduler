# Quickstart

Run the reference demo in a few minutes. It needs Go and `make`; it does not need a GPU or a cluster.

## Prerequisites

| Tool | Version | Check |
|---|---|---|
| Go | 1.24 or later | `go version` |
| Make | Any POSIX make | `make --version` |
| Bash | For the verification scripts | `bash --version` |

On Windows, use Git Bash for `make` and the scripts.

## Run the demo

```bash
git clone https://github.com/xingchenmengguichu/gpu-reconcile-scheduler.git
cd gpu-reconcile-scheduler
make demo
```

`make demo` builds the module, runs every reference scenario, and checks the printed lines against `hack/expected-demo.txt`. Expected output:

```text
scenario=reconcile-gate stock_started=8/8 stock_startup_failures=4 gate_started=8/8 gate_startup_failures=0
scenario=interference stock_sensitive=0/8 aware_sensitive=8/8
scenario=reclaim active_before=1 reclaimed=1 free_mib=6144->8192
scenario=ledger instantaneous=8.33pp cumulative=1.67pp
scenario=real-gap H=0..6144 gap=1088+H spearman=1.0
scenario=dense pods=5000 cards=80 declared_started=5000 declared_startup_failures=8690 gate_started=5000 gate_startup_failures=0 scored_started=5000 scored_startup_failures=0
```

The real-gap scenario also prints one line per hidden hold before its summary line. The demo is deterministic.

## Run one scenario

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile
go run ./cmd/gpu-reconcile-scheduler sim -scenario interference
go run ./cmd/gpu-reconcile-scheduler sim -scenario reclaim
go run ./cmd/gpu-reconcile-scheduler sim -scenario ledger
go run ./cmd/gpu-reconcile-scheduler sim -scenario real-gap
go run ./cmd/gpu-reconcile-scheduler sim -scenario dense
go run ./cmd/gpu-reconcile-scheduler sim -scenario trace
```

| Scenario | What it shows | Evidence |
|---|---|---|
| `reconcile` | Active pre-bind gate rejects a declared-fit placement that the measurement cannot satisfy | [evidence/reconcile-gate.md](../../evidence/reconcile-gate.md) |
| `interference` | Frozen historical neighbor-choice demo: sensitive pods avoid a noisy card when the score uses measured load | [evidence/interference-placement.md](../../evidence/interference-placement.md) |
| `reclaim` | Frozen legacy timer demo: an idle lease expires and returns capacity; active leases require evidence and are not timer-reclaimed | [evidence/idle-reclaim.md](../../evidence/idle-reclaim.md) |
| `ledger` | Frozen historical count-only demo: a cumulative ledger reduces deviation against a target | [evidence/governance-ledger.md](../../evidence/governance-ledger.md) |
| `real-gap` | Active arithmetic anchor: declared free memory overstates measured free memory by a fixed offset plus the hidden hold | [evidence/real-gap-anchor.md](../../evidence/real-gap-anchor.md) |
| `dense` | Frozen historical dense light-edge admission over 5,000 pods and 80 small cards compares declared-only, gate, and score | [evidence/dense-packing.md](../../evidence/dense-packing.md) |
| `trace` | A 1,000-pod deterministic trace compares declared-only, gate, and gate-plus-score; its final stale window is empty (n/a) and cumulative occupancy deviation is 3.20 pp | [evidence/trace-replay.md](../../evidence/trace-replay.md) |

## Read the output

- `stock_*` is the baseline path: it binds on the declared view, then performs a measured startup check.
- `gate_*`, `aware_*`, and `cumulative` are the paths that use the mechanism under test.
- `stock_started=8/8` and `gate_started=8/8` are successful starts after the holder release and the shared retry pass. `stock_startup_failures=4` counts declared-fit pods that failed the measured startup check; the gate has zero.
- Both paths use the same release point and retry budget, so the comparison isolates when the measured check happens.
- `active_before` is the number of active leases before reclaim; `free_mib` is measured free memory before and after.
- `pp` means percentage points. `H` is the hidden hold in MiB. `spearman` is a rank correlation.
- A value of `8/8` is completions or admissions out of the offered count, not a success rate over time.

## Run the extender

```bash
go run ./cmd/gpu-reconcile-scheduler extender -addr=:8080
curl -s http://127.0.0.1:8080/metrics | head
```

The extender exposes Prometheus text metrics at `/metrics`. The dashboards in `deploy/dashboards/` use them; see [docs/operations/metrics.md](../operations/metrics.md).

## Run the core exporter

```bash
go run ./cmd/gpu-reconcile-scheduler exporter -addr=:9090 -interval 5s
curl -s http://127.0.0.1:9090/metrics | grep governance
```

The exporter runs the bind, complete, reclaim, and ledger scenario and publishes the core metrics used by the Governance dashboard. It is a reference adapter, not a production controller. With `-source=file -snapshot=/path/telemetry.json -max-age=15s` it publishes the file telemetry gauges instead.

## Run the MCP server

```bash
go run ./cmd/gpu-reconcile-scheduler mcp
```

The server speaks newline-delimited JSON-RPC over stdio and exposes read-only
tools for the scenarios, the gate explanation, card scoring, and the default
configuration. See [docs/integrations/mcp.md](../integrations/mcp.md).

## Run the operator console (legacy, frozen)

> The operator console is frozen legacy `extender`-mode tooling, not part of the active loop. Helm `activeLoop` rejects `admin.enabled`; active-loop deployments use Prometheus/Grafana, `/readyz`, `/metrics`, and CLI read-only diagnostics instead.

The admin listener is disabled by default. The panel shows actual card state only when the extender also receives `-telemetry-snapshot` or `-telemetry-dir`; without a telemetry source it has no live status. The active-loop deployment is not this panel.

```bash
export EXTENDER_ADMIN_TOKEN="$(openssl rand -hex 16)"
go run ./cmd/gpu-reconcile-scheduler extender \
  -addr=:8080 -admin-addr=127.0.0.1:8081 -admin-token="$EXTENDER_ADMIN_TOKEN" \
  -telemetry-snapshot /path/telemetry.json
```

Open <http://127.0.0.1:8081/ui>. See [docs/operations/control-panel.md](../operations/control-panel.md).

## Run the observability stack

```bash
docker compose -f deploy/observability/docker-compose.yaml up -d
```

Prometheus is at `:9091`, Alertmanager at `:9093`, and Grafana at `:3000`. The
stack provisions the four dashboards and an alert sink. See
[docs/operations/observability.md](../operations/observability.md).

## Explore the code

| Path | Contents |
|---|---|
| `pkg/scenarios/scenarios.go` | Reference scenarios and printed output |
| `internal/cli/exporter.go` | Reference core metrics exporter |
| `pkg/model/types.go` | Card, pod, lease, snapshot, event, and metrics types |
| `pkg/model/interfaces.go` | The seven stage interfaces |
| `pkg/reconcile/reconcile.go` | Pre-bind gate |
| `pkg/lease/lease.go` | Five-state lease store |
| `pkg/execute/execute.go` | Bind, complete, evict, and reclaim with capacity return |
| `pkg/ledger/ledger.go` | Cumulative fairness allocator |
| `pkg/plugin/plugin.go` | Filter, Score, Reserve, PreBind, Unreserve, Bind lifecycle |
| `pkg/metrics/metrics.go` | Prometheus text registry |
| `pkg/config/config.go` | Configuration surface and defaults |

## Verify a change

```bash
make verify
```

`make verify` checks formatting, runs vet and tests, regenerates the version file, and runs the naming, sensitive, link, docs, observability, ruleset, and demo checks. It needs Bash and the scripts under `hack/`.

## Troubleshooting

| Symptom | Fix |
|---|---|
| `go: command not found` | Install Go 1.24 or later and reopen the shell |
| `make: command not found` | Install make or run the `go run` command directly |
| `bash: command not found` on Windows | Use Git Bash |
| Output differs from this page | Run `make docs-check`; it names the line that drifted |
| A scenario name is rejected | Use `reconcile`, `interference`, `reclaim`, `ledger`, `real-gap`, `dense`, `preempt`, `gang`, `trace`, or `all`. `all` runs the six reference scenarios (including `dense`), not the three capability demos. |

## Next

- Read [architecture/overview.md](../architecture/overview.md) for the stage flow.
- Read [interfaces/README.md](../interfaces/README.md) for the contracts.
- Read [evidence/README.md](../../evidence/README.md) for the claim structure.
