# Direct adapter + etcd integration test

This separate Go module exercises the kube-scheduler adapter's direct lease
mode against a real etcd v3 endpoint without adding an etcd dependency to
`plugins/kube-scheduler`.

Requirements:

- `ETCD_ENDPOINT` pointing at a local/dedicated test etcd endpoint (for example
  `http://127.0.0.1:12379`);
- the test creates a unique prefix and deletes it on cleanup;
- `go test -tags k8s ./...` from this directory.

Run:

```bash
cd test/integration/etcd-adapter
ETCD_ENDPOINT=http://127.0.0.1:2379 go test -tags k8s -v ./...
```

The test covers:

- direct adapter Reserve/PreBind/Bind with commit-time Store checks;
- authority loss after the leader closes (`ErrDirectAuthorityLost`);
- takeover by a second adapter backend with term 2 and lease completion;
- rejection of `serve` authority on an `adapter`-bound prefix.

For a temporary local etcd plus both the `backends/etcd` fault-injection tests
(including the in-process proxy partition and concurrent takeover-conflict
cases) and this module, see
[backends/etcd/README.md](../../../backends/etcd/README.md) and run
`ETCD_BIN=/path/to/etcd bash backends/etcd/run-local-etcd-tests.sh` from the
repository root. Tests skip cleanly when `ETCD_ENDPOINT` is unset.

It is local/real-etcd integration evidence only, not owner-cluster two-replica
HA validation; G-26 remains in-progress.
