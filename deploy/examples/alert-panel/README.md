# Alert confirmation panel deployment examples

These examples show the supported single-host and single-instance deployment
boundaries for the panel confirmation flow. They contain placeholders and
Secret references only; no credentials, real hostnames, or private addresses
belong in the repository. The executable contract is
[alert-confirmation-integration.md](../../../docs/operations/alert-confirmation-integration.md).

## Same-host local flow

1. Create a local RBAC file with mode `0600` and PBKDF2-HMAC-SHA256 password
   verifiers. Derive hashes with a local helper; never commit real user
   credentials.
2. Start the panel on loopback with distinct state paths and the shared state
   directory visible to the CLI user:

```bash
gpu-reconcile-scheduler panel \
  -listen 127.0.0.1:8090 \
  -admission-url https://admission.example \
  -token-file /run/panel/admission-token \
  -rbac-file /etc/panel/rbac.json \
  -operations-log /var/lib/panel/operations.jsonl \
  -access-audit-log /var/lib/panel/access-audit.jsonl \
  -confirmation-file /var/lib/panel/confirmations.json \
  -alert-outbox /var/lib/panel/outbox.json
```

3. Generate a handle and a deterministic QR image on the same host. The CLI
   prints the handle and confirmation URL; keep that output out of logs:

```bash
gpu-reconcile-scheduler alerts request \
  -file alert.json \
  -confirmation-file /var/lib/panel/confirmations.json \
  -confirm-base http://127.0.0.1:8090 \
  -qr-out ./alert-confirmation.svg \
  -operations-log /var/lib/panel/operations.jsonl
```

4. Scan the QR image or open the confirmation URL in a browser that can reach
   the panel. Review the target and template, check explicit consent, and
   confirm. The handle is consumed once, the local outbox flushes with the
   dry-run sender, and the panel and CLI share advisory locks on the state
   files.

`-confirmation-auth-mode=loopback-dev` is an explicit development option only:
the CLI requires a loopback `-listen` address, and the mode cannot be combined
with `-rbac-file`. Do not expose it through a proxy or on a LAN interface.
Multiple panel instances must not share one state directory; the file locks are
same-host advisory locks, not a distributed queue.

## Reverse proxy HTTPS for remote or phone scanning

The panel has no TLS listener. Terminate TLS at a reverse proxy and forward
only over a trusted local connection. The default deployment keeps local RBAC:
the browser sends HTTP Basic credentials to the panel through the TLS proxy,
and the panel enforces role visibility and confirmation roles. Forwarded
`Authorization` headers are required; strip `X-Panel-User` and `X-Panel-Role`
at the proxy unless using the explicit loopback `proxy` mode. With
`-session-file` the browser can instead log in once at `/session/login`; the
`HttpOnly` `SameSite=Strict` session cookie lasts eight hours, and the
`Secure` attribute is added only when the panel sees TLS, so a TLS-terminating
proxy must re-encrypt to the panel or accept a cookie without `Secure` on the
loopback hop.

The example [nginx.conf.example](nginx.conf.example) shows TLS termination,
safe access logging that omits the `action` query string, request-size bounds,
and header stripping. Limit `/alerts/confirm` and
`/api/alerts/confirmation` to authenticated users at the proxy as an additional
layer. The panel's local per-actor POST limiter remains active.

For `proxy` mode, run the authenticating proxy as a loopback sidecar and make
sure it overwrites or removes any client-supplied `X-Panel-User` and
`X-Panel-Role` before forwarding. The panel rejects direct or non-loopback
requests in this mode. This repository does not ship an identity provider.

## Kubernetes single-instance sketch

[panel-kubernetes.yaml.example](panel-kubernetes.yaml.example) shows a
single-replica panel Deployment with a ReadWriteOnce PVC for shared state,
Secret references for the admission read-only token and RBAC file, and a
NetworkPolicy that admits only the Ingress controller and allows egress only
to the admission service and cluster DNS. The image tag shown is the
unpublished `0.0.9` candidate; replace it with a published verified digest
only after the owner-gated release is approved. The example enables cookie
sessions and admin QR binding of the Feishu webhook (ADR 0044); nothing is
delivered until an admin binds a webhook, and the image carries no key,
password hash, or webhook.

Kubernetes notes:

- PVCs are ReadWriteOnce; scale the panel to one replica per state volume. The
  session store and the encrypted webhook store live on the same PVC.
- Put the RBAC file, the admission token, and the 32-byte `notify.key` in
  Secrets, mount them read-only, and restrict file permissions for the
  container user. The panel reads the key only from the path named by the
  `PANEL_SECRET_KEY_FILE` environment variable.
- Restrict Ingress to TLS, keep `/alerts/confirm`, `/session/login`,
  `/session/logout`, and `/notify/webhook` out of public navigation and proxy
  logs, and preserve their POST body/origin behavior.
- If the admission service uses a private CA, mount the CA bundle and pass
  `-ca`. Do not disable TLS verification.
- Add a NetworkPolicy egress rule only for the admission service; add a Feishu
  egress rule for `open.feishu.cn` and `open.larksuite.com` on port 443 only
  when binding is enabled, because a bound webhook makes confirmed alerts leave
  the cluster. The CLI never sends network traffic.

## Cleanup

Stop the panel process, remove only temporary test files and loopback ports you
created, and delete any disposable Kubernetes namespace and PVC you created for
the example. Keep audit logs or outbox state only according to the deployment
retention policy. Never delete shared user data or production state files while
the panel is running.
