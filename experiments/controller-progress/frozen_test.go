package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenControllerProgressArtifact(t *testing.T) {
	const want = "bba77b138b298219cd084382efadfb71c1a7f509224b24981206c26b979c859c"
	for _, name := range []string{"controller-progress.csv", "controller-progress-repeat.csv"} {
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
