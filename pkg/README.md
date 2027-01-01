# Public packages

Each subdirectory is one importable Go package. The full table, stability
notes, and the rules for adding a package are in
[docs/architecture/repository-layout.md](../docs/architecture/repository-layout.md).

| Package | One-line purpose |
|---|---|
| `model` | Domain types and the seven stage interfaces |
| `directory` | Declared and measured card state |
| `reconcile` | Pre-bind reconciliation gate |
| `feasibility` | Hard placement constraints |
| `scoring` | Soft placement score |
| `topology` | Opt-in deterministic hierarchy/link model, constraint filter, and integer ranking; not wired into the default scheduler |
| `nodemap` | Strict JSON node alias resolver (canonical names and aliases; no CardID rewriting) |
| `scheduling` | Opt-in policy composing base scoring with fragmentation/topology headroom weights; zero weights preserve legacy scoring |
| `execute` | Bind, reserve, evict, complete, reclaim |
| `lease` | Occupancy lifecycle and terminal transitions |
| `leaseagent` | Pure pod-observation to lease-action planner (heartbeat/complete/abort with grace and retry) |
| `evaluate` | Audit events and aggregate metrics |
| `replay` | Deterministic trace replay and shared full-scan decision |
| `gang` | All-or-none placement planning |
| `preempt` | Victim planning |
| `dra` | DRA allocation core, pool generations, partition metadata, lease protector, and fake node driver; wrapped by `plugins/dra-driver` |
| `placement` | Deterministic placement composing gate, feasibility, scoring, topology constraints/links, and exact device availability |
| `reservation` | Estimated start/wait, hold-window, backfill planner, and single-host reservation queue |
| `notify` | Bounded notification outbox, reservation templates, alert templates/policy/dispatch, Feishu dry-run/fake sender, confirmation handles, and STARTTLS-capable SMTP sender |
| `qr` | Dependency-free deterministic byte-mode QR encoder with SVG/PNG rendering and matrix digest |
| `flow` | Deterministic local closure scenario over the real packages (synthetic devices, loopback HTTP) |
| `cardownership` | Shared strict card ownership manifest and compiled static `dra`/`lease` policy for DRA, admission, extender, and kube-scheduler adapter |
| `partitionlayout` | Pure planner-only GPU slice layout/repartition model with explicit in-use protection |
| `plugin` | Scheduler-agnostic plugin lifecycle |
| `ledger` | Cumulative and weighted fairness accounting |
| `capacityledger` | Deterministic append-only capacity/quota double-entry ledger and regional reconciliation model |
| `catalog` | Deterministic declared/measured virtual GPU catalog merge with staleness, identity/ownership conflicts, capacity, gap, and lease differences |
| `roleplacement` | Deterministic paired prefill/decode placement with KV topology constraints and evidence-gated group lifecycle |
| `regionalplan` | Deterministic regional plan delivery with local fencing, replay, compensation, and reconciliation convergence |
| `audit` | Read-only capacity invariant checks |
| `telemetry` | Snapshot parsing, bounded HTTP/DCGM fetch, declared-view projection, and publishing |
| `trust` | Opt-in cross-channel telemetry consistency checks |
| `runtimeconfig` | Operator configuration store |
| `filelock` | Same-host advisory exclusive lock used by file-backed configuration |
| `fsutil` | Atomic-store directory fsync helper (no-op on Windows) |
| `deviceprovider` | Provider-neutral GPU inventory contract and offline nvidia-smi parser |
| `strictjson` | Strict duplicate-key/unknown-field JSON decoder shared by configuration parsers |
| `config` | JSON configuration surface |
| `metrics` | Prometheus text registry |
| `exporter` | Reference metrics exporter |
| `extender` | HTTP card API and kube-scheduler extender |
| `admission` | Single-writer journal-backed admission HTTP API, bounded audit log, backup/restore helpers, and HTTP client (`pkg/admission/client`) |
| `scenarios` | Deterministic reference scenarios |

`internal/` is not listed here: the Go toolchain prevents other modules from
importing it. `api/protocol` is the wire contract and is imported as a separate
top-level package.
