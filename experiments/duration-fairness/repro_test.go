package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunnerReproducesFrozenDurationFairnessCSVs(t *testing.T) {
	dir := t.TempDir()
	rawPath := filepath.Join(dir, "duration-fairness.csv")
	summaryPath := filepath.Join(dir, "duration-fairness-summary.csv")
	rows := runMatrix()
	if err := writeRaw(rawPath, rows); err != nil {
		t.Fatal(err)
	}
	if err := writeSummary(summaryPath, rows); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ generated, frozen string }{
		{rawPath, filepath.Join("data", "duration-fairness.csv")},
		{summaryPath, filepath.Join("data", "duration-fairness-summary.csv")},
	} {
		got, err := os.ReadFile(tc.generated)
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(tc.frozen)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Fatalf("%s differs from frozen %s", tc.generated, tc.frozen)
		}
	}
}
