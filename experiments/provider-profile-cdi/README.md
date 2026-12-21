# Offline provider profile and CDI identity walk

> Status: pre-registered ｜ data: not yet recorded (generated later from a clean commit).
>
> This file fixes the question, fixtures, mapping rules, metrics, negative
> controls, and criteria before the first recorded run. The runner, fixtures,
> and tests exist in this directory; the recorded CSV and sidecar are added in
> a later clean-commit freeze step. A later criterion change is a new
> pre-registration.

## Question

Can a synthetic nvidia-smi/MIG inventory be mapped deterministically through an
offline provider profile to card/partition attributes, ResourceSlice-style
selector attributes, an exact claim selector match, and a CDI device identity,
while duplicate UUIDs, unknown MIG profiles, over-capacity geometry, generation
changes, and wrong selectors fail closed?

This is a deterministic offline fixture walk. It does not call NVML, load an
NVIDIA runtime, run a real CDI runtime, validate against an NVIDIA driver, or
produce any real GPU/cluster measurement. The provider profile and inventory
are synthetic; CDI spec fixtures and their strict parser are tested separately
in `plugins/dra-driver/internal/driver`.

## Fixed inputs

| Input | Value |
|---|---|
| Inventory fixture | `testdata/nvidia-smi-listing.txt` |
| Profile fixture | `testdata/provider-profile.json` |
| Node | `node-a` |
| Observed clock | `5000` ms |
| Provider | synthetic offline fixture, vendor `nvidia` |
| Attribute domain | `gpu-reconcile.io` |
| CDI mapping | vendor `dra.gpu-reconcile.io`, class `gpu`, version `0.6.0` |
| GPU model | `NVIDIA A100-SXM4-40GB`, 40,960 MiB, 7 MIG slices |
| MIG profiles | `1g.5gb` (1 compute slice, 5,120 MiB), `2g.10gb` (2 compute slices, 10,240 MiB), `7g.40gb` (7 compute slices, 40,960 MiB) |
| Claim generation | `1` for every matching row; slice generation `1` except the generation-change control (`2`) |

Inventory fixture devices:

| Device | Kind | UUID | Profile | Memory MiB | Compute slices |
|---|---|---|---|---:|---:|
| `gpu-0` | whole GPU | `GPU-a100-0` | `whole` | 40,960 | 0 |
| `gpu-0-mig-0-0` | MIG partition | `MIG-a100-0/1/0` | `1g.5gb` | 5,120 | 1 |
| `gpu-0-mig-0-1` | MIG partition | `MIG-a100-0/2/1` | `2g.10gb` | 10,240 | 2 |
| `gpu-1` | whole GPU | `GPU-a100-1` | `whole` | 40,960 | 0 |
| `gpu-1-mig-1-0` | MIG partition | `MIG-a100-1/1/0` | `1g.5gb` | 5,120 | 1 |

The CDI device name is the canonical assignable name: the whole-GPU device ID
(`gpu-0`) or `<device-id>-<partition-id>` (`gpu-0-mig-0-0`). The qualified CDI
name is `<vendor>/<class>=<device-name>`.

## Walk and semantics

1. **Fixture inventory**: `deviceprovider.ParseNVIDIASMIListings` parses the
   synthetic listing into parent whole-GPU devices and two-space-indented MIG
   partitions.
2. **Profile**: `deviceprovider.ParseProfiles` strictly parses the profile
   fixture (unknown/duplicate fields and invalid geometry rejected).
   `ProfileSet.ResolveSnapshot` maps every device to a known model and profile.
3. **Card/partition attributes**: resolved devices carry qualified attributes
   under `gpu-reconcile.io` (UUID, card ID, partition ID, model, form, profile,
   memory, slice counts, and parent UUID/MIG device for partitions).
4. **ResourceSlice-style selector attributes**: the runner derives a
   deterministic attribute map with `type=fake-gpu`, node, canonical
   `device_id`, `card_id`, `card_uuid`, form, profile, memory/slice fields, and
   MIG partition fields.
5. **Exact claim selector match**: a claim selector is a non-empty map of
   qualified attribute keys to exact string values; a device matches only when
   every selector key is present with an equal value and the claim generation
   equals the slice generation.
6. **CDI device identity**: the resolved CDI identity is
   `kind=<vendor>/<class>`, `device_name=<canonical name>`, and
   `qualified_name=<kind>=<device_name>`.

## Negative controls

| Case | Mutation | Expected stage | Expected error kind | Expected outcome |
|---|---|---|---|---|
| `duplicate_uuid` | Two MIG partitions receive the same UUID | `resolve` | `duplicate_uuid` | rejected |
| `unknown_profile` | A partition names `9g.99gb` | `profile` | `unknown_profile` | rejected |
| `over_capacity_geometry` | One GPU 0 partition is reassigned to `7g.40gb` beside its remaining partitions | `profile` | `over_capacity_geometry` | rejected |
| `generation_change` | Claim generation 1, slice generation 2 for `gpu-0-mig-0-0` | `selector` | `generation_mismatch` | no match / rejected |
| `wrong_selector` | Claim selector asks `partition_id=mig-0-9` for `gpu-0-mig-0-0` | `selector` | `selector_mismatch` | no match / rejected |

Row order is the five positive devices in sorted resolved order
(`gpu-0`, `gpu-0-mig-0-0`, `gpu-0-mig-0-1`, `gpu-1`, `gpu-1-mig-1-0`), then
the five negative controls in the table order above.

## Metrics

One CSV row per case with these columns:

```text
case_id,case_kind,stage,device_name,device_id,card_id,partition_id,
uuid,card_uuid,model,profile,memory_mib,slice_count,compute_slices,
attribute_domain,provider_attributes,slice_attributes,claim_selector,
claim_generation,slice_generation,selector_match,
cdi_kind,cdi_device_name,cdi_qualified_name,
rejected,error_stage,error_kind,oracle_violation,verdict
```

`provider_attributes`, `slice_attributes`, and `claim_selector` are sorted
`key=value` pairs joined by `;`. `verdict` is `pass` when the row matches the
oracle and `fail` otherwise. No wall-clock, environment, or machine columns
are emitted.

## Criteria and oracle

- Every row has `attribute_domain=gpu-reconcile.io` and
  `oracle_violation=0`, and `verdict=pass`.
- Every positive row has `stage=complete`, `selector_match=true`,
  `rejected=false`, `error_kind=none`, and a CDI qualified name equal to
  `cdi_kind=cdi_device_name`; its profile, memory, slice count, compute-slice
  count, and qualified name match the fixed inventory table.
- Positive selector attributes and claim selectors contain the exact
  `type`, `node`, `device_id`, `card_id`, `card_uuid`, and `profile` values;
  MIG rows also contain `partition_id` and `mig_profile`.
- Each negative row is rejected at its expected stage with its expected error
  kind and has `selector_match=false`. The generation-change row records
  claim/slice generations `1/2`; the wrong-selector row records generations
  `1/1` and selector fragment `gpu-reconcile.io/partition_id=mig-0-9`.
- The oracle is implemented in `oracleViolation` and independently enforced by
  `validateCriteria`; tests also tamper with rows to confirm criteria reject
  them.

## Reproduce

```bash
go run ./experiments/provider-profile-cdi -out experiments/provider-profile-cdi/data/provider-profile-cdi.csv
go test -count=1 ./experiments/provider-profile-cdi
go vet ./experiments/provider-profile-cdi
```

The runner is deterministic and self-contained via embedded fixtures; tests do
not require pre-generated data. The CDI fixture writer/parser/validator tests
run in the nested driver module:

```bash
cd plugins/dra-driver && go test ./internal/driver
```
