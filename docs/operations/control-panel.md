# Operator console

The extender can expose a small operator console on a separate listener. It is
disabled by default. The console edits four runtime settings:

| Setting | Effect |
|---|---|
| `reconcile_enabled` | Turns the pre-bind gate on or off. Off admits declared-only fits; use only for a documented rollback. |
| `margin_mib` | Headroom subtracted from measured free memory. |
| `max_age_ms` | Maximum telemetry sample age. Zero disables the age check. |
| `weights` | Interference, gap, and packing weights. At least one must be positive. |

Every accepted update increments `config_revision`, appends an audit entry, and
sets `feature_enabled{feature="reconcile"}`. The console never changes the
directory, leases, or a cluster.

## Run

```bash
export EXTENDER_ADMIN_TOKEN="$(openssl rand -hex 16)"
export EXTENDER_ADMIN_INGEST_TOKEN="$(openssl rand -hex 16)"
gpu-reconcile-scheduler extender \
  -addr=:8080 \
  -admin-addr=127.0.0.1:8081 \
  -admin-token="$EXTENDER_ADMIN_TOKEN" \
  -admin-ingest-token="$EXTENDER_ADMIN_INGEST_TOKEN" \
  -admin-tls-cert=admin-tls.crt \
  -admin-tls-key=admin-tls.key
```

Omitting `-admin-ingest-token` keeps the single-token behavior: telemetry
ingestion also accepts the admin token. With both tokens set, the collector can
use the ingest token for `POST /admin/telemetry` without gaining access to
`/admin/config` or `/admin/audit`. Omitting `-admin-tls-cert`/`-admin-tls-key`
keeps the admin listener on plain HTTP for backward compatibility; TLS requires
both flags and `-admin-addr`.

Open <http://127.0.0.1:8081/ui> and paste the token. The token is kept in the
browser tab's session storage, not in a cookie or the page source.

## API

```bash
curl -s -H "Authorization: Bearer $EXTENDER_ADMIN_TOKEN" \
  http://127.0.0.1:8081/admin/config

curl -s -X PUT \
  -H "Authorization: Bearer $EXTENDER_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"margin_mib":256}' \
  http://127.0.0.1:8081/admin/config

curl -s -H "Authorization: Bearer $EXTENDER_ADMIN_TOKEN" \
  http://127.0.0.1:8081/admin/audit
```

`GET /admin/config` returns the current revision and settings. `PUT` accepts a
partial JSON object; unknown fields are rejected by the decoder. The audit ring
holds the last 100 entries. Audit entries record the fixed actor `admin`; a
client-supplied `X-Operator` header is ignored rather than trusted for
attribution. Admin listener bind/TLS load failures abort extender startup, and
a runtime admin listener failure stops the process instead of leaving a
partially available console.

## Security

- The admin listener is separate from the scheduling API and is disabled unless
  both `-admin-addr` and `-admin-token` are set.
- The token is compared in constant time and defaults to `EXTENDER_ADMIN_TOKEN`; the `-admin-token` flag is also accepted, but an environment variable is preferred so it does not appear in the process list. Do not
  put it in a flag in a shared process list or in git.
- Bind the admin listener to localhost or a management network. The chart can
  expose it as a ClusterIP Service port when `admin.enabled` is true, with the
  token read from `admin.existingSecret`; do not put it behind a public ingress.
  Set `admin.tls.enabled=true` and `admin.tls.secretName` to serve the admin
  listener over TLS (the Secret needs `tls.crt`/`tls.key`); the default remains
  plain HTTP unless that block is enabled.
  Restrict the port to the operator and collector networks with a NetworkPolicy
  (`networkPolicy.enabled` plus `adminFrom`/`apiFrom` in the chart).
- The same listener accepts `POST /admin/telemetry?node=<node>` to ingest one
  node's snapshot. It requires the ingest token when `-admin-ingest-token` is
  set (the admin token is also accepted), or the admin token in single-token
  mode, plus `-telemetry-dir`; it writes the file atomically for the standard
  extender to merge.
- Helm `admin.ingestTokenKey` names an optional key in `admin.existingSecret`
  for the ingest token and passes it to the extender and collector by default.
  The default remains one admin token with access to all admin routes.
- The console is an operator convenience, not a multi-tenant control plane. It
  has no per-user identity or role model; audit attribution is the fixed
  `admin` actor (the `X-Operator` header is not trusted), and admin bind/TLS
  configuration errors fail startup.
