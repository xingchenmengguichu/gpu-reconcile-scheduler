# Runbook

Each alert below names the first checks. The order is deliberate: freshness
first, then the card, then the process, then the configuration.

## ReconcileGapHigh

The declared free memory exceeds the measured free memory by more than 2 GiB on
one card for 10 minutes.

1. Read `reconcile_gap_mib{node,card}` and `directory_stale_cards`.
2. Check for an undeclared holder process on the node (`nvidia-smi`).
3. Check whether the telemetry file or adapter is stale; the file exporter's
   `telemetry_sample_age_seconds` is a separate metric.
4. Do not lower `reconcile.margin_mib` to clear the alert.

## StaleCardTelemetry

The extender received a card marked stale for 5 minutes.

1. Check `directory_stale_cards` and the snapshot timestamp.
2. Check the node clock and the collector interval.
3. If the card was removed, confirm the next request no longer includes it.
4. Do not disable the max-age check to restore admissions.

## TelemetrySampleOld

The file exporter sees a sample older than 30 seconds for 5 minutes.

1. Check the collector job or DaemonSet on the GPU node.
2. Check that `hack/collect-gpu-telemetry.sh` can run `nvidia-smi`.
3. Check the file path and permissions used by the exporter.
4. The gate will reject the card once `telemetry.max_age` is exceeded.

## ExtenderDown

Prometheus cannot scrape the extender.

1. Check the pod and service endpoints.
2. Check `/healthz` from inside the cluster.
3. Check the scrape annotation or ServiceMonitor and the port.
4. The recommended extender configuration uses `ignorable: false`, so a filter
   error or timeout blocks the pod; it does not fall back to stock placement.
   Confirm the scheduler configuration before changing anything.

## AdmissionDown

Prometheus cannot scrape the admission service (`job="admission"`).

1. Check the pod, Service, ServiceMonitor component label (`admission`), and
   `/healthz`/`/readyz` through a port-forward. A pod that exits during
   startup may be missing named callers or an `evidence_observer`; see
   [Admission evidence observer startup and token compromise](#admission-evidence-observer-startup-and-token-compromise).
2. Check that the Recreate rollout is not stuck on the journal PVC and that the
   journal path is inside the mounted volume.
3. Check the trusted snapshot mount and that `serve` has read access to it.
4. Do not start a second replica or overlap old/new pods on the journal; this
   service is single-writer with no leader election.

## AdmissionNotReady

The admission service reports `admission_ready == 0` for 5 minutes.

1. Read `/readyz` and the service log; check that the journal is readable and
   its directory accepts writes. Readiness re-runs a bounded writability probe
   (`ReadyTimeout`, default 2s); a persistent `ErrWriterBusy` means another
   writer or a stuck lock holder, not a reason to start a second writer.
   Ordinary API operations are separately bounded by `-operation-timeout`
   (default 5s) and return 503 while a lock stays busy; the reclaim loop logs
   and retries on the next interval instead of exiting. A 503 from `/admit` or
   a transition is safe to retry with the same `request_id` once the lock is
   released.
2. Check for `ErrFenced`/`ErrStaleRevision` or a missing/corrupt journal after a
   handoff; restore the last good journal or explicitly start a single writer.
3. Check audit-log health: a last append failure or broken latch fails readiness
   until a later append succeeds or the storage is repaired.
4. Check snapshot load errors (including no fresh lease-owned card under the
   configured gate/ownership policy), disk full conditions, and reclaim-loop
   failures.
5. Do not delete lease records directly to clear readiness.

## Admission evidence observer startup and token compromise

Active `serve` requires named callers from `-auth-config` and at least one
caller marked `"evidence_observer": true`. Startup fails when named callers or
the observer role are missing.

A minimal active configuration keeps the lease owner separate from the
observer. The file contains bearer tokens, so mount it as a Secret or keep it
mode `0600`:

```json
{
  "callers": [
    {"name": "scheduler-a", "token": "...", "tenants": ["team-a"]},
    {"name": "evidence-observer", "token": "...", "evidence_observer": true}
  ]
}
```

Admission reads `-auth-config` at startup; it has no hot reload or revocation
endpoint. Change the mounted Secret or file and restart exactly one writer.
The observer is a privileged cross-tenant terminal-completion identity: it can
complete or abort any lease and the server records its caller name as
`observed_by`. Evidence authorization does not make the observation truthful.
A compromised observer token can fabricate release evidence:

1. Stop the active admission service if evidence trust is lost or fabricated
   terminal completions are suspected; do not start a second writer.
2. Rotate or revoke the compromised token in the auth-config Secret or file
   and restart one replica. Do not fall back to open or shared-token
   compatibility mode for the active service; those modes remain
   self-attestation-compatible and are not part of the active claim.
3. Inspect the lease journal's `terminal_evidence` records and the audit log's
   `complete`/`abort` entries for the compromised caller name
   (`caller`/`observed_by`), and verify the expected lease states and capacity.
   If fabricated releases are suspected, restore a consistent journal/audit
   pair from backup before re-enabling the service.

## AdmissionErrorRateHigh

More than 5 percent of admission requests returned HTTP 400 or above for 10
minutes.

1. Break down `admission_requests_total` and `admission_errors_total` by
   `method` and `code`.
2. A 409 includes expected gate/feasibility/capacity rejections; check the
   error body and the request’s card snapshot.
3. A 404 often means `card_id`/`node` does not match the trusted snapshot; a
   503 means the store is fenced, stale, or busy on the journal writer lock;
   retry an idempotent admission or transition once the lock holder finishes.
4. Check the auth token and whether long-lived clients are sending
   `/heartbeat` before `-idle-after` expires their leases.
5. If `-audit-log` is configured, read recent `reject` events for the exact
   gate, feasibility, tenant, caller, or card error text.

## Admission audit log write failures

`admission_audit_write_errors_total` is non-zero or the service log reports an
audit append failure.

1. Check the journal PVC for free space and read-only mounts; the audit log and
   lease journal share the volume by default.
2. Confirm the audit file is under the mounted PVC path and writable by UID
   65532; a corrupt or truncated log fails startup rather than being rewritten.
3. The lease journal remains authoritative: requests can still succeed while
   audit appends fail, and maintenance reclaim/compaction failures increment the
   same counter. Readiness stays 503 until a later successful append clears a
   transient error; a broken rotation/partial-write latch requires storage
   repair and restart. Do not assume the audit file is complete until the
   counter stops increasing and a new event appears in the file.
4. Do not delete the audit log to clear the alert; archive or repair the
   storage first, and restore a consistent journal/audit pair from backup.

## Admission journal backup and restore

The lease journal and optional audit log are files on the ReadWriteOnce volume
(`/var/lib/gpu-reconcile` in the Helm and kustomize defaults). There is no
scheduled backup job; the Helm PVC keep policy protects against uninstall, not
against deletion or corruption. Use the offline `backup` command when the
binary is available (for example in a helper pod mounting the PVC); otherwise
the manual copy sequence below remains valid.

1. Quiesce the single writer before backing up: stop the pod (for example
   scale the Deployment to 0) so no admission, reclaim, or audit write is in
   flight. Do not run a second writer against the same volume. The command's
   non-blocking lock probe detects a concurrent write, not an idle `serve`.
2. Run `gpu-reconcile-scheduler backup create -journal <leases.json>
   [-audit-log <events.jsonl>] -output <backup-dir>`; it validates the journal
   (including compacted create-request tombstones) and audit chain (including
   rotated `.1..N` and optional `.N.gz` segments) and writes a SHA-256
   `manifest.json`. Then run `backup verify -input <backup-dir>` and archive
   the whole directory. Record `/status` revision/audit sequence in the backup
   note before stopping the pod when possible.
3. Restore only after removing the old writer: run `backup restore -input
   <backup-dir> -journal <target> [-audit-log <target>]` (add `-force` only
   when deliberately replacing targets or removing stale audit segments). If
   using manual copy, copy both files
   as a pair with UID/GID 65532 ownership and mode `0600`. A corrupt or
   truncated journal or audit log fails startup closed; do not truncate or
   hand-edit records to make it boot. If a restore is interrupted or fails
   mid-install, `<journal>.restore-in-progress` remains and startup fails
   closed; inspect the rollback/target state, restore a consistent pair from
   backup, and remove the marker only after verification.
4. Before scaling back to one replica, optionally validate the journal with
   `gpu-reconcile-scheduler recover -journal <path> -snapshot <snapshot.json>`
   or start `serve` with the trusted snapshot and check `/status` and
   `/readyz`. Restore all replicas to one writer only; the service has no
   leader election or distributed fencing.

## ExtenderErrorRateHigh

More than 5 percent of filter, prioritize, or preempt requests return 400 or
above for 10 minutes.

1. Check `extender_requests_total` and `extender_errors_total` by method.
2. A 401 means the shared token does not match.
3. A 400 means the request body is malformed or exceeds 1 MiB.
4. Check the extender logs and the scheduler's extender configuration.

## ExtenderLatencyHigh

The p95 request latency is above one second for 10 minutes.

1. Check the request rate and the node CPU.
2. Check whether card lists grew unexpectedly.
3. Confirm the scheduler timeout is larger than the observed p99.
4. Add a timeout and a fallback before raising concurrency.

## LeaseGateControllerDown

Prometheus cannot scrape the lease-gate controller (`job="lease-gate-controller"`).

1. Check the Pod, the `<fullname>-lease-gate-controller` Service, and the
   `metrics` port (default `9094`, `leaseGateController.metricsPort`). The
   Service must expose both `webhook` and `metrics`; `/healthz` on the metrics
   port confirms the listener is alive.
2. Check the `-metrics-addr` argument, the Pod scrape annotations, the
   ServiceMonitor `metrics` endpoint, and the `app.kubernetes.io/component:
   lease-gate-controller` label that supplies the job name.
3. Check startup logs for webhook TLS file errors, port collisions between
   `leaseGateController.metricsPort` and the webhook port, or Kubernetes API
   authorization failures while the controller watches Pods.
4. Do not start a second replica. The controller is single-replica,
   single-writer with `Recreate`; matching Pod creates fail closed
   (`failurePolicy: Fail`) until the webhook and controller recover.

## LeaseGateControllerNotReady

The lease-gate controller reports `lease_gate_controller_ready == 0` for 5
minutes.

1. Port-forward the metrics port and read `/readyz` and `/healthz`; `/readyz`
   returns 503 until the Pod informer cache syncs.
2. Check controller logs and Kubernetes API reachability for the controller
   Role (`pods`: `get`, `list`, `watch`, `patch`, `delete`) in
   `activeLoop.namespace`.
3. Confirm the webhook TLS Secret is mounted with `tls.crt` and `tls.key` and
   that `leaseGateController.metricsPort` does not equal the webhook port.
4. Read `lease_gate_controller_reconcile_total{outcome="error"}` and the
   webhook/controller metrics. Readiness recovers after cache sync; do not
   bypass readiness or start a second replica.

## ObserverDown

Prometheus cannot scrape the observer (`job="observer"`).

1. Check the `<fullname>-observer` Pod and Service, its `metrics` port
   (default `9093`, `leaseController.metricsPort`), and the `-metrics-addr`
   argument. Use `/healthz` on that port through a port-forward.
2. Check the Pod scrape annotations, the ServiceMonitor `metrics` endpoint,
   and the `app.kubernetes.io/component: observer` label that supplies the job
   name.
3. Check observer startup logs for missing `-device-release-source`,
   telemetry snapshot mount errors, credential Secret problems, or Kubernetes
   API authorization failures for the Pod Role.
4. Do not start a second observer. One replica owns terminal evidence
   submission and the Deployment uses `Recreate`.

## ObserverNotReady

The observer reports `lease_controller_ready == 0` for 5 minutes.

1. Port-forward the metrics port and read `/readyz` and `/healthz`; `/readyz`
   returns 503 until the Pod informer cache syncs, while `/healthz` stays 200.
2. Check observer logs and Kubernetes API access for the observer Role (`pods`:
   `get`, `list`, `watch`) in `activeLoop.namespace`. A missing cache sync
   keeps readiness at 503 even though the process is alive.
3. Check `lease_controller_errors_total{operation}` for
   `live_leases`, `pod_lookup`, `list_pods`, or `device_release_snapshot`
   failures and inspect `lease_controller_evidence_blocked_total` for stuck
   evidence. The observer fails closed rather than releasing capacity without
   ordered independent release evidence.
4. Do not disable evidence checks or start a second observer to clear the
   alert; fix the cache, API, or snapshot input and let one replica recover.

## LeaseReclaimStalled

Active leases exist but no reclaim happened for 30 minutes. This alert is for a
real scheduler adapter; the reference exporter cannot fire it because its active
gauge is zero at scrape time.

1. List active leases and their `LastActiveMillis`.
2. Find leases whose pod is gone.
3. Call `Executor.Reclaim`; do not delete a lease record directly.
4. Fix the caller that stopped reporting activity.

## ShareDeviationHigh

The cumulative ledger is more than 10 percentage points from its target for 30
minutes. This alert is for a real adapter; the reference exporter replays a
fixed trace.

1. Compare the instantaneous and cumulative shares for the same arrivals.
2. Check the target shares and the demand trace.
3. Do not change the target to clear the alert.

## ReservationControllerDown

Prometheus cannot observe the `reservation-controller` target: the alert uses
`absent(up{job="reservation-controller"}) or up{...} == 0`, so a missing scrape
target also triggers after five minutes.

1. Confirm the process is running and its `-metrics-addr` is reachable.
2. Check the controller logs for queue/outbox writer-lock conflicts or invalid
   telemetry snapshots. A second controller on the same files fails closed.
3. Check `/healthz`, `/readyz`, and `/metrics` on the controller listener; use
   HTTPS when `-metrics-tls-cert`/`-metrics-tls-key` or
   `reservationController.tls` is enabled.
4. Do not delete the queue or outbox file to recover; inspect its JSON state
   and restart one controller writer.

## ReservationHoldFailure

Admission rejected a reservation hold in the last ten minutes. The controller
replans automatically after a failed hold.

1. Check `reservation_hold_total{outcome="failed"}` and controller logs for the
   admission error class (conflict, stale gate, ownership, or invalid device).
2. Compare the admission service's card snapshot and device inventory with the
   controller's `-telemetry-snapshot` and `-device-map`.
3. Inspect `/status` on admission for live leases competing for the same card,
   device, or partition.
4. If the conflict is expected, let the queue replan; otherwise refresh
   telemetry or fix the stale controller inputs.

## ReservationNotificationDeadLetter

The outbox has messages in `failed` state after exhausting retries.

1. Inspect the outbox JSON states without copying recipient addresses into
   tickets or logs.
2. Check SMTP connectivity, STARTTLS certificate/CA (`-smtp-ca`), and credential
   environment variables or the secret file; never print the password.
3. With `-smtp-addr` empty, delivery is dry-run; `dry_run` messages are not
   failures.
4. Correct the SMTP setup and run `reservation-controller -notifications-file
   <file> -requeue-failed` (no admission flags are needed for this mode) to
   move failed messages back to queued with a fresh retry budget. The next
   controller tick delivers them. Missed reminders that expired before delivery
   are failed rather than silently cancelled.

## ReservationWaitHigh

A queued reservation has an estimated scheduling wait above five minutes for
ten minutes.

1. Check `reservation_queue_max_wait_millis`, `reservation_bookings` by state,
   and the admission live leases.
2. Verify the telemetry snapshot is fresh; stale cards are rejected by the gate.
3. Look for held/starting bookings or held/active leases that should have
   activated or completed. Check `reservation_activation_total`,
   `reservation_events_total`, `reservation_controller_errors_total`, and the
   admission lease state; if a separate lease controller is deployed, also check
   `lease_controller_actions_total`. A managed Pod that stays missing or
   unscheduled past `-pod-start-timeout` is released and the booking replanned.
4. Confirm held windows are not blocking earlier gaps; the shared placement
   kernel backfills idle gaps before a future hold window. The wait gauge only
   considers non-terminal bookings.

## ReservationControllerErrors

The controller recorded one or more operation errors in the last ten minutes.

1. Check `reservation_controller_errors_total` by `operation` and controller
   logs. Common causes are a stale telemetry snapshot, admission/claim API
   failures, a missing `pod_image` for a managed reservation, or an allocated
   claim refusing cancellation.
2. Verify the controller's writer locks belong to one process and that its
   `-queue-file`, `-notifications-file`, telemetry, and device-map mounts are
   readable/writable as expected.
3. If a held claim is allocated, delete the Pod and wait for kubelet unprepare
   before retrying cancellation; do not release the lease early.
4. The authenticated `/v1/submit` and `/v1/cancel` endpoints are on the same
   listener as `/metrics` and are disabled unless `-control-token-env` names a
   non-empty environment variable. Use the token only over a trusted channel.

## Chart deployment of reservation-controller

`reservationController.enabled=true` renders one replica with `Recreate`, a
ReadWriteOnce state volume (fsGroup 65532), `/healthz` liveness and `/readyz`
readiness (requires a recent successful reconcile), optional metrics/control TLS
via `reservationController.tls`, optional ServiceMonitor, conditional reservation
rules, and (when `createWorkloads=true`) namespace RBAC plus node-get
ClusterRole. The chart requires either `reservationController.inputsConfigMap`
(keys such as `snapshot.json` and `device-map.json`, optional `topology.json`)
or `allowStateVolumeInputs=true` with files mounted under the state volume, and
requires `admission.enabled=true` or an explicit `reservationController.admissionURL`.
When `networkPolicy.enabled=true`, the chart adds ingress for the reservation
metrics port. SMTP credentials belong in an existing Secret referenced by
`extraEnvFrom`. Opt-in `reservationController.holdSafePlanning=true` and
`reservationController.strictHardEnd=true` render `-hold-safe-planning` and
`-strict-hard-end`; both default false and preserve legacy planning. Admission
mode supports opt-in `admission.requireTerminalEvidence`,
`admission.requireFreshActivation`, `admission.requireFreshness`,
`admission.requireActivationWindow`, and `admission.requireSliceAccounting` in
both file and etcd modes; strict terminal evidence requires clients to send
`PodGone` and `DeviceReleased` on active `/complete` and `/abort`
(legacy defaults unchanged). Optional render-only `leaseController` and
one-shot `placementController` components render their controllers with RBAC,
read-only/non-root security contexts, and probes; both default disabled and are
not a real-cluster deployment claim. With `admission.etcd.enabled=true`, multi-replica renders default to a
`policy/v1` PodDisruptionBudget (`minAvailable: 1`), preferred pod
anti-affinity, and a `ScheduleAnyway` topology spread on
`kubernetes.io/hostname`; required separation (`mode: required` /
`DoNotSchedule`) is an explicit opt-in for clusters with enough nodes, and each
control can be disabled. Single-replica etcd and file/legacy renders emit none
of these. The chart is still render-tested only; it is not an owner-cluster HA
claim. Local validation can run `ETCD_BIN=<etcd-v3.7.5> bash
backends/etcd/run-local-etcd-tests.sh`; with `etcdctl`/`etcdutl` beside the
binary it also runs the two-process pause/resume takeover and snapshot
save/restore drill. This is a test harness, not an operator backup/restore
procedure; RFC 0003 and ADR 0004 keep the operator workflow and shared audit
sink outside the repository.

With
`createWorkloads=true`, set `allowedPodImages` and pass
`-pod-start-timeout` through `extraArgs` if overriding the default; active
cancellation sets the booking to `cancelling` and waits for Pod
deletion/unprepare before releasing the active lease. The controller adopts
live leases by allocation ID and replays committed windows after a crash; a
live Pod with a terminal lease fails closed. This is a single-writer deployment,
not an HA queue.
