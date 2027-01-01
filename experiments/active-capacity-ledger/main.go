// Command active-capacity-ledger runs a deterministic model experiment over
// the production capacity and quota ledger. It checks double-entry
// conservation, idempotent replay, regional epoch and plan fencing, quota
// moves, reconciliation differences, and identifier isolation. It is an
// in-memory model only: no database, controller, transport, multi-cluster
// deployment, or claim-grade evidence is involved.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
)

func main() {
	outPath := flag.String("out", "experiments/active-capacity-ledger/active-capacity-ledger.csv", "CSV output path")
	summaryPath := flag.String("summary", "experiments/active-capacity-ledger/summary.txt", "summary output path")
	flag.Parse()

	if err := runAndWrite(*outPath, *summaryPath); err != nil {
		fmt.Fprintf(os.Stderr, "active-capacity-ledger: %v\n", err)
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
	fmt.Printf("active-capacity-ledger: wrote %d rows to %s\n", len(firstRows), outPath)
	fmt.Printf("active-capacity-ledger: wrote summary to %s\n", summaryPath)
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
