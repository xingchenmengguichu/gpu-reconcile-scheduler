// StateStore persists the prepared claims across driver restarts. One JSON
// file, one entry per prepared device, rewritten atomically after every
// prepare and unprepare. On restart the driver replays the entries through
// the allocation core's pinned path and rewrites the CDI spec files, so a
// restart neither frees a device a running container still uses nor loses a
// prepared claim.
package driver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// StateEntry is one prepared device of one kube ResourceClaim.
type StateEntry struct {
	ClaimUID   string `json:"claimUid"`
	PodUID     string `json:"podUid"`
	Pool       string `json:"pool"`
	Device     string `json:"device"`
	Generation int64  `json:"generation"`
}

// stateFile is the on-disk shape; Entries is always the full set.
type stateFile struct {
	Entries []StateEntry `json:"entries"`
}

// StateStore is a concurrency-safe file-backed store.
type StateStore struct {
	Path string
	mu   sync.Mutex
}

// Load returns the stored entries. A missing file is an empty set; a corrupt
// file is an error the caller must surface because silently dropping entries
// would free devices that running containers still reference.
func (s *StateStore) Load() ([]StateEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

// writeLocked replaces the file atomically.
func (s *StateStore) writeLocked(entries []StateEntry) error {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return fmt.Errorf("state: create dir: %w", err)
	}
	data, err := json.Marshal(stateFile{Entries: entries})
	if err != nil {
		return fmt.Errorf("state: marshal: %w", err)
	}
	file, err := os.CreateTemp(filepath.Dir(s.Path), "state-*.json.tmp")
	if err != nil {
		return fmt.Errorf("state: create temp: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		os.Remove(file.Name())
		return fmt.Errorf("state: write: %w", err)
	}
	if err := file.Close(); err != nil {
		os.Remove(file.Name())
		return fmt.Errorf("state: close: %w", err)
	}
	if err := os.Rename(file.Name(), s.Path); err != nil {
		os.Remove(file.Name())
		return fmt.Errorf("state: rename: %w", err)
	}
	return nil
}

// Add records one prepared device.
func (s *StateStore) Add(entry StateEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.loadLocked()
	if err != nil {
		return err
	}
	for _, existing := range entries {
		if existing.ClaimUID == entry.ClaimUID && existing.Device == entry.Device {
			return nil
		}
	}
	entries = append(entries, entry)
	return s.writeLocked(entries)
}

// RemoveClaim drops every entry of the claim (one claim may hold several
// devices). A missing claim is not an error.
func (s *StateStore) RemoveClaim(claimUID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.loadLocked()
	if err != nil {
		return err
	}
	kept := entries[:0]
	for _, entry := range entries {
		if entry.ClaimUID != claimUID {
			kept = append(kept, entry)
		}
	}
	return s.writeLocked(kept)
}

// RemoveDropped drops one entry that recovery rejected.
func (s *StateStore) RemoveDropped(entry StateEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.loadLocked()
	if err != nil {
		return err
	}
	kept := entries[:0]
	for _, existing := range entries {
		if existing.ClaimUID != entry.ClaimUID || existing.Device != entry.Device {
			kept = append(kept, existing)
		}
	}
	return s.writeLocked(kept)
}

// loadLocked reads the entries; the caller holds the lock.
func (s *StateStore) loadLocked() ([]StateEntry, error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("state: read %s: %w", s.Path, err)
	}
	var file stateFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("state: parse %s: %w", s.Path, err)
	}
	return file.Entries, nil
}
