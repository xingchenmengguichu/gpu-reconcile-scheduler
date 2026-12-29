package preempt

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/fsutil"
)

// ErrTwoPhaseSnapshotIO reports a snapshot file that could not be written,
// read, decoded, or validated. Callers must treat it as fail-closed and must
// not guess whether an attempt was persisted.
var ErrTwoPhaseSnapshotIO = errors.New("preempt: two-phase snapshot I/O failed")

var (
	twoPhaseSnapshotSyncDir = fsutil.SyncDir
	twoPhaseSnapshotRename  = os.Rename
)

// SaveTwoPhaseSnapshot atomically persists one attempt snapshot to path using
// a same-directory temporary file, file fsync, rename, and directory fsync.
// The incoming snapshot is structurally validated before serialization so a
// rejected value never touches the target. A failure after the rename still
// returns ErrTwoPhaseSnapshotIO; callers must not assume the old snapshot
// remains visible on disk.
func SaveTwoPhaseSnapshot(path string, snapshot TwoPhaseSnapshot) error {
	if path == "" {
		return fmt.Errorf("%w: path is required", ErrTwoPhaseSnapshotIO)
	}
	if err := validateTwoPhaseSnapshotEnvelope(snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrTwoPhaseSnapshotIO, err)
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encode snapshot: %v", ErrTwoPhaseSnapshotIO, err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("%w: create snapshot dir: %v", ErrTwoPhaseSnapshotIO, err)
	}
	file, err := os.CreateTemp(dir, ".two-phase-snapshot-*")
	if err != nil {
		return fmt.Errorf("%w: create snapshot temp: %v", ErrTwoPhaseSnapshotIO, err)
	}
	name := file.Name()
	cleanup := func() {
		_ = file.Close()
		_ = os.Remove(name)
	}
	if err := file.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("%w: chmod snapshot temp: %v", ErrTwoPhaseSnapshotIO, err)
	}
	if _, err := file.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("%w: write snapshot temp: %v", ErrTwoPhaseSnapshotIO, err)
	}
	if err := file.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("%w: sync snapshot temp: %v", ErrTwoPhaseSnapshotIO, err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("%w: close snapshot temp: %v", ErrTwoPhaseSnapshotIO, err)
	}
	if err := twoPhaseSnapshotRename(name, path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("%w: replace snapshot: %v", ErrTwoPhaseSnapshotIO, err)
	}
	if err := twoPhaseSnapshotSyncDir(dir); err != nil {
		return fmt.Errorf("%w: sync snapshot dir: %v", ErrTwoPhaseSnapshotIO, err)
	}
	return nil
}

// LoadTwoPhaseSnapshot reads and structurally validates one snapshot file.
// Missing, empty, corrupt, trailing-data, or unknown-field files return an
// error; callers may check errors.Is(err, os.ErrNotExist) to distinguish a
// first start from a damaged snapshot.
func LoadTwoPhaseSnapshot(path string) (TwoPhaseSnapshot, error) {
	if path == "" {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: path is required", ErrTwoPhaseSnapshotIO)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: read snapshot: %w", ErrTwoPhaseSnapshotIO, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: snapshot is empty", ErrTwoPhaseSnapshotIO)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var snapshot TwoPhaseSnapshot
	if err := decoder.Decode(&snapshot); err != nil {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: decode snapshot: %v", ErrTwoPhaseSnapshotIO, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return TwoPhaseSnapshot{}, fmt.Errorf("%w: snapshot has trailing JSON data", ErrTwoPhaseSnapshotIO)
		}
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: decode snapshot trailing data: %v", ErrTwoPhaseSnapshotIO, err)
	}
	if err := validateTwoPhaseSnapshotEnvelope(snapshot); err != nil {
		return TwoPhaseSnapshot{}, fmt.Errorf("%w: %v", ErrTwoPhaseSnapshotIO, err)
	}
	return snapshot, nil
}

func validateTwoPhaseSnapshotEnvelope(snapshot TwoPhaseSnapshot) error {
	if !validBoundedIdentifier(snapshot.AttemptID, MaxEvictionAttemptIDBytes) {
		return fmt.Errorf("attempt_id %q is invalid", snapshot.AttemptID)
	}
	if !validBoundedIdentifier(snapshot.RequestPrefix, MaxEvictionRequestIDBytes) {
		return fmt.Errorf("request_prefix %q is invalid", snapshot.RequestPrefix)
	}
	if !validTwoPhaseStatus(snapshot.Status) {
		return fmt.Errorf("status %q is invalid", snapshot.Status)
	}
	if snapshot.Placement.CardID == "" || snapshot.IncomingPod.ID == "" {
		return fmt.Errorf("incoming pod or placement is invalid")
	}
	for _, victim := range snapshot.Victims {
		if victim.LeaseID == "" || victim.PodID == "" || !validTwoPhaseVictimPhase(victim.Phase) {
			return fmt.Errorf("victim %q is invalid", victim.LeaseID)
		}
	}
	return nil
}
