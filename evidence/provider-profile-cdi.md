# Provider profile and CDI fixture chain

> Module: G-106 local provider profile/CDI fixture evidence ｜ Maintainer: repo owner ｜ Status: recorded ｜ Last updated: 2026-12-21.
>
> Pre-registration: `experiments/provider-profile-cdi/README.md` ｜ Frozen CSV: `experiments/provider-profile-cdi/data/provider-profile-cdi.csv` ｜ Sidecar: `experiments/provider-profile-cdi/data/provider-profile-cdi.csv.meta.json`.

## Claim

An offline, strict provider-profile document maps synthetic `nvidia-smi`/MIG
inventory deterministically through provider-neutral card/device/partition
identity, ResourceSlice-style attributes, exact-selector matching, and CDI
qualified names. All five positive rows (two whole GPUs and three MIG
partitions) reach matching selectors and stable CDI identities; all five
negative controls are rejected at the expected resolve/profile/selector stage
with zero oracle violations. This is a synthetic contract/fixture study, not
NVML, NVIDIA DRA, a real CDI runtime, or real GPU validation.

## Setup

- Fixture files: `testdata/provider-profile.json` (synthetic A100-like model
  with `1g.5gb` and `2g.10gb` MIG geometry; `provider.synthetic=true`) and
  `testdata/nvidia-smi-listing.txt` (two whole GPUs plus three partitions).
- Stage chain: strict `deviceprovider.ParseProfiles` → `ResolveSnapshot` →
  card/partition attributes + `MapDeviceAttributes` → ResourceSlice-style
  selector attributes → exact selector match/generation check → CDI
  vendor/class/qualified-name mapping.
- Negative controls: duplicate UUID, unknown MIG profile, over-capacity
  geometry, generation mismatch (`claim_generation=1`, `slice_generation=2`),
  and a wrong `partition_id` selector.
- Grid: 10 deterministic rows (5 positive, 5 negative); no random input.

## Baseline

The existing `pkg/deviceprovider` package covered provider-neutral `Device`
and nvidia-smi CSV/listing parsing but had no profile model, MIG geometry
validation, or CDI identity mapping. The DRA driver emitted CDI YAML but had
no schema-level fixture validation for whole-GPU/MIG shapes or invalid specs.

## Result

- Frozen CSV SHA-256:
  `f33ce9dd50aedf77984c3780f1c09d7d884eda38bdb2a31dc79716f85a062507`
  (10 data rows + header); repeat bytes are identical.
- 5/5 positive rows: `selector_match=true`, CDI kind
  `dra.gpu-reconcile.io/gpu`, expected qualified names
  `dra.gpu-reconcile.io/gpu=gpu-0` / `...=gpu-1` and partition names
  `...=gpu-0-mig-0-0`, `...=gpu-0-mig-0-1`, `...=gpu-1-mig-1-0`, all
  `oracle_violation=0` and `verdict=pass`.
- 5/5 negative rows: `rejected=true`, expected error stage/kind
  (`duplicate_uuid`, `unknown_profile`, `over_capacity_geometry`,
  `generation_mismatch`, `selector_mismatch`), zero oracle violations.
- `go test -race -count=1 ./pkg/deviceprovider ./experiments/provider-profile-cdi`
  passed; the nested DRA driver fixture tests passed
  (`cd plugins/dra-driver && go test ./internal/driver`).

## Boundary

- Synthetic/offline profile and fixtures only: no NVML, no MIG instance
  creation, no NVIDIA DRA schema, no real CDI runtime, no GPU or cluster.
- Profile schema is a narrow subset: model memory, MIG compute slices,
  memory, partition slice count, attribute domain, CDI vendor/class/version.
  It does not cover full MIG placement constraints or real driver capability
  ranges.
- ResourceSlice attributes and selector checks are local deterministic
  approximations, not a kubelet/scheduler admission run.
- The separate DRA kind/CI evidence covers synthetic kubelet registration and
  CDI injection; real GPU/MIG/NVIDIA integration remains owner-gated
  (G-05/G-30) and G-106 stays `in-progress`.

## Reproduce

```bash
go run ./experiments/provider-profile-cdi -out experiments/provider-profile-cdi/data/provider-profile-cdi.csv
go test -count=1 ./experiments/provider-profile-cdi
go test -race -count=1 ./pkg/deviceprovider
cd plugins/dra-driver && go test -count=1 ./internal/driver
```
