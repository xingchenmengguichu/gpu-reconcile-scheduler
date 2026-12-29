package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenControllerResetFaultArtifacts(t *testing.T) {
	const want = "2c572d1c3b4405e345c21d72561dbe76a420b36d1c472ca81f72c5d220eb0a50"
	root := filepath.Join("..", "..", "..", "..", "experiments", "controller-reset-faults", "data")
	for _, name := range []string{
		"controller-reset-faults.csv",
		"controller-reset-faults-repeat.csv",
	} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Fatalf("%s SHA-256 = %s, want %s", name, got, want)
		}
	}
}
