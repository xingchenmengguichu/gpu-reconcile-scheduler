package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenLeaseIdentityArtifact(t *testing.T) {
	const want = "994c0f58b719d38d780baf087ea4959065df1399b366524882114c6e79459bad"
	for _, name := range []string{"lease-identity.csv", "lease-identity-repeat.csv"} {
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
