package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenStrictHardEndArtifact(t *testing.T) {
	const want = "d05b0cedb7b2a87fbce481366914d929b456c76b7096e20825dadb531781f56a"
	for _, name := range []string{"strict-hard-end.csv", "strict-hard-end-repeat.csv"} {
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
