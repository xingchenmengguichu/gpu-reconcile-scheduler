package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunnerReproducesFrozenTelemetryQueueCSV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry-queue.csv")
	if err := writeCSV(path, runGrid()); err != nil {
		t.Fatal(err)
	}
	generated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := os.ReadFile(filepath.Join("data", "telemetry-queue.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if string(generated) != string(frozen) {
		t.Fatal("runner output differs from frozen telemetry-queue.csv")
	}
}
