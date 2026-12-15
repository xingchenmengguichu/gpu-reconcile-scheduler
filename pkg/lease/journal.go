package lease

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Journal persists one lease snapshot as a JSON file. It is a single-writer
// restart aid, not a multi-replica store: leader election and a shared
// database are out of scope. See docs/architecture/persistence-ha.md.
type Journal struct {
	Path string
}

const journalVersion = 1

type journalFile struct {
	Version int           `json:"version"`
	Leases  []model.Lease `json:"leases"`
}

// Load returns the saved leases. A missing file is an empty journal; a
// corrupt file or an unknown version is an error, because silently dropping
// active leases would free capacity twice.
func (j *Journal) Load() ([]model.Lease, error) {
	if j.Path == "" {
		return nil, fmt.Errorf("lease: journal path is empty")
	}
	data, err := os.ReadFile(j.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lease: read journal %s: %w", j.Path, err)
	}
	var file journalFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("lease: decode journal %s: %w", j.Path, err)
	}
	if file.Version != journalVersion {
		return nil, fmt.Errorf("lease: journal %s has version %d, want %d", j.Path, file.Version, journalVersion)
	}
	return file.Leases, nil
}

// Save replaces the journal atomically: write a temp file in the same
// directory, sync it, then rename over the target. A crash leaves either the
// old complete file or the new complete file, never a partial one.
func (j *Journal) Save(leases []model.Lease) error {
	if j.Path == "" {
		return fmt.Errorf("lease: journal path is empty")
	}
	dir := filepath.Dir(j.Path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("lease: create journal dir: %w", err)
	}
	data, err := json.Marshal(journalFile{Version: journalVersion, Leases: leases})
	if err != nil {
		return fmt.Errorf("lease: encode journal: %w", err)
	}
	file, err := os.CreateTemp(dir, ".lease-journal-*.tmp")
	if err != nil {
		return fmt.Errorf("lease: create journal temp: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		_ = os.Remove(file.Name())
		return fmt.Errorf("lease: write journal: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		_ = os.Remove(file.Name())
		return fmt.Errorf("lease: sync journal: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("lease: close journal: %w", err)
	}
	if err := os.Chmod(file.Name(), 0o600); err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("lease: chmod journal: %w", err)
	}
	if err := os.Rename(file.Name(), j.Path); err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("lease: replace journal: %w", err)
	}
	return nil
}

// ErrConflict reports a placement that would overcommit a card or duplicate a
// live pod. ErrCapacity reports a pod that cannot fit an empty card at all.
var (
	ErrConflict = errors.New("lease: placement conflicts with a live lease")
	ErrCapacity = errors.New("lease: pod does not fit the card")
)

// Store couples a Manager with a journal for restart-safe admission. It is
// single-writer: only the elected leader may call Admit or Save. A caller
// that mutates Manager() directly must call Save afterwards.
type Store struct {
	mu      sync.Mutex
	manager *Manager
	journal *Journal
}

// OpenStore loads the journal, if any, into a new manager. A missing file is
// an empty store; a corrupt or invalid journal is an error.
func OpenStore(path string) (*Store, error) {
	journal := &Journal{Path: path}
	manager := New()
	if path != "" {
		leases, err := journal.Load()
		if err != nil {
			return nil, err
		}
		if err := manager.Restore(leases); err != nil {
			return nil, err
		}
	}
	return &Store{manager: manager, journal: journal}, nil
}

// Manager returns the underlying manager. Direct mutations are not persisted
// until Save. Admit reloads the journal first, so an unsaved direct mutation
// can be discarded; use Save before handing off to another writer.
func (s *Store) Manager() *Manager { return s.manager }

// Reload replaces the in-memory state with the journal. It is the handoff
// path when a second process takes over the same single-writer journal.
func (s *Store) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadLocked()
}

func (s *Store) reloadLocked() error {
	if s.journal.Path == "" {
		return nil
	}
	leases, err := s.journal.Load()
	if err != nil {
		return err
	}
	return s.manager.Restore(leases)
}

// Save writes the current snapshot to the journal.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.journal.Save(s.manager.Snapshot())
}

// Admit reloads the journal, checks that the placement fits the card's live
// occupancy, acquires an active lease, and persists it before returning. A
// failed persist leaves the lease failed, so a retry cannot double-count it.
//
// Reloading before the check is what stops a restarted or new leader from
// admitting a placement that the previous writer already saved. It does not
// make two concurrent writers safe; that still needs leader election.
//
// Admit manages leases only. It does not apply the measured gate or mutate the
// directory; the caller must still validate telemetry and bind the placement
// through the directory.
func (s *Store) Admit(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64) (model.Lease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadLocked(); err != nil {
		return model.Lease{}, err
	}
	if err := checkAdmission(pod, placement, card, s.manager.List()); err != nil {
		return model.Lease{}, err
	}
	created := s.manager.Acquire(pod, placement, nowMillis)
	if err := s.journal.Save(s.manager.Snapshot()); err != nil {
		s.manager.Claim(created.ID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, nowMillis)
		return model.Lease{}, fmt.Errorf("lease: persist admission: %w", err)
	}
	return created, nil
}

func checkAdmission(pod model.Pod, placement model.Placement, card model.Card, leases []model.Lease) error {
	if placement.CardID == "" || card.ID != placement.CardID {
		return fmt.Errorf("%w: placement card %q does not match card %q", ErrCapacity, placement.CardID, card.ID)
	}
	if pod.Slices < 0 || pod.MemoryMiB < 0 {
		return fmt.Errorf("%w: pod %q has a negative request", ErrCapacity, pod.ID)
	}
	if pod.Slices > card.SliceCount || pod.MemoryMiB > card.MemoryMiB {
		return fmt.Errorf("%w: pod %q needs %d slices and %d MiB, card %q has %d and %d", ErrCapacity, pod.ID, pod.Slices, pod.MemoryMiB, card.ID, card.SliceCount, card.MemoryMiB)
	}
	usedSlices := 0
	usedMemory := int64(0)
	for _, live := range leases {
		if live.State != model.LeaseActive && live.State != model.LeasePending {
			continue
		}
		if live.PodID == pod.ID {
			return fmt.Errorf("%w: pod %q already holds lease %q", ErrConflict, pod.ID, live.ID)
		}
		if live.Placement.CardID != placement.CardID {
			continue
		}
		usedSlices += live.Slices
		usedMemory += live.MemoryMiB
	}
	if usedSlices+pod.Slices > card.SliceCount || usedMemory+pod.MemoryMiB > card.MemoryMiB {
		return fmt.Errorf("%w: card %q has %d/%d slices and %d/%d MiB free, pod %q needs %d and %d", ErrConflict, card.ID, card.SliceCount-usedSlices, card.SliceCount, card.MemoryMiB-usedMemory, card.MemoryMiB, pod.ID, pod.Slices, pod.MemoryMiB)
	}
	return nil
}
