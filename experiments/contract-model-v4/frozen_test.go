package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenContractModelV4Artifact(t *testing.T) {
	const want = "1a10f4a12592b3d9e8c090f4530c3e69a3c04678ac0eadca886adae64277f4e0"
	for _, name := range []string{"contract-model-v4.csv", "contract-model-v4-repeat.csv"} {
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
