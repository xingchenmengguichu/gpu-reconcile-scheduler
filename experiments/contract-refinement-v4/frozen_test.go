package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenContractRefinementV4Artifact(t *testing.T) {
	const want = "9a9889970def75c6aac34860409d351f2ce5c0030290b641b3f1aafa9eb6b776"
	for _, name := range []string{"contract-refinement-v4.csv", "contract-refinement-v4-repeat.csv"} {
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
