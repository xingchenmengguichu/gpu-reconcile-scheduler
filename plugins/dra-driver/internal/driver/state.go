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
	// LeaseID optionally records the admission lease created for this exact
	// device so unprepare can complete it without guessing from pod names.
	LeaseID string `json:"leaseId,omitempty"`
}

// stateFile is the on-disk shape; Entries is always the full set.
// MappingDigest records the canonical digest of the last successfully
// published device/mapping set. The publisher uses it to fail closed when the
// configured mapping changes while an allocated-but-not-yet-prepared claim
// could still reference a device from the previous mapping. It is empty for
// legacy files until the first publish records a baseline.
type stateFile struct {
	Entries       []StateEntry `json:"entries"`
	Quarantined   []StateEntry `json:"quarantined,omitempty"`
	MappingDigest string       `json:"mapping_digest,omitempty"`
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
	file, err := s.loadFileLocked()
	if err != nil {
		return nil, err
	}
	return file.Entries, nil
}

// LoadQuarantined returns entries isolated because their lease or device
// identity could not be verified. They are retained for operator diagnosis and
// are never silently deleted.
func (s *StateStore) LoadQuarantined() ([]StateEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.loadFileLocked()
	if err != nil {
		return nil, err
	}
	return file.Quarantined, nil
}

// MappingDigest returns the persisted mapping digest, or "" when no baseline
// has been recorded yet.
func (s *StateStore) MappingDigest() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.loadFileLocked()
	if err != nil {
		return "", err
	}
	return file.MappingDigest, nil
}

// RecordMappingDigest persists the mapping digest while preserving all
// prepared-claim entries. An unchanged digest is a no-op.
func (s *StateStore) RecordMappingDigest(digest string) error {
	if err := validateMappingDigest(digest); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.loadFileLocked()
	if err != nil {
		return err
	}
	if file.MappingDigest == digest {
		return nil
	}
	file.MappingDigest = digest
	return s.writeFileLocked(file)
}

func validateMappingDigest(digest string) error {
	if digest == "" {
		return fmt.Errorf("state: mapping digest is empty")
	}
	if len(digest) > 128 {
		return fmt.Errorf("state: mapping digest exceeds 128 bytes")
	}
	for i := 0; i < len(digest); i++ {
		if digest[i] <= 0x20 || digest[i] >= 0x7f {
			return fmt.Errorf("state: mapping digest contains non-printable characters")
		}
	}
	return nil
}

func validateEntry(entry StateEntry) error {
	if entry.ClaimUID == "" || entry.Pool == "" || entry.Device == "" {
		return fmt.Errorf("state: entry requires claimUid, pool, and device")
	}
	if entry.Generation < 0 {
		return fmt.Errorf("state: entry for claim %q device %q has negative generation %d", entry.ClaimUID, entry.Device, entry.Generation)
	}
	if len(entry.LeaseID) > 128 {
		return fmt.Errorf("state: entry for claim %q device %q lease id exceeds 128 bytes", entry.ClaimUID, entry.Device)
	}
	for i := 0; i < len(entry.LeaseID); i++ {
		if entry.LeaseID[i] <= 0x20 || entry.LeaseID[i] >= 0x7f {
			return fmt.Errorf("state: entry for claim %q device %q lease id contains non-printable characters", entry.ClaimUID, entry.Device)
		}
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

// writeFileLocked replaces the file atomically and durably.
func (s *StateStore) writeFileLocked(file stateFile) error {
	if err := validateEntries(file.Entries); err != nil {
		return err
	}
	if err := validateEntries(file.Quarantined); err != nil {
		return err
	}
	if file.MappingDigest != "" {
		if err := validateMappingDigest(file.MappingDigest); err != nil {
			return err
		}
	}
	entries := file.Entries
	if entries == nil {
		entries = []StateEntry{}
	}
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("state: create dir: %w", err)
	}
	data, err := json.Marshal(stateFile{Entries: entries, Quarantined: file.Quarantined, MappingDigest: file.MappingDigest})
	if err != nil {
		return fmt.Errorf("state: marshal: %w", err)
	}
	temp, err := os.CreateTemp(dir, "state-*.json.tmp")
	if err != nil {
		return fmt.Errorf("state: create temp: %w", err)
	}
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(temp.Name())
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("state: write: %w", err)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("state: chmod: %w", err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("state: sync: %w", err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(temp.Name())
		return fmt.Errorf("state: close: %w", err)
	}
	if err := os.Rename(temp.Name(), s.Path); err != nil {
		_ = os.Remove(temp.Name())
		return fmt.Errorf("state: rename: %w", err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("state: sync dir: %w", err)
	}
	return nil
}

// Add records one prepared device. Re-adding the same claim/device with
// changed metadata (for example a new capacity generation) updates the stored
// entry instead of silently keeping the stale one. The persisted mapping
// digest is preserved.
func (s *StateStore) Add(entry StateEntry) error {
	if err := validateEntry(entry); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.loadFileLocked()
	if err != nil {
		return err
	}
	for i, existing := range file.Entries {
		if existing.ClaimUID == entry.ClaimUID && existing.Device == entry.Device {
			if existing == entry {
				return nil
			}
			file.Entries[i] = entry
			return s.writeFileLocked(file)
		}
	}
	file.Entries = append(file.Entries, entry)
	return s.writeFileLocked(file)
}

// RemoveClaim drops every entry of the claim (one claim may hold several
// devices). A missing claim is not an error. The persisted mapping digest is
// preserved.
func (s *StateStore) RemoveClaim(claimUID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.loadFileLocked()
	if err != nil {
		return err
	}
	kept := make([]StateEntry, 0, len(file.Entries))
	for _, entry := range file.Entries {
		if entry.ClaimUID != claimUID {
			kept = append(kept, entry)
		}
	}
	file.Entries = kept
	return s.writeFileLocked(file)
}

// RemoveQuarantinedClaim drops quarantined entries for one claim after kubelet
// unprepare confirms the workload no longer uses the device.
func (s *StateStore) RemoveQuarantinedClaim(claimUID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.loadFileLocked()
	if err != nil {
		return err
	}
	kept := make([]StateEntry, 0, len(file.Quarantined))
	changed := false
	for _, entry := range file.Quarantined {
		if entry.ClaimUID == claimUID {
			changed = true
			continue
		}
		kept = append(kept, entry)
	}
	if !changed {
		return nil
	}
	file.Quarantined = kept
	return s.writeFileLocked(file)
}

// QuarantineClaim moves every entry of one claim out of the active prepared set
// into the persisted quarantine list. Other claims remain recoverable.
func (s *StateStore) QuarantineClaim(claimUID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.loadFileLocked()
	if err != nil {
		return err
	}
	kept := make([]StateEntry, 0, len(file.Entries))
	var moved []StateEntry
	for _, entry := range file.Entries {
		if entry.ClaimUID == claimUID {
			moved = append(moved, entry)
			continue
		}
		kept = append(kept, entry)
	}
	if len(moved) == 0 {
		return nil
	}
	quarantined := make([]StateEntry, 0, len(file.Quarantined)+len(moved))
	for _, entry := range file.Quarantined {
		if entry.ClaimUID != claimUID {
			quarantined = append(quarantined, entry)
		}
	}
	quarantined = append(quarantined, moved...)
	file.Entries = kept
	file.Quarantined = quarantined
	return s.writeFileLocked(file)
}

// loadFileLocked reads and strictly validates the state file; the caller holds
// the lock.
func (s *StateStore) loadFileLocked() (stateFile, error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return stateFile{}, nil
		}
		return stateFile{}, fmt.Errorf("state: read %s: %w", s.Path, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var file stateFile
	if err := decoder.Decode(&file); err != nil {
		return stateFile{}, fmt.Errorf("state: parse %s: %w", s.Path, err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return stateFile{}, fmt.Errorf("state: parse %s: trailing data", s.Path)
	}
	if err := validateEntries(file.Entries); err != nil {
		return stateFile{}, fmt.Errorf("state: parse %s: %w", s.Path, err)
	}
	if file.MappingDigest != "" {
		if err := validateMappingDigest(file.MappingDigest); err != nil {
			return stateFile{}, fmt.Errorf("state: parse %s: %w", s.Path, err)
		}
	}
	return file, nil
}
