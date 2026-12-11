# gpu-reconcile-scheduler

> 先对账，再调度。

[![build](https://img.shields.io/badge/build-passing-brightgreen)](#)
[![go](https://img.shields.io/badge/go-1.24-00ADD8)](https://go.dev)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![status](https://img.shields.io/badge/status-research%20prototype-orange)](#status)

Kubernetes 把 GPU 当标量。调度器相信声明请求，但卡上可能已经有未声明的显存和算力占用。这个缺口带来四类真实损失：启动 OOM、邻居干扰、碎片拒绝、空占。

本项目把“对账”变成调度的第一步：绑定前比较声明与实测，检查硬约束，给候选打分，原子执行，并让每一次占用都有终态。

```mermaid
flowchart LR
  O[Observe<br/>双轨目录] --> R[Reconcile<br/>声明 vs 实测]
  R --> F[Feasibility<br/>形态 / 切片 / 显存]
  F --> S[Score<br/>干扰 / 对账]
  S --> E[Execute<br/>绑定 / 整组 / 拆分]
  E --> C[Reclaim<br/>租约 / 空占 / 抢占]
  C --> V[Evaluate<br/>指标 / 审计]
  V --> O
```

## 改了什么

| 改进 | 之前 | 之后 | 位置 |
|---|---|---|---|
| 绑定前对账 | 声明够、实测不够 → 启动失败 | 绑定前拦截；受控场景启动失败 8.7 → 0 | [evidence/reconcile-gate.md](evidence/reconcile-gate.md) |
| 双轨目录 | 只有声明账本 | 声明 + 实测；真实单卡 gap 1088 + H MiB | [evidence/real-gap-anchor.md](evidence/real-gap-anchor.md) |
| 干扰感知评分 | 只看显存与卡数 | 邻居实测进评分；完成 8/16 → 16/16 | [evidence/interference-placement.md](evidence/interference-placement.md) |
| 租约占用 | 占用没有终态 | 五态租约 + 回收；空占 26.9% → 0 | [evidence/idle-reclaim.md](evidence/idle-reclaim.md) |
| 累计公平账本 | 瞬时份额，偏差 9.51pp | 累计账本，偏差 1.19pp、完成 +29% | [evidence/governance-ledger.md](evidence/governance-ledger.md) |
| 跨通道信任 | 单通道可伪造 | 四型攻击 20/20 → 0/20，诚实 80/80 | [evidence/trust-check.md](evidence/trust-check.md) |

表中的数字来自研究矩阵。仓库内的参考 demo 在小规模确定性场景上复现同一机制；每个 evidence 页面同时给出参考数字与研究数字，完整矩阵在私有研究档案中。

## 跑起来

```bash
git clone https://github.com/xingchenmengguichu/gpu-reconcile-scheduler.git
cd gpu-reconcile-scheduler
make demo
```

预期输出（节选）：

```text
scenario=reconcile-gate  stock=4/8  reconcile=8/8  startup_failures=4->0
scenario=interference    stock=0/8  aware=8/8
scenario=ledger          instantaneous=9.51pp  cumulative=1.19pp
scenario=real-gap        H=0..6144  gap=1088+H  spearman=1.0
```

## 状态

| 组件 | 状态 | 说明 |
|---|---|---|
| 仿真 / 参考核心 | stable | 确定性，无需集群 |
| HTTP extender | beta | filter / prioritize / preempt，不 bind |
| kube-scheduler 插件 | scaffold | Filter/Score 接口；实现待补；无 Reserve/PreBind/Bind |
| 真实 GPU 集群 | 未开始 | 只有单卡锚点；不声称生产 |

## 为什么不是 X

| 项目 | 它做什么 | 本项目补什么 | 我们不说 |
|---|---|---|---|
| Volcano | 批处理流水线、gang、队列、vGPU 显存占比 | 绑定前对账、实测干扰、租约回收 | 不声称同负载胜过 Volcano |
| Kueue | 配额准入、cohort 借用 | 配额层下的设备级可行性与对账 | 不替代 Kueue |
| KAI | 分数卡、整理 | 对账优先的准入与占用终态 | 不声称整理更强 |
| HAMi | extender、按 Pod 设备权重 | 声明/实测差、陈旧遥测、租约终态 | 不声称兼容 HAMi 或胜出 |

## 文档

- [快速开始](docs/getting-started/quickstart.md)
- [架构](docs/architecture/overview.md)
- [接口](docs/interfaces/README.md)
- [证据](evidence/README.md)
- [上游对比](docs/comparisons/upstream.md)
- [运维](docs/operations/README.md)
- [贡献](CONTRIBUTING.md)

## 贡献

先读 [CONTRIBUTING.md](CONTRIBUTING.md) 和 [AGENTS.md](AGENTS.md)。简短版：小 PR、行为变更带测试、Conventional Commits、DCO 签名、不使用难懂缩写。

## 许可证

Apache-2.0。见 [LICENSE](LICENSE) 与 [NOTICE](NOTICE)。
