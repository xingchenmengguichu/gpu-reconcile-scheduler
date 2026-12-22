package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenControllerAdmissionRestartV2Artifacts(t *testing.T) {
	const want = "08c8ddd7d15a6923ae41267d9768b587784414742fe7fb675eda7f7ed326036e"
	root := filepath.Join("..", "..", "..", "..", "experiments", "controller-admission-restart-v2", "data")
	for _, name := range []string{
		"controller-admission-restart-v2.csv",
		"controller-admission-restart-v2-repeat.csv",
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
