package preempt

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestTwoPhaseRejectsLegacyTerminalVictimWithoutEvidence(t *testing.T) {
	fixture := newPreemptFixture(t)
	clock := newFakeEvictionClock(1000)
	coordinator, _ := startedTwoPhase(t, fixture, mustSubmitHooks(t), clock.now())
	// Terminalize the victim outside the coordinator with the legacy
	// evidence-free manager path, then present both eviction observations.
	if _, ok := fixture.exec.Leases.Claim(fixture.v1.ID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, 1100); !ok {
		t.Fatal("legacy terminalization fixture failed")
	}
	if _, err := coordinator.ObservePodGone(fixture.v1.ID, "pod-gone-v1", clock.advance(100)); err != nil {
		t.Fatalf("ObservePodGone: %v", err)
	}
	if _, err := coordinator.ObserveDeviceReleased(fixture.v1.ID, "device-released-v1", clock.advance(100)); !errors.Is(err, ErrTwoPhaseInvalidState) {
		t.Fatalf("legacy terminal victim release error = %v, want ErrTwoPhaseInvalidState", err)
	}
}

func TestTwoPhaseRestoreRejectsReleasedVictimWithoutPersistedEvidence(t *testing.T) {
	fixture := newPreemptFixture(t)
	clock := newFakeEvictionClock(1000)
	coordinator, _ := startedTwoPhase(t, fixture, mustSubmitHooks(t), clock.now())
	if _, err := coordinator.ObservePodGone(fixture.v1.ID, "pod-gone-v1", clock.advance(100)); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.ObserveDeviceReleased(fixture.v1.ID, "device-released-v1", clock.advance(100)); err != nil {
		t.Fatal(err)
	}
	snapshot := coordinator.Snapshot()
	// Rebuild the executor from terminal leases without their persisted evidence
	// to simulate a legacy terminal lease being presented as an evidence-gated
	// released victim.
	restartedExec := rebuildExecutorFromLeases(t, fixture.exec.Leases.Snapshot())
	restarted, err := NewTwoPhaseEviction(restartedExec, mustSubmitHooks(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.Restore(snapshot); !errors.Is(err, ErrTwoPhaseRestoreRejected) {
		t.Fatalf("Restore without persisted evidence error = %v, want ErrTwoPhaseRestoreRejected", err)
	}
	if restarted.Snapshot().AttemptID != "" {
		t.Fatalf("rejected restore installed state: %+v", restarted.Snapshot())
	}
}

func TestTwoPhaseSnapshotFileStoreRoundTripAndFailClosed(t *testing.T) {
	fixture := newPreemptFixture(t)
	_, snapshot := startedTwoPhase(t, fixture, mustSubmitHooks(t), 1000)
	dir := t.TempDir()
	path := filepath.Join(dir, "attempt.json")
	if err := SaveTwoPhaseSnapshot(path, snapshot); err != nil {
		t.Fatalf("SaveTwoPhaseSnapshot: %v", err)
	}
	loaded, err := LoadTwoPhaseSnapshot(path)
	if err != nil {
		t.Fatalf("LoadTwoPhaseSnapshot: %v", err)
	}
	if loaded.AttemptID != snapshot.AttemptID || loaded.Status != snapshot.Status || len(loaded.Victims) != len(snapshot.Victims) {
		t.Fatalf("loaded snapshot = %+v, want %+v", loaded, snapshot)
	}
	restartedExec := rebuildExecutorFromLeases(t, fixture.exec.Leases.Snapshot())
	restarted, err := NewTwoPhaseEviction(restartedExec, mustSubmitHooks(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.Adopt(loaded); err != nil {
		t.Fatalf("Adopt loaded snapshot: %v", err)
	}
	if restarted.Snapshot().AttemptID != snapshot.AttemptID {
		t.Fatalf("adopted attempt = %q, want %q", restarted.Snapshot().AttemptID, snapshot.AttemptID)
	}

	if _, err := LoadTwoPhaseSnapshot(filepath.Join(dir, "missing.json")); !errors.Is(err, ErrTwoPhaseSnapshotIO) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing snapshot error = %v, want ErrTwoPhaseSnapshotIO wrapping os.ErrNotExist", err)
	}
	emptyPath := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(emptyPath, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTwoPhaseSnapshot(emptyPath); !errors.Is(err, ErrTwoPhaseSnapshotIO) || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty snapshot error = %v, want empty ErrTwoPhaseSnapshotIO", err)
	}
	corruptPath := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corruptPath, []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTwoPhaseSnapshot(corruptPath); !errors.Is(err, ErrTwoPhaseSnapshotIO) {
		t.Fatalf("corrupt snapshot error = %v, want ErrTwoPhaseSnapshotIO", err)
	}
	trailingPath := filepath.Join(dir, "trailing.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trailingPath, append(data, []byte("{}")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTwoPhaseSnapshot(trailingPath); !errors.Is(err, ErrTwoPhaseSnapshotIO) {
		t.Fatalf("trailing snapshot error = %v, want ErrTwoPhaseSnapshotIO", err)
	}
	unknownPath := filepath.Join(dir, "unknown.json")
	if err := os.WriteFile(unknownPath, []byte(`{"attempt_id":"a","request_prefix":"p","status":"draining","unknown":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTwoPhaseSnapshot(unknownPath); !errors.Is(err, ErrTwoPhaseSnapshotIO) {
		t.Fatalf("unknown field snapshot error = %v, want ErrTwoPhaseSnapshotIO", err)
	}
	if err := SaveTwoPhaseSnapshot(path, TwoPhaseSnapshot{}); !errors.Is(err, ErrTwoPhaseSnapshotIO) {
		t.Fatalf("invalid save error = %v, want ErrTwoPhaseSnapshotIO", err)
	}
}

func TestTerminalVictimEvidenceMustMatchLeaseLifetime(t *testing.T) {
	fixture := newPreemptFixture(t)
	clock := newFakeEvictionClock(1000)
	coordinator, _ := startedTwoPhase(t, fixture, mustSubmitHooks(t), clock.now())
	if _, err := coordinator.ObservePodGone(fixture.v1.ID, "pod-gone-v1", clock.advance(100)); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.ObserveDeviceReleased(fixture.v1.ID, "device-released-v1", clock.advance(100)); err != nil {
		t.Fatal(err)
	}
	current, _ := fixture.exec.Leases.Get(fixture.v1.ID)
	// Drop the stored evidence from a rebuilt manager: an already-terminal
	// victim must still fail rather than being considered released.
	if err := validateTerminalVictimEvidence(fixture.exec, current, 0); err != nil {
		t.Fatalf("valid terminal evidence rejected: %v", err)
	}
	if _, ok := fixture.exec.Leases.TerminalEvidenceFor(fixture.v1.ID); !ok {
		t.Fatal("fixture lost terminal evidence")
	}
	// A future observation bound smaller than the evidence timestamp is rejected.
	if err := validateTerminalVictimEvidence(fixture.exec, current, 1); err == nil {
		t.Fatal("evidence after snapshot release bound was accepted")
	}
}
