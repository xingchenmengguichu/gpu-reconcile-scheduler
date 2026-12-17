# Real telemetry adapter plan (owner-gated)

> Status: preparation only ｜ last updated: 2026-12-15.
>
> This page prepares G-16: a DCGM/Prometheus telemetry adapter and real
> multi-node delivery. No production adapter is deployed, no real DCGM or
> Prometheus scrape is claimed, and this page does not create a result.

## Contract

The existing `pkg/telemetry/telemetry.go` schema is the
target; an adapter must emit a snapshot that `telemetry.Load` accepts, not a
new wire format:

| Snapshot field | Source mapping | Validation |
|---|---|---|
| `card.id` | Node-qualified key (`<node>/card-<index>` for the shipped collector), or MIG instance UUID/ID with a stable node-local key | globally unique across the merged snapshot set; never reused across device sets |
| `card.node` | Node name from the cluster identity | must match the admin push `node` query or catalog key |
| `card.memory_mib` | `DCGM_FI_DEV_FB_TOTAL` (bytes / 1,048,576) | positive integer MiB |
| `card.free_mib` | `DCGM_FI_DEV_FB_FREE` (bytes / 1,048,576) | `0..memory_mib`; sum with used must not exceed memory |
| `card.used_mib` | `DCGM_FI_DEV_FB_USED` (bytes / 1,048,576) | `0..memory_mib`; consistency checked on load |
| `card.slice_count` / `used_slices` | Allocator/device view, not DCGM | `used_slices <= slice_count`; omitted values keep the fallback |
| `card.sensitive_used_mib` | Process attribution from runtime or allocator view | `<= used_mib` and `<= memory_mib`; never guessed |
| `card.declared_free_mib` | Allocator view (`-declared-file` or API) | `0..memory_mib`; never synthesized from measured |
| `card.sampled_at_millis` | Collection time in Unix milliseconds | positive; reject future/over-age samples by policy |

DCGM fields are bytes while the snapshot uses MiB; convert once with integer
rounding and reject non-integer or overflowing values. Timestamps are
milliseconds in the snapshot (DCGM/Prometheus often use seconds or float
seconds). A Prometheus adapter must not aggregate away per-card identity or mix
timestamps from different scrapes in one snapshot.

`sensitive_used_mib` requires process attribution; if the runtime cannot provide
it, leave it zero and record that limitation. Do not derive it from total
usage.

## Required tests before migration

The adapter can reuse the existing `pkg/telemetry` parser and validation
boundaries. Before any real deployment, add fixture or injected-source tests
for:

1. byte-to-MiB conversion and integer rounding;
2. missing card, true duplicate card ID, missing node, and unknown node;
3. stale, future, and zero timestamps;
4. memory sum overflow and `sensitive_used_mib > used_mib`;
5. declared view merge with unknown cards and out-of-range values;
6. per-node file isolation and atomic replace (existing collector e2e pattern);
7. a multi-node directory merge with node-qualified same-index cards accepted,
   true duplicate-card IDs rejected, and deterministic ordering.

The existing collector kind e2e (`test/e2e/kind/collector.sh`) covers fixture
CSV parsing and admin push; it is not a DCGM or Prometheus test. Use the same
harness shape for a new fixture source without claiming real telemetry until an
owner-approved run records the environment.

## Owner approval checklist

1. Identify the cluster, nodes, GPU model, driver, and telemetry source; approve
   read-only collection and any node-side install separately.
2. Record the adapter version/commit, scrape interval, units, and clock source.
3. Run in a quiet window with no other GPU work; record raw snapshots and
   computed metrics.
4. Stop on any credential exposure, write to the cluster, or unapproved node
   agent installation.

## Boundary and acceptance

G-16 closes only after an owner-approved real telemetry run records its
configuration and evidence page. Until then the active repository supports only
file snapshots, the collector fixture, and synthetic tests. Do not claim real
DCGM/Prometheus coverage, multi-node delivery, or production telemetry from
this preparation page.
