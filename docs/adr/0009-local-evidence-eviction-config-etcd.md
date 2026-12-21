# 0009: Local score-uplift evidence, Eviction smoke, durable runtime config, and etcd fault boundaries

- Status: Accepted
- Date: 2026-12-18

## Context

After ADR 0008, the remaining local self-gated gaps were G-98 through G-101
and G-105, plus the local portion of G-26. The assessment remained research
prototype B / production D+: owner-gated real cluster, GPU/MIG, registry,
upstream comparison, and HA validation are still blocked. The following work
is local only and must not be read as closing those owner-gated rows.

## Decision

### 1. Archive the local k3s real-GPU smoke as bounded evidence

The executed single-node WSL2 k3s `v1.35.0+k3s1` smoke is recorded in
`evidence/k3s-gpu-smoke.md` with its harness under `experiments/k3s-gpu-smoke/`
and sanitized `artifactmeta/v1` sample data. It records one RTX 4060 Laptop
GPU (8188 MiB, driver 566.24), NVIDIA device-plugin `v0.17.4` time-slicing
with four replicas (`nvidia.com/gpu: 4`), four concurrent GPU pods seeing the
same physical GPU, a real `nvidia-smi` CSV pushed through the collector to a
`timeslice` card (slice_count 4, free 5401 MiB), extender metrics with one
admit and seven `measured_shortfall` rejects, `gpu-fit` scheduled and
`gpu-too-big` left Pending, and the standalone admission `lease-1` active then
released. The kube-scheduler image was the Aliyun mirror `v1.35.8` digest
`sha256:773b2b5775a7f13c6dd9b681ba798d8918e2bd6489b0d69f4c0a74f04bf451dc`,
an explicit environment deviation from the repository's registry.k8s.io pin.

Time-slicing is soft sharing without isolation or memory enforcement; no
MIG, vGPU, real OOM, multi-node, HA, real-cluster, or device-enforcement claim
follows. G-30, G-05, and G-16 remain owner-gated.

### 2. Local Eviction conformance entry and admission hardening

`experiments/eviction-smoke/` and `test/e2e/kind/eviction.sh` add a local
kind-capable probe over `pkg/preempt`'s existing `policy/v1` Eviction client
and `NewEvictionHook` bridge: a PDB-protected pod must be throttled and stay
running while allowed pods are evicted. The script skips cleanly without
Docker/kind and remains outside `ci gate`; no actual kind run is claimed where
Docker was unavailable. The adapter stays a framework/library component, with
no standalone scheduler binary and no PreFilter pruning change.

Optional `-admin-client-ca` (admin listener) and `-client-ca` (admission
`serve`) require and verify client certificates when configured with TLS.
Optional `nodes` on `ingest` identities in the admin auth config restricts
telemetry ingestion to declared nodes; legacy shared tokens and identities
without a list remain compatible. These are opt-in hardening controls, not
mTLS by default, token rotation, full RBAC, or a security certification.

### 3. Single-writer durable runtime configuration

`pkg/runtimeconfig` gains an optional file-backed persistence mode
(`-runtime-config-file`, Helm `admin.runtimeConfigFile` with an optional
single-writer PVC): strict persistence schema, preserved revisions and audit
entries, startup loading, atomic replacement with fsync, fail-closed corrupt
or unknown files, and failure paths that leave in-memory state unchanged.
The in-process path lock serializes readers/writers only within one process
and does not provide cross-process locking or multi-replica consistency. The
default remains process-local. `/admin/overview` reports whether the config
is file-backed.

### 4. Local etcd fault-injection evidence and RFC boundary

New local real-etcd tests exercise an in-process TCP proxy partition, stale
writer fencing across the mutation matrix, concurrent takeover conflict, and
an optional auth/ACL endpoint; `backends/etcd/run-local-etcd-tests.sh`
reproduces the local run and skips cleanly without an etcd binary. RFC 0003
records the proposed shared-audit-sink and etcd snapshot backup/restore
direction without implementing them. No owner-cluster two-replica, real
network-partition, TLS-endpoint, HA, or backup automation claim is made;
G-26 remains in-progress.

### 5. Accept ADR 0005 scope and align release artifacts

ADR 0005 is accepted: opt-in mechanisms stay library/opt-in (G-98), and
`plugins/partition` stays planner-only with its image removed from
`hack/build-images.sh` and release lists while source, tests, and docs remain
(G-99). Release checks assert the partition image is absent. No registry
image, collector release, or G-07 claim is created.

## Consequences

- New evidence links only local, sanitized or fixture results; the assessment
  may raise local dimensions modestly where these tests/pages support it, but
  research prototype B / production D+ remains until owner-gated evidence
  exists.
- G-100, G-101, G-105, and G-26 retain their remaining boundaries; G-30,
  G-05, G-16, G-04, G-06, G-07, and owner-cluster G-26 remain gated.
- No new dependency, registry push, real-cluster write, or security
  certification is introduced.
