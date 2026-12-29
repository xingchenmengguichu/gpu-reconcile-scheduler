package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenControllerAdmissionRestartArtifacts(t *testing.T) {
	const want = "aae5f240d379ec063f3e05d7e4e24d518dc29c42fec8b24e915623ae6f855d77"
	root := filepath.Join("..", "..", "..", "..", "experiments", "controller-admission-restart", "data")
	for _, name := range []string{"controller-admission-restart.csv", "controller-admission-restart-repeat.csv"} {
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
