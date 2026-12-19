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

Tests skip cleanly when `ETCD_ENDPOINT` is unset. `TestBackendAuthACLAgainstRealEtcd`
and `TestBackendTLSConfigAgainstRealEtcd` are optional local endpoint checks:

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

These are local real-etcd tests, not a live process pause/SIGSTOP or an
owner-cluster two-replica HA run.
