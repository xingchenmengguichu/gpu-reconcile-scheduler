# etcd lease backend

`backends/etcd` implements `pkg/lease.SnapshotBackend` with etcd v3
transactions and election-session ownership. It is local/real-etcd test
evidence only; no owner-cluster two-replica HA claim is made (see
[docs/rfcs/0001-leader-election-fencing.md](../../docs/rfcs/0001-leader-election-fencing.md)
and [evidence/etcd-ha.md](../../evidence/etcd-ha.md)).

## Local etcd test harness

Requirements:

- etcd v3.7.x binary available as `ETCD_BIN` or on `PATH` (not committed);
- Go 1.26+;
- an unused pair of local ports (defaults `23790` and `23800`, override with
  `ETCD_CLIENT_PORT` / `ETCD_PEER_PORT`);
- OpenSSL on `PATH` for the optional local TLS listener check (default TLS
  client port `23792`, override with `ETCD_TLS_CLIENT_PORT`). If OpenSSL is
  absent the script prints a skip notice and the TLS test skips cleanly.

Run the backend tests and the separate direct-adapter integration module
against a temporary single-node etcd started by the script:

```bash
ETCD_BIN=/path/to/etcd bash backends/etcd/run-local-etcd-tests.sh
```

The script creates a temporary data directory and, when OpenSSL is available,
generates an ephemeral CA, server certificate, and client certificate under
that temp directory. It starts one temporary single-node etcd with a plaintext
client URL plus a TLS-only client URL using `--client-cert-auth=true`, waits
for `/health`, exports `ETCD_ENDPOINT` and the `ETCD_TLS_*` certificate paths,
and removes the temp directory (including all generated keys/certs) on exit.
When TLS is enabled the script runs `TestBackendTLSConfigAgainstRealEtcd` in a
dedicated verbose pass and fails unless that test reports PASS; the test
requires an `https://` endpoint, connects with the ephemeral CA/client pair,
and verifies that a plaintext connection to the TLS listener is rejected.
Set `RUN_ADAPTER_TESTS=0` to run only `backends/etcd`. Override race/count flags
with `GO_TEST_FLAGS` (default `-race -count=1`).

Manual run against an already running etcd:

```bash
cd backends/etcd
ETCD_ENDPOINT=http://127.0.0.1:2379 go test -race ./...

cd ../../test/integration/etcd-adapter
ETCD_ENDPOINT=http://127.0.0.1:2379 go test -tags k8s -v ./...
```

Tests skip cleanly when `ETCD_ENDPOINT` is unset. The harness also runs the
automated HA and snapshot-restore drill described below when etcdctl and etcdutl
are available; set `RUN_HA_DRILL=0` to skip it locally. Outside CI the script
prints an explicit SKIP notice when those tools are missing; in CI (or with
`REQUIRE_ETCD_HA_DRILL=1`) a missing tool fails the run. Point `ETCDCTL_BIN` /
`ETCDUTL_BIN` at local tools, install them on `PATH`, or place them next to
`ETCD_BIN` (the official etcd release archive ships all three binaries).

`TestBackendAuthACLAgainstRealEtcd` and `TestBackendTLSConfigAgainstRealEtcd`
are optional local endpoint checks:

- auth/ACL: `ETCD_AUTH_ENDPOINT`, `ETCD_AUTH_ROOT_USER`,
  `ETCD_AUTH_ROOT_PASSWORD` pointing at an auth-enabled local etcd. The test
  creates a unique restricted user/role for a unique prefix and deletes it on
  cleanup; generate the root credential locally (for example with `etcdctl`) and
  do not commit it.
- TLS: `ETCD_TLS_ENDPOINT` (must use `https://`), `ETCD_TLS_CA`,
  `ETCD_TLS_CERT`, `ETCD_TLS_KEY` pointing at a TLS-enabled local etcd and
  locally generated certificate files. The test also derives the matching
  plaintext `http://` endpoint and verifies that a backend without TLS is
  rejected by the TLS-only listener.

## Fault-injection coverage

`fault_test.go` adds an in-process TCP proxy around the real etcd endpoint:

- `TestBackendProxyPartitionFencesStaleLeaderAgainstRealEtcd` cuts active
  connections, blackholes new ones past the election TTL, verifies operations
  fail closed without changing etcd state, heals the proxy, and checks that a
  new leader takes over at term 2 while the stale writer returns `ErrFenced`
  across the mutation matrix.
- `TestBackendConcurrentWriterTakeoverConflictAgainstRealEtcd` revokes the
  active session while a second replica campaigns, runs concurrent stale
  writer admissions alongside the new leader's admissions, and verifies only
  the new leader commits and capacity is not overcommitted.

These are local real-etcd tests; the drill below now covers a live process
pause/resume, but both remain local evidence, not an owner-cluster two-replica
HA run.

## Automated HA and snapshot-restore drill

`TestEtcdHADrillAgainstRealEtcd` (`ha_drill_test.go`, gated by
`ETCD_HA_DRILL=1`) runs against the temporary real etcd started by
`run-local-etcd-tests.sh` and two real `serve-etcd` processes sharing one
prefix:

- replica-a admits two leases; replica-a is paused (`SIGSTOP` on Unix,
  `NtSuspendProcess` on Windows), replica-b takes over at epoch/term 2 and
  preserves both leases, replays the original `request_id`, and commits a new
  admission at revision 3;
- replica-a is resumed, its stale admission is fenced (HTTP 503, no state
  change), and the process exits non-zero without serving further mutations;
- an operator-style `etcdctl snapshot save` is taken, all writers are stopped,
  `etcdutl snapshot restore` writes a temporary data directory, and a restored
  etcd is started on ephemeral local ports;
- the restored authority marker (`serve`), persistent fence term, and state key
  (valid journal with three leases) are verified; wrong-authority use is
  rejected with `ErrFenced`; one new leader advances the term to 3 and loads
  the restored leases; stale-term and pre-restore active-writer handles are
  fenced without changing state; a second active writer cannot campaign.

The test creates only temporary files/data directories (under its `TempDir`),
builds `serve-etcd` into the script's temp directory, uses a generated local
bearer token, and requires neither committed binaries nor committed
certificates/data. It does not ship a production backup CLI or audit sink
(ADR 0004 / RFC 0003 keep those operator-owned).

The harness runs the drill automatically. To run only the drill test against
an existing temporary etcd endpoint with a prebuilt `serve-etcd` binary:

```bash
cd backends/etcd
ETCD_HA_DRILL=1 ETCD_ENDPOINT=http://127.0.0.1:23790 \
  SERVE_ETCD_BIN=/tmp/serve-etcd ETCD_BIN=/path/to/etcd \
  ETCDCTL_BIN=/path/to/etcdctl ETCDUTL_BIN=/path/to/etcdutl \
  go test -race -count=1 -run '^TestEtcdHADrillAgainstRealEtcd$' -v .
```
