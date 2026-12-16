// StateStore persists the prepared claims across driver restarts. One JSON
// file, one entry per prepared device, rewritten atomically after every
// prepare and unprepare. On restart the driver replays the entries through
// the allocation core's pinned path and rewrites the CDI spec files, so a
// restart neither frees a device a running container still uses nor loses a
// prepared claim.
package driver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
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

func validateEntry(entry StateEntry) error {
	if entry.ClaimUID == "" || entry.Pool == "" || entry.Device == "" {
		return fmt.Errorf("state: entry requires claimUid, pool, and device")
	}
	if entry.Generation < 0 {
		return fmt.Errorf("state: entry for claim %q device %q has negative generation %d", entry.ClaimUID, entry.Device, entry.Generation)
	}
	return nil
}

func validateEntries(entries []StateEntry) error {
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if err := validateEntry(entry); err != nil {
			return err
		}
		key := entry.ClaimUID + "\x00" + entry.Device
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("state: duplicate entry for claim %q device %q", entry.ClaimUID, entry.Device)
		}
		seen[key] = struct{}{}
	}
	return nil
}

// writeLocked replaces the file atomically and durably.
func (s *StateStore) writeLocked(entries []StateEntry) error {
	if err := validateEntries(entries); err != nil {
		return err
	}
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("state: create dir: %w", err)
	}
	data, err := json.Marshal(stateFile{Entries: entries})
	if err != nil {
		return fmt.Errorf("state: marshal: %w", err)
	}
	file, err := os.CreateTemp(dir, "state-*.json.tmp")
	if err != nil {
		return fmt.Errorf("state: create temp: %w", err)
	}
	cleanup := func() {
		file.Close()
		os.Remove(file.Name())
	}
	if _, err := file.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("state: write: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("state: chmod: %w", err)
	}
	if err := file.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("state: sync: %w", err)
	}
	if err := file.Close(); err != nil {
		os.Remove(file.Name())
		return fmt.Errorf("state: close: %w", err)
	}
	if err := os.Rename(file.Name(), s.Path); err != nil {
		os.Remove(file.Name())
		return fmt.Errorf("state: rename: %w", err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("state: sync dir: %w", err)
	}
	return nil
}

// Add records one prepared device. Re-adding the same claim/device with
// changed metadata (for example a new capacity generation) updates the stored
// entry instead of silently keeping the stale one.
func (s *StateStore) Add(entry StateEntry) error {
	if err := validateEntry(entry); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.loadLocked()
	if err != nil {
		return err
	}
	for i, existing := range entries {
		if existing.ClaimUID == entry.ClaimUID && existing.Device == entry.Device {
			if existing == entry {
				return nil
			}
			entries[i] = entry
			return s.writeLocked(entries)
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

// loadLocked reads and strictly validates the entries; the caller holds the
// lock.
func (s *StateStore) loadLocked() ([]StateEntry, error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("state: read %s: %w", s.Path, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var file stateFile
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("state: parse %s: %w", s.Path, err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("state: parse %s: trailing data", s.Path)
	}
	if err := validateEntries(file.Entries); err != nil {
		return nil, fmt.Errorf("state: parse %s: %w", s.Path, err)
	}
	return file.Entries, nil
}
