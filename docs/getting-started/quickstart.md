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

`make demo` builds the module and runs every reference scenario. Expected output:

```text
scenario=reconcile-gate stock=4/8 reconcile=8/8 startup_failures=4->0
scenario=interference stock=0/8 aware=8/8
scenario=ledger instantaneous=9.51pp cumulative=1.19pp
scenario=real-gap H=0..6144 gap=1088+H spearman=1.0
```

The values should match. The real-gap scenario also prints one line per hidden hold before its summary line. The demo is deterministic.

## Run one scenario

```bash
go run ./cmd/sim -scenario reconcile
go run ./cmd/sim -scenario interference
go run ./cmd/sim -scenario ledger
go run ./cmd/sim -scenario real-gap
```

| Scenario | What it shows | Evidence |
|---|---|---|
| `reconcile` | Pre-bind gate rejects a declared-fit placement that the measurement cannot satisfy | [evidence/reconcile-gate.md](../../evidence/reconcile-gate.md) |
| `interference` | Sensitive pods avoid a noisy card when the score uses measured load | [evidence/interference-placement.md](../../evidence/interference-placement.md) |
| `ledger` | Cumulative shares reduce deviation against a target | [evidence/governance-ledger.md](../../evidence/governance-ledger.md) |
| `real-gap` | Declared free memory overstates measured free memory by a fixed offset plus the hidden hold | [evidence/real-gap-anchor.md](../../evidence/real-gap-anchor.md) |

## Read the output

- `stock` is the baseline path: first-fit on declared state, or the stock placement rule for the scenario.
- `reconcile` and `aware` are the paths that use the mechanism under test.
- `startup_failures=4->0` means the baseline path had failures and the tested path had none.
- `pp` means percentage points. `H` is the hidden hold in MiB. `spearman` is a rank correlation.
- A value of `8/8` is completions or admissions out of the offered count, not a success rate over time.

## Explore the code

| Path | Contents |
|---|---|
| `cmd/sim/main.go` | Reference scenarios and printed output |
| `pkg/model/types.go` | Card, pod, lease, snapshot, event, and metrics types |
| `pkg/model/interfaces.go` | The seven stage interfaces |
| `pkg/reconcile/reconcile.go` | Pre-bind gate |
| `pkg/lease/lease.go` | Five-state lease store and reclaim |
| `pkg/config/config.go` | Configuration surface and defaults |

## Verify a change

```bash
make verify
```

`make verify` runs formatting, vet, tests, and the repository checks. It needs Bash and the scripts under `hack/`. If your checkout does not include them, run `go test ./...` and `go vet ./...` for a partial check.

## Troubleshooting

| Symptom | Fix |
|---|---|
| `go: command not found` | Install Go 1.24 or later and reopen the shell |
| `make: command not found` | Install make or run the `go run` command directly |
| `bash: command not found` on Windows | Use Git Bash |
| Output differs from this page | Check `make version` and the commit; the demo should match the release |
| A scenario name is rejected | Use `reconcile`, `interference`, `ledger`, `real-gap`, or `all` |

## Next

- Read [architecture/overview.md](../architecture/overview.md) for the stage flow.
- Read [interfaces/README.md](../interfaces/README.md) for the contracts.
- Read [evidence/README.md](../../evidence/README.md) for the claim structure.
