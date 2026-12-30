//go:build !windows

package main

import "os"

func platformOpenFileDescriptorCount() (int, bool) {
	for _, directory := range []string{"/proc/self/fd", "/dev/fd"} {
		entries, err := os.ReadDir(directory)
		if err == nil {
			return len(entries), true
		}
	}
	return 0, false
}
