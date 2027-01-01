# Deterministic lease lifecycle state-machine experiment

> Status: deterministic lifecycle model; last updated: 2027-01-01.
>
> This experiment exercises the production lease manager, journal store,
> role-group lifecycle, and capacity-ledger coordinator over the five lease
> states. It is deterministic local model evidence (`claim_grade=false`), not
> a real GPU, scheduler, DRA, or native Linux result.

## Question

Do all five lease states (`pending`, `active`, `released`, `expired`,
`failed`) enforce the same accepted/rejected transition matrix, evidence gate,
terminal absorption, replay/restart semantics, and exactly-once capacity return
across single-host, multi-card/node/zone, DRA claim rollback, and cross-model
lifecycles?

## Fixed inputs

| Input | Value |
|---|---|
| Seed | `20270101` |
| Logical clock | `1000`, `1200`, `1300`, `1400`, `2500`, `3000`, `5000`, `15000` ms |
| Card | `node-a/card-0`, time slice, 4 slices, 8192 MiB, declared/measured sample at `900` ms |
| Pod | `pod-<uid>`, one slice, 1024 MiB, tenant `tenant-a` |
| Evidence | both `PodGone` and `DeviceReleased` true; ordered timestamps; max age `1000` ms in the evidence-gate scenario |
| Store | real `lease.OpenActiveStore` JSON journal in a temporary directory per scenario |
| Role group | one prefill/decode pair on distinct cards, `hold-for-operator` policy |
| Ledger region | `region-a`, 2 cards / 2048 MiB, tenant quota 2 cards / 2048 MiB |
| Multi-card scope | 3 cards across 2 nodes and 2 zones (`node-a/0`, `node-a/1`, `node-b/0`), DRA claim identities, catalog projection |
| DRA rollback scope | 4 negative arms (`claim_create_failed`, `activation_failed`, `bind_conflict`, `duplicate_claim`) on one local JSON store per arm |

No wall-clock value, host path, or host identity enters the pinned CSV or
summary. Store scenarios remove their temporary directories before exit.

## Covered scenarios

| Scenario | Cases | Required result |
|---|---|---|
| `transition_matrix` | 6 source states (`pending_unbound`, `pending_bound`, `active`, `released`, `expired`, `failed`) x 5 operations (`activate`, `complete`, `abort`, `reclaim`, `heartbeat`) | Only legal transitions are accepted; attempted transitions leave state and history valid; terminal states reject every mutation; active leases are never timer-reclaimed |
| `evidence_gate` | Valid evidence, missing `pod_gone`, missing `device_released`, future timestamp, stale evidence, wrong lease/pod/card identity, reversed order, missing ordered timestamps, duplicate terminal attempt | Missing or invalid evidence is rejected with state and capacity preserved; valid evidence releases once, returns 1024 MiB exactly once, and a duplicate terminal attempt is rejected without another capacity return |
| `replay_restart_compaction` | Reserve/bind/activate replay, active journal reopen, evidence persistence, live lease preservation during compaction, compacted request replay | Activation replay is idempotent; restart preserves terminal state, history, evidence, and strict policy; compaction removes only the old terminal lease and rejects its request ID with `ErrRequestCompacted` |
| `concurrent_terminal` | Eight concurrent `CompleteWithEvidence` calls on one active lease through the real store | Exactly one caller succeeds, seven fail, the lease ends `released` with a valid three-entry history, and capacity returns once |
| `role_group_and_ledger` | PD group activation, half evidence, all evidence under hold policy, compensation replay/terminal rejection; ledger reserve/settle/release and reserve/compensate replay and conservation | Half-group capacity is never released; hold policy requires compensation; compensation and ledger settlement/release are idempotent where specified; ledger balances conserve capacity and quota after release and compensation |
| `multicard_node_zone` | 3 DRA-claim leases on 2 nodes and 2 zones, catalog reconciliation before/after one card release, duplicate release rejection, restart | Each card has its own lease and catalog occupancy; releasing one card returns exactly 1024 MiB and leaves two active leases untouched; zone/node entries and restart state survive |
| `dra_claim_failure_rollback` | Claim creation failure, activation failure without Pod UID, conflicting bind, and duplicate claim reservation, each followed by rollback and a card probe | Failed DRA setup is aborted to failed state with valid history, no live lease remains, and the card is selectable again; duplicate claim and bind conflicts fail closed |

## Pinned outputs

`active-lifecycle.csv` has one row per scenario, case, and metric with
`evidence_class=deterministic_lifecycle`; `summary.txt` records the seed,
counts, failure total, CSV digest, repeat match, and criteria. Both are
generated twice in process and required to be byte-identical. The package
test pins their SHA-256 digests:

- `active-lifecycle.csv`: `617e9637ad1d29f24066c52d3058ff122b8f9a1afb4622537a69a2bc911b0707`
- `summary.txt`: `64537a36eb9ad4187961e660c721e7f7191e062e1834d77e16dabb8c8631c214`

The checked-in matrix has 7 scenarios, 270 checks, and 0 failures. The files
sit beside the runner and are classified as runner-local hash-pinned output in
`experiments/README.md` and `test/provenance`. They carry no `artifactmeta/v1`
sidecar and are not claim-grade evidence.

## Reproduce

```bash
go run ./experiments/active-lifecycle
go test -count=1 -race ./experiments/active-lifecycle
```

`go run ./experiments/active-lifecycle` writes the default CSV and summary in
this directory; use `-out` and `-summary` for a temporary directory.

## Boundary

- Deterministic local model only. The multi-card scenario uses a local JSON
  journal and catalog projection, not a scheduler, DRA driver, or real node
  topology; it adds no real GPU, kubelet, kube-scheduler, DRA driver,
  cross-node cluster, HA store, or inference runtime.
- The role-group and ledger parts exercise their production in-memory models;
  they do not establish a deployed global ledger, remote transport, durable
  storage, or PD performance result.
- Restart and compaction use the real local JSON journal in a temporary
  directory; no real power loss, filesystem crash, or stale writer race is
  simulated beyond the concurrent terminal calls shown here.
- These results are deterministic `claim_grade=false` evidence, not native
  Linux claim-grade, out-of-memory prevention, or production evidence.
