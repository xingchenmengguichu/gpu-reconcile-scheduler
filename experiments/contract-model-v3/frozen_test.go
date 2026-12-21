package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenContractModelV3Artifact(t *testing.T) {
	const want = "82903d1a47a93a362bb977591498fcb0fe62612de70127812c853217c2d156e9"
	for _, name := range []string{"contract-model-v3.csv", "contract-model-v3-repeat.csv"} {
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
