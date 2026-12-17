package main

import (
	"fmt"
	"os"
)

// prepareHostDirs creates the kubelet plugin and CDI directories and hands
// them to the non-root driver UID. It runs in a narrow root init container
// with only CAP_CHOWN; no other host path is modified.
func prepareHostDirs(pluginDir, cdiDir string, uid, gid int) error {
	for _, dir := range []string{pluginDir, cdiDir} {
		if dir == "" {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("dra-driver: create host directory %s: %w", dir, err)
		}
		if err := os.Chown(dir, uid, gid); err != nil {
			return fmt.Errorf("dra-driver: chown host directory %s: %w", dir, err)
		}
	}
	return nil
}
