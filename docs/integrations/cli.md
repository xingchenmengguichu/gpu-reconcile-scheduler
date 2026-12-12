# Command line

`gpu-reconcile-scheduler` is the only command entry point. The earlier
`cmd/sim` and `cmd/exporter` wrappers were removed before `0.1.0`; every
subcommand below lives in the same binary.

```bash
go run ./cmd/gpu-reconcile-scheduler <command> [flags]
```

## Commands

| Command | Purpose |
|---|---|
| `sim` | Run the deterministic scenarios. `-scenario all` is the default. |
| `exporter` | Serve the reference core metrics on `:9090`. |
| `extender` | Serve the HTTP decision service on `:8080`. |
| `mcp` | Serve the read-only MCP tools over stdio. |
| `telemetry collect` | Parse an `nvidia-smi` CSV into a snapshot file. |
| `alert-sink` | Receive Alertmanager webhooks for the local demo. |
| `config validate` | Parse a JSON configuration file, reject unknown fields, and validate values. |
| `version` | Print the build version (`-json` for JSON). |

## Examples

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario reconcile
go run ./cmd/gpu-reconcile-scheduler exporter -addr=:9090 -interval 5s
go run ./cmd/gpu-reconcile-scheduler extender -addr=:8080 -margin-mib=512 -max-age=10s
go run ./cmd/gpu-reconcile-scheduler extender -addr=:8080 -telemetry-snapshot=/var/lib/gpu/snapshot.json
go run ./cmd/gpu-reconcile-scheduler config validate -config ./config.json
go run ./cmd/gpu-reconcile-scheduler version
```

The extender accepts `-tls-cert`/`-tls-key` together and an optional
`-auth-token` (default `EXTENDER_AUTH_TOKEN`). An empty token disables
authentication. The metrics and probe endpoints stay open. Setting
`-telemetry-snapshot` or `-telemetry-dir` enables the standard kube-scheduler
extender protocol under `/extender`; `-pod-inventory` adds the UID-to-card view
used for meta victims in preempt. An admin listener (`-admin-addr` plus
`-admin-token`) serves the operator console, the config/audit API, and
`POST /admin/telemetry` for per-node snapshot ingestion. See
[kube-scheduler extender](kube-scheduler-extender.md).

## Configuration file

`config validate` accepts JSON and rejects unknown fields. Durations accept a
Go duration string or an integer nanosecond count.

```json
{
  "config_version": "v1",
  "cluster": {"nodes": 1, "cards_per_node": 8, "memory_mib": 24576, "slice_count": 4},
  "telemetry": {"max_age": "10s", "sample_interval": "1s"},
  "reconcile": {"enabled": true, "margin_mib": 512},
  "scoring": {"interference_weight": 1.0, "accounting_weight": 1.0, "fragmentation_weight": 0.5}
}
```

`config validate` prints the normalized configuration on success. The extender
loads the same file with `-config` at startup: the file supplies the margin,
max age, gate switch, and scoring weights, and an explicit flag
(`-margin-mib`, `-max-age`) wins over the file. Runtime changes after startup
go through the operator console's `/admin/config`, not a file reload.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | Runtime error (server, file, or validation) |
| 2 | Usage error or unknown scenario/command |
