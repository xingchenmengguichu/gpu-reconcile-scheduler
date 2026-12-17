package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/config"
)

func runConfig(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stdout, "usage: gpu-reconcile-scheduler config validate -config <file>")
		return 0
	}
	if len(args) == 0 || args[0] != "validate" {
		fmt.Fprintln(stderr, "usage: gpu-reconcile-scheduler config validate -config <file>")
		return 2
	}
	fs := flag.NewFlagSet("config validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", "", "JSON configuration file")
	if err := fs.Parse(args[1:]); err != nil {
		return flagParseExit(err)
	}
	if *path == "" {
		fmt.Fprintln(stderr, "config validate: -config is required")
		return 2
	}
	cfg, err := config.Load(*path)
	if err != nil {
		fmt.Fprintf(stderr, "config validate: %v\n", err)
		return 1
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(cfg); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
