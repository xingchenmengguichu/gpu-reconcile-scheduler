# FAQ

## Is this a production scheduler?

No. It is a research prototype. The reference core is in-memory and single-process by default; an opt-in lease journal with a same-host advisory writer lock and revision guard exists, and the opt-in etcd backend/`serve-etcd`/adapter direct mode have local tests for election and fencing. Owner-cluster two-replica validation is blocked by the owner environment, so there is no validated high availability, production deployment, or upgrade story. See [persistence and HA](architecture/persistence-ha.md) and [evidence/boundaries.md](../evidence/boundaries.md).

## Does it replace kube-scheduler?

No. The supported integration path is the HTTP decision service. It serves a card-based protocol for a controller that already knows the cards, and the standard kube-scheduler extender protocol under `/extender` (`urlPrefix: .../extender`). The tagged kube-scheduler framework adapter implements PreFilter validation/caching, Filter, Score, Reserve, PreBind, Unreserve, and a Bind callback over an injected `CardSource`, but it has no real kube-scheduler cluster run or device enforcement. The extender chooses nodes, not devices; the core owns leases.

## What is reconciliation?

A comparison between the declared view of a GPU and the measured view before a pod is bound. The declared view comes from the directory and the request. The measured view comes from the device. When the measured card cannot satisfy the request plus margin, the gate rejects the placement.

## Why not trust the device plugin or the declared allocation?

The declared allocation is a ledger, not a measurement. It can miss an undeclared holder, lag a release, or include a driver reservation. A declared fit can still fail at container start. The gate checks the measured value, not the request alone.

## What is the gap?

The declared free memory minus the measured free memory. On the real single-card anchor, the gap is `1088 + H` MiB when an undeclared process holds `H` MiB. See [real-gap-anchor.md](../evidence/real-gap-anchor.md).

## What happens when telemetry is stale?

The gate rejects the card. It checks the explicit stale flag and the sample age when a max age is configured; a card without a sample timestamp is rejected when the age check is on. It does not fall back to the declared value. A rejection is visible; a guessed admission becomes a startup failure or a noisy neighbor.

## How does a lease end?

A lease starts active and ends in one of three terminal states: released after a successful run, expired after idle reclaim, or failed after an eviction or bind failure. `Reserve` creates a pending lease and `Activate` promotes it. See [interfaces/README.md](interfaces/README.md).

## Does it support gang scheduling?

`pkg/gang` plans and reserves a group all-or-none, with rollback on failure. It is a planning library, not a scheduler: nothing wires it into kube-scheduler yet. A partial gang remains a defect. See [skills/gang-atomicity/SKILL.md](../skills/gang-atomicity/SKILL.md).

## Does it beat Volcano, Kueue, KAI, or HAMi?

This repository makes no same-workload throughput claim against any of them. [upstream.md](comparisons/upstream.md) lists mechanism differences and states what this project does not claim. A feature list is not a benchmark.

## Can it prevent real OOM?

It rejects binds whose measured free memory cannot cover the request plus margin. That is a narrower claim than preventing OOM. Real OOM cannot be measured on the single-card platform used for the anchor. See [boundaries.md](../evidence/boundaries.md).

## Was this validated on a real cluster?

No real GPU cluster. The real evidence is a single-card anchor. The rest of the evidence comes from deterministic reference scenarios and kind fixtures; the DRA driver has single/two-node kind conformance with synthetic devices. There is no real multi-node GPU or production deployment claim.

## Why does the demo print numbers from a simulator?

The simulator reproduces a mechanism on controlled inputs. It is deterministic and needs no GPU. It is the main evidence source in this repository; the single-card anchors and kind e2e add hardware and protocol evidence. Each evidence page states its boundary.

## How do I reproduce a number?

Run `make demo` or the scenario named on the evidence page:

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile
```

Every evidence page has a Reproduce section with the exact command.

## What is the license?

Apache-2.0. See [LICENSE](../LICENSE), [NOTICE](../NOTICE), and [TRADEMARK.md](../TRADEMARK.md).

## How do I contribute?

Read [CONTRIBUTING.md](../CONTRIBUTING.md) and the [review guide](contributing/review.md). Small pull requests, tests with behavior changes, conventional commits, DCO sign-off, and no secrets.

## Where do I report a security issue?

Use the private reporting form described in [SECURITY.md](../SECURITY.md). Do not open a public issue.
