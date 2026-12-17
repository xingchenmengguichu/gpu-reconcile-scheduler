//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package admission

import "os"

func syncAuditDir(dir string) error {
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := file.Sync()
	closeErr := file.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
