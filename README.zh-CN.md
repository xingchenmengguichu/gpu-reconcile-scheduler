# gpu-reconcile-scheduler

> 先对账，再调度。

[![ci](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml)
[![go](https://img.shields.io/badge/go-1.24%2B-00ADD8)](https://go.dev)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![status](https://img.shields.io/badge/status-research%20prototype-orange)](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/README.zh-CN.md#状态)

[English](README.md)

Kubernetes 按声明请求调度 GPU。卡上可能已有请求看不见的显存和算力占用。声明能过的 Pod，启动时仍可能失败；敏感任务可能落在吵闹邻居旁边；容量可能被一条没有终态的占用记录占着。

这个仓库把一条绑定前契约做成可执行机制：绑定前同时核验声明请求与实测状态（实测门控 + 声明可行性），并给每次占用不可变的 allocation 身份和带终态的租约。仓库还包含一个 opt-in 的累计公平账本，其接入实验是已记录的负面结果；它不在默认调度路径中，也不作为已证实的公平性收益来声明。

![调度闭环](docs/assets/loop.zh-CN.svg)

## 一张卡上的失败

一张 24 GiB 的卡声明 20 GiB 空闲。一个 Kubernetes 之外的进程占了 9 GiB，设备实测只剩 11 GiB。一个 12 GiB 的 Pod 能通过声明检查。没有对账门时，调度器把它绑上去，容器启动即失败。

![一张卡，两套视图](docs/assets/gap.zh-CN.svg)

有对账门时：

```text
实测 11 GiB − 余量 0.5 GiB = 10.5 GiB < 请求 12 GiB  → 拒绝
```

Pod 等待。占用释放后，同一个 Pod 被接纳。闭环的其余部分，是让这个决定一致、可审计、可恢复。

## 闭环做什么

| 机制 | 规则 | 代码 |
|---|---|---|
| 绑定前对账 | 实测空闲减余量低于请求，或样本缺失/超过最大年龄，就拒绝这张卡 | `pkg/reconcile` |
| 每次占用都有租约 | 每次绑定开一条带不可变 allocation/claim/Pod 身份和终态的租约；终态迁移只归还一次容量。opt-in 严格路径要求活跃租约在终态化并归还容量前具备 Pod 消失与设备释放证据（以及 opt-in 两阶段驱逐）；旧完成/驱逐默认行为不变 | `pkg/lease`、`pkg/execute` |
| 累计公平账本（opt-in） | 按累计使用而不是某一瞬间份额分配；仅为库/实验路径，接入实验是负面结果 | `pkg/ledger` |

评分不能覆盖硬约束。陈旧卡只能拒绝、不能猜。

标准 HTTP extender 只执行对账门和评分。租约、回收与账本这三行由参考仿真器和
exporter 运行；extender 本身不创建租约，也不消费账本。

本地 `flow` 命令已能在一条确定性时间线里串起真实包：拓扑约束放置、准入 HTTP
服务、精确设备租约与 DRA 分配、预约估算/hold/提醒、租约生命周期心跳与完成、
本地通知 outbox 和控制台 flow 视图。它使用合成设备、loopback HTTP、假时钟和本地
捕获 sender；可部署运行路径仍缺真实集群/GPU/MIG/HA 与外部邮件验证。
[端到端流程审计](docs/architecture/end-to-end-flow.md) 与
[ADR 0012](docs/adr/0012-end-to-end-closure.md) 记录了链路和剩余边界，原始输出见
[evidence/full-flow-local.md](evidence/full-flow-local.md)。

可选的单写者 `reservation-controller`（嵌套模块
`plugins/kube-scheduler/cmd/reservation-controller`）在此基础上补齐 hold 时创建精确
claim、开始时间创建 Pod 并绑定真实 UID、崩溃后按 allocation ID 接管活跃租约并重放
已提交窗口、观察 Pod 调度/阶段并超时释放缺失或未调度 Pod、通过删除 Pod 并等待
unprepare 取消活跃工作、活跃 Pod 对应终态租约 fail-closed、Pod/claim 清理删除携带
已观测非空 UID 的 `DeleteOptions.Preconditions.UID`（空 UID fail-closed，同名替换对象
不被误删）、reset 故障注入矩阵、隔离设备阻断复用，
并提供单写者 Helm `reservationController` 组件（显式输入 ConfigMap 或 state-volume
输入 opt-in、fsGroup/非 root、可选 TLS、`/readyz`、node-get RBAC、`allowedPodImages`、
NetworkPolicy metrics 端口与条件化预约告警）。`pkg/deviceprovider` 是面向未来
provider 的离线通用清单契约/解析器，并提供严格合成的 provider profile 模型
（模型/MIG 几何、属性域、CDI vendor/class 映射）以及 DRA driver 的合成
whole-GPU/MIG CDI 夹具校验；它不是 NVML、NVIDIA DRA 或真实 CDI runtime。合成/loopback 与
合成单节点 kind 运行（`50479995937`、最终 `50481319134`、`50708508718`）通过了
预约路径；见 [ADR 0017](docs/adr/0017-allocation-identity-runtime-controller-and-occupancy.md)、
[ADR 0018](docs/adr/0018-lifecycle-recovery-deploy-hardening-and-provider-prep.md)、
[ADR 0022](docs/adr/0022-local-ha-provider-profile-and-experiment-closure.md)、
[ADR 0023](docs/adr/0023-contract-refinement-and-atomic-enforcement.md)、
[ADR 0024](docs/adr/0024-contract-closure-v5-and-full-chain-evidence.md)、
[ADR 0025](docs/adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md)、
[ADR 0026](docs/adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md)、
[reservation-controller-local.md](evidence/reservation-controller-local.md) 与
[reservation-runtime-local.md](evidence/reservation-runtime-local.md)。G-106 仍为
`in-progress`；真实 GPU/MIG、owner 集群 etcd/HA、外部 SMTP、registry 与安全认证
证据仍未提供。

## 60 秒证明

```bash
git clone https://github.com/xingchenmengguichu/gpu-reconcile-scheduler.git
cd gpu-reconcile-scheduler
make demo
```

demo 跑五个确定性场景和一次硬件锚点算术重放，不需要 GPU 或集群。下面这张记分卡把输出翻译成每个场景回答的问题：

| 问题 | 基线 | 加入闭环 | 变化意味着什么 |
|---|---|---|---|
| 第一轮能启动多少 Pod？ | 8 个里的 4 个 | 8 个里的 0 个 | 同样 4 张卡、8 个 Pod、同一释放点和同一重试预算。常规路径按声明直接绑定；对账门等占用释放后才绑定。 |
| 多少 Pod 在实测启动检查中失败？ | 4 个 | 0 个 | 常规路径绑定了 4 个启动不了的 Pod；对账门避免了这 4 次失败。两条路径最终都启动 8/8，收益是更少失败启动，不是更多最终放置。 |
| 多少敏感 Pod 被隔离到安静的卡？ | 8 个里的 0 个 | 8 个里的 8 个 | 常规路径混放敏感与吵闹 Pod；评分把敏感 Pod 移到安静的卡。 |
| 收回多少容量？ | 租约继续占用 | 收回 2 GiB | 一条 2 GiB 租约空闲 10 秒；回收让它过期并把容量还给卡。 |
| 离目标份额多远？ | 8.33 pp | 1.67 pp | 固定 12 轮 trace 的 count-only 演示（不是 duration-aware 或默认路径公平性收益；`ledger-wiring` 实验是已记录负面结果）；越低越好。 |

在同样的模拟卡上，闭环消除了 4 次本可避免的启动失败，把敏感 Pod 隔离从 0 个变成 8 个，从一条空闲租约收回 2 GiB，并在固定 trace 上展示 count-only 账本差值。两条路径最终都放置 8/8；对账门用等待换取零失败启动。场景很小；方向和机制才是重点。账本行是固定 trace 的计数演示，不是公平性胜利；预注册的 `ledger-wiring` 实验发现加权账本在其活跃占用指标上比 FIFO 更差。

每条场景输出都由 demo 打印；百分比和 GiB 数字是对这些输出行的算术。回收那一行的基线是同一条租约不做回收；demo 跑的是回收路径。原始输出（节选）：

<details>
<summary>展开 demo 原始输出</summary>

```text
scenario=reconcile-gate stock_started=8/8 stock_startup_failures=4 gate_started=8/8 gate_startup_failures=0
scenario=interference stock_sensitive=0/8 aware_sensitive=8/8
scenario=reclaim active_before=1 reclaimed=1 free_mib=6144->8192
scenario=ledger instantaneous=8.33pp cumulative=1.67pp
scenario=real-gap H=0..6144 gap=1088+H spearman=1.0
scenario=dense pods=5000 cards=80 declared_started=5000 declared_startup_failures=8690 gate_started=5000 gate_startup_failures=0 scored_started=5000 scored_startup_failures=0
```

</details>

`real-gap` 还会按隐藏占用逐行打印，从 `H=0MiB gap=1088MiB` 到 `H=6144MiB gap=7232MiB`。

| 场景 | 设置 | 隔离的变量 |
|---|---|---|
| `reconcile` | 4 张卡、8 个 3.7 GiB 的 Pod；声明 8 GiB、实测 4 GiB；余量 0.5 GiB | 准入时机与启动失败计数；输出标签为 `reconcile-gate` |
| `interference` | 2 张卡、16 个 Pod，一半敏感 | 邻居选择 |
| `reclaim` | 一条 2 GiB 租约，空闲 10 秒 | 终态与容量归还 |
| `ledger` | 3 个租户、12 轮、目标 50/30/20 | 累计记账 vs 陈旧样本 |
| `dense` | 5,000 个 Pod、80 张小卡、512 MiB 隐藏占用 | 密集准入与 packing |
| `real-gap` | `1088 + H` MiB 重放 | 声明与实测的差额算术 |

`make demo` 不包含三个能力演示：`sim -scenario preempt` 打印 victim 计划，`sim -scenario gang` 打印全有或全无放置结果，`sim -scenario trace` 重放 1,000 个 Pod 的确定性 trace。

每一行的基线与加入闭环使用同样的模拟卡、Pod、释放点和重试预算，只改准入规则或评分。收益来自决策，不是来自更多硬件。

### demo 不展示什么

demo 使用小的确定性输入。它不复现早期研究归档里的更大受控矩阵；那些历史数字
不是本仓库产出的证据。每个证据页只写仓库内命令实际打印的内容。

每个证据页都写明设置、结果和边界。重复数字前先读 [evidence/README.md](evidence/README.md)。

## 贡献边界：什么是新的，什么不是

最近邻工作已经识别了相邻问题：No Capacity Resurrection（arXiv:2612.26410）为 Kubernetes DRA 定义了 allocation non-reinterpretation 与 information-loss monotonicity；duration-aware GPU-time accounting 和 Kueue 学习增强准入也是活跃方向。本仓库不声称首次识别声明-实测或记账缺口，不声称新调度算法，也不声称对上游系统的同负载胜利。文献核验与契约差异见 [related-work.md](docs/comparisons/related-work.md) 和 [formal-contract.md](docs/architecture/formal-contract.md)。

1. **绑定前对账契约，而非监控指标。** 对账门在绑定前拒绝陈旧/未来/缺失实测样本，以及实测空闲低于请求加余量的情况，评分不能越过硬约束。可选的声明新鲜度检查和 opt-in 跨通道信任库存在，但默认门只读实测通道、feasibility 检查声明通道；未配置 allocator 声明视图时 gap 结构性为零。（`pkg/reconcile`、`pkg/feasibility`）
2. **占用是带终态的不可变契约。** 五态租约携带稳定的 allocation/claim/Pod 身份；活跃精确设备租约不会被定时回收；容量只归还一次。启用 opt-in 严格路径时，活跃取消、两阶段抢占、隔离与恢复需要 Pod 消失/unprepare 观察证据（`RequireTerminalEvidence`、`*WithEvidence`、`preempt.TwoPhaseEviction`）；旧原始完成/驱逐默认行为不变，不属于上述证据声明范围。预约窗口、hold 承诺与 hard end 使用同一保守占用模型，并提供 opt-in hold-safe 规划与严格 hard-end 投影（`RespectHoldIntervals`、`StrictHardEnd`）。（`pkg/lease`、`pkg/execute`、`pkg/placement`、`pkg/reservation`、`pkg/preempt`）
3. **可复现的契约参考实现。** 贡献是把门控与占用契约在同一个参考实现里闭合，并配以证明草图、有界可执行模型、确定性本地实验和明确的证明/真实环境边界；不声称机器证明、生产调度器或集群级测量。新增预注册离线证据与保留的负面结果见 [contract-model.md](evidence/contract-model.md)、[contract-model-v2.md](evidence/contract-model-v2.md)、[gap-sweep.md](evidence/gap-sweep.md)、[recovery-comparison.md](evidence/recovery-comparison.md)、[gate-sensitivity.md](evidence/gate-sensitivity.md)、[reservation-ablation.md](evidence/reservation-ablation.md)、[binding-freshness.md](evidence/binding-freshness.md)、[lifecycle-evidence.md](evidence/lifecycle-evidence.md)、[hold-safe.md](evidence/hold-safe.md)、[deadline-queue.md](evidence/deadline-queue.md)、[telemetry-queue.md](evidence/telemetry-queue.md)、[duration-fairness.md](evidence/duration-fairness.md)、[integrated-stress.md](evidence/integrated-stress.md)、[contract-model-v3.md](evidence/contract-model-v3.md)、[lease-identity.md](evidence/lease-identity.md)、[slice-accounting.md](evidence/slice-accounting.md)、[strict-hard-end.md](evidence/strict-hard-end.md)、[controller-progress.md](evidence/controller-progress.md)、[contract-model-v5.md](evidence/contract-model-v5.md)、[contract-refinement-v2.md](evidence/contract-refinement-v2.md)、[contract-model-v6.md](evidence/contract-model-v6.md)、[contract-model-v7.md](evidence/contract-model-v7.md)、[contract-refinement-v4.md](evidence/contract-refinement-v4.md)、[controller-admission-restart-v2.md](evidence/controller-admission-restart-v2.md)、[controller-reset-faults.md](evidence/controller-reset-faults.md)、[two-phase-local-flow.md](evidence/two-phase-local-flow.md) 与 [contract-closure-matrix.md](evidence/contract-closure-matrix.md)。贡献与闭环边界汇总见 [contribution-and-closure.md](docs/architecture/contribution-and-closure.md)、[ADR 0024](docs/adr/0024-contract-closure-v5-and-full-chain-evidence.md)、[ADR 0025](docs/adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md) 与 [ADR 0026](docs/adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md)。

Kubernetes 的术语沿用常规做法；HTTP 决策服务有两个入口：面向已持有卡片信息的控制器使用卡片协议，面向上游调度器使用 `/extender` 下的标准 kube-scheduler extender 协议。带标签测试的 framework adapter 实现了 PreFilter 校验/缓存、Filter/Score/Reserve/PreBind/Unreserve 以及注入 CardSource 的 Bind 回调；它尚未在真实 kube-scheduler 集群运行，也不挂载设备。extender 不选择也不挂载设备。七环拆分是本项目的结构；贡献是形式化对账门与占用契约及诚实的本地证据边界，不是新调度算法。

## 状态

| 组件 | 状态 | 说明 |
|---|---|---|
| 参考核心与仿真 | stable | 确定性，无需集群 |
| 核心指标导出器（参考） | beta | 场景与 snapshot 文件两种来源；生产适配器替换它 |
| 插件核心（与调度器无关） | beta | Filter、Score、Reserve、PreBind、Unreserve、Bind 回调 |
| HTTP 决策服务 | beta | 卡片协议的 filter、prioritize、抢占规划；不 bind |
| 准入服务 | beta | 单写者 journal 准入 HTTP API（`serve`）：可信快照校验、命名调用方/租户白名单、逐租约所有权、租户范围 `/status`、提交时新鲜度重查、创建与迁移 `request_id` 幂等及压缩墓碑、生命周期/回收/保留、有界操作超时与忙锁 503、有界轮转及崩溃可恢复的可选 gzip 审计日志、有界 readiness/审计健康、带回滚标记与陈旧段清理的分阶段离线备份/校验/恢复、Prometheus 指标、Go 客户端与 adapter 租约委托及本地完成/回收辅助、Helm/kustomize PVC 与命名调用方/TLS overlay；另有本地测试覆盖的 etcd 后端/`serve-etcd`/Helm render/直接 adapter 模式，以及 opt-in 严格新鲜度/声明新鲜度、激活重校验/窗口、持久粘性终态证据与实测 slice 记账 flag（`-require-freshness`、`-declared-max-age-millis`、`-require-fresh-activation`、`-require-activation-window`、`-require-terminal-evidence`、`-require-slice-accounting`），file 与 etcd 模式均支持，并提供 Go client 证据方法；旧默认行为不变；未做 owner 集群双副本验证，不提供 HA |
| 预约控制器 | beta | 嵌套模块单写者 `reservation-controller`：规划/hold/激活、hold 时创建精确 claim、开始时创建 Pod、崩溃接管与已提交窗口重放、Pod 感知生命周期与经 unprepare 等待的活跃取消、活跃 Pod 对应终态租约 fail-closed、Pod/claim 清理删除使用已观测非空 UID 的 Delete Preconditions（空 UID fail-closed）、reset 故障注入矩阵、隔离设备阻断复用、用户创建 Pod 引用预分配 claim 绑定、托管 Pod 非 root/只读安全上下文与 `activeDeadlineSeconds`、提醒/outbox SMTP、指标/`/readyz` 与可选认证 submit/cancel 端点；可选 Helm `reservationController` 组件（显式输入或 state-volume opt-in、fsGroup/非 root、可选 TLS、node-get RBAC、`allowedPodImages`、NetworkPolicy metrics 端口、条件化预约告警，以及 opt-in `holdSafePlanning`/`strictHardEnd` 控制器 flag）；可选 Helm `leaseController` 与 one-shot `placementController` 组件渲染控制器 Dockerfile、RBAC/只读安全上下文且默认关闭；仅合成/loopback 与合成 kind 证据（运行 `50708508718`），不声称 HA 或真实集群/GPU |
| 标准 kube-scheduler extender | beta | `/extender/{filter,prioritize,preempt}`；节点级，需要遥测快照；Kubernetes sidecar/overhead 转换与注解下限；不做设备挂载 |
| Gang 与抢占规划 | beta | 全有或全无事务放置；抢占规划器支持可选 Never/BestEffort 保护与最小运行时间窗口，注入钩子带回滚的事务执行器；本地 HTTP `policy/v1` Eviction client adapter（`httptest` 覆盖，另有一次合成单节点 kind smoke 运行 `50430233947`，见 [evidence/eviction-kind.md](evidence/eviction-kind.md)；不读 kubeconfig/service-account，无真实集群验证）；未接入真实集群 |
| 拓扑模型 | prototype（opt-in） | 严格校验调用方声明的 Node/Switch/Rack/Domain 层级与显式 PCIe/NVLink 链路，确定性过滤/整数排序，并提供显式 opt-in 碎片化/余量策略（零权重保持旧评分）；未接入默认评分，不做 fabric 发现或集合通信建模 |
| DRA driver（fixture） | prototype | `plugins/dra-driver`：Kubernetes 1.35 GA `resource.k8s.io/v1`/`dra.v1`、ResourceSlice、CDI、kubelet 注册；单/双节点 kind conformance；合成设备 |
| Partition planner | prototype | 只输出放置计划与 planner-only 布局/重分区规划（显式 in-use 保护）；DRA/CDI 未实现；不是发布镜像 |
| CLI 与 MCP | beta | 单一二进制，只读 MCP 工具、capacity audit 与单写者 journal `recover`/`serve` 命令 |
| 可观测性栈 | beta | Prometheus、Alertmanager、Grafana、文件遥测、runbook；Helm 两种模式都渲染共享 recording rules |
| 操作台 | beta | 独立 admin 端口，默认关闭；可选 ingest-only 遥测 token 与可选静态命名 `viewer`/`operator`/`ingest`/`admin` 身份；经浏览器测试的明暗/移动端/只读控制台，session-only token、非乐观部分 PUT、可选 `If-Match`/409、显式审计理由与旧/新值、非破坏性状态刷新、只读 `/admin/overview` 状态/access/form-policy、危险变更确认与收紧的静态资源安全头；默认进程内 runtime 配置、可选单写者文件化持久化（同主机 advisory lock 与 revision CAS）、兼容旧共享 admin token，无跨进程/多副本一致性或完整 RBAC |
| 遥测采集器 | beta | `telemetry collect` 支持 nvidia-smi CSV 与有界 Prometheus/DCGM HTTP 拉取；Helm DaemonSet；可选 ingest-only 管理员凭据；本地/CI kind e2e 检查 admin push 与 filter 路径；镜像未发布 |
| kube-scheduler adapter | alpha | tagged 适配器实现 PreFilter 校验/缓存、Kubernetes sidecar/overhead 转换及注解下限与各 hook（注入 CardSource），CI 测试；本地 Reserve 串行化、gang 预留事务化；可选 UUID/PCI 身份与节点别名、opt-in 拓扑策略、opt-in 严格 Card.Form 策略、opt-in 静态 ownership 强制与 opt-in live lease 水合；支持本地内存、HTTP 准入和直接 store-backed 租约模式（均有本地测试）；无真实集群运行或设备挂载 |
| 真实 GPU 集群 | 未开始 | 只有单卡锚点；不声称生产可用 |

> 已知缺口与当前状态维护在 [缺口台账](docs/operations/gap-register.md) 与 [评估](docs/architecture/assessment-2026-12.md)；Kubernetes 1.35 依赖/kind/chart 矩阵已对齐并纳入 CI（G-66 已关闭）；G-97 已由 action/基础镜像 pin、无抑制 nested govulncheck 干净结果与 release 环境 reviewer 记录关闭；G-33 为 owner 接受的外部扫描限制（不声称安全认证）；G-26 为 in-progress：etcd 后端/`serve-etcd`/Helm render/直接 adapter 模式（含独立本地 real-etcd 集成模块）有本地测试（含本地 TLS listener），共享审计/备份恢复、owner 集群 TLS/ACL 与双副本等验证仍开放；G-98、G-99 已由接受的 ADR 0005 关闭（opt-in 保持库/opt-in；partition 保持 planner-only 且移出发布镜像列表）；G-100、G-101、G-105 仍开放；ADR 0009 记录本地 k3s 真 GPU 冒烟证据、本地 Eviction harness、单写者文件化 runtime config、可选 mTLS/节点范围 ingest、以及本地 real-etcd 故障证据与 RFC 0003 边界；ADR 0006 记录 2026-12-18 本地正确性/身份/拓扑策略/控制台/旧仓补充并新增 G-102–G-105；ADR 0007 记录可选严格 Card.Form 策略、最小化全量可见 live lease 水合与 DRA canonical 身份/静态所有权契约，关闭 G-102–G-104；ADR 0008 记录经浏览器验证的控制台修复/截图、静态命名 admin 角色、双边静态 ownership 强制、进程内按凭据限流、dense repeat/metadata sidecar 与默认路径 opt-in 守卫，G-100、G-101、G-105 仍因剩余边界（共享原子占用、持久化/多副本配置、真实集群/GPU 证据）保持开放；其余 owner 门控项目以台账为准；G-67 已由合成的 live-stack 运行证据关闭（[evidence/observability-live.md](evidence/observability-live.md)），G-93–G-96 关闭了第 6 轮核心、适配器、证据与 CI/发布加固。ADR 0010–0018 记录了其后的本地正确性/集成加固、预 live 收口、端到端流程审计与闭环批次（精确设备权威、共享放置/预约时间窗、可选 reservation-controller 运行时/Helm 组件、精确 selector 预分配/驱动接管、生命周期/崩溃恢复/隔离加固、chart 部署守卫与离线 `pkg/deviceprovider` 准备）；ADR 0019 记录形式化契约定位与离线证据范围；ADR 0020 记录 opt-in 严格执法细化与有界模型 v2（终态证据/两阶段驱逐、激活重校验、严格新鲜度/声明新鲜度、hold-safe 规划、strict hard-end；旧默认不变）。ADR 0022 增加多副本 etcd 的 PDB/反亲和/拓扑分散渲染夹具、真实 etcd 自动 failover 与 snapshot restore drill、离线 provider profile/CDI 夹具、实验清单与字节级复现收口，以及 provider-profile-cdi/slice-accounting-e2e/controller-loop 新实验；均为本地证据。ADR 0023 增加契约精化修复（声明/实测独立采样时钟、restore live 冲突校验、writer lock 内激活/设备重校验、严格策略即时持久化、replay 证据匹配、结构性 pending 回收保护、DRA stale 设备阻断、严格配置冲突拒绝）、证明义务台账、contract-model-v4、contract-refinement 与 controller-admission-restart 证据；仅为有界本地证据，不是机器证明或真实环境验证。ADR 0024 增加 P0 闭环修复（reservation 预激活清理会等待 Pod 删除与已分配 claim 释放后才删除 claim；严格终态证据 CLI 与 Helm 组合在未显式限定范围时拒绝，需 `-device-release-observer=pod-only` 及对应 Helm 守卫）以及 `contract-model-v5`（4 个模型/14 行：4 条 contract 臂零违规，10 条负向控制全部检出）、`contract-refinement-v2`（10 行：6 条 contract、4 条负向控制）与 `contract-closure-matrix`（4 场景 × 3 种子 = 66 行），并补入 `contract-refinement-v3`（contract 行与负向控制数量见证据页）、OS 进程 kill/restart 的 admission 持久化测试，以及 reservation reset 故障注入/`resetting` 崩溃标记修复；ADR 0025 补入提交时激活时钟、reset Pod/claim 身份安全、`contract-model-v6`、`contract-refinement-v4`、快照观测的 `controller-admission-restart-v2`（取代 v1 观测结论）以及 opt-in 两阶段本地 flow adapter；ADR 0026 补入 Pod/claim 清理删除的 UID Preconditions（O3.6）、`contract-model-v7`（3 模型/21 行：3 条 contract 臂零违规，18 条 mutant 全部检出）与 `controller-reset-faults`（6 场景 × 3 种子 = 18 行全部通过），使 `hack/verify-evidence-repro.sh` 复现全部 45 个确定性产物；仅为有界本地证据，不是机器证明、真实环境验证或安全认证。G-106 仍为 `in-progress`，等待框架运行时/自定义调度器一致性、真实 device provider/NVIDIA DRA 集成与 owner 门控真实环境证据，评估分数不变。

分支、发布与构建状态（2026-12-17）：`VERSION` 为 0.0.7，v0.0.7 已从 main 合并提交 `658851c` 以 annotated tag `v0.0.7` 发布为 GitHub Release（不推送 registry）。v0.0.6 仍为此前已发布版本。CI 使用 Go 1.27.5 测试；`go 1.24+` 徽章只覆盖根模块（Go 1.24），`plugins/kube-scheduler`、`plugins/dra-driver` 与 `backends/etcd` 声明 Go 1.26（`golang.org/x/net` v0.64.0；`make verify-plugins` 需要 Go >= 1.26）。目标到代码/测试/证据的映射与 owner 决策见 [需求追溯矩阵](docs/architecture/requirements-traceability.md)。

## 为什么不是 X

| 项目 | 它做什么 | 本项目补什么 | 我们不说 |
|---|---|---|---|
| Volcano | 批处理流水线、gang、队列、vGPU 显存占比 | 绑定前对账、实测干扰、租约回收 | 不声称同负载胜过 Volcano |
| Kueue | 配额准入、cohort 借用 | 配额层下的设备级可行性与对账 | 不替代 Kueue |
| KAI | 分数卡、整理 | 对账优先的准入与占用终态 | 不声称整理更强 |
| HAMi | extender、按 Pod 设备显存与核心比例 | 声明/实测差、陈旧遥测、租约终态 | 不声称兼容 HAMi 或胜出 |

## 仓库结构

| 路径 | 是什么 |
|---|---|
| `cmd/gpu-reconcile-scheduler` | 唯一的命令行入口 |
| `pkg/` | 可被外部导入的库包；每个子目录是一个 Go package |
| `internal/` | 私有 CLI、MCP 与生成的版本代码 |
| `api/` | HTTP 线上类型 |
| `plugins/` | 适配器产物：partition planner、kube-scheduler adapter 与嵌套模块 DRA 驱动 |
| `deploy/`、`test/`、`hack/` | 部署资产、测试与校验脚本 |
| `docs/`、`evidence/` | 文档站与每个公开结论一页的证据 |

`pkg/` 是公开库表面，不是应用分层。逐包职责、稳定性与新增代码规则见
[仓库结构](docs/architecture/repository-layout.md)。

## 文档

- [快速开始](docs/getting-started/quickstart.md)
- [仓库结构](docs/architecture/repository-layout.md)
- [第一性原理](docs/architecture/first-principles.md)
- [需求追溯](docs/architecture/requirements-traceability.md)
- [贡献与闭环](docs/architecture/contribution-and-closure.md)
- [接口](docs/interfaces/README.md)
- [证据](evidence/README.md)
- [设计拷问](docs/architecture/design-review.md)
- [上游对比](docs/comparisons/upstream.md)
- [运维](docs/operations/README.md)
- [可观测性栈](docs/operations/observability.md)
- [告警](docs/operations/alerting.md) · [Runbook](docs/operations/runbook.md)
- [操作台](docs/operations/control-panel.md)
- [CLI](docs/integrations/cli.md) · [MCP](docs/integrations/mcp.md)
- [分支保护](docs/operations/branch-protection.md)
- [指标](docs/operations/metrics.md) · [面板](deploy/dashboards/README.md)
- [安全](docs/security/threat-model.md)
- [贡献](CONTRIBUTING.md) · [评审指南](docs/contributing/review.md)

## 贡献

先读 [CONTRIBUTING.md](CONTRIBUTING.md)、[评审指南](docs/contributing/review.md) 和 [AGENTS.md](AGENTS.md)。简短版：小 PR、行为变更带测试、Conventional Commits、DCO 签名、不使用难懂缩写。

## 许可证

Apache-2.0。见 [LICENSE](LICENSE) 与 [NOTICE](NOTICE)。
