package cli

import (
	"flag"
	"fmt"
	"io"
	"runtime"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/version"
)

func runVersion(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOutput := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if *jsonOutput {
		fmt.Fprintf(stdout, "{\"version\":%q,\"go\":%q}\n", version.Version, runtime.Version())
		return 0
	}
	fmt.Fprintf(stdout, "gpu-reconcile-scheduler %s (%s)\n", version.Version, runtime.Version())
	return 0
}
