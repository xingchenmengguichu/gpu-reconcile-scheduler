// Package cli implements the unified command line for the scheduler tools.
package cli

import (
	"fmt"
	"io"
)

// usageText is the top-level help text.
const usageText = `gpu-reconcile-scheduler <command> [flags]

Commands:
  sim       run the deterministic reference scenarios
  exporter  serve the reference core metrics
  extender  serve the HTTP decision service
  mcp       serve the MCP tools over stdio
  telemetry parse an nvidia-smi CSV into a snapshot
  alert-sink receive Alertmanager webhooks (demo helper)
  config    validate a JSON configuration file
  audit     check capacity invariants over a JSON snapshot
  backup    create, verify, or restore an offline journal/audit backup
  recover   restore a lease journal, reclaim idle leases, and save the result
  serve     serve the single-writer journal-backed admission API
  version   print the build version

Run "gpu-reconcile-scheduler <command> -h" for command flags.
`

// Run dispatches a command and returns a process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	switch args[0] {
	case "sim":
		return runSim(args[1:], stdout, stderr)
	case "exporter":
		return runExporter(args[1:], stdout, stderr)
	case "extender":
		return runExtender(args[1:], stderr)
	case "mcp":
		return runMCP(args[1:], stderr)
	case "telemetry":
		return runTelemetry(args[1:], stdout, stderr)
	case "alert-sink":
		return runAlertSink(args[1:], stderr)
	case "config":
		return runConfig(args[1:], stdout, stderr)
	case "audit":
		return runAudit(args[1:], stdout, stderr)
	case "backup":
		return runBackup(args[1:], stdout, stderr)
	case "recover":
		return runRecover(args[1:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stderr)
	case "version":
		return runVersion(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usageText)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n", args[0])
		fmt.Fprint(stderr, usageText)
		return 2
	}
}
