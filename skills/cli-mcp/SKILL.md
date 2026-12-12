---
name: cli-mcp
description: Extend or debug the unified CLI and the read-only MCP server. Use when adding a subcommand, a tool, or an integration config.
---

# CLI and MCP

## When to use

- Adding a subcommand or flag to `gpu-reconcile-scheduler`.
- Adding or changing an MCP tool.
- Debugging a tool call or a command's exit code.
- Writing client configuration for an MCP host.

## Procedure

1. Read `internal/cli/cli.go` and the existing command file.
2. Use a per-command `flag.FlagSet` with `ContinueOnError`; never call the global `flag` package.
3. Keep exit codes stable: 0 success, 1 runtime, 2 usage/unknown.
4. For MCP, read `internal/mcp/mcp.go`; keep tools read-only and return text content.
5. Add a test: `internal/cli/cli_test.go` for flags, `internal/mcp/mcp_test.go` for JSON-RPC.
6. Update `docs/integrations/cli.md` or `docs/integrations/mcp.md` and the example config.

```bash
go test ./internal/cli ./internal/mcp
go run ./cmd/gpu-reconcile-scheduler version
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}' \
  | go run ./cmd/gpu-reconcile-scheduler mcp
```

## Pitfalls

- Reading the global `os.Args` inside a command; pass the `FlagSet` args.
- Adding a tool that writes files or changes runtime configuration; the MCP
  server is read-only by design.
- Returning a non-JSON line on stdout; stdout is the protocol channel.
- Adding a second `package main` under `cmd/`; the repository has exactly one
  command entry, `cmd/gpu-reconcile-scheduler`.

## Code pointers

- `cmd/gpu-reconcile-scheduler/main.go`
- `internal/cli/cli.go`
- `internal/mcp/mcp.go`
- `docs/integrations/cli.md`
- `docs/integrations/mcp.md`
