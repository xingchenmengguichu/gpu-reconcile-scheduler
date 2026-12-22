package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenContractClosureMatrixArtifact(t *testing.T) {
	const want = "f05f3b5e504a05072d524ef70b4b4bdf8d40498549c92abf503f2fede3e11634"
	for _, name := range []string{"contract-closure-matrix.csv", "contract-closure-matrix-repeat.csv"} {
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
