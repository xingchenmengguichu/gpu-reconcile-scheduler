package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenContractRefinementV3Artifact(t *testing.T) {
	const want = "59a97f91158f33668b15cfee8c278f0b23d6b663462848705ee97cf646bf0c98"
	for _, name := range []string{"contract-refinement-v3.csv", "contract-refinement-v3-repeat.csv"} {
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
