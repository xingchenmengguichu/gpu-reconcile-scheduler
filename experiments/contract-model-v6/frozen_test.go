package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenContractModelV6Artifact(t *testing.T) {
	const want = "6d22f268a667b9eb01ec84725217a967b898b0c856d97fa3b100ff1809bf34af"
	for _, name := range []string{"contract-model-v6.csv", "contract-model-v6-repeat.csv"} {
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
