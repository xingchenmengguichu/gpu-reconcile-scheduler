package admission

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
)

const (
	// BackupManifestName is the manifest file written inside a backup directory.
	BackupManifestName = "manifest.json"
	backupVersion      = 1
	backupJournalName  = "journal.json"
	backupAuditName    = "audit.jsonl"
)

// BackupFile describes one file inside a backup directory.
type BackupFile struct {
	Name   string `json:"name"`
	Role   string `json:"role"` // journal, audit, audit_backup
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// BackupManifest is the integrity record for a journal and optional audit log
// backup pair. Hashes detect accidental corruption or partial restore; they are
// not signatures.
type BackupManifest struct {
	Version           int          `json:"version"`
	CreatedAtMillis   int64        `json:"created_at_millis"`
	JournalEpoch      uint64       `json:"journal_epoch"`
	JournalRevision   uint64       `json:"journal_revision"`
	AuditIncluded     bool         `json:"audit_included"`
	AuditLastSequence uint64       `json:"audit_last_sequence,omitempty"`
	AuditBackups      int          `json:"audit_backups,omitempty"`
	Files             []BackupFile `json:"files"`
}

// BackupOptions configures CreateBackup.
type BackupOptions struct {
	JournalPath  string
	AuditLogPath string
	OutputDir    string
	Force        bool
	NowMillis    int64
}

// RestoreOptions configures RestoreBackup.
type RestoreOptions struct {
	InputDir     string
	JournalPath  string
	AuditLogPath string
	Force        bool
}

// CreateBackup copies a validated journal and optional audit log (including
// rotated audit segments) into outputDir and writes a manifest last. It holds a
// non-blocking writer-lock probe on the source journal; operators must quiesce
// the serve process before running it so no writer is active.
func CreateBackup(opts BackupOptions) (BackupManifest, error) {
	if strings.TrimSpace(opts.JournalPath) == "" {
		return BackupManifest{}, fmt.Errorf("admission: backup journal path is required")
	}
	if strings.TrimSpace(opts.OutputDir) == "" {
		return BackupManifest{}, fmt.Errorf("admission: backup output directory is required")
	}
	if opts.AuditLogPath != "" && samePath(opts.JournalPath, opts.AuditLogPath) {
		return BackupManifest{}, fmt.Errorf("admission: backup journal and audit log paths must differ")
	}
	if opts.NowMillis < 0 {
		return BackupManifest{}, fmt.Errorf("admission: backup clock returned a negative timestamp")
	}
	if opts.NowMillis == 0 {
		opts.NowMillis = time.Now().UnixMilli()
	}
	journalInfo, err := os.Stat(opts.JournalPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return BackupManifest{}, fmt.Errorf("admission: backup journal %s does not exist", opts.JournalPath)
		}
		return BackupManifest{}, fmt.Errorf("admission: stat backup journal: %w", err)
	}
	if journalInfo.IsDir() {
		return BackupManifest{}, fmt.Errorf("admission: backup journal %s is a directory", opts.JournalPath)
	}
	release, err := lease.TryLockWriter(opts.JournalPath)
	if err != nil {
		if errors.Is(err, lease.ErrWriterBusy) {
			return BackupManifest{}, fmt.Errorf("admission: backup refused: %w; stop serve before backup", lease.ErrWriterBusy)
		}
		return BackupManifest{}, fmt.Errorf("admission: backup writer lock: %w", err)
	}
	defer func() { _ = release() }()

	store, err := lease.OpenStore(opts.JournalPath)
	if err != nil {
		return BackupManifest{}, fmt.Errorf("admission: backup journal validation: %w", err)
	}
	journalBytes, err := os.ReadFile(opts.JournalPath)
	if err != nil {
		return BackupManifest{}, fmt.Errorf("admission: read backup journal: %w", err)
	}

	var auditBytes []byte
	var auditBackupBytes = map[int][]byte{}
	auditBackupCompressed := map[int]bool{}
	auditIndices := []int{}
	if opts.AuditLogPath != "" {
		if _, err := os.Stat(opts.AuditLogPath); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return BackupManifest{}, fmt.Errorf("admission: backup audit log %s does not exist", opts.AuditLogPath)
			}
			return BackupManifest{}, fmt.Errorf("admission: stat backup audit log: %w", err)
		}
		auditBytes, err = os.ReadFile(opts.AuditLogPath)
		if err != nil {
			return BackupManifest{}, fmt.Errorf("admission: read backup audit log: %w", err)
		}
		auditIndices, err = discoverAuditBackups(opts.AuditLogPath)
		if err != nil {
			return BackupManifest{}, err
		}
		if err := validateBackupAuditChain(opts.AuditLogPath, auditBytes, auditIndices); err != nil {
			return BackupManifest{}, err
		}
		for _, index := range auditIndices {
			segmentPath, compressed, exists, err := auditBackupLocation(opts.AuditLogPath, index)
			if err != nil {
				return BackupManifest{}, fmt.Errorf("admission: resolve backup audit segment %d: %w", index, err)
			}
			if !exists {
				return BackupManifest{}, fmt.Errorf("admission: backup audit segment %d is missing", index)
			}
			data, err := os.ReadFile(segmentPath)
			if err != nil {
				return BackupManifest{}, fmt.Errorf("admission: read backup audit segment %d: %w", index, err)
			}
			auditBackupBytes[index] = data
			auditBackupCompressed[index] = compressed
		}
	}

	plannedOutput := map[string]bool{BackupManifestName: true, backupJournalName: true}
	if opts.AuditLogPath != "" {
		plannedOutput[backupAuditName] = true
		for _, index := range auditIndices {
			name := backupAuditName + "." + strconv.Itoa(index)
			if auditBackupCompressed[index] {
				name += ".gz"
			}
			plannedOutput[name] = true
		}
	}
	var staleOutput []string
	if entries, err := os.ReadDir(opts.OutputDir); err == nil {
		if len(entries) > 0 && !opts.Force {
			return BackupManifest{}, fmt.Errorf("admission: backup output directory %s is not empty; use -force to replace it", opts.OutputDir)
		}
		if opts.Force {
			for _, entry := range entries {
				info, statErr := entry.Info()
				if statErr != nil {
					return BackupManifest{}, fmt.Errorf("admission: inspect backup output entry %q: %w", entry.Name(), statErr)
				}
				if !info.Mode().IsRegular() || !isBackupArtifactName(entry.Name()) {
					return BackupManifest{}, fmt.Errorf("admission: backup output directory %s contains unrelated entry %q; use a clean directory", opts.OutputDir, entry.Name())
				}
				if !plannedOutput[entry.Name()] {
					staleOutput = append(staleOutput, filepath.Join(opts.OutputDir, entry.Name()))
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return BackupManifest{}, fmt.Errorf("admission: read backup output directory: %w", err)
	}
	if err := os.MkdirAll(opts.OutputDir, 0o750); err != nil {
		return BackupManifest{}, fmt.Errorf("admission: create backup output directory: %w", err)
	}

	manifest := BackupManifest{
		Version:         backupVersion,
		CreatedAtMillis: opts.NowMillis,
		JournalEpoch:    store.Epoch(),
		JournalRevision: store.Revision(),
		AuditIncluded:   opts.AuditLogPath != "",
		AuditBackups:    len(auditIndices),
		Files:           make([]BackupFile, 0, 1+len(auditIndices)+1),
	}
	if err := atomicWriteFile(filepath.Join(opts.OutputDir, backupJournalName), journalBytes, 0o600); err != nil {
		return BackupManifest{}, fmt.Errorf("admission: write backup journal: %w", err)
	}
	manifest.Files = append(manifest.Files, backupFileEntry(backupJournalName, "journal", journalBytes))
	if opts.AuditLogPath != "" {
		if err := atomicWriteFile(filepath.Join(opts.OutputDir, backupAuditName), auditBytes, 0o600); err != nil {
			return BackupManifest{}, fmt.Errorf("admission: write backup audit log: %w", err)
		}
		manifest.Files = append(manifest.Files, backupFileEntry(backupAuditName, "audit", auditBytes))
		for _, index := range auditIndices {
			name := backupAuditName + "." + strconv.Itoa(index)
			if auditBackupCompressed[index] {
				name += ".gz"
			}
			data := auditBackupBytes[index]
			if err := atomicWriteFile(filepath.Join(opts.OutputDir, name), data, 0o600); err != nil {
				return BackupManifest{}, fmt.Errorf("admission: write backup audit segment %d: %w", index, err)
			}
			manifest.Files = append(manifest.Files, backupFileEntry(name, "audit_backup", data))
		}
		manifest.AuditLastSequence = auditLastSequence(opts.AuditLogPath, auditBytes, auditIndices)
	}
	for _, stale := range staleOutput {
		if err := os.Remove(stale); err != nil && !errors.Is(err, os.ErrNotExist) {
			return BackupManifest{}, fmt.Errorf("admission: remove stale backup file %s: %w", stale, err)
		}
	}
	if len(staleOutput) > 0 {
		if err := syncAuditDir(opts.OutputDir); err != nil {
			return BackupManifest{}, fmt.Errorf("admission: sync backup output directory: %w", err)
		}
	}
	if err := writeBackupManifest(opts.OutputDir, manifest, opts.Force); err != nil {
		return BackupManifest{}, err
	}
	return manifest, nil
}

// VerifyBackup validates a backup directory's manifest, file hashes/sizes,
// journal structure, and audit segment continuity.
func VerifyBackup(dir string) (BackupManifest, error) {
	manifest, err := readBackupManifest(dir)
	if err != nil {
		return BackupManifest{}, err
	}
	if manifest.Version != backupVersion {
		return BackupManifest{}, fmt.Errorf("admission: backup manifest version %d is unsupported", manifest.Version)
	}
	if manifest.CreatedAtMillis < 0 {
		return BackupManifest{}, fmt.Errorf("admission: backup manifest has a negative timestamp")
	}
	expected := map[string]string{backupJournalName: "journal"}
	if manifest.AuditIncluded {
		expected[backupAuditName] = "audit"
	} else if manifest.AuditBackups != 0 || manifest.AuditLastSequence != 0 {
		return BackupManifest{}, fmt.Errorf("admission: backup manifest has audit metadata without audit_included")
	}
	if manifest.AuditBackups < 0 {
		return BackupManifest{}, fmt.Errorf("admission: backup manifest has a negative audit backup count")
	}
	if manifest.AuditBackups > len(manifest.Files) {
		return BackupManifest{}, fmt.Errorf("admission: backup manifest audit backup count %d exceeds listed files %d", manifest.AuditBackups, len(manifest.Files))
	}
	seen := make(map[string]bool, len(manifest.Files))
	backupIndexes := make(map[int]bool, len(manifest.Files))
	for _, entry := range manifest.Files {
		if filepath.Base(entry.Name) != entry.Name || strings.HasPrefix(entry.Name, ".") {
			return BackupManifest{}, fmt.Errorf("admission: backup manifest has unsafe file name %q", entry.Name)
		}
		if seen[entry.Name] {
			return BackupManifest{}, fmt.Errorf("admission: backup manifest lists file %q twice", entry.Name)
		}
		seen[entry.Name] = true
		if entry.Role == "audit_backup" {
			if !manifest.AuditIncluded {
				return BackupManifest{}, fmt.Errorf("admission: backup manifest has unexpected file %q", entry.Name)
			}
			index, ok := parseBackupAuditSegmentName(entry.Name)
			if !ok || index < 1 || index > manifest.AuditBackups {
				return BackupManifest{}, fmt.Errorf("admission: backup manifest has unexpected file %q", entry.Name)
			}
			if backupIndexes[index] {
				return BackupManifest{}, fmt.Errorf("admission: backup manifest has duplicate audit backup index %d", index)
			}
			backupIndexes[index] = true
		} else {
			role, ok := expected[entry.Name]
			if !ok || entry.Role != role {
				return BackupManifest{}, fmt.Errorf("admission: backup manifest has unexpected file %q or wrong role", entry.Name)
			}
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name))
		if err != nil {
			return BackupManifest{}, fmt.Errorf("admission: read backup file %q: %w", entry.Name, err)
		}
		if int64(len(data)) != entry.Bytes {
			return BackupManifest{}, fmt.Errorf("admission: backup file %q size %d does not match manifest %d", entry.Name, len(data), entry.Bytes)
		}
		if sha256Hex(data) != entry.SHA256 {
			return BackupManifest{}, fmt.Errorf("admission: backup file %q SHA-256 does not match manifest", entry.Name)
		}
	}
	if manifest.AuditIncluded {
		if len(backupIndexes) != manifest.AuditBackups {
			return BackupManifest{}, fmt.Errorf("admission: backup manifest lists %d audit backup files, want %d", len(backupIndexes), manifest.AuditBackups)
		}
		for index := 1; index <= manifest.AuditBackups; index++ {
			if !backupIndexes[index] {
				return BackupManifest{}, fmt.Errorf("admission: backup manifest is missing audit backup %d", index)
			}
		}
	}
	if len(seen) != len(expected)+len(backupIndexes) {
		return BackupManifest{}, fmt.Errorf("admission: backup manifest lists %d files, want %d", len(seen), len(expected)+len(backupIndexes))
	}
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return BackupManifest{}, fmt.Errorf("admission: read backup directory: %w", err)
	}
	allowed := map[string]bool{BackupManifestName: true}
	for name := range seen {
		allowed[name] = true
	}
	for _, entry := range dirEntries {
		if !allowed[entry.Name()] {
			return BackupManifest{}, fmt.Errorf("admission: backup directory contains unexpected entry %q", entry.Name())
		}
		info, err := entry.Info()
		if err != nil {
			return BackupManifest{}, fmt.Errorf("admission: inspect backup entry %q: %w", entry.Name(), err)
		}
		if !info.Mode().IsRegular() {
			return BackupManifest{}, fmt.Errorf("admission: backup entry %q is not a regular file", entry.Name())
		}
	}

	journalPath := filepath.Join(dir, backupJournalName)
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		return BackupManifest{}, fmt.Errorf("admission: backup journal validation: %w", err)
	}
	if store.Epoch() != manifest.JournalEpoch || store.Revision() != manifest.JournalRevision {
		return BackupManifest{}, fmt.Errorf("admission: backup journal epoch/revision (%d/%d) does not match manifest (%d/%d)",
			store.Epoch(), store.Revision(), manifest.JournalEpoch, manifest.JournalRevision)
	}
	if manifest.AuditIncluded {
		auditPath := filepath.Join(dir, backupAuditName)
		auditData, err := os.ReadFile(auditPath)
		if err != nil {
			return BackupManifest{}, err
		}
		if err := validateBackupAuditChain(auditPath, auditData, descendingIndices(manifest.AuditBackups)); err != nil {
			return BackupManifest{}, err
		}
		last := auditLastSequence(auditPath, auditData, descendingIndices(manifest.AuditBackups))
		if last != manifest.AuditLastSequence {
			return BackupManifest{}, fmt.Errorf("admission: backup audit last sequence %d does not match manifest %d", last, manifest.AuditLastSequence)
		}
	}
	return manifest, nil
}

// RestoreBackup verifies a backup and restores the journal and optional audit
// log (and its rotated segments) to the target paths. Existing targets are
// refused unless Force is set. It takes a non-blocking writer-lock probe on the
// target journal; the operator must stop serve before restoring.
func RestoreBackup(opts RestoreOptions) (BackupManifest, error) {
	if strings.TrimSpace(opts.InputDir) == "" {
		return BackupManifest{}, fmt.Errorf("admission: restore input directory is required")
	}
	if strings.TrimSpace(opts.JournalPath) == "" {
		return BackupManifest{}, fmt.Errorf("admission: restore journal target is required")
	}
	manifest, err := VerifyBackup(opts.InputDir)
	if err != nil {
		return BackupManifest{}, err
	}
	if opts.AuditLogPath != "" && samePath(opts.JournalPath, opts.AuditLogPath) {
		return BackupManifest{}, fmt.Errorf("admission: restore journal and audit log targets must differ")
	}
	if manifest.AuditIncluded && strings.TrimSpace(opts.AuditLogPath) == "" {
		return BackupManifest{}, fmt.Errorf("admission: backup includes an audit log; -audit-log target is required")
	}
	if !manifest.AuditIncluded && strings.TrimSpace(opts.AuditLogPath) != "" {
		return BackupManifest{}, fmt.Errorf("admission: backup does not include an audit log")
	}
	if manifest.AuditIncluded && isAuditSegmentPath(opts.AuditLogPath, opts.JournalPath) {
		return BackupManifest{}, fmt.Errorf("admission: restore journal target %s collides with the audit segment namespace of %s", opts.JournalPath, opts.AuditLogPath)
	}
	ops := planRestoreOperations(opts, manifest)
	marker := lease.RestoreMarkerPath(opts.JournalPath)
	lockPath := opts.JournalPath + ".lock"
	seenTargets := make(map[string]string, len(ops))
	registerTarget := func(path, label string) error {
		key := canonicalRestorePath(path)
		if previous, duplicate := seenTargets[key]; duplicate {
			return fmt.Errorf("admission: restore target %s collides between %s and %s", path, previous, label)
		}
		switch key {
		case canonicalRestorePath(marker):
			return fmt.Errorf("admission: restore target %s collides with the restore marker %s", path, marker)
		case canonicalRestorePath(lockPath):
			return fmt.Errorf("admission: restore target %s collides with the writer lock %s", path, lockPath)
		}
		seenTargets[key] = label
		return nil
	}
	for _, op := range ops {
		if err := registerTarget(op.dst, op.label); err != nil {
			return BackupManifest{}, err
		}
	}
	for _, op := range ops {
		if info, err := os.Stat(op.dst); err == nil {
			if info.IsDir() {
				return BackupManifest{}, fmt.Errorf("admission: restore target %s is a directory", op.dst)
			}
			if !opts.Force {
				return BackupManifest{}, fmt.Errorf("admission: restore target %s exists; use -force to overwrite", op.dst)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return BackupManifest{}, fmt.Errorf("admission: stat restore target %s: %w", op.dst, err)
		}
	}
	stale, err := restoreStaleAuditSegments(opts.AuditLogPath, manifest, ops)
	if err != nil {
		return BackupManifest{}, err
	}
	for _, stalePath := range stale {
		if err := registerTarget(stalePath, "stale audit segment"); err != nil {
			return BackupManifest{}, err
		}
	}
	if len(stale) > 0 && !opts.Force {
		return BackupManifest{}, fmt.Errorf("admission: restore target %s exists as a stale audit segment; use -force to overwrite", stale[0])
	}
	release, err := lease.TryLockWriter(opts.JournalPath)
	if err != nil {
		if errors.Is(err, lease.ErrWriterBusy) {
			return BackupManifest{}, fmt.Errorf("admission: restore refused: %w; stop serve before restore", lease.ErrWriterBusy)
		}
		return BackupManifest{}, fmt.Errorf("admission: restore writer lock: %w", err)
	}
	defer func() { _ = release() }()

	if _, err := os.Stat(marker); err == nil {
		return BackupManifest{}, fmt.Errorf("admission: restore marker %s already exists; resolve the previous restore before retrying", marker)
	} else if !errors.Is(err, os.ErrNotExist) {
		return BackupManifest{}, fmt.Errorf("admission: stat restore marker %s: %w", marker, err)
	}
	if err := applyRestorePlan(ops, stale, marker); err != nil {
		return BackupManifest{}, err
	}
	return manifest, nil
}

func parseBackupAuditSegmentName(name string) (int, bool) {
	prefix := backupAuditName + "."
	if !strings.HasPrefix(name, prefix) {
		return 0, false
	}
	suffix := strings.TrimPrefix(name, prefix)
	suffix = strings.TrimSuffix(suffix, ".gz")
	index, err := strconv.Atoi(suffix)
	if err != nil || index < 1 || strconv.Itoa(index) != suffix {
		return 0, false
	}
	return index, true
}

func isBackupArtifactName(name string) bool {
	if name == BackupManifestName || name == backupJournalName || name == backupAuditName {
		return true
	}
	_, ok := parseBackupAuditSegmentName(name)
	return ok
}

func canonicalRestorePath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	abs = filepath.Clean(abs)
	if resolved, ok := resolveSymlinksBestEffort(abs); ok {
		abs = resolved
	}
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(abs)
	}
	return abs
}

func resolveSymlinksBestEffort(path string) (string, bool) {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved), true
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", false
	}
	resolvedParent, ok := resolveSymlinksBestEffort(parent)
	if !ok {
		return "", false
	}
	return filepath.Join(resolvedParent, filepath.Base(path)), true
}

// isAuditSegmentPath reports whether candidate lies in the "<audit>.<n>[.gz]"
// namespace that audit log rotation and restore use for rotated segments.
func isAuditSegmentPath(auditLogPath, candidate string) bool {
	prefix := canonicalRestorePath(auditLogPath) + "."
	target := canonicalRestorePath(candidate)
	if !strings.HasPrefix(target, prefix) {
		return false
	}
	suffix := strings.TrimPrefix(target, prefix)
	suffix = strings.TrimSuffix(suffix, ".gz")
	index, err := strconv.Atoi(suffix)
	return err == nil && index >= 1 && strconv.Itoa(index) == suffix
}

func discoverAuditBackups(path string) ([]int, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("admission: read audit backup dir: %w", err)
	}
	prefix := base + "."
	found := map[int]bool{}
	maxIndex := 0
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
		if found[index] {
			plain := auditBackupPath(path, index)
			if err := healDuplicateAuditBackup(plain, plain+".gz", index); err != nil {
				return nil, err
			}
			continue
		}
		found[index] = true
		if index > maxIndex {
			maxIndex = index
		}
	}
	for index := 1; index <= maxIndex; index++ {
		if !found[index] {
			return nil, fmt.Errorf("admission: audit backup segment %s.%d is missing", path, index)
		}
	}
	indices := make([]int, 0, maxIndex)
	for index := maxIndex; index >= 1; index-- {
		indices = append(indices, index)
	}
	return indices, nil
}

func validateBackupAuditChain(path string, current []byte, backupIndices []int) error {
	var previousLast uint64
	for _, index := range backupIndices {
		segmentPath, _, exists, err := auditBackupLocation(path, index)
		if err != nil {
			return fmt.Errorf("admission: audit backup segment %d validation: %w", index, err)
		}
		if !exists {
			return fmt.Errorf("admission: audit backup segment %d is missing or empty", index)
		}
		segment, exists, err := loadAuditSegment(segmentPath)
		if err != nil {
			return fmt.Errorf("admission: audit backup segment %d validation: %w", index, err)
		}
		if !exists || segment.Count == 0 {
			return fmt.Errorf("admission: audit backup segment %d is missing or empty", index)
		}
		if previousLast > 0 && segment.First != previousLast+1 {
			return fmt.Errorf("admission: audit backup segment %d is not sequence-contiguous (expected %d, found %d)", index, previousLast+1, segment.First)
		}
		previousLast = segment.Last
	}
	if len(current) == 0 {
		return nil
	}
	// Validate the current segment from the in-memory bytes by writing a
	// temporary scan through the same parser.
	events, err := decodeAuditBytes(path+" (current)", current)
	if err != nil {
		return err
	}
	if len(events) > 0 {
		if previousLast > 0 && events[0].Sequence != previousLast+1 {
			return fmt.Errorf("admission: audit current segment is not sequence-contiguous (expected %d, found %d)", previousLast+1, events[0].Sequence)
		}
		for i := 1; i < len(events); i++ {
			if events[i].Sequence != events[i-1].Sequence+1 {
				return fmt.Errorf("admission: audit current segment has a sequence gap at %d", events[i].Sequence)
			}
		}
	}
	return nil
}

func decodeAuditBytes(label string, data []byte) ([]AuditEvent, error) {
	var events []AuditEvent
	if _, err := scanAuditBytes(label, data, true, &events); err != nil {
		return nil, err
	}
	return events, nil
}

func descendingIndices(count int) []int {
	indices := make([]int, 0, count)
	for index := count; index >= 1; index-- {
		indices = append(indices, index)
	}
	return indices
}

func auditLastSequence(path string, current []byte, backupIndices []int) uint64 {
	var last uint64
	for _, index := range backupIndices {
		segmentPath, _, exists, err := auditBackupLocation(path, index)
		if err != nil || !exists {
			continue
		}
		segment, exists, err := loadAuditSegment(segmentPath)
		if err == nil && exists && segment.Count > 0 {
			last = segment.Last
		}
	}
	if len(current) > 0 {
		if events, err := decodeAuditBytes(path, current); err == nil && len(events) > 0 {
			last = events[len(events)-1].Sequence
		}
	}
	return last
}

func backupFileEntry(name, role string, data []byte) BackupFile {
	return BackupFile{Name: name, Role: role, Bytes: int64(len(data)), SHA256: sha256Hex(data)}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeBackupManifest(dir string, manifest BackupManifest, force bool) error {
	path := filepath.Join(dir, BackupManifestName)
	if !force {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("admission: backup manifest %s already exists; use -force to replace it", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("admission: stat backup manifest: %w", err)
		}
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("admission: encode backup manifest: %w", err)
	}
	data = append(data, '\n')
	if err := atomicWriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("admission: write backup manifest: %w", err)
	}
	return nil
}

func readBackupManifest(dir string) (BackupManifest, error) {
	if strings.TrimSpace(dir) == "" {
		return BackupManifest{}, fmt.Errorf("admission: backup directory is empty")
	}
	const maxManifestBytes = 4 << 20
	file, err := os.Open(filepath.Join(dir, BackupManifestName))
	if err != nil {
		return BackupManifest{}, fmt.Errorf("admission: read backup manifest: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxManifestBytes+1))
	_ = file.Close()
	if err != nil {
		return BackupManifest{}, fmt.Errorf("admission: read backup manifest: %w", err)
	}
	if len(data) > maxManifestBytes {
		return BackupManifest{}, fmt.Errorf("admission: backup manifest exceeds %d bytes", maxManifestBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var manifest BackupManifest
	if err := dec.Decode(&manifest); err != nil {
		return BackupManifest{}, fmt.Errorf("admission: decode backup manifest: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return BackupManifest{}, fmt.Errorf("admission: backup manifest has multiple JSON values")
		}
		return BackupManifest{}, fmt.Errorf("admission: decode backup manifest: %w", err)
	}
	return manifest, nil
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".admission-backup-*")
	if err != nil {
		return err
	}
	name := file.Name()
	cleaned := false
	defer func() {
		if !cleaned {
			_ = os.Remove(name)
		}
	}()
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	cleaned = true
	return syncAuditDir(dir)
}

func samePath(a, b string) bool {
	return canonicalRestorePath(a) == canonicalRestorePath(b)
}
