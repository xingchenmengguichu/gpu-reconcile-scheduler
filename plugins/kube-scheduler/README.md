# kube-scheduler plugin

Status: **alpha scaffold**. The module is isolated from the core so the core
stays dependency-free. The real plugin needs `k8s.io/kube-scheduler` and
`k8s.io/api`; this environment has no network access, so the module is not
built by default.

## What it implements

- `Filter`: reject cards whose measured free memory cannot satisfy the pod
  after the reconciliation margin.
- `Score`: rank feasible cards by interference, accounting, and fragmentation.
- `ScoreExtensions.NormalizeScore`: normalize to the framework's 0..100 range.

It does **not** implement `Reserve`, `PreBind`, `PostBind`, or `Bind`. A no-bind
guard should fail the build if those methods appear.

## Enable

```bash
cd plugins/kube-scheduler
go mod tidy          # requires network access
go build -tags k8s ./...
```

## Wire format

The plugin converts `v1.Pod` and node metadata into the same `api/v1alpha1`
types used by the HTTP extender. The conversion lives in `convert.go`; it is
the only place that imports Kubernetes API types.
