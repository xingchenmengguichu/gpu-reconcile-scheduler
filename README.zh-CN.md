# gpu-reconcile-scheduler

> 先对账，再调度。

[![ci](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml)
[![go](https://img.shields.io/badge/go-1.24%2B-00ADD8)](https://go.dev)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![status](https://img.shields.io/badge/status-research%20prototype-orange)](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/README.zh-CN.md#状态)

[English](README.md)

> **当前范围（2026-12-30）：** 论文核心只有“绑定前实测门 + 带证据的终态租约”，
> 范围限定在单节点单 GPU。active CLI 路径强制使用新鲜实测遥测，且活跃租约只有在
> Pod 消失与设备释放证据齐备后才进入终态；活跃租约不会被定时回收。后面描述的公平性、
> 预约、控制面和 DRA 均为冻结历史记录，不属于当前主张。当前契约见
> [形式化契约](docs/architecture/formal-contract.md) 的 C1-C3、[项目范围](docs/scope.md)
> 与其中的[证据矩阵](docs/scope.md#evidence-boundary)。确定性合成 active-loop 实验与 kind
> 闭环冒烟只验证功能接线。claim-grade 单节点失败实验尚未运行：首次 collect 在 Windows/WDDM
> 上是平台性负结果，页写入 canary 在 Windows/WDDM 与 WSL2 上同样失败，真实显存不足导致
> 启动失败尚未被证实。一次 WSL2 平台受限功能验证跑通了 k3s smoke 与 lease-only 流程，
> 结果归档在 `experiments/single-node/platform-limited/`（`claim_grade=false`；其 preflight
> 与 k3s smoke 原始日志未归档，因此这些阶段无法独立审计）；它只验证管线，不代表防 OOM
> 实证。原生 Linux 闭环部署阶段已预注册，但由 owner 门控且尚未运行。ADR 0029 将
> active-loop 镜像构建、Helm `activeLoop` 打包/部署以及打包构建/Helm/kind 验证列为
> active 工程范围，镜像使用 digest 固定。ADR 0030 将 GitHub release 打包、签名与发布列为
> active 且由 owner 门控的工程工作，发布镜像矩阵含五个镜像
> （`extender`、`lease-controller`、`lease-gate-controller`、`collector` 以及冻结兼容镜像
> `dra-driver`；`activeLoop` 支持前四个）。registry 发布是独立的 owner 门控工作流，chart
> 接受 digest 固定引用，OpenSSF Scorecard 的结构性限制按限制记录而不规避，供应链认证仍
> 不在范围内。v0.0.8 已于 2026-12-30 发布为带签名资产与 provenance 的 GitHub Release，
> 其五个矩阵镜像由 owner 门控工作流推送到 `ghcr.io`；已核验的 digest 与剩余边界见
> [v0.0.8 发布记录](docs/operations/releases/v0.0.8.md)。Kustomize 仍只是 legacy 仅准入
> 示例，DRA、MIG、多节点与 HA 仍冻结；后续发布仍需相同 owner 审批。

Kubernetes 按声明请求调度 GPU。卡上可能已有请求看不见的显存和算力占用。声明能过的 Pod，启动时仍可能失败；敏感任务可能落在吵闹邻居旁边；容量可能被一条没有终态的占用记录占着。

这个仓库把一条绑定前契约做成可执行机制：绑定前同时核验声明请求与实测状态（实测门控 + 声明可行性），并给每次占用不可变的 allocation 身份和带证据终态的租约。冻结的历史归档还包含一个累计公平账本，其接入实验是已记录的负面结果；它不在 active 路径中，也不作为已证实的公平性收益来声明。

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
| 绑定前实测门 | 样本缺失、陈旧或在未来，或实测空闲减余量低于请求，就拒绝这张卡。active `extender` 拒绝禁用门和 `-max-age <= 0` | `pkg/reconcile`、`pkg/feasibility` |
| 带证据的终态租约 | 每次绑定开一条带不可变 allocation/claim/Pod 身份和终态的租约。active 路径只有在 Pod 消失与设备释放证据齐备后才释放活跃租约，容量只归还一次，且活跃租约永不被定时回收。active `serve` 路径强制执行；兼容路径保留为冻结历史 | `pkg/lease`、`pkg/execute`、`pkg/admission` |
| 累计公平账本（冻结历史） | 按累计使用而不是某一瞬间份额分配；仅为库/实验路径，接入实验是负面结果 | `pkg/ledger` |

评分不能覆盖硬约束。缺失、陈旧或在未来的实测样本只能拒绝、不能猜；评分与可行性的硬约束有回归测试。

标准 HTTP extender 只执行实测门和评分；active 路径拒绝 `-reconcile-enabled=false` 和
`-max-age <= 0`。可选的 ADR 0027 与
[ADR 0028](docs/adr/0028-closed-loop-evidence-and-recovery.md) 单节点闭环模式增加了只读
租约读取、带 `-require-lease` 的 live-lease 叠加、scheduling-gate controller，以及使用独立
`evidence_observer` 凭据的 observer；ADR 0028 增加有序终态证据、observer 恢复、统一严格路径
与 gate-controller 前置条件。[ADR 0029](docs/adr/0029-deployable-active-loop.md) 让闭环可部署：
Helm `activeLoop` 是受支持安装方式，覆盖 digest 固定镜像、持久 journal 准入服务、严格
lease-aware extender、webhook 调度器登记的 lease-gate controller、独立 observer 与
共享快照 collector；见[Kubernetes 安装](docs/getting-started/install.md#active-loop-profile-activeloop)。
确定性合成功能实验见
[experiments/active-loop](experiments/active-loop/README.md)，kind 功能冒烟见
`test/e2e/active-loop/README.md`，二者都不是 OOM 或
claim-grade 证据。原生 Linux 闭环部署阶段预注册在
[experiments/single-node/README.md](experiments/single-node/README.md)，但由 owner 门控且尚未运行。
单写者 `serve` 准入服务持久化 journal 租约，并且只在 Pod 消失加设备释放证据齐备后
释放活跃租约；它不会定时回收活跃租约。准入在任何租约状态或 journal revision 变化前
拒绝无效 scheduled window，将解析到终态租约的幂等 create 重放明确报告给 controller
以便换用新 request ID，并在 lease status 视图中保留 `pod_bound_millis`，使
bound-pending 超时使用绑定时间。默认 extender 本身不创建租约，也不消费账本。
参考仿真器和 exporter 仍然承载冻结历史的租约/回收/账本演示。

### 冻结的历史集成

下面的本地 `flow` 命令、预约控制器、DRA driver 和可观测性记录作为 v0.0.8 之前的
历史保留，不在 active 范围，也不属于 required CI 主张。

操作台（`docs/operations/control-panel.md`）同样是冻结的 legacy `extender` 模式工具。
Helm `activeLoop` 拒绝 `admin.enabled`，因此 active-loop 部署使用
Prometheus/Grafana、`/readyz`、`/metrics` 与 CLI 只读诊断，而不是该操作台。

本地 `flow` 命令已能在一条确定性时间线里串起真实包：拓扑约束放置、准入 HTTP
服务、精确设备租约与 DRA 分配、预约估算/hold/提醒、租约生命周期心跳与完成、
本地通知 outbox 和控制台 flow 视图。它使用合成设备、loopback HTTP、假时钟和本地
捕获 sender；当时可部署运行路径仍缺真实集群/GPU/MIG/HA 与外部邮件验证。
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
[reservation-runtime-local.md](evidence/reservation-runtime-local.md)。当时 G-106 仍为
`in-progress`，真实 GPU/MIG、owner 集群 etcd/HA、外部 SMTP、registry 与安全认证证据
仍未提供。v0.0.8 后来发布了 GitHub Release 与 registry 镜像，记录见
[v0.0.8 发布记录](docs/operations/releases/v0.0.8.md)；这些冻结集成、目标集群部署与
安全认证仍不在 active 主张内。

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
| 历史定时回收：收回多少容量？ | 租约继续占用 | 收回 2 GiB | 保留的冻结旧版场景：一条 2 GiB 租约空闲 10 秒，旧定时路径让它过期。这不是 active 租约语义；active 路径要求 Pod 消失与设备释放证据，且永不回收活跃租约。 |
| 离目标份额多远？ | 8.33 pp | 1.67 pp | 冻结历史的固定 12 轮 trace count-only 演示（不是 duration-aware 或 active 路径公平性收益；`ledger-wiring` 实验是已记录负面结果）；越低越好。 |

在同样的模拟卡上，门控消除了 4 次本可避免的启动失败，并把所有 8 个敏感 Pod 隔离。2 GiB
定时回收行和 count-only 账本行是保留的冻结历史演示，不是 active 租约或公平性主张。两条
路径最终都放置 8/8；门控用等待换取零失败启动。场景很小；方向和机制才是重点。预注册的
`ledger-wiring` 实验发现加权账本在其活跃占用指标上比 FIFO 更差。

每条场景输出都由 demo 打印；回收行复现冻结的旧定时路径，active 契约不会定时回收活跃
租约。百分比和 GiB 数字是对这些输出行的算术。原始输出（节选）：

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
| `reconcile` | 4 张卡、8 个 3.7 GiB 的 Pod；声明 8 GiB、实测 4 GiB；余量 0.5 GiB | active 参考仿真：准入时机与启动失败计数；输出标签为 `reconcile-gate` |
| `interference` | 2 张卡、16 个 Pod，一半敏感 | 冻结历史的邻居选择演示 |
| `reclaim` | 一条 2 GiB 租约，空闲 10 秒 | 冻结旧版定时回收；不是 active 租约语义 |
| `ledger` | 3 个租户、12 轮、目标 50/30/20 | 冻结历史的 count-only 公平性演示 |
| `dense` | 5,000 个 Pod、80 张小卡、512 MiB 隐藏占用 | 冻结历史的密集准入与 packing 演示 |
| `real-gap` | `1088 + H` MiB 重放 | 声明与实测的差额算术 |

`make demo` 不包含三个能力演示：`sim -scenario preempt` 打印 victim 计划，`sim -scenario gang` 打印全有或全无放置结果，`sim -scenario trace` 重放 1,000 个 Pod 的确定性 trace。

每一行的基线与加入闭环使用同样的模拟卡、Pod、释放点和重试预算，只改准入规则或评分。收益来自决策，不是来自更多硬件。

### demo 不展示什么

demo 使用小的确定性输入。它不复现早期研究归档里的更大受控矩阵；那些历史数字
不是本仓库产出的证据。每个证据页只写仓库内命令实际打印的内容。

每个证据页都写明设置、结果和边界。重复数字前先读 [evidence/README.md](evidence/README.md)。

## 贡献边界：什么是新的，什么不是

最近邻工作已经识别了相邻问题：No Capacity Resurrection（arXiv:2612.26410）为 Kubernetes DRA 定义了 allocation non-reinterpretation 与 information-loss monotonicity；duration-aware GPU-time accounting 和 Kueue 学习增强准入也是活跃方向。本仓库不声称首次识别声明-实测或记账缺口，不声称新调度算法，也不声称对上游系统的同负载胜利。文献核验与契约差异见 [related-work.md](docs/comparisons/related-work.md) 和 [formal-contract.md](docs/architecture/formal-contract.md)。

1. **绑定前实测门，而非监控指标。** 样本缺失、陈旧或在未来，或实测空闲低于请求加余量时，绑定前直接拒绝这张卡；评分不能越过硬约束。active `extender` 路径拒绝禁用门和非正 max age；active 门读取实测通道，feasibility 检查声明通道；未配置 allocator 声明视图时 gap 结构性为零。声明新鲜度与跨通道信任检查是冻结历史扩展。（`pkg/reconcile`、`pkg/feasibility`、`pkg/extender`、`pkg/admission`）
2. **占用是带证据终态的契约。** 每次绑定或预约创建五态租约，携带不可变 allocation/claim/Pod 身份。active 路径下活跃租约只有在 Pod 消失与设备释放证据齐备后才终止，容量只归还一次，终态吸收且活跃租约永不被定时回收。active `serve` 路径强制终态证据；旧兼容入口是冻结历史。预约窗口、hold-safe 规划、严格 hard end、两阶段抢占、精确设备 DRA 与隔离均为冻结历史扩展。（`pkg/lease`、`pkg/execute`、`pkg/admission`）
3. **可复现的 active 证据边界。** active 贡献是门控与带证据占用契约在同一参考实现里的闭合，并配以证明草图与明确的证明/真实环境边界；不声称机器证明、生产调度器、DRA/MIG 系统、HA 部署或集群级测量。[范围矩阵](docs/scope.md#evidence-boundary) 区分确定性核心/模型检查、确定性合成 active-loop、kind 功能接线、WSL2 平台受限检查（`claim_grade=false`）与原生 Linux owner 门控证据。active 实证证据是预注册单节点协议及其已登记的原生 Linux 运行；见 [单节点结果](experiments/single-node/RESULTS.md) 与 [形式化契约](docs/architecture/formal-contract.md)。确定性 active-loop 实验与 kind 冒烟只验证接线。首次 collect 在 WDDM 上未观察到实际分配失败，因此门的实际效果仍是平台性负结果。此后的页写入探针在 Windows/WDDM 与 WSL2 上仍然超额承诺内存并失败于平台有效性门，因此 claim-grade 失败实验需要原生 Linux 单 GPU 主机；集群阶段与原生闭环部署阶段均未运行。

冻结历史证据页与有界模型仅作为记录保留，不是 active 主张或 required CI 范围：
[contract-model.md](evidence/contract-model.md)、[contract-model-v2.md](evidence/contract-model-v2.md)、[gap-sweep.md](evidence/gap-sweep.md)、[recovery-comparison.md](evidence/recovery-comparison.md)、[gate-sensitivity.md](evidence/gate-sensitivity.md)、[reservation-ablation.md](evidence/reservation-ablation.md)、[binding-freshness.md](evidence/binding-freshness.md)、[lifecycle-evidence.md](evidence/lifecycle-evidence.md)、[hold-safe.md](evidence/hold-safe.md)、[deadline-queue.md](evidence/deadline-queue.md)、[telemetry-queue.md](evidence/telemetry-queue.md)、[duration-fairness.md](evidence/duration-fairness.md)、[integrated-stress.md](evidence/integrated-stress.md)、[contract-model-v3.md](evidence/contract-model-v3.md)、[lease-identity.md](evidence/lease-identity.md)、[slice-accounting.md](evidence/slice-accounting.md)、[strict-hard-end.md](evidence/strict-hard-end.md) 与 [controller-progress.md](evidence/controller-progress.md)。

Kubernetes 的术语沿用常规做法；HTTP 决策服务有两个入口：面向已持有卡片信息的控制器使用卡片协议，面向上游调度器使用 `/extender` 下的标准 kube-scheduler extender 协议。冻结历史的带标签 framework adapter 实现了 PreFilter 校验/缓存、Filter/Score/Reserve/PreBind/Unreserve 以及注入 CardSource 的 Bind 回调；它尚未在真实 kube-scheduler 集群运行，也不挂载设备。extender 不选择也不挂载设备。七环拆分是本项目的结构；贡献是形式化门控与带证据占用契约及诚实的单节点证据边界，不是新调度算法。

## 状态

历史清单（2026-12-21）：本表记录当时仓库中的组件。active 门控与租约范围之外的行均为冻结历史记录，不是当前要求；见 [项目范围](docs/scope.md)。

| 组件 | 状态 | 说明 |
|---|---|---|
| 参考核心与仿真 | stable | 确定性，无需集群 |
| 核心指标导出器（参考） | beta | 场景与 snapshot 来源；生产适配器替换它 |
| 插件核心 | beta | Filter、Score、Reserve、PreBind、Unreserve、Bind 回调 |
| HTTP 决策服务 | beta | 卡片协议的 filter、prioritize、抢占规划；不 bind |
| 准入服务 | beta | 单写者 journal 准入 HTTP API（`serve`）：可信快照校验、命名调用方/租户白名单、逐租约所有权、租户范围 `/status`、提交时新鲜度重查、创建与迁移 `request_id` 幂等及压缩墓碑、生命周期/回收/保留、有界操作超时与忙锁 503、有界轮转审计日志、备份/校验/恢复、Prometheus 指标与 Go 客户端/adapter 租约委托。active 路径要求正 max age/新鲜度以及活跃租约终态前的 Pod 消失加设备释放证据，容量只归还一次且活跃租约永不被定时回收。声明新鲜度、激活重校验/窗口、实测 slice 记账与 etcd 模式为冻结历史扩展；不提供 HA |
| 预约控制器 | beta | 嵌套模块单写者 `reservation-controller`：规划/hold/激活、hold 时创建精确 claim、开始时创建 Pod、崩溃接管与已提交窗口重放、Pod 感知生命周期与经 unprepare 等待的活跃取消、活跃 Pod 对应终态租约 fail-closed、隔离设备阻断复用、用户创建 Pod 引用预分配 claim 绑定、托管 Pod 非 root/只读安全上下文与 `activeDeadlineSeconds`、提醒/outbox SMTP、指标/`/readyz` 与可选认证 submit/cancel 端点；可选 Helm `reservationController` 组件（显式输入或 state-volume opt-in、fsGroup/非 root、可选 TLS、node-get RBAC、`allowedPodImages`、NetworkPolicy metrics 端口、条件化预约告警，以及 opt-in `holdSafePlanning`/`strictHardEnd` 控制器 flag）；可选 Helm `leaseController` 与 one-shot `placementController` 组件渲染控制器 Dockerfile、RBAC/只读安全上下文且默认关闭；仅合成/loopback 与合成 kind 证据（运行 `50708508718`），不声称 HA 或真实集群/GPU |
| 标准 kube-scheduler extender | beta | `/extender/{filter,prioritize,preempt}`；节点级，需要遥测快照；Kubernetes sidecar/overhead 转换与注解下限；不做设备挂载 |
| Gang 与抢占规划 | beta | 全有或全无事务放置；抢占规划器支持可选 Never/BestEffort 保护与最小运行时间窗口，注入钩子带回滚的事务执行器；本地 HTTP `policy/v1` Eviction client adapter（`httptest` 覆盖，另有一次合成单节点 kind smoke 运行 `50430233947`，见 [evidence/eviction-kind.md](evidence/eviction-kind.md)；不读 kubeconfig/service-account，无真实集群验证）；未接入真实集群 |
| 拓扑模型 | prototype（opt-in） | 严格校验调用方声明的 Node/Switch/Rack/Domain 层级与显式 PCIe/NVLink 链路，确定性过滤/整数排序，并提供显式 opt-in 碎片化/余量策略（零权重保持旧评分）；未接入默认评分，不做 fabric 发现或集合通信建模 |
| DRA driver（fixture） | prototype | `plugins/dra-driver`：Kubernetes 1.35 GA `resource.k8s.io/v1`/`dra.v1`、ResourceSlice、CDI、kubelet 注册；单/双节点 kind conformance；合成设备 |
| Partition planner | prototype | 只输出放置计划与 planner-only 布局/重分区规划（显式 in-use 保护）；DRA/CDI 未实现；不是发布镜像 |
| CLI 与 MCP | beta | 单一二进制，只读 MCP 工具、capacity audit 与单写者 journal `recover`/`serve` 命令 |
| 可观测性栈 | beta | Prometheus、Alertmanager、Grafana、文件遥测、runbook；Helm 两种模式都渲染共享 recording rules |
| 操作台 | 冻结 legacy | 独立 admin 端口，默认关闭；仅 legacy extender 模式，不属于 Helm `activeLoop`（后者拒绝 `admin.enabled`）；可选 ingest-only 遥测 token 与可选静态命名 `viewer`/`operator`/`ingest`/`admin` 身份；经浏览器测试的明暗/移动端/只读控制台，session-only token、非乐观部分 PUT、可选 `If-Match`/409、显式审计理由与旧/新值、非破坏性状态刷新、只读 `/admin/overview` 状态/access/form-policy、危险变更确认与收紧的静态资源安全头；默认进程内 runtime 配置、可选单写者文件化持久化（同主机 advisory lock 与 revision CAS）、兼容旧共享 admin token，无跨进程/多副本一致性或完整 RBAC |
| 遥测采集器 | beta | `telemetry collect` 支持 nvidia-smi CSV 与有界 Prometheus/DCGM HTTP 拉取；Helm DaemonSet；可选 ingest-only 管理员凭据；本地/CI kind e2e 检查 admin push 与 filter 路径；v0.0.8 镜像已发布到 ghcr.io |
| kube-scheduler adapter | alpha | tagged 适配器实现 PreFilter 校验/缓存、Kubernetes sidecar/overhead 转换及注解下限与各 hook（注入 CardSource），CI 测试；本地 Reserve 串行化、gang 预留事务化；可选 UUID/PCI 身份与节点别名、opt-in 拓扑策略、opt-in 严格 Card.Form 策略、opt-in 静态 ownership 强制与 opt-in live lease 水合；支持本地内存、HTTP 准入和直接 store-backed 租约模式（均有本地测试）；无真实集群运行或设备挂载 |
| 真实 GPU 集群 | 未开始 | 只有单卡锚点；不声称生产可用 |

> 历史缺口台账（2026-12-21）：[缺口台账](docs/operations/gap-register.md) 与 [评估](docs/architecture/assessment-2026-12.md) 作为历史记录保留，不是当前状态或 CI 要求；Kubernetes 1.35 依赖/kind/chart 矩阵已对齐并纳入 CI（G-66 已关闭）；G-97 已由 action/基础镜像 pin、无抑制 nested govulncheck 干净结果与 release 环境 reviewer 记录关闭；G-33 为 owner 接受的外部扫描限制（不声称安全认证）；G-26 为 in-progress：etcd 后端/`serve-etcd`/Helm render/直接 adapter 模式（含独立本地 real-etcd 集成模块）有本地测试（含本地 TLS listener），共享审计/备份恢复、owner 集群 TLS/ACL 与双副本等验证仍开放；G-98、G-99 已由接受的 ADR 0005 关闭（opt-in 保持库/opt-in；partition 保持 planner-only 且移出发布镜像列表）；G-100、G-101、G-105 仍开放；ADR 0009 记录本地 k3s 真 GPU 冒烟证据、本地 Eviction harness、单写者文件化 runtime config、可选 mTLS/节点范围 ingest、以及本地 real-etcd 故障证据与 RFC 0003 边界；ADR 0006 记录 2026-12-18 本地正确性/身份/拓扑策略/控制台/旧仓补充并新增 G-102–G-105；ADR 0007 记录可选严格 Card.Form 策略、最小化全量可见 live lease 水合与 DRA canonical 身份/静态所有权契约，关闭 G-102–G-104；ADR 0008 记录经浏览器验证的控制台修复/截图、静态命名 admin 角色、双边静态 ownership 强制、进程内按凭据限流、dense repeat/metadata sidecar 与默认路径 opt-in 守卫，G-100、G-101、G-105 仍因剩余边界（共享原子占用、持久化/多副本配置、真实集群/GPU 证据）保持开放；其余 owner 门控项目以台账为准；G-67 已由合成的 live-stack 运行证据关闭（[evidence/observability-live.md](evidence/observability-live.md)），G-93–G-96 关闭了第 6 轮核心、适配器、证据与 CI/发布加固。ADR 0010–0018 记录了其后的本地正确性/集成加固、预 live 收口、端到端流程审计与闭环批次（精确设备权威、共享放置/预约时间窗、可选 reservation-controller 运行时/Helm 组件、精确 selector 预分配/驱动接管、生命周期/崩溃恢复/隔离加固、chart 部署守卫与离线 `pkg/deviceprovider` 准备）；ADR 0019 记录形式化契约定位与离线证据范围；ADR 0020 记录 opt-in 严格执法细化与有界模型 v2（终态证据/两阶段驱逐、激活重校验、严格新鲜度/声明新鲜度、hold-safe 规划、strict hard-end；当时的历史默认）。ADR 0022 增加多副本 etcd 的 PDB/反亲和/拓扑分散渲染夹具、真实 etcd 自动 failover 与 snapshot restore drill、离线 provider profile/CDI 夹具、实验清单与字节级复现收口，以及 provider-profile-cdi/slice-accounting-e2e/controller-loop 新实验；均为本地证据。G-106 仍为 `in-progress`，等待框架运行时/自定义调度器一致性、真实 device provider/NVIDIA DRA 集成与 owner 门控真实环境证据，评估分数不变。

历史分支、发布与构建状态（2026-12-17）：`VERSION` 为 0.0.7，v0.0.7 已从 main 合并提交 `658851c` 以 annotated tag `v0.0.7` 发布为 GitHub Release（不推送 registry）。v0.0.6 仍为此前已发布版本。CI 文件固定 Go 1.27.5。required `ci gate` 运行 `build and test`、`repository guards` 与 `dco sign-off`；需要 Go 1.26 的嵌套 plugin、DRA 与 etcd 模块检查（`golang.org/x/net` v0.64.0）运行在非 required 的 `historical checks` job 与 `make verify-plugins` 中，`go 1.24+` 徽章只覆盖根模块（Go 1.24）。目标到代码/测试/证据的映射与 owner 决策作为历史记录保留在 [需求追溯矩阵](docs/architecture/requirements-traceability.md)。

## 为什么不是 X

| 项目 | 它做什么 | 本项目补什么 | 我们不说 |
|---|---|---|---|
| Volcano | 批处理流水线、gang、队列、vGPU 显存占比 | 绑定前对账、实测干扰、带证据的租约终态释放 | 不声称同负载胜过 Volcano |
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
