package cli

import (
	"flag"
	"fmt"
	"io"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scenarios"
)

func runSim(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sim", flag.ContinueOnError)
	fs.SetOutput(stderr)
	scenario := fs.String("scenario", "all", "reconcile, interference, reclaim, ledger, real-gap, dense, preempt, gang, trace, or all")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if err := scenarios.Run(*scenario, stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	return 0
}
