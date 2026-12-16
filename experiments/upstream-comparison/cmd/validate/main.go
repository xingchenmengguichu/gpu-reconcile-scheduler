// Command validate checks one pinned upstream comparison manifest and its
// workload digest. It is an offline validator; it does not run a cluster.
package main

import (
	"flag"
	"fmt"
	"os"

	upstream "github.com/xingchenmengguichu/gpu-reconcile-scheduler/experiments/upstream-comparison"
)

func main() {
	manifestPath := flag.String("manifest", "", "path to the pinned manifest.json")
	workloadPath := flag.String("workload", "experiments/upstream-comparison/workload.csv", "path to the fixed workload CSV")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "validate-manifest: unexpected positional arguments")
		os.Exit(2)
	}
	if *manifestPath == "" {
		fmt.Fprintln(os.Stderr, "validate-manifest: -manifest is required")
		os.Exit(2)
	}
	if err := upstream.ValidateManifestFile(*manifestPath, *workloadPath); err != nil {
		fmt.Fprintln(os.Stderr, "validate-manifest:", err)
		os.Exit(1)
	}
	fmt.Printf("validate-manifest: ok (%s)\n", *manifestPath)
}
