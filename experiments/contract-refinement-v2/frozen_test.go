package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenContractRefinementV2Artifact(t *testing.T) {
	const want = "b5833cc0dcad2a9da006fac2b79eac8d928a8671d89bab5179eccf1b05939cfb"
	for _, name := range []string{"contract-refinement-v2.csv", "contract-refinement-v2-repeat.csv"} {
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
