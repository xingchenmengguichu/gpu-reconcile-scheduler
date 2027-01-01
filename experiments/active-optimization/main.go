// Command active-optimization compares deterministic naive and indexed
// algorithms for catalog duplicate identity detection, operation filtering,
// and ledger idempotency lookup. It records operation counts rather than wall
// clock time; all results are deterministic model evidence.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	outPath := flag.String("out", "experiments/active-optimization/active-optimization.csv", "CSV output path")
	summaryPath := flag.String("summary", "experiments/active-optimization/summary.txt", "summary output path")
	flag.Parse()

	if err := runAndWrite(*outPath, *summaryPath); err != nil {
		fmt.Fprintf(os.Stderr, "active-optimization: %v\n", err)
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
	fmt.Printf("active-optimization: wrote %d rows to %s\n", len(firstRows), outPath)
	fmt.Printf("active-optimization: wrote summary to %s\n", summaryPath)
	if failed := failedCheckCount(firstRows); failed > 0 {
		return fmt.Errorf("%d check(s) failed", failed)
	}
	return nil
}

func writeOutput(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create output directory for %s: %w", path, err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
