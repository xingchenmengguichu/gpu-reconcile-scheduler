package admission

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// restoreRename is replaced in tests to inject an installation failure.
var restoreRename = os.Rename

type restoreOperation struct {
	label string
	src   string
	dst   string
}

type stagedRestore struct {
	op        restoreOperation
	temp      string
	installed bool
}

type movedTarget struct {
	target string
	backup string
}

func planRestoreOperations(opts RestoreOptions, manifest BackupManifest) []restoreOperation {
	ops := make([]restoreOperation, 0, 2+manifest.AuditBackups)
	if manifest.AuditIncluded {
		for _, entry := range manifest.Files {
			if entry.Role != "audit_backup" {
				continue
			}
			suffix := strings.TrimPrefix(entry.Name, backupAuditName+".")
			ops = append(ops, restoreOperation{
				label: "audit segment " + filepath.Base(entry.Name),
				src:   filepath.Join(opts.InputDir, entry.Name),
				dst:   opts.AuditLogPath + "." + suffix,
			})
		}
		ops = append(ops, restoreOperation{
			label: "audit log",
			src:   filepath.Join(opts.InputDir, backupAuditName),
			dst:   opts.AuditLogPath,
		})
	}
	ops = append(ops, restoreOperation{
		label: "journal",
		src:   filepath.Join(opts.InputDir, backupJournalName),
		dst:   opts.JournalPath,
	})
	return ops
}

func restoreStaleAuditSegments(auditLogPath string, manifest BackupManifest, ops []restoreOperation) ([]string, error) {
	if auditLogPath == "" || !manifest.AuditIncluded {
		return nil, nil
	}
	expected := make(map[string]bool, len(ops))
	for _, op := range ops {
		expected[canonicalRestorePath(op.dst)] = true
	}
	dir := filepath.Dir(auditLogPath)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("admission: read restore target directory %s: %w", dir, err)
	}
	prefix := filepath.Base(auditLogPath) + "."
	var stale []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		suffix := strings.TrimPrefix(entry.Name(), prefix)
		suffix = strings.TrimSuffix(suffix, ".gz")
		index, err := strconv.Atoi(suffix)
		if err != nil || index < 1 || strconv.Itoa(index) != suffix {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		if !expected[canonicalRestorePath(full)] {
			stale = append(stale, full)
		}
	}
	return stale, nil
}

func resolveTempPath(dir, pattern string) (string, error) {
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err := os.Remove(name); err != nil {
		return "", err
	}
	return name, nil
}

func stageRestoreFile(dst string, data []byte) (string, error) {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("admission: create restore target directory %s: %w", dir, err)
	}
	file, err := os.CreateTemp(dir, ".restore-stage-*.tmp")
	if err != nil {
		return "", fmt.Errorf("admission: stage restore target %s: %w", dst, err)
	}
	name := file.Name()
	cleaned := false
	defer func() {
		if !cleaned {
			_ = os.Remove(name)
		}
	}()
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return "", fmt.Errorf("admission: chmod staged restore file: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return "", fmt.Errorf("admission: write staged restore file: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return "", fmt.Errorf("admission: sync staged restore file: %w", err)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("admission: close staged restore file: %w", err)
	}
	cleaned = true
	return name, nil
}

func syncRestoreDirs(paths ...string) error {
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		dir := filepath.Dir(path)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		if err := syncAuditDir(dir); err != nil {
			return fmt.Errorf("admission: sync restore directory %s: %w", dir, err)
		}
	}
	return nil
}

func applyRestorePlan(ops []restoreOperation, stale []string, marker string) error {
	staged := make([]*stagedRestore, 0, len(ops))
	cleanupTemps := func() {
		for _, entry := range staged {
			if entry.temp != "" {
				_ = os.Remove(entry.temp)
				entry.temp = ""
			}
		}
	}
	for _, op := range ops {
		data, err := os.ReadFile(op.src)
		if err != nil {
			cleanupTemps()
			return fmt.Errorf("admission: read restore source for %s: %w", op.label, err)
		}
		temp, err := stageRestoreFile(op.dst, data)
		if err != nil {
			cleanupTemps()
			return err
		}
		staged = append(staged, &stagedRestore{op: op, temp: temp})
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o750); err != nil {
		cleanupTemps()
		return fmt.Errorf("admission: create restore marker directory: %w", err)
	}
	markerData := fmt.Sprintf("restore-in-progress\njournal=%s\nwritten=%d\n", ops[len(ops)-1].dst, time.Now().UnixMilli())
	if err := atomicWriteFile(marker, []byte(markerData), 0o600); err != nil {
		cleanupTemps()
		return fmt.Errorf("admission: write restore marker: %w", err)
	}
	markerPresent := true
	removeMarker := func() error {
		if !markerPresent {
			return nil
		}
		if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("admission: remove restore marker %s: %w", marker, err)
		}
		markerPresent = false
		return syncRestoreDirs(marker)
	}

	var moved []movedTarget
	rollbackMoved := func() error {
		var firstErr error
		for i := len(moved) - 1; i >= 0; i-- {
			entry := moved[i]
			if err := os.Rename(entry.backup, entry.target); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("restore rollback %s: %w", entry.target, err)
			}
		}
		return firstErr
	}
	targets := make([]string, 0, len(ops)+len(stale))
	for _, op := range ops {
		targets = append(targets, op.dst)
	}
	targets = append(targets, stale...)
	for _, target := range targets {
		if _, err := os.Stat(target); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			rollbackErr := rollbackMoved()
			removeErr := removeMarker()
			cleanupTemps()
			if rollbackErr != nil || removeErr != nil {
				return fmt.Errorf("admission: stat restore target %s: %v; rollback=%v marker=%v", target, err, rollbackErr, removeErr)
			}
			return fmt.Errorf("admission: stat restore target %s: %w", target, err)
		}
		backup, err := resolveTempPath(filepath.Dir(target), ".restore-old-*.tmp")
		if err != nil {
			rollbackErr := rollbackMoved()
			removeErr := removeMarker()
			cleanupTemps()
			if rollbackErr != nil || removeErr != nil {
				return fmt.Errorf("admission: reserve rollback name for %s: %v; rollback=%v marker=%v", target, err, rollbackErr, removeErr)
			}
			return fmt.Errorf("admission: reserve rollback name for %s: %w", target, err)
		}
		if err := os.Rename(target, backup); err != nil {
			rollbackErr := rollbackMoved()
			removeErr := removeMarker()
			cleanupTemps()
			if rollbackErr != nil || removeErr != nil {
				return fmt.Errorf("admission: preserve restore target %s: %v; rollback=%v marker=%v", target, err, rollbackErr, removeErr)
			}
			return fmt.Errorf("admission: preserve restore target %s: %w", target, err)
		}
		moved = append(moved, movedTarget{target: target, backup: backup})
	}

	for i, entry := range staged {
		if err := restoreRename(entry.temp, entry.op.dst); err != nil {
			var rollbackErrors []string
			for j := i - 1; j >= 0; j-- {
				if !staged[j].installed {
					continue
				}
				if removeErr := os.Remove(staged[j].op.dst); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
					rollbackErrors = append(rollbackErrors, fmt.Sprintf("remove %s: %v", staged[j].op.dst, removeErr))
				}
				staged[j].installed = false
			}
			cleanupTemps()
			if rollbackErr := rollbackMoved(); rollbackErr != nil {
				rollbackErrors = append(rollbackErrors, rollbackErr.Error())
			}
			if len(rollbackErrors) == 0 {
				if markerErr := removeMarker(); markerErr != nil {
					rollbackErrors = append(rollbackErrors, markerErr.Error())
				}
			}
			if len(rollbackErrors) > 0 {
				return fmt.Errorf("admission: install %s: %v; rollback failed: %s (marker %s may remain)", entry.op.label, err, strings.Join(rollbackErrors, "; "), marker)
			}
			return fmt.Errorf("admission: install %s: %w", entry.op.label, err)
		}
		entry.installed = true
		entry.temp = ""
	}
	if err := syncRestoreDirs(targets...); err != nil {
		return err
	}
	if err := syncRestoreDirs(marker); err != nil {
		return err
	}
	for _, entry := range moved {
		_ = os.Remove(entry.backup)
	}
	if err := removeMarker(); err != nil {
		return err
	}
	return nil
}
