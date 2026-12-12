# kube-scheduler plugin

Status: **core lifecycle stable, framework shim alpha**. The scheduler-agnostic
core is in `pkg/plugin` and has tests. The kube-scheduler shim needs
`k8s.io/kube-scheduler` and `k8s.io/api`; this environment has no network
access, so the module is not built by default.

## What the core implements

| Hook | Core method | State |
|---|---|---|
| Filter | `plugin.Filter` | Gate and feasibility; returns the passing cards and the first rejection reason |
| Score | `plugin.Score` | 0..100, deterministic tie-break by card ID |
| Reserve | `plugin.Reserve` | Holds capacity and opens a **pending** lease |
| PreBind | `plugin.PreBind` | Activates the pending lease |
| Unreserve | `plugin.Unreserve` | Releases the pending lease and returns capacity |
| Bind | `plugin.Bind` | Calls an injected `BindFunc`; without one it returns `ErrBindOwnedByScheduler` |

The core never talks to the Kubernetes API. The adapter injects the bind call.
The framework shim in `plugin.go` is still a stub: it does not convert framework
types or call the core methods yet. The conversion file and the registration
are listed under Wire format as not implemented.

## Enable

```bash
cd plugins/kube-scheduler
go mod tidy          # requires network access
go build -tags k8s ./...
go test -tags k8s ./...
```

## Lifecycle

```text
Filter -> Score -> Reserve (pending)
                      |
                 PreBind (active) -> Bind (adapter)
                      |
                 Unreserve (failed, capacity returned)
```

A pending lease that never reaches PreBind expires through
`Executor.Reclaim`, so a lost reservation cannot hold capacity forever.

## Wire format

The intended adapter converts `v1.Pod` and node metadata into the same
`api/protocol` types used by the HTTP decision service. That conversion file
(`convert.go`) and the framework registration are **not implemented**. The
current `plugin.go` only records the intended hooks behind the `k8s` build tag;
the supported adapter is the HTTP decision service in `pkg/extender`.
