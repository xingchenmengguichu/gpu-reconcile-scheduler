package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPrepareHostDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("host directory ownership is POSIX-specific")
	}
	root := t.TempDir()
	pluginDir := filepath.Join(root, "plugins")
	cdiDir := filepath.Join(root, "cdi")
	if err := prepareHostDirs(pluginDir, cdiDir, os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{pluginDir, cdiDir} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat %s: %v", dir, err)
		}
		if !info.IsDir() {
			t.Fatalf("%s is not a directory", dir)
		}
	}
}
