# gpu-reconcile-scheduler

> 先对账，再调度。

[![ci](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml)
[![go](https://img.shields.io/badge/go-1.27.5-00ADD8)](https://go.dev)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![status](https://img.shields.io/badge/status-research%20prototype-orange)](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/blob/dev/README.zh-CN.md#状态)

[English](README.md)

## 五分钟路径

先在[当前范围](#当前范围)与[形式化契约](docs/architecture/formal-contract.md)了解问题与契约，再通过
[贡献与证据映射](docs/architecture/contributions-and-evidence.md)查看六项机制、不变量与固定证据。
[产物评估指南](docs/artifact-evaluation.md)列出 `make verify`、演示、QR 解码与跨进程检查的精确命令和预期结果。
本地告警与面板边界见[告警](docs/operations/alerts.md)和[开放边界](docs/architecture/open-boundaries.md)。

## 当前范围

当前主张是单节点单 GPU 上的“绑定前实测门 + 带证据的终态租约”。契约为[形式化契约](docs/architecture/formal-contract.md)中的 C1-C3；[项目范围](docs/scope.md)与[证据矩阵](docs/scope.md#evidence-boundary)定义验证表面和证据类别。策略、预约、生产控制面与生产级 DRA/MIG 属于冻结历史；默认关闭的 ADR 0031/0032 合成实验与确定性核心库属于 active engineering 范围。

| 区域 | 当前状态 | 证据与边界 |
|---|---|---|
| active 门与终态租约 | active `extender` 拒绝禁用门和非正 max age。active `serve` 要求新鲜遥测与命名调用方，并且只有 Pod 消失加设备释放证据齐备后才让活跃租约进入终态。 | [形式化契约](docs/architecture/formal-contract.md) C1-C3；required CI 测试 |
| active 单节点闭环 | 可选 ADR 0027 与 ADR 0028 模式：只读 `/status` 与 `/live-leases`、带 `-require-lease` 的 live-lease 叠加、带 webhook 的 lease-gate controller，以及独立的 `evidence_observer` 角色。 | 确定性合成实验与 kind 功能冒烟；只验证接线，不是 claim-grade OOM 证据 |
| 多卡 DRA 实验 | 默认关闭的 ADR 0031 路径：单节点多卡、每 Pod 一卡、每卡一条活跃租约、exact DRA claim 与任意 Pod webhook/gate 登记。仅确定性模型、合成 kind spike 与本地多卡 API/UI 演示。 | [多卡流程](docs/architecture/multicard-flow.md)、[ADR 0031](docs/adr/0031-multicard-dra-claim-and-lease.md)、[模型实验](experiments/active-multicard/README.md)、[DRA spike](evidence/multicard-dra-spike.md)；不是真实多卡、NVIDIA DRA 或 claim-grade |
| 多节点与多可用区实验 | 默认关闭的 ADR 0032 扩展，限定在单集群内：共享的逐节点遥测目录、可选可用区筛选、无固定节点的 gate 对账，以及目录驱动的 observer 证据。 | [多节点流程](docs/architecture/multinode-flow.md)、[ADR 0032](docs/adr/0032-multinode-multizone-active-loop.md)、两节点合成 kind 运行 `test/e2e/multinode/run.sh`；不是真实多节点 GPU、NVIDIA DRA、HA、多集群或 claim-grade |
| 容量/配额总账核心 | 确定性 ADR 0033 核心库：复式记账、幂等、区域 epoch 与计划版本 fencing、借用/转移、补偿以及区域对账差异。 | [总账模型](docs/architecture/capacity-ledger.md)、[ADR 0033](docs/adr/0033-capacity-quota-ledger-and-regional-reconciliation.md)；仅确定性的内存库，不是已部署的全局总账或多集群能力 |
| 预填充/解码角色放置模型 | 确定性 ADR 0034 核心库：配对 prefill/decode gang 放置、KV 拓扑约束、角色组失败状态、证据门控整组释放与补偿策略。 | [角色放置](docs/architecture/role-placement.md)、[ADR 0034](docs/adr/0034-role-group-placement-and-lifecycle.md)；仅确定性库，不含推理运行时、KV 路由或性能声明 |
| 区域计划下发模型 | 确定性 ADR 0035 核心库：面向区域本地租约权威的带 fencing 计划下发、重复/丢结果重放、分区补偿与对账收敛。 | [区域计划](docs/architecture/regional-planning.md)、[ADR 0035](docs/adr/0035-regional-plan-delivery-and-convergence.md)；仅内存模型，不含已部署控制器、传输、存储或多集群能力 |
| 虚拟目录对账核心 | 确定性 ADR 0036 模型：合并声明与实测卡视图，处理 epoch/序号顺序、过期、身份/所有权冲突、可用容量、gap 与活跃租约差异；ADR 0037 增加只读 admission `GET /catalog` 与面板 `/catalog` 投影。 | [目录对账](docs/architecture/catalog-reconciliation.md)、[ADR 0036](docs/adr/0036-virtual-catalog-reconciliation.md)、[ADR 0037](docs/adr/0037-read-only-catalog-projection.md)；仅只读投影，不含遥测读取或准入决策变更 |
| 本地运维面板 | 默认关闭的 `panel` 子命令与可选 chart 组件，服务端持有 `read_only` token；GET 页面/API 展示 overview、leases、cards、可过滤的 catalog 对账、nodes/zones topology、components、audit events 与 Operations（API 审计加有界 CLI 日志），并支持可选本地 Basic RBAC（`viewer`/`operator`/`admin`）记录可见性。ADR 0041 增加唯一的窄面板写入口 `/alerts/confirm`：认证、角色/CSRF/同源校验、目标与模板预览、明确确认、幂等 dry-run outbox 与审计；ADR 0042 增加可选的独立访问审计、发送端本地时间窗口/并发限速与有界告警冷却/抑制策略；无 GPU/租约/配置写入，无真实飞书外发，未做集群 owner 验证。 | [本地面板](docs/operations/panel.md)、[ADR 0039](docs/adr/0039-read-only-operations-console-and-local-rbac.md)、[ADR 0041](docs/adr/0041-panel-alert-confirmation-endpoint.md)、[告警模板](docs/operations/alerts.md)；legacy `extender` 控制台保持冻结且独立 |
| 租约生命周期确定性实验 | 固定哈希 `active-lifecycle` 矩阵覆盖五态迁移、证据门控、重放/重启/压缩、并发终态完成、多卡/节点/zone 占用、DRA claim 失败回滚、角色组 hold/compensate 与账本 reserve/settle/release/compensate 守恒（`claim_grade=false`）。 | [生命周期实验](experiments/active-lifecycle/README.md)、[需求追踪](docs/architecture/requirements-traceability.md) |
| 确定性优化对比实验 | 固定哈希 `active-optimization` 用可计数工作单元比较 catalog 重复身份、操作过滤与账本幂等查询的 naive 扫描和索引结构，验证与生产结果等价，并包含性质测试与可选本地基准（`claim_grade=false`）。 | [优化实验](experiments/active-optimization/README.md)、[需求追踪](docs/architecture/requirements-traceability.md) |
| 打包 active 闭环与发布 | Helm `activeLoop` 是受支持安装方式。`v0.0.8` 已于 2026-12-30 发布，五个 GHCR 镜像包含四个 active-loop 镜像与冻结兼容镜像 `dra-driver`。`VERSION` 为 `0.0.9`（未发布候选）；发布仍需 owner 批准。 | [安装](docs/getting-started/install.md#active-loop-profile-activeloop)、[v0.0.8 发布记录](docs/operations/releases/v0.0.8.md)、[v0.0.9 草案](docs/operations/releases/v0.0.9.md)、[ADR 0029](docs/adr/0029-deployable-active-loop.md)、[ADR 0030](docs/adr/0030-release-assurance-and-active-loop-hardening.md) |
| claim-grade 单节点证据 | 尚未展示。Windows/WDDM 上的首次 collect 运行，以及 Windows/WDDM 与 WSL2 上的页写入探针都是平台性负结果。原生 Linux 阶段由 owner 门控且未运行。 | [单节点结果](experiments/single-node/RESULTS.md)、[证据矩阵](docs/scope.md#evidence-boundary) |
| 平台受限功能运行 | 一次 WSL2 lease-only 运行通过，`claim_grade=false`；其 preflight 与 k3s smoke 原始日志未归档，因此这些阶段无法独立审计。 | [平台受限归档](experiments/single-node/platform-limited/README.md) |
| required CI | 运行 active 包测试、active loopback 冒烟、单节点协议与 runner 测试、可观测性与面板检查、provenance 锁定、嵌套模块测试、chart 与镜像检查以及仓库守卫。 | [项目范围](docs/scope.md)；非 required 的历史检查复现冻结实验 |
| 冻结区域 | 策略实验、预约与批处理路径、操作台、生产级 DRA/MIG、生产级多节点/多集群、HA 与 Kustomize 不在 active 主张和 required CI 内；默认关闭的 ADR 0031/0032 合成实验仍属 active engineering。 | [冻结区域](docs/scope.md#frozen-areas)与[历史](#历史) |

工具链：根模块声明 Go 1.24；嵌套 `plugins/kube-scheduler`、`plugins/dra-driver`、`backends/etcd` 模块声明 Go 1.26；required CI 与容器镜像使用 Go 1.27.5。Go 徽章显示 CI 测试工具链，不是模块最低版本。

Kubernetes 按声明请求调度 GPU。卡上可能已有请求看不见的显存和算力占用。声明能过的 Pod，启动时仍可能失败；敏感任务可能落在吵闹邻居旁边；容量可能被一条没有终态的占用记录占着。

这个仓库把一条绑定前契约做成可执行机制：绑定前核验声明请求与实测状态，并给每次占用不可变的 allocation 身份和带证据终态的租约。冻结的历史归档还包含一个累计公平账本，其接入实验是已记录的负面结果；它不在 active 路径中，也不作为已证实的公平性收益。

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
| 绑定前实测门 | 样本缺失、陈旧或在未来，或实测空闲减余量低于请求，就拒绝这张卡。active `extender` 拒绝禁用门和非正 max age。 | `pkg/reconcile`、`pkg/feasibility` |
| 带证据的终态租约 | 每次绑定开一条带不可变 allocation、claim 与 Pod 身份和终态的租约。active 路径只有在 Pod 消失与设备释放证据齐备后才释放活跃租约，容量只归还一次，且活跃租约永不被定时回收。 | `pkg/lease`、`pkg/execute`、`pkg/admission` |
| 累计公平账本（冻结历史） | 按累计使用而不是某一瞬间份额分配；仅为库与实验路径，接入实验是负面结果。 | `pkg/ledger` |

评分不能覆盖硬约束。缺失、陈旧或在未来的实测样本只能拒绝、不能猜；评分与可行性的硬约束有回归测试。

active `extender` 拒绝 `-reconcile-enabled=false` 和 `-max-age <= 0`。active `serve` 要求新鲜遥测，并且只有 Pod 消失加设备释放证据齐备后才让活跃租约进入终态；容量只归还一次，活跃租约永不被定时回收。

[ADR 0027](docs/adr/0027-active-single-node-closed-loop.md) 与 [ADR 0028](docs/adr/0028-closed-loop-evidence-and-recovery.md) 的单节点闭环模式增加只读租约读取、带 `-require-lease` 的 live-lease 叠加、scheduling-gate controller，以及使用独立 `evidence_observer` 凭据的 observer。ADR 0028 增加有序终态证据、observer 恢复、统一严格路径与 gate-controller 前置条件。

[ADR 0029](docs/adr/0029-deployable-active-loop.md) 让闭环可部署。Helm `activeLoop` 是受支持安装方式，覆盖 digest 固定镜像、持久 journal 准入服务、严格 lease-aware extender、webhook 调度器登记的 lease-gate controller、独立 observer 与共享快照 collector；见 [Kubernetes 安装](docs/getting-started/install.md#active-loop-profile-activeloop)。

确定性合成功能实验见 [experiments/active-loop](experiments/active-loop/README.md)，kind 功能冒烟见 `test/e2e/active-loop/README.md`；二者都不是 OOM 或 claim-grade 证据。原生 Linux 闭环部署阶段预注册在 [experiments/single-node/README.md](experiments/single-node/README.md)，但由 owner 门控且尚未运行。

[ADR 0031](docs/adr/0031-multicard-dra-claim-and-lease.md) 与[多卡流程](docs/architecture/multicard-flow.md)定义默认关闭的多卡 DRA 实验：单节点多卡、每 Pod 一卡、每卡一条活跃租约、exact claim 绑定与任意 Pod webhook/gate 登记。

[ADR 0032](docs/adr/0032-multinode-multizone-active-loop.md) 与[多节点流程](docs/architecture/multinode-flow.md)将其默认关闭地扩展到单集群多节点与多可用区。DRA（`resource.k8s.io/v1`）是卡级强制执行的前提。确定性[模型实验](experiments/active-multicard/README.md)、[合成 kind spike](evidence/multicard-dra-spike.md)、两节点合成运行与本地 loopback [运维面板](docs/operations/panel.md)演示不验证真实多卡或多节点硬件、NVIDIA DRA、集群部署或 claim-grade 行为。

单写者 `serve` 准入服务持久化 journal 租约。它在任何租约状态或 journal revision 变化前拒绝无效 scheduled window，将解析到终态租约的幂等 create 重放明确报告，并在 lease status 视图中保留 `pod_bound_millis`，使 bound-pending 超时使用绑定时间。默认 extender 不创建租约，也不消费账本。参考仿真器和 exporter 仍承载冻结历史的租约、回收与账本演示。

### 冻结的历史集成

本地 `flow` 命令、预约控制器、DRA driver、可观测性记录和操作台作为 v0.0.8 之前的历史保留，不在 active 范围与 required CI 主张内。操作台是冻结的 legacy `extender` 模式工具；Helm `activeLoop` 拒绝 `admin.enabled`，因此 active 部署使用 Prometheus/Grafana、`/readyz`、`/metrics` 与 CLI 只读诊断。

| 冻结区域 | 历史记录 |
|---|---|
| 本地全流程闭环 | [端到端流程审计](docs/architecture/end-to-end-flow.md)、[ADR 0012](docs/adr/0012-end-to-end-closure.md)、[evidence/full-flow-local.md](evidence/full-flow-local.md) |
| 预约控制器 | [reservation-controller-local.md](evidence/reservation-controller-local.md)、[reservation-runtime-local.md](evidence/reservation-runtime-local.md)、[ADR 0017](docs/adr/0017-allocation-identity-runtime-controller-and-occupancy.md) 至 [ADR 0026](docs/adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md) |
| 设备 provider 与 DRA 准备 | `pkg/deviceprovider` 是离线 provider 中立清单契约与解析器，带合成 profile 与 CDI 夹具校验；不是 NVML、NVIDIA DRA 或真实 CDI runtime。 |
| 发布与缺口记录 | [v0.0.8 发布记录](docs/operations/releases/v0.0.8.md)、[缺口台账](docs/operations/gap-register.md)、[评估](docs/architecture/assessment-2026-12.md) |

更早的状态表和完整冻结集成叙述已迁至[需求追溯归档](docs/architecture/requirements-traceability-archive.md)，并保留在 git 历史中。

## 60 秒证明

```bash
git clone https://github.com/xingchenmengguichu/gpu-reconcile-scheduler.git
cd gpu-reconcile-scheduler
make demo
```

demo 跑五个确定性合成场景和一次硬件锚点算术重放，不需要 GPU 或集群，也不是真实集群或生产测量。下面这张记分卡把输出翻译成每个场景回答的问题：

| 问题 | 基线 | 加入闭环 | 变化意味着什么 |
|---|---|---|---|
| 第一轮能启动多少 Pod？ | 8 个里的 4 个 | 8 个里的 0 个 | 同样 4 张卡、8 个 Pod、同一释放点和同一重试预算。常规路径按声明直接绑定；对账门等占用释放后才绑定。 |
| 多少 Pod 在实测启动检查中失败？ | 4 个 | 0 个 | 常规路径绑定了 4 个启动不了的 Pod；对账门避免了这 4 次失败。两条路径最终都启动 8/8，收益是更少失败启动，不是更多最终放置。 |
| 多少敏感 Pod 被隔离到安静的卡？ | 8 个里的 0 个 | 8 个里的 8 个 | 常规路径混放敏感与吵闹 Pod；评分把敏感 Pod 移到安静的卡。 |
| 历史定时回收：收回多少容量？ | 租约继续占用 | 收回 2 GiB | 保留的冻结旧版场景：一条 2 GiB 租约空闲 10 秒，旧定时路径让它过期。这不是 active 租约语义；active 路径要求 Pod 消失与设备释放证据，且永不回收活跃租约。 |
| 离目标份额多远？ | 8.33 pp | 1.67 pp | 冻结历史的固定 12 轮 trace count-only 演示（不是 duration-aware 或 active 路径公平性收益；`ledger-wiring` 实验是已记录负面结果）；越低越好。 |

在同样的模拟卡上，门控消除了 4 次本可避免的启动失败，并把所有 8 个敏感 Pod 隔离。2 GiB 定时回收行和 count-only 账本行是保留的冻结历史演示，不是 active 租约或公平性主张。两条路径最终都放置 8/8；门控用等待换取零失败启动。

预注册的 `ledger-wiring` 实验发现加权账本在其活跃占用指标上比 FIFO 更差。每条场景输出都由 demo 打印；回收行复现冻结的旧定时路径，active 契约不会定时回收活跃租约。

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

demo 使用小的确定性输入。它不复现早期研究归档里的更大受控矩阵；那些历史数字不是本仓库产出的证据。

每个证据页都写明设置、结果和边界。重复数字前先读 [evidence/README.md](evidence/README.md)。

## 贡献边界：什么是新的，什么不是

最近邻工作已经识别了相邻问题：No Capacity Resurrection（arXiv:2612.26410）为 Kubernetes DRA 定义了 allocation non-reinterpretation 与 information-loss monotonicity；duration-aware GPU-time accounting 和 Kueue 学习增强准入也是活跃方向。本仓库不声称首次识别声明-实测或记账缺口，不声称新调度算法，也不声称对上游系统的同负载胜利。文献核验与契约差异见 [related-work.md](docs/comparisons/related-work.md) 和 [formal-contract.md](docs/architecture/formal-contract.md)。

1. **绑定前实测门，而非监控指标。** 样本缺失、陈旧或在未来，或实测空闲低于请求加余量时，绑定前直接拒绝这张卡；评分不能越过硬约束。active `extender` 拒绝禁用门和非正 max age；active 门读实测通道，feasibility 检查声明通道；未配置 allocator 声明视图时 gap 为零。声明新鲜度与跨通道信任检查是冻结历史扩展。（`pkg/reconcile`、`pkg/feasibility`、`pkg/extender`、`pkg/admission`）
2. **占用是带证据终态的契约。** 每次绑定或预约创建带不可变 allocation/claim/Pod 身份的五态租约。active 路径下活跃租约只有在 Pod 消失与设备释放证据齐备后才终止，容量只归还一次，终态吸收且永不被定时回收。active `serve` 强制终态证据；旧兼容入口是冻结历史。其余预约、抢占与 DRA 为冻结历史扩展。（`pkg/lease`、`pkg/execute`、`pkg/admission`）
3. **可复现的 active 证据边界。** active 贡献是门控与带证据占用契约在同一参考实现里的闭合，并配以证明草图与明确边界。它不是机器证明、生产调度器、DRA/MIG 系统、HA 部署或集群级测量。[范围矩阵](docs/scope.md#evidence-boundary) 区分确定性核心与模型检查、确定性合成 active-loop、kind 功能接线、WSL2 平台受限检查（`claim_grade=false`）与原生 Linux owner 门控证据。

active 实证证据是预注册单节点协议及其已登记的原生 Linux 运行；见 [单节点结果](experiments/single-node/RESULTS.md) 与 [形式化契约](docs/architecture/formal-contract.md)。确定性 active-loop 实验与 kind 冒烟只验证接线。

首次 collect 在 WDDM 上未观察到实际分配失败，因此门的实际效果仍是平台性负结果。此后的页写入探针在 Windows/WDDM 与 WSL2 上仍然超额承诺内存并失败于平台有效性门，因此 claim-grade 失败实验需要原生 Linux 单 GPU 主机；集群阶段与原生闭环部署阶段均未运行。

冻结历史证据页与有界模型仅作为记录保留，不是 active 主张或 required CI 范围：[contract-model.md](evidence/contract-model.md)、[contract-model-v2.md](evidence/contract-model-v2.md)、[gap-sweep.md](evidence/gap-sweep.md)、[recovery-comparison.md](evidence/recovery-comparison.md)、[gate-sensitivity.md](evidence/gate-sensitivity.md)、[reservation-ablation.md](evidence/reservation-ablation.md)、[binding-freshness.md](evidence/binding-freshness.md)、[lifecycle-evidence.md](evidence/lifecycle-evidence.md)、[hold-safe.md](evidence/hold-safe.md)、[deadline-queue.md](evidence/deadline-queue.md)、[telemetry-queue.md](evidence/telemetry-queue.md)、[duration-fairness.md](evidence/duration-fairness.md)、[integrated-stress.md](evidence/integrated-stress.md)、[contract-model-v3.md](evidence/contract-model-v3.md)、[lease-identity.md](evidence/lease-identity.md)、[slice-accounting.md](evidence/slice-accounting.md)、[strict-hard-end.md](evidence/strict-hard-end.md) 与 [controller-progress.md](evidence/controller-progress.md)。

Kubernetes 的术语沿用常规做法；HTTP 决策服务有两个入口：面向已持有卡片信息的控制器使用卡片协议，面向上游调度器使用 `/extender` 下的标准 kube-scheduler extender 协议。冻结历史的带标签 framework adapter 实现了 PreFilter、Filter、Score、Reserve、PreBind、Unreserve 与注入 CardSource 的 Bind；它尚未在真实 kube-scheduler 集群运行，也不挂载设备。extender 不选择也不挂载设备。

七环拆分是本项目的结构；贡献是形式化门控与带证据占用契约及诚实的单节点证据边界，不是新调度算法。

## 状态

| 组件 | 当前状态 |
|---|---|
| 参考核心与仿真 | Stable；确定性；无需集群 |
| HTTP 决策服务与 extender | Beta；卡片协议与 `/extender/{filter,prioritize,preempt}`；active 路径强制要求门 |
| 准入服务（`serve`） | Beta；单写者 journal API、严格遥测、命名调用方与带证据活跃租约终态化 |
| active 单节点闭环 | 可选；Helm `activeLoop` 受支持；kind 功能接线通过；原生 Linux 部署阶段由 owner 门控且未运行 |
| 遥测采集器 | Beta；nvidia-smi CSV 与有界 Prometheus/DCGM 拉取；v0.0.8 镜像已发布到 `ghcr.io` |
| 发布与镜像 | `VERSION` 为 `0.0.9`（未发布候选）；v0.0.8 GitHub Release 与五个 GHCR 镜像于 2026-12-30 发布；0.0.9 的 tag、Release 与镜像发布仍需 owner 批准 |
| 操作台、预约控制器、DRA driver、partition planner 与策略库 | 冻结历史或可选的库表面；不属于 active 主张 |
| 真实 GPU 集群与 claim-grade 启动失败 | 未运行；单节点 collect 运行是平台性负结果；需要原生 Linux 主机 |

2026-12-17 与 2026-12-21 的历史状态记录保存在[需求追溯归档](docs/architecture/requirements-traceability-archive.md)与 [ROADMAP.md](ROADMAP.md) 中。当前状态以本表、[项目范围](docs/scope.md)与[需求追溯](docs/architecture/requirements-traceability.md)为准。

## 历史

- [当前需求追溯](docs/architecture/requirements-traceability.md)与[归档](docs/architecture/requirements-traceability-archive.md)
- [历史路线图](ROADMAP.md)
- [缺口台账](docs/operations/gap-register.md)与[评估](docs/architecture/assessment-2026-12.md)
- [v0.0.8 发布记录](docs/operations/releases/v0.0.8.md)
- [证据索引](evidence/README.md)与[更新日志](CHANGELOG.md)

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
| `plugins/` | 适配器产物：DRA driver、partition planner 与 kube-scheduler adapter |
| `deploy/`、`test/`、`hack/` | 部署资产、测试与校验脚本 |
| `docs/`、`evidence/` | 文档站与每个公开结论一页的证据 |

`pkg/` 是公开库表面，不是应用分层。逐包职责、稳定性与新增代码规则见 [仓库结构](docs/architecture/repository-layout.md)。

## 文档

- [快速开始](docs/getting-started/quickstart.md)
- [仓库结构](docs/architecture/repository-layout.md)
- [第一性原理](docs/architecture/first-principles.md)
- [接口](docs/interfaces/README.md)
- [证据](evidence/README.md)
- [设计评审](docs/architecture/design-review.md)
- [设计与证据总览](docs/architecture/design-implementation-and-evidence.md)
- [论文完整性与拷问](docs/architecture/thesis-completeness-and-interrogation-2026-12.md)
- [需求追溯](docs/architecture/requirements-traceability.md)
- [贡献与闭环](docs/architecture/contribution-and-closure.md)
- [评估](docs/architecture/assessment-2026-12.md) · [缺口台账](docs/operations/gap-register.md)
- [上游对比](docs/comparisons/upstream.md)
- [运维](docs/operations/README.md)
- [本地测试](docs/operations/local-testing.md)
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
