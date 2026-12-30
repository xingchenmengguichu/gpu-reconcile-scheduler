// Command active-load drives the production active admission HTTP handler over
// a real file journal with concurrent loopback workers and records structural
// invariants plus descriptive latency, throughput, journal, memory, and file
// descriptor metrics. It is a timing and loopback experiment only: it does not
// run a GPU, kubelet, scheduler, driver, or claim-grade workload.
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	workers := flag.Int("workers", defaultWorkers, "concurrent loopback workers per trial")
	operations := flag.Int("operations", defaultOperationsPerTrial, "workload lifecycle operations per trial")
	trials := flag.Int("trials", defaultTrials, "independent trials with fresh journals")
	seed := flag.Int64("seed", defaultSeed, "fixed workload seed")
	cards := flag.Int("cards", defaultCards, "single-slot cards available to the workload")
	outPath := flag.String("out", "experiments/active-load/active-load.csv", "CSV output path")
	summaryPath := flag.String("summary", "experiments/active-load/summary.txt", "summary output path")
	flag.Parse()

	options := experimentOptions{
		Workers:    *workers,
		Operations: *operations,
		Trials:     *trials,
		Seed:       *seed,
		Cards:      *cards,
	}
	results, err := runExperiment(options)
	if err != nil {
		fmt.Fprintf(os.Stderr, "active-load: %v\n", err)
		os.Exit(1)
	}
	csvData, err := renderCSV(results)
	if err != nil {
		fmt.Fprintf(os.Stderr, "active-load: %v\n", err)
		os.Exit(1)
	}
	summaryData := renderSummary(options, results, csvData)
	if err := writeOutput(*outPath, csvData); err != nil {
		fmt.Fprintf(os.Stderr, "active-load: %v\n", err)
		os.Exit(1)
	}
	if err := writeOutput(*summaryPath, summaryData); err != nil {
		fmt.Fprintf(os.Stderr, "active-load: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("active-load: wrote %d trial rows to %s\n", len(results), *outPath)
	fmt.Printf("active-load: wrote summary to %s\n", *summaryPath)
}

func writeOutput(path string, data []byte) error {
	if err := os.MkdirAll(parentDirectory(path), 0o755); err != nil {
		return fmt.Errorf("create output directory for %s: %w", path, err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
