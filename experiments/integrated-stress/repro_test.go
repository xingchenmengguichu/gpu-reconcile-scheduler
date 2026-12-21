package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunnerReproducesFrozenIntegratedStressCSV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "integrated-stress.csv")
	if err := writeCSV(path, runGrid()); err != nil {
		t.Fatal(err)
	}
	generated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := os.ReadFile(filepath.Join("data", "integrated-stress.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if string(generated) != string(frozen) {
		t.Fatal("runner output differs from frozen integrated-stress.csv")
	}
}
