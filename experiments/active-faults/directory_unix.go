//go:build !windows

package main

import (
	"fmt"
	"os"
	"sync"
)

func restrictDirectoryWrite(directory string) (func() error, error) {
	info, err := os.Stat(directory)
	if err != nil {
		return nil, fmt.Errorf("stat journal directory: %w", err)
	}
	originalMode := info.Mode().Perm()
	if err := os.Chmod(directory, originalMode&^0o222); err != nil {
		return nil, fmt.Errorf("make journal directory read-only: %w", err)
	}
	var once sync.Once
	var restoreErr error
	return func() error {
		once.Do(func() {
			restoreErr = os.Chmod(directory, originalMode)
		})
		return restoreErr
	}, nil
}
