// Package cli implements the unified command line for the scheduler tools.
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
)

// usageText is the top-level help text.
const usageText = `gpu-reconcile-scheduler <command> [flags]

Commands:
  sim       run the deterministic reference scenarios
  flow      run one local closed-loop placement/lease/reservation simulation
  exporter  serve the reference core metrics
  extender  serve the HTTP decision service
  mcp       serve the MCP tools over stdio
  telemetry collect an nvidia-smi CSV into a snapshot
  alert-sink receive Alertmanager webhooks (demo helper)
  config    validate a JSON configuration file
  topology  validate a JSON topology declaration and report counts
  audit     check capacity invariants over a JSON snapshot
  backup    create, verify, or restore an offline journal/audit backup
  recover   restore a lease journal, reclaim idle leases, and save the result
  serve      serve the single-writer journal-backed admission API
  status     read active-loop admission readiness and leases (read-only)
  catalog    read the admission catalog reconciliation snapshot (read-only)
  operations list or show local CLI operation records (read-only)
  alerts     render alert templates and use local confirmation handles (dry-run)
  panel      serve the read-only admission panel (static UI and JSON API)
  version   print the build version

Run "gpu-reconcile-scheduler <command> -h" for command flags.
`

// flagParseExit maps flag.ErrHelp (-h/-help) to success and other parse
// errors to the CLI usage exit code.
func flagParseExit(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	return 2
}

// Run dispatches a command and returns a process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	switch args[0] {
	case "sim":
		return runSim(args[1:], stdout, stderr)
	case "flow":
		return runFlow(args[1:], stdout, stderr)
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
	case "topology":
		return runTopology(args[1:], stdout, stderr)
	case "audit":
		return runAudit(args[1:], stdout, stderr)
	case "backup":
		return runBackup(args[1:], stdout, stderr)
	case "recover":
		return runRecover(args[1:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stderr)
	case "status":
		return runStatus(args[1:], stdout, stderr)
	case "catalog":
		return runCatalog(args[1:], stdout, stderr)
	case "operations":
		return runOperations(args[1:], stdout, stderr)
	case "alerts":
		return runAlerts(args[1:], stdout, stderr)
	case "panel":
		return runPanel(args[1:], stderr)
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
