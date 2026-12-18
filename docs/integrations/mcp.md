# MCP server

`gpu-reconcile-scheduler mcp` serves a small, read-only MCP server over stdio.
It exposes the deterministic scenarios and the pure gate/score helpers. It does
not read a cluster, change configuration, or write files.

## Client configuration

Build the binary once and point the client at it:

```bash
go build -o bin/gpu-reconcile-scheduler ./cmd/gpu-reconcile-scheduler
```

```json
{
  "mcpServers": {
    "gpu-reconcile-scheduler": {
      "command": "/absolute/path/to/bin/gpu-reconcile-scheduler",
      "args": ["mcp"]
    }
  }
}
```

A `go run` variant works too; the client must support a working directory:

```json
{
  "mcpServers": {
    "gpu-reconcile-scheduler": {
      "command": "go",
      "args": ["run", "./cmd/gpu-reconcile-scheduler", "mcp"],
      "cwd": "/absolute/path/to/gpu-reconcile-scheduler"
    }
  }
}
```

The repository includes `.mcp.json.example`; copy it and replace the path. Do
not commit a client configuration that contains a personal path.

## Tools

| Tool | Input | Output |
|---|---|---|
| `list_scenarios` | none | The scenario names. |
| `run_scenario` | `{"scenario":"ledger"}` | The exact text the demo prints. |
| `explain_reconcile` | `{"request_mib":4096,"measured_free_mib":4096,"margin_mib":512,"sample_age_ms":1000,"max_age_ms":10000}` | `{"admit":false,"reason":"measured_shortfall"}` |
| `score_cards` | `{"pod":{...},"cards":[...],"form_policy":"legacy"}` (policy optional; `strict` opt-in) | Cards sorted by score, highest first. |
| `describe_config` | none | The default public configuration. |

The server speaks newline-delimited JSON-RPC 2.0 and implements `initialize`,
`notifications/initialized`, `ping`, `tools/list`, and `tools/call`. It is
read-only by design; a tool that changes configuration would need its own
authentication and audit design.
