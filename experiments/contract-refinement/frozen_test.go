package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenContractRefinementArtifact(t *testing.T) {
	const want = "fbff540fce2b6e4a47b7b70ac7dbcbbaa64ccfbf5fd801f3ab9357dd22185580"
	for _, name := range []string{"contract-refinement.csv", "contract-refinement-repeat.csv"} {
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
