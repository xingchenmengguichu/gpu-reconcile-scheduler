package cli

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/mcp"
)

func runMCP(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	transport := fs.String("transport", "stdio", "transport; only stdio is supported")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if *transport != "stdio" {
		fmt.Fprintf(stderr, "mcp: unsupported transport %q; only stdio is supported\n", *transport)
		return 2
	}
	if err := mcp.Serve(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
