package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenSliceAccountingArtifact(t *testing.T) {
	const want = "2fa2193640b6d1442f8d8dc7cbf157a43b1d37bfabdbb4fa99a93a4f478e0176"
	for _, name := range []string{"slice-accounting.csv", "slice-accounting-repeat.csv"} {
		data, err := os.ReadFile(filepath.Join("data", name))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Fatalf("%s SHA-256 = %s, want %s", name, got, want)
		}
	}
}
