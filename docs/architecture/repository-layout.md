# Repository layout

This page explains what each top-level directory is for. It is written for a
new contributor who knows Go but has not seen this repository.

## The short version

| Directory | Role | Importable by another module? |
|---|---|---|
| `cmd/` | Command entry points. Exactly one: `cmd/gpu-reconcile-scheduler` | No; `package main` |
| `pkg/` | The public library surface. Each subdirectory is one Go package | Yes |
| `internal/` | Private implementation used by the CLI and MCP server | No, by the Go toolchain |
| `api/` | Wire types shared by the HTTP API and adapters | Yes |
| `plugins/` | Adapter artifacts: the planner-only partition command, the nested-module kube-scheduler adapter (including lease controllers), and the nested-module DRA driver | Depends on the plugin; see below |
| `backends/` | Nested storage backend modules; `backends/etcd` implements the linearizable lease snapshot backend without adding etcd dependencies to the root module | No; nested module |
| `deploy/` | Helm, Kustomize, container files, dashboards, alert-panel deployment examples, local observability stack | No |
| `test/` | Contract, dashboard, provenance, and end-to-end tests | No |
| `hack/` | Verification and build scripts, including the repository guards | No |
| `docs/` | The documentation site source | No |
| `evidence/` | One page per public claim, with setup, result, boundary, and reproduce | No |
| `experiments/` | Comparison protocols and experiment data | No |
| `requirements/` | Pinned CI Python requirements, including MkDocs and PyYAML | No |
| `skills/` | Agent-facing procedures for working on the repository | No |
| `paper/` | The paper source | No |

## Why `cmd/` has one directory

Go builds a binary from a directory containing `package main`. The directory
name becomes the binary name. `cmd/gpu-reconcile-scheduler/main.go` is a 15-line
adapter around `internal/cli.Run`; every subcommand lives in `internal/cli`.

The repository deliberately keeps exactly one command directory. The earlier
`cmd/sim` and `cmd/exporter` wrappers and the duplicate `plugins/extender`
entry point were removed because they repeated the same process with fewer
flags. `hack/verify-layout.sh` fails if a second `cmd/` directory appears.

Do not move `main.go` to the module root. The root would become `package main`,
which prevents other modules from importing the library packages and breaks
`go install ./cmd/...`.

`plugins/partition/main.go` is the one intentional executable outside `cmd/`.
It is a planner-only command, not a CLI subcommand or release image target: it
is excluded from `hack/build-images.sh` and the release artifact path, while
its source, tests, and planner documentation remain. The layout guard allows it
and the README in that directory explains its scope.

`plugins/kube-scheduler` and `plugins/dra-driver` are nested Go modules with
their own commands (`cmd/dra-driver` for the DRA driver,
`cmd/lease-controller`, `cmd/lease-gate-controller`,
`cmd/reservation-controller`, and the one-shot `cmd/placement-controller` under
`plugins/kube-scheduler`, with shared claim preallocation in
`plugins/kube-scheduler/claim`). They carry Kubernetes dependencies so the root
module stays dependency-free; each `go.mod` replaces the root module with the
parent directory, and each layout guard exemption is explicit. `backends/etcd`
follows the same pattern for the optional etcd transactional lease backend and
its `serve-etcd` command; the root module and the default file-backed `serve`
command do not import it.

## Why `pkg/` exists

`pkg/` is the public library surface: a caller can import
`github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile` and use the
gate without importing the CLI or the HTTP server. `internal/` is for code that
must not be imported: the CLI dispatch, the MCP server, and the generated
version constant.

The name `pkg/` is a Go convention, not an application layer. The value is in
the packages, not the directory name. Renaming it would break every import path,
the documented commands, GoReleaser, the container builds, and downstream
adapters; the layout would be no clearer.

| Package | Responsibility | Stability |
|---|---|---|
| `pkg/model` | Card, pod, lease, placement, decision, event, and interface types | Stable contract |
| `pkg/directory` | Declared and measured card state; atomic bind and release | Stable |
| `pkg/reconcile` | Pre-bind gate: measured free memory, margin, sample age, future samples | Stable |
| `pkg/feasibility` | Hard constraints: free slices, declared memory, freshness | Stable |
| `pkg/scoring` | Soft score: two-way interference, declared-measured gap, best-fit packing | Stable |
| `pkg/topology` | Opt-in deterministic hierarchy/link model, constraint filter, and integer ranking | Prototype (opt-in; not wired) |
| `pkg/nodemap` | Strict JSON node alias/canonical-name resolver; never rewrites Card IDs | Beta |
| `pkg/scheduling` | Opt-in policy composing base score with fragmentation/topology weights; zero weights preserve legacy path | Prototype (opt-in) |
| `pkg/execute` | Bind, reserve, activate, unreserve, evict, complete, reclaim | Stable |
| `pkg/lease` | Lease lifecycle, single-owner terminal transitions, snapshot/restore, effective-card overlay | Stable |
| `pkg/leaseagent` | Pure pod-observation to lease-action planner with missing-pod grace, heartbeat cadence, idempotent request IDs, and retry backoff | Beta |
| `pkg/evaluate` | Bounded audit events and aggregate metrics | Beta |
| `pkg/replay` | Deterministic trace replay, shared full-scan decision, and config validation | Beta |
| `pkg/gang` | All-or-none placement planning | Beta |
| `pkg/preempt` | Victim selection and post-preemption gate check | Beta |
| `pkg/dra` | DRA allocation core: pools, devices, claims, generations, partition metadata, lease protector, fake node lifecycle | Prototype |
| `pkg/placement` | Deterministic gate/feasibility/score/topology/exact-device placement planner | Beta |
| `pkg/reservation` | Reservation ETA/hold/backfill planner and single-host queue | Beta |
| `pkg/notify` | Notification outbox, reservation templates, alert templates/policy/dispatch, Feishu dry-run/fake sender, confirmation handles, and SMTP sender | Beta |
| `pkg/qr` | Dependency-free deterministic byte-mode QR encoder with SVG/PNG rendering and matrix digest | Beta |
| `plugins/kube-scheduler/claim` | Exact-selector ResourceClaim/Pod builder and lease-first preallocator | Beta (nested module) |
| `pkg/flow` | Local deterministic closure scenario using the real packages | Reference only |
| `pkg/cardownership` | Shared strict card ownership manifest and compiled static `dra`/`lease` enforcement policy; static agreement, not a shared occupancy authority | Beta |
| `pkg/partitionlayout` | Planner-only slice layout and minimal-destruction repartition model with explicit in-use protection | Prototype (planner-only) |
| `pkg/plugin` | Scheduler-agnostic Filter/Score/Reserve/PreBind/Unreserve/Bind lifecycle | Beta |
| `pkg/ledger` | Cumulative fairness allocator and weighted service ledger | Beta |
| `pkg/capacityledger` | Deterministic append-only capacity/quota double-entry ledger and regional reconciliation model | Active core library |
| `pkg/roleplacement` | Deterministic paired prefill/decode placement with KV topology constraints and evidence-gated group lifecycle model | Active core library |
| `pkg/regionalplan` | Deterministic regional plan delivery, local fencing, partition/lost-result replay, and reconciliation convergence model | Active core library |
| `pkg/catalog` | Deterministic declared/measured virtual GPU catalog merge with staleness, conflict, capacity, gap, and lease differences | Active core library |
| `pkg/audit` | Read-only capacity invariant checker over directory and leases | Beta |
| `pkg/telemetry` | Telemetry snapshot parsing, bounded HTTP/DCGM fetch, declared-view projection, and publishing | Beta |
| `pkg/trust` | Opt-in cross-channel telemetry consistency checks | Beta |
| `pkg/runtimeconfig` | Revisioned operator configuration with an audit trail | Beta |
| `pkg/filelock` | Same-host advisory exclusive lock for cooperating local writers | Beta |
| `pkg/fsutil` | Directory fsync helper for atomic JSON stores | Beta |
| `pkg/deviceprovider` | Provider-neutral GPU inventory contract and offline nvidia-smi parser (preparation, not real driver) | Alpha |
| `pkg/strictjson` | Strict duplicate-key/unknown-field JSON decoder shared by configuration parsers | Beta |
| `pkg/config` | JSON configuration surface and validation | Beta |
| `pkg/metrics` | Dependency-free Prometheus text registry | Beta |
| `pkg/exporter` | Reference core metrics exporter | Beta |
| `pkg/extender` | HTTP card API and standard kube-scheduler extender | Beta |
| `pkg/admission` | Single-writer journal-backed admission HTTP API, audit log, and HTTP client (`pkg/admission/client`) | Beta |
| `pkg/scenarios` | Deterministic reference scenarios | Reference only |

`test/contract/interfaces_test.go` pins the seven stage interfaces. The wire
contract is `api/protocol`; the domain contract is `pkg/model`.

## Where to add code

| Change | Location |
|---|---|
| A new scheduling stage or pure helper | New package under `pkg/`, with a package comment and tests |
| A change to the seven interfaces | `pkg/model/interfaces.go` plus an RFC |
| A new CLI subcommand or flag | `internal/cli/`, then register it in `internal/cli/cli.go` |
| A new wire field | `api/protocol/types.go`; keep the JSON backward-compatible pre-1.0 |
| A new adapter or plugin binary | `plugins/<name>/` with its own README and, if it is a release artifact, an image target in `hack/build-images.sh` |
| An executable CLI | `cmd/` only if it is the main binary; otherwise a `plugins/` artifact |
| A public claim | `evidence/<claim>.md` with Claim, Setup, Result, Boundary, Reproduce |
| A verification rule | `hack/verify-*.sh` and the CI `repository guards` job |
| A deployment change | `deploy/helm`, `deploy/kustomize`, or `deploy/observability` |

## Toolchain and generated files

| Surface | Go version |
|---|---|
| Root module (`go.mod`) | 1.24 minimum |
| Nested modules (`plugins/kube-scheduler`, `plugins/dra-driver`, `backends/etcd`) | 1.26 minimum |
| Required CI and container images | 1.27.5 |

The root module keeps Go 1.24 as its minimum so the core stays dependency-free.
The nested modules declare Go 1.26, so `make verify-plugins` and their CI jobs
need a Go 1.26 or later toolchain. Required CI and the container images use Go
1.27.5. The README badge shows the tested CI toolchain, not the module minimum.

`internal/version/version.go` is generated by `make version` from the `VERSION`
file and is committed; CI regenerates it and fails on a diff. `.site/`, `dist/`,
`bin/`, and `paper/build/` are generated or local and are not source.

## Local-only paths

`.local/`, `thesis/`, and `artifacts/` are ignored and must never be committed.
The sensitive guard scans tracked content; the evidence provenance test rejects
references to those paths from public pages.
