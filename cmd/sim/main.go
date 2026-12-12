// Command sim runs the deterministic reference scenarios.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scenarios"
)

func main() {
	scenario := flag.String("scenario", "all", "reconcile, interference, reclaim, ledger, real-gap, preempt, gang, or all")
	flag.Parse()

	if err := scenarios.Run(*scenario, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}
