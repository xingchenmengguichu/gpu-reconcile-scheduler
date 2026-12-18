package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

// runTopology validates a strict topology declaration without mutating any
// service state. It reports only the declared endpoint and link counts.
func runTopology(args []string, stdout, stderr io.Writer) int {
	const usage = "usage: gpu-reconcile-scheduler topology validate -file <file>"
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	if len(args) == 0 || args[0] != "validate" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("topology validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("file", "", "JSON topology file")
	if err := fs.Parse(args[1:]); err != nil {
		return flagParseExit(err)
	}
	if *path == "" {
		fmt.Fprintln(stderr, "topology validate: -file is required")
		return 2
	}
	spec, err := topology.LoadSpec(*path)
	if err != nil {
		fmt.Fprintf(stderr, "topology validate: %v\n", err)
		return 1
	}
	result := struct {
		Valid     bool `json:"valid"`
		Endpoints int  `json:"endpoints"`
		Links     int  `json:"links"`
	}{Valid: true, Endpoints: len(spec.Endpoints), Links: len(spec.Links)}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(result); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
