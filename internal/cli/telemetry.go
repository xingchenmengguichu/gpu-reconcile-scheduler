package cli

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func runTelemetry(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "collect" {
		fmt.Fprintln(stderr, "usage: gpu-reconcile-scheduler telemetry collect -input <csv|-> -output <file>")
		return 2
	}
	fs := flag.NewFlagSet("telemetry collect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	input := fs.String("input", "-", "nvidia-smi CSV file, or - for stdin")
	output := fs.String("output", "", "snapshot output file")
	node := fs.String("node", "", "node name")
	form := fs.String("form", "timeslice", "sharing form")
	slices := fs.Int("slice-count", 4, "slice count per card")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *output == "" {
		fmt.Fprintln(stderr, "telemetry collect: -output is required")
		return 2
	}
	var reader io.Reader = os.Stdin
	if *input != "-" {
		file, err := os.Open(*input)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer file.Close()
		reader = file
	}
	data, err := io.ReadAll(io.LimitReader(reader, (4<<20)+1))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if len(data) > 4<<20 {
		fmt.Fprintln(stderr, "telemetry collect: input exceeds 4 MiB")
		return 1
	}
	snapshot, err := telemetry.Parse(string(data), *node, *form, *slices)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := telemetry.WriteFile(*output, snapshot); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "wrote %d card(s) to %s\n", len(snapshot.Cards), *output)
	return 0
}
