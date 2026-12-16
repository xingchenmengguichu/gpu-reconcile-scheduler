// Command score computes the upstream-comparison protocol metrics from one
// raw event CSV. It is an offline scorer; it does not run a cluster.
package main

import (
	"flag"
	"fmt"
	"os"

	upstream "github.com/xingchenmengguichu/gpu-reconcile-scheduler/experiments/upstream-comparison"
)

func main() {
	logPath := flag.String("log", "", "path to the raw event CSV log")
	outPath := flag.String("out", "", "optional output JSON path (default stdout)")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "score: unexpected positional arguments")
		os.Exit(2)
	}
	if *logPath == "" {
		fmt.Fprintln(os.Stderr, "score: -log is required")
		os.Exit(2)
	}
	metrics, err := upstream.ScoreLogFile(*logPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "score:", err)
		os.Exit(1)
	}
	data, err := upstream.MarshalScore(metrics)
	if err != nil {
		fmt.Fprintln(os.Stderr, "score:", err)
		os.Exit(1)
	}
	if *outPath != "" {
		if err := os.WriteFile(*outPath, data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "score:", err)
			os.Exit(1)
		}
		return
	}
	if _, err := os.Stdout.Write(data); err != nil {
		fmt.Fprintln(os.Stderr, "score:", err)
		os.Exit(1)
	}
}
