# 0022 — Local etcd HA rendering and drills, provider-profile/CDI fixtures, and experiment provenance closure

- Status: Accepted
- Date: 2026-12-21

## Context

[ADR 0021](0021-strict-enforcement-production-integration.md) closed the
strict-enforcement integration path and added deterministic refinement
experiments, but the completion roadmap still listed two local-next items:

- the opt-in `admission.etcd` Helm mode had multi-replica rendering and real
  etcd fault tests, but no PodDisruptionBudget or pod-separation controls, and
  the two-process failover/backup procedure was a manual evidence narrative
  without a repeatable automated drill;
- `pkg/deviceprovider` had a provider-neutral inventory contract and offline
  `nvidia-smi` parsers, but no offline profile model tying model/MIG geometry to
  ResourceSlice attributes and CDI identities, and no synthetic but
  schema-realistic whole-GPU/MIG CDI fixtures.

The experiment surface also had upkeep gaps: there was no top-level experiment
inventory, several deterministic runners were covered by hash/repeat tests but
not by the byte-reproduction script, historical CSVs and sidecars were not
explicitly classified, and the measured-slice and controller-progress studies
did not cover the full protocol-to-admission path or the real controller loop.

## Decision

1. **Opt-in etcd availability rendering.** `admission.etcd` gains optional
   PDB, pod anti-affinity, and topology-spread values. They render only for
   multi-replica etcd mode; file/single-replica renders stay unchanged. The
   defaults are non-blocking (PDB with `minAvailable=1`, preferred anti-affinity,
   `ScheduleAnyway` spread) so a single-node cluster can still schedule the
   replicas; required separation is explicit opt-in. Render fixtures pin these
   paths and invalid-value failures.

2. **Local etcd failover and snapshot drill, not a new operator CLI.** Local
   drills run against a pinned real etcd version and multiple `serve-etcd`
   processes: leader pause/kill, takeover term/epoch/revision, lease
   preservation, request replay, stale-writer fencing, and a snapshot
   save/restore cycle with writers stopped and authority/fence/state checks.
   This is a test harness; RFC 0003 and ADR 0004 remain unchanged: no shared
   etcd audit sink, no repository-provided production backup/restore command,
   and no owner-cluster HA claim. G-26 stays `in-progress`.

3. **Offline provider profile and CDI fixtures.** `pkg/deviceprovider` adds a
   strict JSON profile document (unknown/duplicate/trailing fields rejected)
   that requires `provider.synthetic=true` and validates model/MIG geometry,
   attribute domain, and CDI vendor/class/version mapping. It resolves devices
   deterministically into neutral identity, partition geometry, attribute, and
   CDI identity values using the same offline `nvidia-smi`/MIG fixtures. The DRA
   driver tests add synthetic whole-GPU/MIG CDI fixture coverage for
   write/read/validate/remove/recovery, duplicate-device, invalid-node, and
   generation-change cases. None of this claims NVML, MIG creation, NVIDIA DRA,
   a real CDI runtime, or real GPU validation; G-106 stays `in-progress`.

4. **Experiment inventory and byte-reproduction coverage.** A top-level
   `experiments/README.md` classifies every directory as byte-repro, timing,
   live-cluster, host-measurement, input-CLI, reference-scenario, or
   owner-gated, with its runner, outputs, evidence link, and reproduce script.
   `hack/verify-evidence-repro.sh` regenerates every deterministic runner that
   produces byte-stable CSV output (including historical deterministic studies)
   and compares bytes in a temporary directory; timing/live/host/input/upstream
   artifacts remain excluded and explicitly classified.

5. **New deterministic closure experiments.** Add
   `experiments/provider-profile-cdi` (inventory/profile/ResourceSlice/selector/
   CDI identity chain), `experiments/slice-accounting-e2e` (raw telemetry/
   protocol/extender/gate/admission commit chain), and
   `experiments/controller-loop` (fake-clock/fake-client real reservation
   controller loop with timeout, adoption, active cancel, strict evidence, and
   mutant arms). Each has a pre-registered README, a deterministic runner,
   oracle/criteria tests, and clean frozen CSV/repeat/sidecar artifacts.

6. **Historical provenance is not rewritten.** Existing frozen CSVs, hashes,
   and sidecars are preserved byte-for-byte. Historical missing or dirty
   sidecars are classified by an explicit allowlist in provenance tests; new
   deterministic directories must carry clean `artifactmeta/v1` sidecars.
   A stale Phase-1 README placeholder is corrected without changing data.

7. **Residual boundaries stay explicit.** This ADR does not implement full
   RBAC or per-principal authorization (G-100), durable raw-log storage/retention
   (G-101), or multi-replica/shared runtime-config and credential rotation
   (G-105). Those require an owner identity, retention, or coordination decision.
   Owner-gated G-04–G-07, G-16, G-30, owner-cluster G-26, and real-hardware
   G-106 remain open/in-progress. No assessment score changes and no security
   certification is claimed.

## Alternatives considered

- **Make anti-affinity required by default.** Rejected: a single-node or
  small test cluster could leave all replicas Pending; explicit `required` and
  `DoNotSchedule` values preserve the hard-placement opt-in.
- **Ship an etcd backup/restore command.** Rejected: etcd snapshots cover the
  whole cluster and restoring while writers are live risks term/authority
  rollback; RFC 0003 keeps operator tooling outside the repository. A local
  drill validates the boundary without pretending to be a production CLI.
- **Infer a real provider profile without a synthetic marker.** Rejected: an
  offline fixture could otherwise be misread as validated NVIDIA hardware
  support. Requiring `synthetic=true` keeps the boundary machine-checkable.
- **Retroactively rewrite historical sidecars or exclude non-byte-repro
  experiments silently.** Rejected: historical evidence must stay untouched,
  and silent exclusion hides timing/live/environment assumptions.

## Consequences

- Etcd multi-replica renders are more deployable without changing file-mode or
  single-replica manifests; local failover/backup behavior is repeatable and CI
  visible while the owner-cluster HA claim remains absent.
- Provider profile resolution and CDI fixtures are deterministic and testable
  offline; real NVML/NVIDIA DRA/GPU validation remains owner-gated.
- Experiment classification and repro coverage are machine-checked, while
  historical dirty/missing metadata is documented rather than rewritten.
- The new experiments and clean sidecars must be generated from a clean commit
  before merge; PR #255 and the final `dev`→`main` merge remain subject to
  branch protection and green CI.
