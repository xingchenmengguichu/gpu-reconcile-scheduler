# gpu-reconcile-scheduler

> 先对账，再调度。

[![ci](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/actions/workflows/ci.yml)
[![go](https://img.shields.io/badge/go-1.24-00ADD8)](https://go.dev)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![status](https://img.shields.io/badge/status-research%20prototype-orange)](#状态)

Kubernetes 按声明请求调度 GPU。卡上可能已有请求看不见的显存和算力占用。声明能过的 Pod，启动时仍可能失败；敏感任务可能落在吵闹邻居旁边；容量可能被一条没有终态的占用记录占着。

这个仓库把“对账”做成调度阶段：绑定前比较声明与实测，拒绝设备实际满足不了的卡，让每次占用都有带终态的租约，并按整个运行周期而不是某一瞬间计算公平。

![调度闭环](docs/assets/loop.zh-CN.svg)

参考 demo：放置 `4/8 → 8/8`，敏感完成 `0/8 → 8/8`，空占租约 `1 → 0`，份额偏差 `8.33 → 1.67 pp`。

## 一张卡上的失败

一张 24 GiB 的卡声明 20 GiB 空闲。一个 Kubernetes 之外的进程占了 9 GiB，设备实测只剩 11 GiB。一个 12 GiB 的 Pod 能通过声明检查。没有对账门时，调度器把它绑上去，容器启动即失败。

![一张卡，两套视图](docs/assets/gap.zh-CN.svg)

有对账门时：

```text
实测 11 GiB − 余量 0.5 GiB = 10.5 GiB < 请求 12 GiB  → 拒绝
```

Pod 等待。占用释放后，同一个 Pod 被接纳。闭环的其余部分，是让这个决定一致、可审计、可恢复。

## 改了什么

| 损失 | 闭环做什么 | 参考 demo（`make demo`） | 受控实验 | 证据 |
|---|---|---|---|---|
| 启动失败 | 绑定前对账实测空闲显存；陈旧遥测直接拒绝 | `stock_placed=4/8` → 占用释放后 `reconcile_placed=8/8` | 每轮平均启动失败 `8.7 → 0` | [reconcile-gate](evidence/reconcile-gate.md) |
| 邻居干扰 | 用实测邻居负载给可行卡打分 | 敏感 Pod 完成 `0/8 → 8/8` | 完成 `8/16 → 16/16` | [interference](evidence/interference-placement.md) |
| 空占 | 租约进入终态；回收时归还容量 | `active_before=1 reclaimed=1 free_mib=6144->8192` | 空占 `26.9% → 0` | [idle-reclaim](evidence/idle-reclaim.md) |
| 记账不公 | 用累计账本替代瞬时份额 | 最大偏差 `8.33 pp → 1.67 pp` | `9.51 → 1.19 pp`，完成 `+29%` | [ledger](evidence/governance-ledger.md) |
| 声明/实测差 | 双轨目录同时保留两套视图 | 扫描范围内 `gap = 1088 + H MiB` | 真机锚点，Spearman `1.0` | [real-gap](evidence/real-gap-anchor.md) |

第一行里，卡、Pod、负载都没有变。对账门只改了决策时点和等待策略，结果从放下 4 个变成放下 8 个。

两列结果来自不同输入。demo 是确定性的，在本仓库直接运行；受控实验是头条数字背后的研究矩阵。两者不平均、不互相换算；每个证据页同时写明两者。

跨通道信任目前只有受控结果、没有 demo：四类攻击 `20/20 → 0/20`，诚实请求 `80/80`。见 [trust-check](evidence/trust-check.md)。

## 跑出证据

```bash
git clone https://github.com/xingchenmengguichu/gpu-reconcile-scheduler.git
cd gpu-reconcile-scheduler
make demo
```

```text
scenario=reconcile-gate stock_placed=4/8 stock_unplaced=4 reconcile_placed=8/8 reconcile_unplaced=0
scenario=interference stock_sensitive=0/8 aware_sensitive=8/8
scenario=reclaim active_before=1 reclaimed=1 free_mib=6144->8192
scenario=ledger instantaneous=8.33pp cumulative=1.67pp
scenario=real-gap H=0..6144 gap=1088+H spearman=1.0
```

`real-gap` 还会按隐藏占用逐行打印，从 `H=0MiB gap=1088MiB` 到 `H=6144MiB gap=7232MiB`。

| 输出行 | 场景 | 说明 |
|---|---|---|
| `reconcile-gate` | 4 张卡、8 个 Pod，每个 3.7 GiB；声明 8 GiB、实测 4 GiB；余量 0.5 GiB | 常规路径放下 4 个；对账门等占用释放后放下 8 个 |
| `interference` | 2 张卡、16 个 Pod，一半敏感 | 常规路径混放；评分把敏感 Pod 留在安静的卡上 |
| `reclaim` | 一条 2 GiB 租约，空闲 10 秒 | 回收让租约过期并归还 2 GiB |
| `ledger` | 固定 12 轮需求序列，3 个租户 | 陈旧样本份额 vs 累计份额 |
| `real-gap` | 单卡锚点的算术重放 | 声明减实测 = 1088 + H MiB |

## 七环各自回答一个问题

| 阶段 | 问题 | 代码 | 失败响应 |
|---|---|---|---|
| 观测 | 声明和实测此刻各是什么？ | `pkg/directory` | 标记陈旧；对账门拒绝 |
| 对账 | 实测卡能否满足请求加余量？ | `pkg/reconcile` | 带原因拒绝该卡 |
| 可行性 | 请求是否满足形态、切片、声明显存？ | `pkg/feasibility` | 跳过该卡 |
| 评分 | 哪张可行卡是更好的邻居？ | `pkg/scoring` | 确定性 tie-break |
| 执行 | 绑定 Pod 并开租约 | `pkg/execute` | 回滚；半绑定是缺陷 |
| 回收 | 活跃租约还有工作吗？ | `pkg/lease`、`pkg/execute` | 过期并归还容量 |
| 评估 | 发生了什么，能否重放？ | `pkg/evaluate` | 保留审计事件 |

顺序是契约：评分不能覆盖硬约束，陈旧卡只能拒绝、不能猜。

## 真正新增的是什么

1. **对账是准入规则，不是指标。** 对账门读取实测空闲显存，减去余量，绑定前拒绝。声明够，不等于真的够。（`pkg/reconcile`）
2. **占用是有终态的契约。** 租约带 owner、放置、开始时间和唯一出口。回收在同一个操作里归还容量，过期租约不能继续占着显存。（`pkg/lease`、`pkg/execute`）
3. **公平按整个运行周期记账。** 累计账本消除了“等下一轮就重新开始”的瞬时份额重置。（`pkg/ledger`）

Kubernetes 的术语、extender 和插件接口是常规做法；七环拆分是本项目的结构。贡献是对账门和占用契约，不是新调度算法。

## 状态

| 组件 | 状态 | 说明 |
|---|---|---|
| 参考核心与仿真 | stable | 确定性，无需集群 |
| 核心指标导出器（参考） | stable | 确定性场景；生产适配器替换它 |
| HTTP extender | beta | filter、prioritize、preempt；不 bind |
| kube-scheduler 插件 | scaffold | Filter/Score 桩；无 Reserve、PreBind、Bind |
| 真实 GPU 集群 | 未开始 | 只有单卡锚点；不声称生产可用 |

## 为什么不是 X

| 项目 | 它做什么 | 本项目补什么 | 我们不说 |
|---|---|---|---|
| Volcano | 批处理流水线、gang、队列、vGPU 显存占比 | 绑定前对账、实测干扰、租约回收 | 不声称同负载胜过 Volcano |
| Kueue | 配额准入、cohort 借用 | 配额层下的设备级可行性与对账 | 不替代 Kueue |
| KAI | 分数卡、整理 | 对账优先的准入与占用终态 | 不声称整理更强 |
| HAMi | extender、按 Pod 设备权重 | 声明/实测差、陈旧遥测、租约终态 | 不声称兼容 HAMi 或胜出 |

## 文档

- [快速开始](docs/getting-started/quickstart.md)
- [第一性原理](docs/architecture/first-principles.md)
- [接口](docs/interfaces/README.md)
- [证据](evidence/README.md)
- [设计拷问](docs/architecture/design-review.md)
- [上游对比](docs/comparisons/upstream.md)
- [运维](docs/operations/README.md)
- [指标](docs/operations/metrics.md) · [面板](deploy/dashboards/README.md)
- [安全](docs/security/threat-model.md)
- [贡献](CONTRIBUTING.md) · [评审指南](docs/contributing/review.md)

## 贡献

先读 [CONTRIBUTING.md](CONTRIBUTING.md)、[评审指南](docs/contributing/review.md) 和 [AGENTS.md](AGENTS.md)。简短版：小 PR、行为变更带测试、Conventional Commits、DCO 签名、不使用难懂缩写。

## 许可证

Apache-2.0。见 [LICENSE](LICENSE) 与 [NOTICE](NOTICE)。
