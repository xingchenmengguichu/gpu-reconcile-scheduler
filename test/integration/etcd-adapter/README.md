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

It is local/real-etcd integration evidence only, not owner-cluster two-replica
HA validation; G-26 remains in-progress.
