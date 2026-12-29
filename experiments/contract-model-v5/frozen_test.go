package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenContractModelV5Artifact(t *testing.T) {
	const want = "6bf9d070dd1c4c2bdb8219a859abdb7f488f238a0ebdb27768dc71e3a9520867"
	for _, name := range []string{"contract-model-v5.csv", "contract-model-v5-repeat.csv"} {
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
