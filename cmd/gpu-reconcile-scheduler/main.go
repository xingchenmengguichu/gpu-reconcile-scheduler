// Command gpu-reconcile-scheduler is the unified entry point for the
// deterministic simulator, the reference metrics exporter, the HTTP decision
// service, the MCP server, the telemetry parser, the alert sink, and
// configuration validation.
package main

import (
	"os"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
