package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunnerReproducesFrozenDeadlineQueueCSV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deadline-queue.csv")
	if err := writeCSV(path, runMatrix()); err != nil {
		t.Fatal(err)
	}
	generated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := os.ReadFile(filepath.Join("data", "deadline-queue.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if string(generated) != string(frozen) {
		t.Fatal("runner output differs from frozen deadline-queue.csv")
	}
}
