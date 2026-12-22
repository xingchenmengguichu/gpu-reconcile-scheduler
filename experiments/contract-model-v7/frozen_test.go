package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenContractModelV7Artifact(t *testing.T) {
	const want = "e9642451010b3b672c09a3e5527881058f1fe38986eebb6b2cdfb51bc9318ce4"
	for _, name := range []string{"contract-model-v7.csv", "contract-model-v7-repeat.csv"} {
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
