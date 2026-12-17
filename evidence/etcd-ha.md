# etcd transactional lease backend — local real-etcd evidence

> Status: local evidence only; G-26 remains open ｜ last updated: 2026-12-17.
>
> This page records local tests against a real etcd v3.7.5 server for the
> `backends/etcd` storage backend and `serve-etcd` command. It is not an
> owner-cluster two-replica run, not a production HA claim, and not a security
> certification.

## What was tested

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
  over with term 3 and observes both committed leases.

The root lease tests additionally exercise the `SnapshotBackend` contract with
an in-memory fake (`TestOpenStoreWithBackendUsesLinearizableContract`,
`TestBackendUnknownOutcomeDoesNotClaimCommit`,
`TestBackendCASConflictIsStaleRevision`).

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
```

## What this does not prove

- It is not the owner-approved multi-node cluster run required by RFC 0001
  acceptance item 6; the namespace/context/window still need owner confirmation
  before any cluster write.
- The stale-leader case used server-side lease revocation, not a live process
  pause/SIGSTOP or a network partition proxy; ambiguous etcd response
  reconciliation was not exercised through a proxy.
- The kube-scheduler adapter etcd authority mode, Helm etcd deployment mode,
  two-replica Kubernetes manifests, and audit-log durability with a shared sink
  are not implemented in this step.
- No multi-minute soak, managed-etcd latency, TLS/ACL cluster test, or HA SLA
  is claimed. G-26 stays open until the RFC 0001 acceptance evidence is
  complete.
