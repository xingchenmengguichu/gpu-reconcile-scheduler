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
3. **可复现的契约参考实现。** 贡献是把门控与占用契约在同一个参考实现里闭合，并配以证明草图、有界可执行模型、确定性本地实验和明确的证明/真实环境边界；不声称机器证明、生产调度器或集群级测量。
   - 预注册离线证据与负面结果：[contract-model.md](evidence/contract-model.md)、[contract-model-v2.md](evidence/contract-model-v2.md)、[gap-sweep.md](evidence/gap-sweep.md)、[recovery-comparison.md](evidence/recovery-comparison.md)、[gate-sensitivity.md](evidence/gate-sensitivity.md)、[reservation-ablation.md](evidence/reservation-ablation.md)、[binding-freshness.md](evidence/binding-freshness.md)。
   - 生命周期、hold-safe 与压力证据：[lifecycle-evidence.md](evidence/lifecycle-evidence.md)、[hold-safe.md](evidence/hold-safe.md)、[deadline-queue.md](evidence/deadline-queue.md)、[telemetry-queue.md](evidence/telemetry-queue.md)、[duration-fairness.md](evidence/duration-fairness.md)、[integrated-stress.md](evidence/integrated-stress.md)。
   - 契约模型与精化证据：[contract-model-v3.md](evidence/contract-model-v3.md)、[lease-identity.md](evidence/lease-identity.md)、[slice-accounting.md](evidence/slice-accounting.md)、[strict-hard-end.md](evidence/strict-hard-end.md)、[controller-progress.md](evidence/controller-progress.md)、[contract-model-v5.md](evidence/contract-model-v5.md)、[contract-refinement-v2.md](evidence/contract-refinement-v2.md)。
   - 闭环与恢复证据：[contract-model-v6.md](evidence/contract-model-v6.md)、[contract-model-v7.md](evidence/contract-model-v7.md)、[contract-refinement-v4.md](evidence/contract-refinement-v4.md)、[controller-admission-restart-v2.md](evidence/controller-admission-restart-v2.md)、[controller-reset-faults.md](evidence/controller-reset-faults.md)、[two-phase-local-flow.md](evidence/two-phase-local-flow.md)、[contract-closure-matrix.md](evidence/contract-closure-matrix.md)。
   - 贡献与闭环边界汇总见 [contribution-and-closure.md](docs/architecture/contribution-and-closure.md)、[ADR 0024](docs/adr/0024-contract-closure-v5-and-full-chain-evidence.md)、[ADR 0025](docs/adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md) 与 [ADR 0026](docs/adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md)。

Kubernetes 的术语沿用常规做法；HTTP 决策服务有两个入口：面向已持有卡片信息的控制器使用卡片协议，面向上游调度器使用 `/extender` 下的标准 kube-scheduler extender 协议。带标签测试的 framework adapter 实现了 PreFilter 校验/缓存、Filter/Score/Reserve/PreBind/Unreserve 以及注入 CardSource 的 Bind 回调；它尚未在真实 kube-scheduler 集群运行，也不挂载设备。extender 不选择也不挂载设备。七环拆分是本项目的结构；贡献是形式化对账门与占用契约及诚实的本地证据边界，不是新调度算法。

## 状态

| 组件 | 状态 | 说明 |
|---|---|---|
| 参考核心与仿真 | stable | 确定性，无需集群 |
| 核心指标导出器（参考） | beta | 场景与 snapshot 来源；生产适配器替换它 |
| 插件核心 | beta | Filter、Score、Reserve、PreBind、Unreserve、Bind 回调 |
| HTTP 决策服务 | beta | 卡片协议的 filter、prioritize、抢占规划；不 bind |
| 准入服务 | beta | 单写者 journal/etcd 租约 API，支持审计/备份与可选严格开关；无 HA |
| 预约控制器 | beta | hold/激活/清理使用 UID 前置条件，含 reset 故障矩阵；仅本地 loopback/kind 证据 |
| 标准 kube-scheduler extender | beta | `/extender/{filter,prioritize,preempt}`；不做设备挂载 |
| Gang 与抢占 | beta | 事务规划与本地 `policy/v1` Eviction adapter；未接入真实集群 |
| 拓扑模型 | prototype（opt-in） | 严格 JSON 层级/链路；不进入默认评分 |
| DRA driver | prototype | 单/双节点合成 kind conformance；不声称真实 GPU |
| Partition planner | prototype | 仅规划器；不是发布镜像 |
| CLI 与 MCP | beta | 单一二进制；只读 MCP、容量审计、`recover`、`serve` |
| 可观测性栈 | beta | Prometheus、Alertmanager、Grafana、文件遥测、runbook |
| 操作台 | beta | admin 端口默认关闭；可选命名角色与文件配置；无多副本一致性或完整 RBAC |
| 遥测采集器 | beta | nvidia-smi CSV 与 Prometheus/DCGM 拉取；仅本地/CI 证据；镜像未发布 |
| kube-scheduler adapter | alpha | tagged adapter 与本地测试；无真实集群运行 |
| 真实 GPU 集群 | 未开始 | 只有单卡锚点；不声称生产可用 |

## 已知缺口与非声明

当前状态维护在 [缺口台账](docs/operations/gap-register.md) 与 [评估](docs/architecture/assessment-2026-12.md)。简要如下：

- **本地契约证据已闭合**：C1–C5、有界模型 v1–v7、具体精化 v1–v4、闭环矩阵、restart-v2、reset 故障矩阵，以及 45 个确定性产物均已逐字节复现。
- **本地/设计仍开放**：G-100（安全/审计/RBAC/限流边界）、G-101（持久化原始日志存储）、G-105（多副本配置与身份）。
- **需要负责人批准或尚未完成**：G-26 etcd HA/TLS/ACL 验证、G-04/G-16 实时遥测与只读集群验证、G-05 真实 GPU/MIG/DRA、G-06 上游对比、G-07 注册/发布；G-106 仍为 in-progress，等待框架运行时与真实设备 provider 集成。
- **不做声明**：不声称新调度算法、机器证明、真实集群/GPU/HA 结果或安全认证；严格行为仍为 opt-in，旧默认行为不变。

发布/构建状态：`VERSION` 为 0.0.7（从 main 合并提交 `658851c` 发布 GitHub Release；不推送 registry）。CI 测试可使用 Go 1.27.5；`go 1.24+` 徽章覆盖根模块，嵌套模块声明 Go 1.26。详见 [需求追溯矩阵](docs/architecture/requirements-traceability.md)。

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
- [设计与证据总览](docs/architecture/design-implementation-and-evidence.md)
- [论文完整性与拷问](docs/architecture/thesis-completeness-and-interrogation-2026-12.md)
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
