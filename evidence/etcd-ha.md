# etcd transactional lease backend — local evidence

> Status: local evidence only; G-26 remains in-progress ｜ last updated: 2026-12-21.
>
> This page records local tests against a real etcd v3.7.5 server for the
> `backends/etcd` storage backend and `serve-etcd` command, plus local Helm
> render, fake-backend adapter, and direct-adapter real-etcd integration tests
> for the opt-in etcd modes. It is not an owner-cluster two-replica run, not a
> production HA claim, and not a security certification.

## Claim

Local real-etcd tests demonstrate correctness and fencing of the opt-in etcd
backend for the tested single-node scenarios: a fenced stale writer is rejected
across mutations, takeover preserves leases and idempotent request replay, and
local TLS/auth/ACL and direct-adapter integration paths pass. An automated
two-process drill additionally pauses/resumes a real `serve-etcd` leader,
verifies takeover/fencing, and exercises an operator-style
`etcdctl`/`etcdutl` snapshot save, writer stop, restore, and stale-term/state
checks. This is local integration evidence only; owner-cluster two-replica HA
remains unvalidated.

## Setup

Environment: Windows host, Go 1.27.5, `go.etcd.io/etcd/client/v3` v3.7.5,
single-node etcd v3.7.5 listening on `http://127.0.0.1:2379` (the server was
built from the official `go.etcd.io/etcd/server/v3` module for this local run;
no etcd binary or credentials are committed).

### Backend integration test

```bash
cd backends/etcd
ETCD_ENDPOINT=http://127.0.0.1:2379 go test -race ./...
```

Result: `ok` for `backends/etcd` and `backends/etcd/cmd/serve-etcd`.
`TestBackendFencingAndTakeoverAgainstRealEtcd` covers:

- a second replica cannot campaign while the first holds the election;
- server-side revocation of the first replica's election lease models a paused
  old leader; its next admission returns `lease.ErrFenced` without changing
  state;
- after takeover, the new leader has term 2 and reads the committed lease;
- the stale replica returns `ErrFenced` for `Snapshot`, `LookupCreate`,
  `AdmitWithOptions`, `ReserveWithOptions`, `ActivateWithOptions`,
  `UnreserveWithOptions`, `MarkActiveWithOptions`, `CompleteWithOptions`,
  `AbortWithOptions`, `Reclaim`, and `CompactWithOptions`;
- idempotent replay of the original `request_id` returns the same lease with
  `replayed=true` across the takeover;
- capacity and duplicate-pod checks still reject overcommit;
- a direct CAS with an old `ModRevision` returns `ErrStaleRevision`;
- revocation of the second replica's session fences it; a third replica takes
  over with term 3 and observes both committed leases;
- `TestBackendConfigRequiresKnownAuthority` rejects an empty/unknown authority;
  `TestBackendRejectsMixedAuthorityAgainstRealEtcd` shows a `serve`-bound prefix
  rejects an `adapter` backend with `ErrFenced` and accepts a same-mode takeover.

The root lease tests additionally exercise the `SnapshotBackend` contract with
an in-memory fake (`TestOpenStoreWithBackendUsesLinearizableContract`,
`TestBackendUnknownOutcomeDoesNotClaimCommit`,
`TestBackendCASConflictIsStaleRevision`).

### Fault injection, concurrent takeover, and local auth/ACL (2026-12-18)

The local script `backends/etcd/run-local-etcd-tests.sh` started a temporary
single-node etcd v3.7.5 on `http://127.0.0.1:23790` and ran
`go test -race -count=1 -v` for `backends/etcd` and
`test/integration/etcd-adapter` (with `-tags k8s`). New local real-etcd tests
passed:

- `TestBackendProxyPartitionFencesStaleLeaderAgainstRealEtcd` used an
  in-process TCP proxy that cut active connections and blackholed new ones past
  the 1s election TTL. The stale leader's `Snapshot`/`Admit` failed closed and
  the etcd state key `ModRevision` stayed unchanged during the partition; the
  session `Done` closed and the election key expired; after the proxy healed a
  new leader took over at term 2, saw the committed lease, admitted one more,
  and the stale writer returned `ErrFenced` across the same eleven-path
  mutation matrix with no state change (final snapshot: 2 leases).
- `TestBackendConcurrentWriterTakeoverConflictAgainstRealEtcd` revoked the
  active session while replica-b was campaigning. Eight concurrent stale
  admissions all returned `ErrFenced`; replica-b took over at term 2 with the
  existing lease preserved; four concurrent admissions on the new leader
  produced exactly one success (the others were conflict/capacity); the final
  snapshot had 2 leases and no stale-writer pod.
- `TestBackendAuthACLAgainstRealEtcd` ran against a separate temporary local
  auth-enabled etcd on `http://127.0.0.1:23791`: a root-authenticated admin
  created a unique restricted user/role for a unique prefix, the authorized
  backend admitted a lease, and backends with no credentials, a wrong password,
  or a prefix outside the ACL were rejected. Credentials were generated for the
  local run and supplied through environment variables; none are committed.
- `TestBackendTLSConfigAgainstRealEtcd` (optional TLS endpoint check) was
  skipped in the 2026-12-18 recorded run because `ETCD_TLS_ENDPOINT` was not
  set; the 2026-12-19 local TLS listener run below exercises it.

### Local TLS listener validation (2026-12-19)

`backends/etcd/run-local-etcd-tests.sh` was extended and run locally on
2026-12-19 with the local etcd v3.7.5 binary. When OpenSSL is available the
script generates a temporary CA, server certificate, and client certificate
under its temp directory (never committed), starts one temporary single-node
etcd with both `http://127.0.0.1:23790` and a TLS-only
`https://127.0.0.1:23792` client listener using `--client-cert-auth=true`,
and exports `ETCD_TLS_ENDPOINT`, `ETCD_TLS_CA`, `ETCD_TLS_CERT`, and
`ETCD_TLS_KEY` for the test process. The temp directory and all generated keys
are removed on exit.

Result for `ETCD_BIN=<local etcd v3.7.5> bash backends/etcd/run-local-etcd-tests.sh`:

- `backends/etcd` passed with `-race -count=1` (including the real-etcd
  fencing/takeover, fault/proxy, concurrent takeover, auth/ACL skip when unset,
  and TLS tests) and `backends/etcd/cmd/serve-etcd` passed; the separate
  `test/integration/etcd-adapter` module passed with `-tags k8s`.
- `TestBackendTLSConfigAgainstRealEtcd` reported `PASS` in the script's
  dedicated verbose pass. It connected to the `https://` endpoint with the
  ephemeral CA and client certificate, opened the lease backend, and admitted a
  lease. It then derived the matching plaintext `http://` endpoint and
  confirmed a backend without TLS was rejected; the client logged the failed
  `LeaseGrant` attempt (connection preface EOF/closed) and returned an error.
- While validating this path, `backends/etcd.New` was hardened so its setup
  context bounds `concurrency.NewSession` (grant/keepalive setup), while the
  client's own lifetime stays independent until `Close`; the new local
  `TestNewBoundsSessionSetupByContext` confirms an unreachable endpoint cannot
  block setup beyond the context.

This remains a single-node local TLS listener test with ephemeral generated
certificates; it does not validate an owner cluster, managed etcd, certificate
rotation, multi-node TLS, or auth/ACL plus TLS together, and G-26 remains
in-progress.

### Two-process HTTP failover

Two `serve-etcd` processes shared prefix `etcd-ha-local-1` with a static card
snapshot, `-idle-after=0`, and distinct holders `replica-a` (port 18080) and
`replica-b` (port 18081).

1. `POST /admit` on replica-a created `lease-1` (`pod-a1`, `req-a1`) and
   `lease-2` (`pod-a2`, `req-a2`); `GET /status` returned `epoch=1`,
   `revision=2`, `holder="replica-a"`, `live=2` with both leases.
2. Replica-a was stopped. After its 10s election TTL expired, replica-b became
   ready on port 18081; `GET /status` returned `epoch=2`, `revision=2`,
   `holder="replica-b"`, `live=2` with the same two leases.
3. Replaying `req-a1` on replica-b returned `lease-1` with `replayed=true`; a
   new `pod-b1` (`req-b1`) became `lease-3`, `revision=3`, `live=3`.

Both processes and the local etcd data directory were stopped/removed after
the run; test keys were deleted through the etcd client in the integration
test cleanup.

### Automated two-process HA and snapshot-restore drill (2026-12-21)

The manual two-process check above is now automated in
`backends/etcd/ha_drill_test.go` (`TestEtcdHADrillAgainstRealEtcd`, gated by
`ETCD_HA_DRILL=1`) and wired into `backends/etcd/run-local-etcd-tests.sh`.
The harness starts a temporary single-node etcd v3.7.5, builds `serve-etcd`
into its temporary directory, and locates `etcdctl`/`etcdutl` next to
`ETCD_BIN`, from `PATH`, or from `ETCDCTL_BIN`/`ETCDUTL_BIN`. Outside CI the
script prints an explicit SKIP notice if those tools are missing; in CI (or
with `REQUIRE_ETCD_HA_DRILL=1`) a missing tool fails the run. A local Windows
2026-12-21 run used the official etcd v3.7.5 etcd/etcdctl/etcdutl binaries
(downloaded locally, not committed) with Go 1.27.5:

```bash
ETCD_BIN=<local etcd v3.7.5> RUN_ADAPTER_TESTS=0 GO_TEST_FLAGS="-race -count=1" \
  bash backends/etcd/run-local-etcd-tests.sh
```

Result: `backends/etcd` (`ok`, 20.7s), `backends/etcd/cmd/serve-etcd` (`ok`,
3.2s), the dedicated TLS test `PASS`, and
`TestEtcdHADrillAgainstRealEtcd` `PASS` (8.7s). The adapter module was not
re-run in this invocation (`RUN_ADAPTER_TESTS=0`; its earlier local real-etcd
run is recorded above), and the script was run from Git Bash on Windows rather
than the CI Linux runner.

The drill used two real `serve-etcd` processes (`drill-a`, `drill-b`) against
one unique shared prefix and a temporary telemetry snapshot:

- `drill-a` admitted `drill-pod-1` (`drill-req-1`) and `drill-pod-2`
  (`drill-req-2`); `GET /status` returned `epoch=1`, `revision=2`,
  `holder=drill-a`, `live=2` with both leases.
- The test paused the `drill-a` process (`NtSuspendProcess` on Windows;
  `SIGSTOP` on Unix). After the 2s election TTL expired, `drill-b` took over
  with `epoch=2`, `revision=2`, `holder=drill-b`, `live=2` and both leases
  preserved.
- Replaying `drill-req-1` on `drill-b` returned the same lease with
  `replayed=true` and left `revision=2`; admitting `drill-pod-3` committed
  `revision=3`, `live=3` with all three leases.
- The test resumed `drill-a` (`NtResumeProcess` on Windows; `SIGCONT` on Unix).
  Its stale `POST /admit` returned HTTP 503 with
  `{"error":"lease: writer epoch is stale: election key is no longer present"}`;
  the process exited non-zero, the etcd state `ModRevision` did not change,
  `drill-b` stayed at `epoch=2`, `revision=3`, `live=3`, and no
  `drill-pod-stale` lease appeared.
- With `drill-b` still leader, the drill ran `etcdctl snapshot save` to a
  temporary file, then stopped both writers. It restored the snapshot with
  `etcdutl snapshot restore --data-dir <temp>` and started a restored etcd on
  ephemeral local ports.
- On the restored etcd, the drill verified `<prefix>/authority` = `serve`,
  `<prefix>/fence` = `2`, and `<prefix>/state` bytes equal to the pre-snapshot
  state (valid journal version 1, revision 3, three leases). Because the
  snapshot was taken while the old leader was active, the test waits for any
  pre-restore election-key lease artifact on the restored etcd to expire before
  starting a new leader.
- A wrong-authority `AuthorityAdapter` attempt on the restored prefix returned
  `ErrFenced` and left authority/fence/state unchanged. One new serve leader
  then advanced the persistent term to 3, loaded the three restored leases at
  epoch 3/revision 3, and did not change the restored state key. A stale-term
  (term 2) handle failed `Load`/`CompareAndSwap` with `ErrFenced`, a handle
  using the pre-restore active writer's election key failed
  `CheckWritable`/`CompareAndSwap` with `ErrFenced`, and a second writer could
  not campaign while the restored leader was active; state and fence stayed
  unchanged.

All binaries, snapshot files, and data directories were temporary (the
test's `TempDir` and the script's temp directory) and were removed; only
generated ephemeral local tokens were used and none are committed.

### Helm etcd render mode and adapter direct mode (local, no cluster)

Local-only checks without etcd, kubeconfig, or cluster commands:

- `bash hack/verify-chart.sh` passed render fixtures for the default file mode
  and the opt-in `admission.etcd` mode: `serve-etcd` command, replicas,
  endpoints/prefix, snapshot and auth flags, optional etcd auth/TLS mounts,
  Readiness without liveness, no journal PVC/audit mount, and failure fixtures
  for missing endpoints/prefix, non-empty `auditLog`, invalid replicas, static
  holder with multiple replicas, and incomplete TLS/auth settings.
- Multi-replica `admission.etcd` availability render fixtures (2026-12-21):
  the default multi-replica render includes a `policy/v1` PodDisruptionBudget
  (`minAvailable: 1`), preferred pod anti-affinity, and a `ScheduleAnyway`
  topology spread on `kubernetes.io/hostname`; single-replica etcd and
  file/legacy modes render none of them. Explicit opt-ins for
  `required` anti-affinity, `DoNotSchedule` spread, `minAvailable: 2`,
  `maxSkew: 2`, and custom topology keys render; disabling each control omits
  it; invalid values (`minAvailable` 0/2/non-integer, bad anti-affinity mode,
  empty topology keys, bad `whenUnsatisfiable`, `maxSkew: 0`) fail to render.
  `bash hack/verify-chart.sh` reported
  `security-context: checked 7 manifest file(s)` and
  `chart: render fixtures passed`, and the existing etcd strict/TLS/PVC/audit
  fixtures still passed.
- `cd plugins/kube-scheduler && go test -tags k8s ./...` passed the direct-mode
  unit tests using an in-memory fake `LeadershipBackend` (no real etcd):
  local/HTTP modes unchanged; `NewWithDirectConfig` validation and
  `NewWithConfig` fail-closed behavior; Reserve/PreBind/Bind/complete lifecycle
  with same-cycle replay; commit-time capacity and duplicate-pod rejection
  across two plugin instances sharing a fake linearizable backend; pending
  overlay; `LookupCreate` recovery for a lost Reserve response; abort-key retry
  and Bind-failure rollback; ambiguous commit reconciliation for
  Reserve/Activate/Abort/Complete; `Done` closure and `ErrFenced` fail-closed
  latches (BindFunc not called); `CompleteDirectLease` idempotence and
  `ReclaimDirectLeases` expiry; local helper rejection in direct mode.
- `test/integration/etcd-adapter` (separate module, no etcd dependency added to
  the plugin module) passed against local etcd v3.7.5:
  `TestDirectAdapterLifecycleFailoverAndAuthorityAgainstRealEtcd` covers
  Reserve/PreBind/Bind, authority loss after leader close, takeover at term 2,
  completion, and rejection of `serve` authority on an `adapter`-bound prefix.

These checks are local render/unit/real-etcd evidence only. The adapter has not
been deployed in an owner cluster; shared audit durability and etcd backup/restore
are not implemented (ADR 0004 records these boundaries).

## Result

- `TestBackendFencingAndTakeoverAgainstRealEtcd` passed against real etcd: the
  stale writer returned `ErrFenced` for all eleven mutation/read paths,
  replica-b took over at term 2 with the committed lease preserved, an
  idempotent `request_id` replay returned the same lease, and replica-c took
  over at term 3 with both committed leases.
- The two-process HTTP run admitted `lease-1` and `lease-2` under holder
  `replica-a` (`epoch=1`, `revision=2`), failed over to `replica-b`
  (`epoch=2`, same two leases), replayed `req-a1` with `replayed=true`, and
  admitted `lease-3` at `revision=3` (`live=3`).
- The automated two-process drill passed locally: `drill-a` admitted two
  leases (`epoch=1`, `revision=2`), paused and resumed to HTTP 503 fencing
  after `drill-b` took over at `epoch=2` (same leases, `request_id` replay,
  new lease at `revision=3`), and the snapshot save -> stop writers -> restore
  drill verified authority `serve`, fence term `2`, state revision 3, a new
  leader advancing to term 3, and rejection of wrong-authority, stale-term,
  and pre-restore active-writer use without state changes.
- Helm `admission.etcd` render fixtures (including multi-replica PDB and
  preferred/required separation fixtures), adapter direct-mode fake-backend
  tests, and the separate real-etcd adapter integration test passed locally;
  the adapter and Helm mode still have no owner-cluster deployment validation.
- The 2026-12-18 local fault run passed the in-process proxy partition test,
  the concurrent stale-writer/takeover conflict test, and the local auth/ACL
  endpoint test; the optional TLS endpoint test was skipped in that run and
  passed in the 2026-12-19 local TLS listener run documented above (with
  plaintext rejection and setup-context bounding).

## Reproduce

```bash
# Start a local etcd v3.7.5 endpoint on 127.0.0.1:2379, then:
cd backends/etcd
ETCD_ENDPOINT=http://127.0.0.1:2379 go test -race ./...

# Two-process HTTP check (separate terminals):
go build -o /tmp/serve-etcd ./cmd/serve-etcd
/tmp/serve-etcd -etcd-endpoints=http://127.0.0.1:2379 -etcd-prefix=etcd-ha-local \
  -etcd-holder=replica-a -addr=127.0.0.1:18080 \
  -telemetry-snapshot=../../deploy/observability/admission/snapshot.json \
  -margin-mib=0 -max-age=0 -idle-after=0 -interval=2s
/tmp/serve-etcd -etcd-endpoints=http://127.0.0.1:2379 -etcd-prefix=etcd-ha-local \
  -etcd-holder=replica-b -addr=127.0.0.1:18081 \
  -telemetry-snapshot=../../deploy/observability/admission/snapshot.json \
  -margin-mib=0 -max-age=0 -idle-after=0 -interval=2s

# Local-only render/adapter checks (no cluster or etcd required):
bash hack/verify-chart.sh
cd plugins/kube-scheduler && go test -tags k8s ./...

# Direct adapter integration against local etcd:
cd test/integration/etcd-adapter
ETCD_ENDPOINT=http://127.0.0.1:2379 go test -tags k8s -v ./...

# Reproducible local harness (starts temporary etcd; ETCD_BIN is not committed).
# It auto-runs the two-process HA and snapshot-restore drill when etcdctl and
# etcdutl are available next to ETCD_BIN, on PATH, or via ETCDCTL_BIN/ETCDUTL_BIN;
# outside CI a missing tool prints an explicit SKIP notice unless
# REQUIRE_ETCD_HA_DRILL=1 is set.
ETCD_BIN=/path/to/etcd bash backends/etcd/run-local-etcd-tests.sh

# Supply etcdctl/etcdutl explicitly when they are not next to ETCD_BIN:
ETCD_BIN=/path/to/etcd \
  ETCDCTL_BIN=/path/to/etcdctl ETCDUTL_BIN=/path/to/etcdutl \
  bash backends/etcd/run-local-etcd-tests.sh

# Or run only the drill test with an existing temporary etcd endpoint and
# prebuilt serve-etcd binary:
cd backends/etcd
ETCD_HA_DRILL=1 ETCD_ENDPOINT=http://127.0.0.1:23790 \
  SERVE_ETCD_BIN=/tmp/serve-etcd ETCD_BIN=/path/to/etcd \
  ETCDCTL_BIN=/path/to/etcdctl ETCDUTL_BIN=/path/to/etcdutl \
  go test -race -count=1 -run '^TestEtcdHADrillAgainstRealEtcd$' -v .

# Optional local auth/ACL endpoint test (temp credentials generated at runtime):
cd backends/etcd
ETCD_ENDPOINT=http://127.0.0.1:23791 \
ETCD_AUTH_ENDPOINT=http://127.0.0.1:23791 \
ETCD_AUTH_ROOT_USER=root ETCD_AUTH_ROOT_PASSWORD='<local-root-password>' \
go test -race -count=1 -run TestBackendAuthACLAgainstRealEtcd -v .
```

## Boundary

- It is not the owner-approved multi-node cluster run required by RFC 0001
  acceptance item 6; the owner reported on 2026-12-17 that no writable/read-only
  cluster or GPU is available and no validation namespace is approved, so any
  cluster write remains blocked.
- The earlier stale-leader case used server-side lease revocation and an
  in-process TCP proxy partition (connection cut/blackhole and heal). The
  2026-12-21 automated drill adds a live process pause/resume
  (`NtSuspendProcess`/`NtResumeProcess` on Windows, `SIGSTOP`/`SIGCONT` on
  Unix), but still uses one local etcd server and does not cover a multi-node
  network partition; ambiguous etcd response reconciliation was not exercised
  through a proxy.
- The 2026-12-21 snapshot drill restored a local single-member etcd snapshot
  into a temporary data directory on ephemeral ports after stopping the two
  serve-etcd writers. It does not validate a multi-member etcd cluster restore,
  member reconfiguration, auth/TLS snapshot restore, managed etcd, or an
  owner-cluster run, and it ships no production backup/restore CLI or shared
  audit sink (RFC 0003 / ADR 0004 keep those owner decisions). The drill
  requires locally available `etcdctl`/`etcdutl`; outside CI the harness skips
  explicitly when they are absent, while CI's real-etcd job uses the official
  etcd release archive that includes them.
- The local auth/ACL test used a single-node auth-enabled etcd and a
  default/root-certificate-free HTTP endpoint. The 2026-12-19 local TLS check
  used a single-node TLS listener with ephemeral CA/server/client certificates
  and `--client-cert-auth=true`; no managed-etcd cluster, certificate rotation,
  or combined auth/ACL-plus-TLS endpoint validation was run.
- The Helm `admission.etcd` mode is render-tested only (including the optional
  multi-replica PDB and preferred/required anti-affinity/topology-spread
  rendering) and the chart has not been deployed to a cluster. The adapter
  direct mode has local fake-backend and local real-etcd integration tests,
  but no cluster deployment or owner-cluster two-replica run; shared audit
  durability and etcd backup/restore are not implemented (ADR 0004).
- No multi-minute soak, managed-etcd latency, multi-node TLS endpoint test,
  auth/ACL cluster test, or HA SLA is claimed. G-26 remains in-progress until
  the RFC 0001 acceptance evidence is complete; shared audit sink and etcd
  snapshot backup/restore remain proposed/operator-owned (RFC 0003, ADR 0004).
