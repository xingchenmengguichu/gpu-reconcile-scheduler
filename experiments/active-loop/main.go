// Command active-loop runs a deterministic synthetic experiment over the
// production admission HTTP handler, lease store, and file journal. It models
// the active single-node closed loop with an injected fake clock, a synthetic
// scheduler binding driver, and a synthetic observer with an independent
// device-release source. It is functional synthetic evidence only: not a real
// kube-scheduler, kubelet, GPU, or out-of-memory measurement.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
)

func main() {
	outPath := flag.String("out", "experiments/active-loop/active-loop.csv", "CSV output path")
	summaryPath := flag.String("summary", "experiments/active-loop/summary.txt", "summary output path")
	flag.Parse()

	if err := runAndWrite(*outPath, *summaryPath); err != nil {
		fmt.Fprintf(os.Stderr, "active-loop: %v\n", err)
		os.Exit(1)
	}
}

func runAndWrite(outPath, summaryPath string) error {
	firstRows, err := runExperiment()
	if err != nil {
		return err
	}
	firstCSV, err := renderCSV(firstRows)
	if err != nil {
		return err
	}
	secondRows, err := runExperiment()
	if err != nil {
		return err
	}
	secondCSV, err := renderCSV(secondRows)
	if err != nil {
		return err
	}
	if !bytes.Equal(firstCSV, secondCSV) {
		return fmt.Errorf("repeat run produced different CSV bytes")
	}
	summaryData := renderSummary(firstRows, firstCSV, true)
	if err := writeOutput(outPath, firstCSV); err != nil {
		return err
	}
	if err := writeOutput(summaryPath, summaryData); err != nil {
		return err
	}
	fmt.Printf("active-loop: wrote %d rows to %s\n", len(firstRows), outPath)
	fmt.Printf("active-loop: wrote summary to %s\n", summaryPath)
	if failed := failedCheckCount(firstRows); failed > 0 {
		return fmt.Errorf("%d check(s) failed", failed)
	}
	return nil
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
