# etcd transactional lease backend — local evidence

> Status: local evidence only; G-26 remains in-progress ｜ last updated: 2026-12-19.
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
local TLS/auth/ACL and direct-adapter integration paths pass. This is local
integration evidence only; owner-cluster two-replica HA remains unvalidated.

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

### Helm etcd render mode and adapter direct mode (local, no cluster)

Local-only checks without etcd, kubeconfig, or cluster commands:

- `bash hack/verify-chart.sh` passed render fixtures for the default file mode
  and the opt-in `admission.etcd` mode: `serve-etcd` command, replicas,
  endpoints/prefix, snapshot and auth flags, optional etcd auth/TLS mounts,
  Readiness without liveness, no journal PVC/audit mount, and failure fixtures
  for missing endpoints/prefix, non-empty `auditLog`, invalid replicas, static
  holder with multiple replicas, and incomplete TLS/auth settings.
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
- Helm `admission.etcd` render fixtures, adapter direct-mode fake-backend tests,
  and the separate real-etcd adapter integration test passed locally; the
  adapter and Helm mode still have no owner-cluster deployment validation.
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

# Reproducible local harness (starts temporary etcd; ETCD_BIN is not committed):
ETCD_BIN=/path/to/etcd bash backends/etcd/run-local-etcd-tests.sh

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
- The stale-leader case used server-side lease revocation and an in-process
  TCP proxy partition (connection cut/blackhole and heal), not a live process
  pause/SIGSTOP or a multi-node/owner-cluster network partition; ambiguous etcd
  response reconciliation was not exercised through a proxy.
- The local auth/ACL test used a single-node auth-enabled etcd and a
  default/root-certificate-free HTTP endpoint. The 2026-12-19 local TLS check
  used a single-node TLS listener with ephemeral CA/server/client certificates
  and `--client-cert-auth=true`; no managed-etcd cluster, certificate rotation,
  or combined auth/ACL-plus-TLS endpoint validation was run.
- The Helm `admission.etcd` mode is render-tested only and the chart has not been
  deployed to a cluster. The adapter direct mode has local fake-backend and
  local real-etcd integration tests, but no cluster deployment or owner-cluster
  two-replica run; shared audit durability and etcd backup/restore are not
  implemented (ADR 0004).
- No multi-minute soak, managed-etcd latency, multi-node TLS endpoint test,
  auth/ACL cluster test, or HA SLA is claimed. G-26 remains in-progress until
  the RFC 0001 acceptance evidence is complete; shared audit sink and etcd
  snapshot backup/restore remain proposed/operator-owned (RFC 0003, ADR 0004).
