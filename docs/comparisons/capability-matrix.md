# Capability matrix

This page places the capabilities in this repository next to Volcano, Kueue,
KAI, and HAMi. The **This repository** row is checked against the code. The
upstream rows are a snapshot of public documentation reviewed on 2026-12-12;
they are not a source-code audit. An absent upstream cell means the reviewed
public documentation does not describe the capability. It is not proof that the
project lacks it. For the current release and commit snapshot, including
Gateway API Inference Extension, llm-d, and Dynamo, see the build-vs-adopt
table in [upstream.md](upstream.md#build-vs-adopt-snapshot-2027-01-02)
(verified 2027-01-02).

This repository is a scheduling stage, not a scheduler replacement. It does not
own general pod lifecycle, queue admission, or kube-scheduler registration; an
optional single-host reservation controller manages only its own managed
reservation Pods/claims and has synthetic/loopback/kind evidence, not HA or
real-cluster validation. The supported adapters are the HTTP decision service
in `pkg/extender`, including the standard kube-scheduler extender protocol under
`/extender`, and the card-based API. The kube-scheduler framework adapter
compiles behind a build tag and implements conversion and
Filter/Score/Reserve/PreBind/Unreserve/Bind hooks over an injected `CardSource`;
tagged CI tests exercise them, with no real cluster run or device enforcement.

| Project | Pre-bind reconciliation | Gang | Queue and quota | Preemption transaction | Fractional GPU | Device plugin, DRA, MIG | Real kube-scheduler plugin | HA and leader election | CRDs and admission | CLI and UI | Same-workload benchmark |
|---|---|---|---|---|---|---|---|---|---|---|---|
| This repository | filter-time gate: `pkg/reconcile/reconcile.go`, `pkg/extender/server.go`; `pkg/plugin`/`pkg/execute` implement reserve and pending leases; no real-cluster reservation | partial: `pkg/gang/gang.go` plans and reserves a group; no scheduler wiring | absent: `pkg/ledger/ledger.go` is a fairness allocator, not queue admission | partial: `pkg/preempt/preempt.go` plans victims; `transaction.go` executes with injected eviction/bind hooks and rollback; a local HTTP `policy/v1` Eviction client adapter with `httptest` tests exists and a synthetic single-node kind Eviction smoke passed (run 50430233947), but there is no real-cluster Eviction conformance and rescheduling remains the caller's responsibility | partial: `pkg/model/types.go` carries slices; `pkg/gang/gang.go` plans against them; no real GPU enforcement | partial: `plugins/dra-driver` publishes `ResourceSlice`, registers with kubelet, writes CDI specs, adopts/activates preallocated leases, and passes single/two-node kind conformance with synthetic devices; `plugins/partition` is a planner only; `pkg/deviceprovider` is an offline provider-neutral parser/contract (no NVML, MIG creation, or NVIDIA DRA integration) | partial: `pkg/plugin/plugin.go` holds the core lifecycle; `plugins/kube-scheduler` implements PreFilter validation/caching and Filter/Score/Reserve/PreBind/Unreserve/Bind hooks over an injected CardSource with tagged CI tests, plus exact-selector claim/Pod preallocation and the optional single-writer reservation-controller Helm component; no real kube-scheduler cluster run or device enforcement | partial: `pkg/lease/journal.go` and the `recover` CLI restore leases for one writer and reject re-admission; the opt-in etcd v3 backend/`serve-etcd`/direct adapter mode have local real-etcd/fake-backend fencing tests, but no owner-cluster two-replica validation or HA claim | absent: no CRDs or admission webhooks | partial: `cmd/gpu-reconcile-scheduler`, MCP, and the operator console; not a management UI | absent: no same-workload run; the comparison protocol keeps the result table empty |
| Volcano | absent from reviewed docs | implemented, documented | implemented, documented | partial: documented, transaction boundary not described | partial: vGPU memory ratio documented | partial: device sharing documented; DRA and MIG not part of reviewed docs | absent: own scheduler | implemented, documented | implemented, documented | implemented: CLI and dashboard documented | absent: no run in this repository |
| Kueue | absent from reviewed docs | partial: workload-level admission, not device placement | implemented, documented | partial: quota preemption documented, not a device transaction | absent | absent | partial: integrates with kube-scheduler, not a plugin | implemented, documented | implemented, documented | partial: CLI integration documented | absent: no run in this repository |
| KAI | absent from reviewed docs | implemented, documented | implemented, documented | partial: documented, transaction boundary not described | implemented, documented | partial: GPU sharing documented; DRA and MIG not confirmed | absent: own scheduler | partial: deployment HA not described in reviewed docs | implemented, documented | implemented: CLI documented | absent: no run in this repository |
| HAMi | absent from reviewed docs | absent from reviewed docs | absent from reviewed docs | absent from reviewed docs | implemented, documented | partial: device plugin documented; DRA and MIG not confirmed | absent: scheduler extender, not a plugin | partial: scheduler HA not described in reviewed docs | absent from reviewed docs | partial: Helm and configuration tooling documented | absent: no run in this repository |

## Reading the matrix

- **implemented** means the code in this repository performs the capability, or
  the reviewed upstream documentation describes it as available.
- **partial** means the capability exists in a limited form. For this repository
  it usually means a planner or decision helper without the controller, device,
  or scheduler integration that would make it operational.
- **absent** means the code does not implement the capability, or the reviewed
  public documentation does not describe it. For upstream projects, absence is a
  documentation boundary, not a claim about the source.

The same-workload column is about evidence in this repository, not about the
upstream projects' own benchmarks. A feature list is not a benchmark. The
mechanism comparison is in [upstream.md](upstream.md); a performance claim
requires the fixed workload and result table in
[the comparison protocol](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/main/experiments/upstream-comparison/README.md).

## Operator, audit, and notification boundary (2027-01-02)

This matrix covers scheduling capabilities, not operator security. A separate
2027-01-02 review checked Kubernetes RBAC good practices and audit
documentation, Alertmanager webhook/group/inhibition/silence configuration,
the Feishu custom-bot and message-card guide, and Kubernetes DRA status (DRA
stable since v1.35; alpha DRA preemption in v1.38; CEL device filtering). This
repository provides only a local file-backed `viewer`/`operator`/`admin`
visibility boundary, bounded local operation/access JSONL audit, deterministic
cooldown/silence state, a credential-free Feishu card template, deterministic
QR output, and owner-gated live delivery. It does not implement Kubernetes
RBAC, API-server audit backends, Alertmanager routing/inhibition, Feishu HMAC
signing, or OIDC; adopted boundaries and sources are in
[upstream.md](upstream.md#operator-rbac-and-alerting-design-notes-2027-01-02).

## Sources

- Volcano: <https://volcano.sh/> and <https://github.com/volcano-sh/volcano>
- Kueue: <https://kueue.sigs.k8s.io/> and <https://github.com/kubernetes-sigs/kueue>
- KAI: <https://github.com/NVIDIA/KAI-Scheduler>
- HAMi: <https://github.com/Project-HAMi/HAMi>
- Kubernetes DRA: <https://kubernetes.io/docs/concepts/scheduling-eviction/dynamic-resource-allocation/>
- Kubernetes RBAC good practices: <https://kubernetes.io/docs/concepts/security/rbac-good-practices/>
- Kubernetes audit: <https://kubernetes.io/docs/tasks/debug/debug-cluster/audit/>
- Alertmanager configuration: <https://prometheus.io/docs/alerting/latest/configuration/>
- Feishu custom bot: <https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot>

Review these sources before editing an upstream cell. If a project changes its
public description, update the cell and the review date in the same change.
