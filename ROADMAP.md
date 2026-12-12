# Roadmap

This roadmap is directional, not a commitment. Items move when tests, evidence, and review exist.

## Where the project is

| Component | State | Note |
|---|---|---|
| Reference core and simulator | Stable | Deterministic; no cluster required |
| HTTP extender | Beta | Filter, prioritize, preempt; no bind |
| kube-scheduler plugin | Alpha | Filter and Score hooks are stubs; no Reserve, PreBind, or Bind |
| Real GPU validation | Single-card anchor | No production or multi-node claim |

## Now

- Keep the seven interfaces narrow and the core dependency-free.
- Keep the demo deterministic and every evidence number reproducible.
- Keep the pre-bind gate's margin, sample age, and reason codes covered by tests.
- Keep the lease lifecycle's terminal transitions and reclaim covered by tests.
- Improve the cumulative ledger and the interference score with tests, not new defaults.
- Keep [evidence/boundaries.md](evidence/boundaries.md) in sync with every claim.

## Next

- Gang execution: all members or none, with rollback on partial bind. A feature gate will land with the implementation.
- Split placement: per-slice feasibility and memory accounting. A feature gate will land with the implementation.
- Defragmentation: a dry-run mode and an audit trail. A feature gate will land with the implementation.
- A telemetry adapter layer that records freshness and rejects unknown sources.
- kube-scheduler plugin work: Reserve, PreBind, Bind, and timeout behavior.
- Extender work: consistent failure responses, preemption hints, and request limits.

## Later

- Multi-node real-GPU experiments with recorded configurations and failure injections.
- A reclaim controller that survives process restart without losing capacity.
- A benchmark harness that compares mechanisms on the same workload. Until such a harness exists, this project makes no throughput or win claims against another scheduler.
- Production hardening: leader election, persistence, upgrade safety, and an operational runbook.

## Research questions

- How much declared-versus-measured gap appears across GPU models and sharing forms?
- Which interference signals predict completion, and which only correlate with memory use?
- When does a cumulative ledger beat an instantaneous share on the same arrivals?
- Which cross-channel checks catch forged telemetry without rejecting honest nodes?
- How should a lease expire when the workload runtime stops reporting?

## Out of scope

- Replacing kube-scheduler.
- A raw throughput leaderboard.
- Claims about production clusters, real OOM rates, or a same-workload win over Volcano, Kueue, KAI, or HAMi.
- Proprietary hardware or a closed telemetry format.

## How items enter the roadmap

Open an issue with the `roadmap` label. A large item needs an RFC that states the problem, the failure mode, the experiment, and the evidence it will produce. Accepted items update this page and the issue. Rejected items stay closed with a reason.
