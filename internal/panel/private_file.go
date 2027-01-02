package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/fsutil"
)

// writePrivateJSON replaces path atomically with JSON written under mode
// 0600. The parent directory must exist, and the caller holds any
// cross-process lock for the path. The temporary file is removed on failure.
func writePrivateJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("parent directory does not exist")
	}
	temp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	fail := func(cause error) error {
		_ = temp.Close()
		_ = os.Remove(tempName)
		return cause
	}
	if err := temp.Chmod(0o600); err != nil {
		return fail(fmt.Errorf("chmod: %w", err))
	}
	if _, err := temp.Write(data); err != nil {
		return fail(fmt.Errorf("write: %w", err))
	}
	if err := temp.Sync(); err != nil {
		return fail(fmt.Errorf("sync: %w", err))
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return fmt.Errorf("close: %w", err)
	}
	if err := os.Rename(tempName, path); err != nil {
		_ = os.Remove(tempName)
		return fmt.Errorf("rename: %w", err)
	}
	return fsutil.SyncDir(dir)
}
