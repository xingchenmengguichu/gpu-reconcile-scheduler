# 0042: Feishu rate limits, alert cooldown, and panel access audit

- Status: Accepted
- Date: 2027-01-01

## Context

ADR 0040 added deterministic alert templates, outbox dedupe/retry, Feishu URL
and destination checks, and QR confirmation handles. ADR 0041 added the narrow
authenticated panel confirmation endpoint. Three local safety gaps remained:
`FeishuSender` bounded timeout and response size but had no request-rate or
in-flight concurrency cap; the alert model had dedupe and retry backoff but no
cooldown or explicit silence policy; and panel role checks covered data
visibility and confirmation actions without a complete persisted audit of role
accesses and denied authorization attempts.

## Decision

`FeishuSender` accepts a `FeishuRateLimit` with `RequestsPerWindow`, `Window`,
and `MaxConcurrent`. Zero fields use bounded defaults (`20` requests per
minute and `4` concurrent requests); negative values fail before any network
activity. A sender-local fixed window and semaphore wait for capacity until the
context is canceled, returning `ErrFeishuRateLimit` without exposing the
webhook URL, body, or credentials. The limit is single-process state and not a
distributed quota.

`pkg/notify` adds `AlertSuppressor`, a bounded persisted JSON state machine for
local cooldown and explicit suppression rules. The suppression key is the
explicit dedupe key when present, otherwise the alert type/source/scope
identity without the event ID so repeated firing observations share a
cooldown. A firing alert inside cooldown is suppressed unless severity
escalates; a resolved notification always passes and clears the key; silence
rules match exact scope fields (empty is a wildcard) until a positive UTC
timestamp.

`QueueFeishuAlertWithPolicy` applies the policy before the existing outbox
dedupe and retry path. State is bounded to 2048 keys, loaded with validation,
written atomically with mode `0600`, and fails closed on corrupt or unsupported
content. Local panel confirmation remains explicit and continues to use its
dedicated `alert.confirm` audit record.

The panel adds an optional `-access-audit-log` path (also
`Config.AccessAuditLogPath`) for every authenticated page/API access and every
unauthenticated or forbidden request. Records use the bounded operations JSONL
schema with `scope=panel-access`, `action=panel.access`, actor, role, method,
HTTP status, and the URL path only. Query strings, alert action handles,
passwords, admission tokens, request bodies, and response bodies are never
recorded. Static assets and `/healthz` are skipped. The path must be distinct
from the confirmation store, alert outbox, and operations log. Access records
are appended after the response as best-effort diagnostics; sensitive preview
and confirmation audit records remain required in the operations log.

## Alternatives

- Applying a shared token-bucket dependency or external queue would add
  dependencies and a distributed-state contract outside the local scope.
- Persisting only global cooldown timestamps in memory would lose suppression
  across panel or worker restarts; a bounded file is dependency-free and
  testable.
- Auditing every request into the Operations log would mix access traffic with
  operation output and complicate role filtering; a separate audit file keeps
  the read-model contract and retention choices explicit.

## Consequences

- Local Feishu attempts are bounded by configurable time window and
  concurrency; real-network rate limits, target deployment quotas, and
  multi-process coordination remain owner-gated.
- Alert cooldown, escalation bypass, resolved reset, silence rules, and
  persistence are deterministic and testable without a network or new
  dependency.
- Role accesses, denied authentication, and denied visibility attempts are
  auditable without exposing query secrets or action handles.
- Existing dry-run, outbox dedupe/retry, SMTP, panel confirmation, and
  admission behavior remain unchanged.
