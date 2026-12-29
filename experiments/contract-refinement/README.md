# Contract refinement: concrete API traces against abstract contract labels

**Question.** Do the exported implementations of the contract rules changed in
ADR 0023 produce the same abstract outcomes as the bounded model v4 for the
critical counterexample traces: dual-channel overlay clocks, restore duplicate
live conflicts, durable strict-policy reopen, replay evidence mismatch,
pending exact-device reclaim protection, DRA stale-generation device blocking,
device revalidation at activation, disabled-gate strict configuration, strict
terminal evidence, and activation-window bounds?

This is a deterministic concrete-to-abstract refinement matrix over real
exported packages. It is not production model checking and not a machine proof.
Frozen CSV SHA-256:
`fbff540fce2b6e4a47b7b70ac7dbcbbaa64ccfbf5fd801f3ab9357dd22185580`
(10 data rows + header; repeat identical; clean sidecars from source commit
`ed53248100a5f737f95b2dcd668210b793db8ec7`).

## Fixed inputs

- Ten fixed cases, one row each, run against temporary local files,
  in-memory DRA core, or a loopback admission HTTP server; no external
  services, cluster, GPU, or credentials.
- Each case executes an exported API path and projects its result to a small
  abstract label (for example `declared=3/1024;measured=2/2048`,
  `reject;persisted`, `blocked_then_released`, `activation_rejected`).
  `expected` is fixed by the abstract contract; `refinement_match=1` only when
  the concrete observation equals the expectation.
- Grid: 10 cases; every case must pass. Two runs in one test process must
  produce byte-identical CSV.

## Cases

| Case | Component | Probe |
|---|---|---|
| `dual_channel_declared_older` | `pkg/lease` | `EffectiveCard` with declared sample older than activation and measured sample newer |
| `restore_duplicate_live_device` | `pkg/lease` | `Manager.Restore` with two pending leases on one exact device |
| `strict_policy_reopen_without_mutation` | `pkg/lease` | Open store → persist strict policy → reopen with no other mutation |
| `replay_evidence_mismatch` | `pkg/lease` | Complete with evidence → replay same request ID with altered evidence |
| `pending_exact_device_reclaim` | `pkg/lease` | Reserve pending exact device with empty `Source` → idle reclaim |
| `dra_replacepool_stale_block` | `pkg/dra` | Allocate → `ReplacePool` → allocate → `Release` → allocate |
| `strict_activation_device_revalidation` | `pkg/admission` | Loopback HTTP reserve → remove device inventory → activate |
| `gate_disabled_with_strict_config` | `pkg/admission` | `NewHandler` with `Gate.Disabled` and strict activation |
| `strict_evidence_completion` | `pkg/lease` | Strict complete without evidence → complete with evidence |
| `activation_window_bounds` | `pkg/lease` | Reserve [2000,3000] → activate 1500 → activate 3000 |

## Criteria

- 10 rows; every row has `refinement_match=1`, `oracle_violation=0`,
  `verdict=pass`.
- CSV output is byte-identical across two runs.

## Reproduce

```bash
go run ./experiments/contract-refinement -out experiments/contract-refinement/data/contract-refinement.csv
go test -race -count=1 ./experiments/contract-refinement
go vet ./experiments/contract-refinement
```

## Boundary

- Ten deterministic local API traces only; not exhaustive state-space
  exploration, not a proof of implementation refinement, and not a substitute
  for the bounded model v4 mutants or unit/race tests.
- Loopback HTTP and temporary files only; no real Kubernetes API, kubelet, DRA
  driver, GPU, cluster, or HA claim.
