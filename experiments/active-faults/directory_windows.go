//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

func restrictDirectoryWrite(directory string) (func() error, error) {
	if err := runICACLS(directory, "/deny", "*S-1-1-0:(W)"); err != nil {
		return nil, fmt.Errorf("make journal directory read-only: %w", err)
	}
	var once sync.Once
	var restoreErr error
	return func() error {
		once.Do(func() {
			restoreErr = runICACLS(directory, "/remove:d", "*S-1-1-0")
		})
		return restoreErr
	}, nil
}

func runICACLS(directory string, arguments ...string) error {
	commandArguments := append([]string{directory}, arguments...)
	output, err := exec.Command("icacls", commandArguments...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("icacls %v: %w: %s", arguments, err, strings.TrimSpace(string(output)))
	}
	return nil
}
