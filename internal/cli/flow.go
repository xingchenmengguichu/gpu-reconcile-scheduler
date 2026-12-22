package cli

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/flow"
)

func runFlow(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("flow", flag.ContinueOnError)
	fs.SetOutput(stderr)
	twoPhaseEviction := fs.Bool("two-phase-eviction", false, "append the opt-in local two-phase eviction adapter scenario (library simulation only, no cluster)")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	result, err := flow.RunWithOptions(context.Background(), flow.Options{TwoPhaseEviction: *twoPhaseEviction})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if _, err := result.WriteTo(stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
