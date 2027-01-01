# Command line

`gpu-reconcile-scheduler` is the only command entry point. The earlier
`cmd/sim` and `cmd/exporter` wrappers were removed before `0.1.0`; every
subcommand below lives in the same binary.

```bash
go run ./cmd/gpu-reconcile-scheduler <command> [flags]
```

## Commands

| Command | Purpose |
|---|---|
| `sim` | Run the deterministic scenarios. `-scenario all` is the default. |
| `flow` | Run one deterministic local closure scenario over topology placement, admission leases, exact DRA device allocation, reservations/holds/reminders, lifecycle actions, notifications, and the console overview (synthetic devices and loopback HTTP). |
| `exporter` | Serve the reference core metrics on `:9090`. |
| `extender` | Serve the HTTP decision service on `:8080`. |
| `mcp` | Serve the read-only MCP tools over stdio. |
| `telemetry collect` | Parse an `nvidia-smi` CSV into a snapshot file. |
| `alert-sink` | Receive Alertmanager webhooks for the local demo. |
| `config validate` | Parse a JSON configuration file, reject unknown fields, and validate values. |
| `topology validate` | Strictly decode a topology JSON declaration and report endpoint/link counts without changing state. |
| `audit` | Read a JSON snapshot and check capacity invariants A1-A4 without mutating any store. |
| `backup` | Create, verify, or restore an offline journal and optional audit-log backup with a SHA-256 manifest. |
| `recover` | Restore a lease journal against a telemetry snapshot, reclaim idle leases, and save the post-reclaim journal. |
| `serve` | Serve the single-writer, journal-backed admission HTTP API (lifecycle, status, metrics, caller identity, idempotency, audit log). |
| `status` | Read active-loop admission readiness and lease status over `GET /readyz` and `GET /status` (read-only). |
| `catalog` | Read admission catalog reconciliation with node/zone/status/kind filters, entry pagination, table or JSON output, and optional operation logging (read-only). |
| `operations` | `operations list` or `operations show` reads bounded local CLI operation records and output logs (read-only). |
| `alerts` | Render local alert cards, create/preview/confirm single-use QR handles, and exercise dry-run outbox delivery; no network sender is exposed. |
| `version` | Print the build version (`-json` for JSON). |

## Examples

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile
go run ./cmd/gpu-reconcile-scheduler flow
go run ./cmd/gpu-reconcile-scheduler exporter -addr=:9090 -interval 5s
go run ./cmd/gpu-reconcile-scheduler extender -addr=:8080 -margin-mib=512 -max-age=10s
go run ./cmd/gpu-reconcile-scheduler extender -addr=:8080 -telemetry-snapshot=/var/lib/gpu/snapshot.json
go run ./cmd/gpu-reconcile-scheduler config validate -config ./config.json
go run ./cmd/gpu-reconcile-scheduler audit -input ./audit.json
go run ./cmd/gpu-reconcile-scheduler backup create -journal ./leases.json -audit-log ./events.jsonl -output ./backup
go run ./cmd/gpu-reconcile-scheduler backup verify -input ./backup
go run ./cmd/gpu-reconcile-scheduler backup restore -input ./backup -journal ./leases.json -audit-log ./events.jsonl
go run ./cmd/gpu-reconcile-scheduler recover -journal ./leases.json -snapshot ./snapshot.json -idle-after 5m
go run ./cmd/gpu-reconcile-scheduler serve -journal ./leases.json -telemetry-snapshot ./snapshot.json -addr=:8080
go run ./cmd/gpu-reconcile-scheduler status -admission-url=http://127.0.0.1:8080
go run ./cmd/gpu-reconcile-scheduler catalog -admission-url=http://127.0.0.1:8080 -node=node-a -json
go run ./cmd/gpu-reconcile-scheduler operations list -operations-log=./operations.jsonl
go run ./cmd/gpu-reconcile-scheduler alerts render -file ./alert.json
go run ./cmd/gpu-reconcile-scheduler alerts request -file ./alert.json -confirmation-file ./confirmations.json -confirm-base https://panel.example
go run ./cmd/gpu-reconcile-scheduler version
```

The extender accepts `-tls-cert` and `-tls-key` together and an optional
`-auth-token` (default `EXTENDER_AUTH_TOKEN`). An empty token disables
authentication. The metrics and probe endpoints stay open.

Setting `-telemetry-snapshot` or `-telemetry-dir` enables the standard
kube-scheduler extender protocol under `/extender`. `-pod-inventory` adds the
UID-to-card view used for meta victims in preempt. `-require-telemetry` makes
`/readyz` return 503 when no telemetry source is configured.

When a source is configured, `/readyz` aligns with ownership-filtered and
disabled-gate decision behavior. With the gate enabled it requires at least one
fresh lease-owned card (applying `-ownership-file` when set) and returns 503
when every card is stale or filtered out. A disabled gate does not fail
readiness solely on stale cards.

An admin listener (`-admin-addr` plus `-admin-token` or `-admin-auth-config`)
serves the operator console, the config/audit/overview API, and
`POST /admin/telemetry` for per-node snapshot ingestion.
`-admin-ingest-token` (environment `EXTENDER_ADMIN_INGEST_TOKEN`) is an optional
ingest-only token that requires `-admin-addr`; without it the admin token also
accepts telemetry. Add `-admin-tls-cert` and `-admin-tls-key` together with
`-admin-addr` to serve that listener over TLS; the default remains HTTP. Add
`-admin-client-ca <pem>` with those TLS flags to require and verify a client
certificate (opt-in mTLS).

`-runtime-config-file <path>` optionally persists runtime configuration to a
strict JSON file loaded at startup. The default empty value keeps process-local
state. Corrupt, invalid, or duplicate-key files fail startup. Pre-rename
failures leave in-memory state unchanged; a post-rename directory-sync failure
is commit-uncertain and retains the committed in-memory state and revision.

File operations take a same-host advisory lock and reject a stale in-memory
revision (`ErrRevisionConflict`) rather than overwrite a newer persisted
revision. The lock and revision check do not provide multi-host fencing or
multi-replica consistency.

`-admin-auth-config <path>` loads a strict static named-identity JSON file at
startup: `{"identities":[{"name":"ops","role":"operator","token":"..."}]}`. It
requires `-admin-addr` and may replace `-admin-token`. Legacy tokens, when also
set, form an additive union with duplicate tokens rejected at startup. The file
is checked for content changes and reloaded atomically; an invalid, missing, or
duplicate-union reload is logged without token values and keeps the previous
identities serving.

Roles are `viewer` (GET `/admin/config`, `/admin/overview`, `/admin/audit`),
`operator` (viewer plus PUT `/admin/config`), `ingest` (POST
`/admin/telemetry` only), and `admin` (all admin routes). Unknown roles,
empty or duplicate names or tokens, reserved names (`admin`, `ingest`,
`unknown`, `startup`), oversized values, unknown fields, and trailing JSON fail
startup without echoing tokens.

An `ingest` identity may also set `"nodes":["node-a","node-b"]` to restrict
telemetry ingestion to valid node names. Duplicates, empty lists, invalid
names, and `nodes` on other roles fail startup. An out-of-scope node returns
403, while legacy and unscoped tokens keep all-node compatibility. Audit entries
use the identity name (legacy admin is `admin`); overview includes `form_policy`
and `access: {"role":"...","can_write":bool}`. Helm values
`admin.authConfigSecret`, `admin.authConfigKey`, and
`admin.authConfigMountPath` mount the Secret read-only and are mutually
exclusive with `admin.existingSecret` and legacy token keys.

Extender scoring flags are `-reconcile-enabled`, `-interference-weight`,
`-gap-weight`, and `-packing-weight`; each explicitly supplied flag overrides
the corresponding `-config` field. Opt-in topology policy flags are
`-topology-file`, `-fragmentation-weight`, and `-topology-weight`; defaults 0
disable the policy and preserve legacy scoring exactly. The topology file is
validated strictly at startup; missing or partial mappings fail closed when a
policy weight is positive.

Optional `-form-policy=legacy|strict` (default legacy) enforces exclusive
full-card `whole`/`vgpu` placement under strict. It requires an empty card, all
card slices reserved, and a positive memory request no larger than card capacity
under the normal gate margin, freshness, and measured-free check. `serve` and
the separate `serve-etcd` entrypoint accept the same flag.

Optional `-ownership-file` (extender, serve, and serve-etcd) loads a strict
static ownership manifest and limits new creates and decisions to `lease`-owned
cards with matching node, card_id, UUID, and PCI identity. Legacy paths without
the flag are unchanged. `serve` and `serve-etcd` also accept opt-in in-memory
per-credential limits `-rate-limit-per-second` and `-rate-limit-burst`. Default
0 disables the limit; when enabled it requires auth and returns 429 with
Retry-After above the limit.

`telemetry collect -push-ca <pem>` adds a private CA bundle for an `https://`
`-push-url`. `-sampled-at <unix-ms>` sets the snapshot sample time explicitly;
when omitted, a conservative collection timestamp is used rather than a later
post-parse clock (see [telemetry collector](../operations/collector.md)).

`telemetry collect -dcgm-url <url>` pulls a Prometheus/DCGM exposition instead
of CSV. It uses `-dcgm-token-env` (default `DCGM_HTTP_TOKEN`), optional
`-dcgm-ca`, `-dcgm-timeout`, and `-dcgm-max-bytes` (default 4 MiB), disables
redirects, and never includes the token or URL query in errors. It cannot be
combined with `-input` or `-sampled-at`. Per-line Prometheus timestamps are
honored; otherwise the pre-request capture time is used.

The extender's console flow view accepts optional `-flow-admission-url`
(read-only), `-flow-admission-token-env`, `-flow-admission-ca`,
`-flow-admission-timeout`, `-flow-reservations-file`, and
`-flow-notifications-file`. `-topology-file` also supplies the topology
section. These sources are read with a short timeout; errors degrade the flow
section without blocking configuration.

`serve-etcd` remains a separate image entrypoint for etcd-mode admission,
invoked by the Helm chart rather than a subcommand of this binary. See
[kube-scheduler extender](kube-scheduler-extender.md).

## Configuration file

`config validate` accepts JSON and rejects unknown fields. Durations accept a
Go duration string or an integer nanosecond count.

```json
{
  "config_version": "v1",
  "cluster": {"nodes": 1, "cards_per_node": 8, "memory_mib": 24576, "slice_count": 4},
  "telemetry": {"max_age": "10s", "sample_interval": "1s"},
  "reconcile": {"enabled": true, "margin_mib": 512},
  "scoring": {"interference_weight": 1.0, "gap_weight": 1.0, "packing_weight": 0.5},
  "topology": {"file": "/etc/gpu-reconcile/topology.json", "fragmentation_weight": 0, "topology_weight": 0},
  "form_policy": "legacy"
}
```

`config validate` prints the normalized configuration on success. The extender
loads the same file with `-config` at startup. The file supplies the margin,
max age, gate switch, scoring weights, optional form policy, and optional
topology policy; explicit flags win per field over the file. Helm `extender.*`
values render the corresponding flags, with `extraArgs` appended last.

Runtime base-weight and gate changes after startup go through the operator
console's `/admin/config`. They are process-local and reset on restart unless
`-runtime-config-file` is configured. That file is loaded at startup, takes
precedence over startup weight and gate overrides, and uses a same-host advisory
lock with revision checks for cooperating local processes; it is not
replicated. Topology policy and `form_policy` remain startup inputs.

`cluster.*` and `telemetry.sample_interval` are documented offline configuration
fields. They are not consumed by the HTTP extender or admission service at
runtime. `topology validate -file topology.json` validates the strict topology
declaration; MCP exposes the same check as `validate_topology`.

## Capacity audit

`audit` is a read-only consumer for the `pkg/audit` A1-A4 checks. It reads a
JSON snapshot with snake_case keys and rejects unknown fields:

```json
{
  "cards": [
    {"id": "card-0", "node": "node-0", "slice_count": 4, "used_slices": 1,
     "memory_mib": 8192, "declared_free_mib": 7168, "measured_free_mib": 7168}
  ],
  "leases": [
    {"id": "lease-1", "pod_id": "pod-0", "card_id": "card-0", "node": "node-0",
     "state": "active", "start_millis": 1, "memory_mib": 1024, "slices": 1}
  ],
  "base_declared": {"card-0": 8192}
}
```

`base_declared` is optional; when a card is absent, only its slice and lease
consistency are checked. A clean snapshot prints `audit: clean` and exits 0.
Violations print one `audit: ...` line each and exit 1. It does not mutate the
directory or leases and does not wire the weighted service ledger; see
[operations](../operations/README.md).

## Backup and restore

`backup` is the offline journal/audit backup tool. It refuses to run when the
advisory writer lock is busy and requires the operator to stop `serve` (or
`recover -watch`) before running; an idle writer is not detected by the lock
probe, and no live/write-transactional backup is claimed.

```bash
gpu-reconcile-scheduler backup create \
  -journal ./leases.json [-audit-log ./events.jsonl] -output ./backup [-force] [-json]
gpu-reconcile-scheduler backup verify -input ./backup [-json]
gpu-reconcile-scheduler backup restore \
  -input ./backup -journal ./leases.json [-audit-log ./events.jsonl] [-force] [-json]
```

`backup create` validates the journal and the audit log (including rotated
`.1..N` segments). It copies them into fixed names (`journal.json`,
`audit.jsonl`, `audit.jsonl.1...`) with temp-write/fsync/rename, and writes
`manifest.json` last with sizes, SHA-256 digests, journal epoch and revision,
and audit last sequence. It rejects a non-empty output directory unless
`-force` is set.

`backup verify` re-hashes files, validates the journal with `lease.OpenStore`,
checks audit segment continuity, and cross-checks metadata.

`backup restore` verifies first and refuses existing targets, including stale
audit segments, unless `-force` is set. It stages every target as a fsynced
temp file, preserves preexisting targets for rollback, installs audit segments
and the current file before the journal last, and writes mode `0600`. It creates
`<journal>.restore-in-progress` while applying targets. An interrupted or
unrecoverable restore leaves the marker, and `OpenStore`/`Journal` fail closed
until an operator verifies the pair and removes it.

Manifest hashes verify the backup contents and detect corruption; they are not
signatures or tamper-evidence. Use `-json` to print the manifest.

## Journal recovery

`recover` is the single-writer restart path from
[persistence and HA](../architecture/persistence-ha.md). It reads the telemetry
snapshot shape produced by `telemetry collect`, rebuilds occupancy from pending
leases and active leases started at or after the snapshot sample, expires leases
idle for at least `-idle-after` (default `5m`; `0` disables fixed-window
reclaim), saves the post-reclaim journal, and prints one line per reclaimed or
live lease. `-now-millis` sets a deterministic clock (`0` uses the current
time); `-json` prints the same summary as JSON.

With `-watch`, after printing the initial recovery summary the command keeps a
foreground, single-writer reclaim loop on `-interval` (default `30s`), saves the
journal whenever a pass expires leases, prints `recover: watch reclaimed ...`
for each one, and exits cleanly on interrupt. `-retention` (default `0`,
disabled) optionally compacts terminal leases whose end is older than the given
duration on each pass; it requires `-watch`, rejects negative values, and must
be `0` or at least `1ms`. `-json` cannot be combined with `-watch`.

The command fails closed on a missing or future-dated card timestamp, a lease
that names a missing card, or a lease that no longer fits the snapshot. It does
not provide leader election or distributed fencing and does not serve
admissions: stop every other writer before running it against the same journal
(the same-host writer lock only rejects stale writes).

## Admission service

`serve` runs the single-writer, journal-backed admission API. It opens the
journal fail-closed, performs an initial reclaim and optional retention
compaction, then serves on `-addr` (default `:8080`) while a background reclaim
loop runs on `-interval` (default `30s`). Flags:

- `-journal <path>` (required): lease journal file; its parent directory is also
  used for the advisory `.lock` file.
- `-telemetry-snapshot <path>` or `-telemetry-dir <dir>` (one required):
  trusted telemetry snapshot source for admission cards. The service refreshes
  it per request, rejects duplicate card IDs and cards without a node, and
  resolves `/admit` by `card_id` and `node`. `-allow-request-cards` is retired
  and rejected on the active `serve` path; request-supplied cards are not
  accepted.
- `-margin-mib` (default `512`) and `-max-age` (default `10s`): measured gate
  settings applied to every `/admit` request.
- `-idle-after` (default `5m`): expire pending leases whose last activity is at
  least this old; `0` disables fixed-window reclaim. Active leases require
  Pod-gone and device-release evidence and are never timer-reclaimed on the
  active path. Long-running clients must call `/heartbeat` to keep a lease
  active.
- `-retention` (default `0`, disabled): remove terminal leases ended older than
  this duration on each pass; must be `0` or at least `1ms`. Removed create
  `request_id` values become bounded tombstones and are pruned after one
  further retention window; a late retry returns 409 (`compacted lease`) until
  then. The Helm admission mode defaults to `24h` and enables the audit log
  below.
- `-audit-log <path>`: optional append-only JSONL audit log with fsync per
  event; empty disables it. Existing records are validated on startup and a
  corrupt or out-of-order log fails closed. Helm admission mode defaults to
  `/var/lib/gpu-reconcile/events.jsonl` on the journal PVC. See
  [the audit log](../operations/audit-log.md) for schema and durability
  boundaries. `-audit-compress` gzips newly rotated segments as `.N.gz` and
  requires `-audit-log` plus `-audit-max-bytes > 0`; existing plain segments
  stay readable.
- `-interval` (default `30s`): reclaim/compaction loop interval.
- `-operation-timeout` (default `5s`): bound how long ordinary store
  operations (admission, transitions, status, reclaim, compaction) wait for the
  in-process and advisory journal locks. A held lock returns HTTP 503 with the
  `ErrWriterBusy` reason instead of blocking the request; `0` restores
  indefinite waiting. `/readyz` keeps its separate 2s readiness probe timeout.
- `-tls-cert` and `-tls-key`: optional TLS, required together.
- `-client-ca <pem>`: optional client CA bundle; requires `-tls-cert` and
  `-tls-key` and makes the admission listener require and verify a client
  certificate (mTLS). Off by default; client certificates do not replace bearer
  authentication, and kubelet HTTP probes cannot present client certificates.
- `-auth-token` (default `ADMISSION_AUTH_TOKEN`): shared bearer token
  compatibility mode. Empty disables authentication; API and status routes
  require `Authorization: Bearer <token>` when set. `/metrics`, `/healthz`, and
  `/readyz` stay open. The active `serve` contract requires named callers
  through `-auth-config`; open and shared-token modes are not part of the
  active claim.
- `-auth-config <path>`: JSON file with named callers
  `{"callers":[{"name":"scheduler-a","token":"...","tenants":["team-a"]}]}`.
  Replaces `-auth-token` (the flags are mutually exclusive). Names and tokens
  must be unique; callers without `tenants` may admit any tenant. Setting
  `"evidence_observer": true` permits terminal release evidence on the active
  path, and the server records the authenticated caller name as `observed_by`.
  The active contract requires named callers and at least one
  `evidence_observer`; `serve` fails startup when either is missing. The file
  contains secrets and must be mode `0600`; only caller names reach leases and
  audit events.

An active caller config separates the lease owner from the observer:

```json
{
  "callers": [
    {"name": "scheduler-a", "token": "...", "tenants": ["team-a"]},
    {"name": "evidence-observer", "token": "...", "evidence_observer": true}
  ]
}
```

The owner entry is not an observer and cannot submit terminal evidence for its
own leases. The observer is a privileged cross-tenant terminal-completion
identity for the active single-node service: it can complete or abort leases
across tenants, and evidence authorization does not make observations
truthful. A compromised observer token can fabricate release evidence, so keep
the file secret (`0600` or a mounted Secret), use separate tokens, and rotate
by updating the file or Secret and restarting the single writer. Open and
shared-token compatibility modes remain self-attestation-compatible and are
not part of the active claim.

API shapes are JSON; unknown fields and extra JSON values are rejected:

```bash
curl -fsS -H "Authorization: Bearer $ADMISSION_AUTH_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"pod":{"id":"pod-1","slices":1,"memory_mib":1024,"tenant":"team-a"},"card_id":"card-0","node":"node-a","request_id":"attempt-1"}' \
  http://127.0.0.1:8080/admit

curl -fsS -H "Authorization: Bearer $ADMISSION_AUTH_TOKEN" \
  http://127.0.0.1:8080/status
```

`/admit` resolves the card from the trusted snapshot, subtracts live leases
admitted after the card sample from its free values, applies the gate and
feasibility checks, and persists an active lease. Gate, feasibility, and
capacity conflicts return HTTP 409; unknown cards return 404; tenant or caller
violations return 403; and an unavailable snapshot source returns 503.
Request-supplied `card` bodies are rejected.

`/reserve` uses the same validation and persists a pending lease. `/activate`
moves pending to active; `/unreserve` moves pending to failed; `/complete`
releases a completed active lease; `/abort` fails an active or pending lease.
These routes accept `{"lease_id":"lease-1","request_id":"optional-id"}`. They
return 404 for an unknown lease to unauthenticated or shared-token admin callers,
409 for an invalid transition or request-id kind conflict, and 403 when the lease
caller does not match the authenticated caller.

Named callers receive the same 403 for an unknown or foreign lease ID, so the
route cannot be used to enumerate leases. Duplicate-pod conflicts do not include
the existing lease ID. When `request_id` matches the most recent transition of
the same method on that lease, the route returns HTTP 200 with `"replayed":true`
and does not rewrite the journal or change timestamps. A different method
reusing the same id returns 409, and a transition without `request_id` clears
the previous key so older keys are not replayed.

`/heartbeat` accepts the same body, updates the lease's last active time (a
replay keeps the original timestamp), and rejects clocks that move backwards.
Active and pending leases idle past `-idle-after` are expired by the reclaim
loop.

`/status` returns epoch, revision, `audit_sequence` when audit is enabled, live
and terminal counts, and lease views. A named caller with a tenant allow-list
sees only leases in its allowed tenants; the shared token, empty tenant list,
and unauthenticated mode keep the full view. `/status` is scoped by tenant, not
by caller, so named callers sharing a tenant see each other's leases.

The shared token is the admin compatibility mode. It can admit any tenant and
mutate or replay any lease, including unowned legacy leases; treat it as a
superuser credential and prefer named callers with tenant allow-lists. Each
`/status` lease view includes `transition_history` with `sequence`,
`from_state`, `to_state`, `operation`, `at_millis`, and `request_id`.
`/live-leases` omits that history and stays the minimal pending/active view.

`/readyz` rechecks journal writability with a bounded writer-lock wait and audit
health. When a card source is configured it also requires at least one fresh
lease-owned card under the effective gate and ownership policy. `/metrics`
serves the admission metrics documented in
[metrics](../operations/metrics.md).

`/admit` and `/reserve` accept an optional `request_id` (1–128 printable
non-space ASCII characters). Replaying the same id with the same operation
(`admit` or `reserve`), pod, placement, resource request, tenant, sensitivity,
priority, and deadline returns the original lease with `"replayed":true` and
does not advance the journal revision. A different payload or caller returns
409 or 403. Legacy journals without the newer metadata keep their historical
comparison semantics.

After retention compaction removes the terminal lease, the request id remains
as a tombstone until the next retention window expires. A retry returns HTTP 409
with a compacted-lease reason instead of creating a second lease.

The optional Go client in `pkg/admission/client` wraps these routes, including
`*WithRequestID` transition helpers and `NewRequestID`. It reports response
bodies above its 4 MiB bound as `ErrResponseTooLarge`. The tagged kube-scheduler
adapter can delegate Reserve, PreBind, and Unreserve lease ownership through
`Config.Admission` ([RFC 0002](../rfcs/0002-admission-service-integration.md)).
The adapter stores create, activate, and abort request ids in `CycleState` and
reuses the same key on ambiguous retries; ambiguous transition retries require
the same key.

Its remote pending overlay is per-process by default. The adapter can opt into
TTL-cached hydration from `GET /live-leases` or the direct store snapshot with
`Config.HydrateLeases` and `LeaseRefresh`, while commit-time store checks remain
authoritative. Optional `-ownership-file` rejects non-lease cards for new
creates while preserving replays and transitions. Completion stays a workload
or controller client call. The service is single-writer; it is not leader
election, multi-host fencing, or a high-availability mechanism. Per-credential
rate limits are per-process and reset on restart.

## Read-only admission status

`status` diagnoses an active-loop admission service without changing state. It
only sends `GET /readyz` and `GET /status`; it has no mutation routes and no
token command-line flag.

| Flag | Default | Meaning |
|---|---|---|
| `-admission-url` | required | Admission base URL (`http://` or `https://`). |
| `-token-env` | `ADMISSION_TOKEN` | Environment variable holding the bearer token. |
| `-ca` | empty | PEM CA bundle for an `https` URL; rejected for plain HTTP. |
| `-json` | false | Print the raw `/status` response unchanged. |
| `-timeout` | `10s` | Request timeout; must be positive. |

The token is read from the named environment variable and sent as
`Authorization: Bearer <token>`. A 401 error names the environment variable, a
403 explains that the credential lacks read access, and timeouts report that
the request timed out; token values are never printed.

The default output prints readiness from `/readyz` and a lease table with
`ID`, `STATE`, `POD`, `NODE`, `CARD`, `SEQUENCE`, and `HISTORY`. `HISTORY` is
the ordered transition operation chain from `transition_history` (for example
`reserve>activate>complete`), `SEQUENCE` is the latest transition sequence, and
both render as `-` for leases without history or older admission processes
that omit the field. `-json` prints `/status` verbatim for piped tools.

```bash
export ADMISSION_TOKEN="<read-only-bearer-token>"
go run ./cmd/gpu-reconcile-scheduler status \
  -admission-url=http://127.0.0.1:8080

go run ./cmd/gpu-reconcile-scheduler status \
  -admission-url=https://127.0.0.1:8080 \
  -ca ./ca.pem -json
```

An unreachable service, non-2xx `/status`, malformed payload, or timeout exits
`1`; flag usage errors exit `2`. A reachable service whose `/readyz` returns
non-2xx still prints the readiness failure and the lease table and exits `0`.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success, including graceful `serve`/`recover -watch` shutdown on interrupt |
| 1 | Runtime error (server, file, validation) or audit violations |
| 2 | Usage error or unknown scenario/command |
