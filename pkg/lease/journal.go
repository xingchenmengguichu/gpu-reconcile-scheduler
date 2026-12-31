package lease

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Journal persists one lease snapshot as a JSON file. It is a single-writer
// restart aid, not a multi-replica store: leader election and a shared
// database are out of scope. See docs/architecture/persistence-ha.md.
//
// Save takes the same-host advisory writer lock Store uses and checks the
// revision last loaded or saved by this Journal, so a raw Journal write cannot
// race a Store operation or overwrite a newer revision it has not observed.
// Save still replaces the whole snapshot and does not update a Store's
// in-memory state; a Store sharing the file must Reload or reopen after an
// external Save.
type Journal struct {
	Path    string
	Backend SnapshotBackend

	mu              sync.Mutex
	revision        uint64
	revisionKnown   bool
	backendRevision int64
}

// SnapshotBackend is a linearizable compare-and-swap store for the encoded
// journal snapshot. External backends (for example etcd) implement it in a
// separate module so the root module stays dependency-free. Load and
// CompareAndSwap must validate the caller's current ownership; a stale writer
// returns ErrFenced before reading or mutating state. CompareAndSwap returns
// ErrOutcomeUnknown when it cannot determine whether the transaction committed;
// callers must reconcile rather than retry blindly. Term is the current
// monotonically increasing ownership term for observability.
type SnapshotBackend interface {
	Load() (data []byte, modRevision int64, exists bool, err error)
	CompareAndSwap(expectedModRevision int64, data []byte) (int64, error)
	CheckWritable() error
	Term() uint64
}

const journalVersion = 1

// journalRename and journalSyncDir are replaced in tests to inject save
// failures before and after the atomic rename.
var (
	journalRename  = os.Rename
	journalSyncDir = syncDir
)

type journalFile struct {
	Version          int                         `json:"version"`
	Epoch            uint64                      `json:"epoch,omitempty"`
	Revision         uint64                      `json:"revision,omitempty"`
	NextSeq          int                         `json:"next_seq,omitempty"`
	Leases           []model.Lease               `json:"leases"`
	Tombstones       []requestTombstone          `json:"request_tombstones,omitempty"`
	TerminalEvidence map[string]TerminalEvidence `json:"terminal_evidence,omitempty"`
	// RequireTerminalEvidence persists the store's strict terminal-evidence
	// policy across restarts. Legacy journals omit it and decode as false.
	RequireTerminalEvidence bool `json:"require_terminal_evidence,omitempty"`
	// ActivePolicy persists the active identity policy separately from strict
	// terminal evidence so Pod identity rules cannot be enabled or disabled by
	// an evidence-only toggle. Legacy journals omit it and decode as false.
	ActivePolicy bool `json:"active_policy,omitempty"`
}

// RestoreMarkerPath returns the marker written beside a journal target while
// an offline backup restore is in progress. OpenStore and Journal load/save
// fail closed while this marker exists so a partially restored journal/audit
// pair cannot be served or overwritten until an operator verifies the targets
// and removes the marker.
func RestoreMarkerPath(journalPath string) string {
	return journalPath + ".restore-in-progress"
}

func (j *Journal) loadFile() (journalFile, bool, error) {
	if j.Backend != nil {
		data, modRevision, exists, err := j.Backend.Load()
		if err != nil {
			return journalFile{}, false, err
		}
		j.backendRevision = modRevision
		if !exists {
			return journalFile{Version: journalVersion}, false, nil
		}
		var file journalFile
		if err := json.Unmarshal(data, &file); err != nil {
			return journalFile{}, false, fmt.Errorf("lease: decode backend journal: %w", err)
		}
		if file.Version != journalVersion {
			return journalFile{}, false, fmt.Errorf("lease: backend journal has version %d, want %d", file.Version, journalVersion)
		}
		return file, true, nil
	}
	if j.Path == "" {
		return journalFile{}, false, fmt.Errorf("lease: journal path is empty")
	}
	marker := RestoreMarkerPath(j.Path)
	if _, err := os.Stat(marker); err == nil {
		return journalFile{}, false, fmt.Errorf("lease: incomplete restore marker %s exists; verify the restored journal/audit pair and remove the marker after recovery", marker)
	} else if !errors.Is(err, os.ErrNotExist) {
		return journalFile{}, false, fmt.Errorf("lease: check restore marker %s: %w", marker, err)
	}
	data, err := os.ReadFile(j.Path)
	if errors.Is(err, os.ErrNotExist) {
		return journalFile{Version: journalVersion}, false, nil
	}
	if err != nil {
		return journalFile{}, false, fmt.Errorf("lease: read journal %s: %w", j.Path, err)
	}
	var file journalFile
	if err := json.Unmarshal(data, &file); err != nil {
		return journalFile{}, false, fmt.Errorf("lease: decode journal %s: %w", j.Path, err)
	}
	if file.Version != journalVersion {
		return journalFile{}, false, fmt.Errorf("lease: journal %s has version %d, want %d", j.Path, file.Version, journalVersion)
	}
	return file, true, nil
}

// Load returns the saved leases. A missing file is an empty journal; a
// corrupt file or an unknown version is an error, because silently dropping
// active leases would free capacity twice. A successful load records the
// observed revision so a later Save rejects a concurrent newer write.
func (j *Journal) Load() ([]model.Lease, error) {
	leases, _, err := j.LoadWithEvidence()
	return leases, err
}

// LoadWithEvidence is Load with the persisted terminal evidence records. A
// legacy journal without evidence returns a nil map.
func (j *Journal) LoadWithEvidence() ([]model.Lease, map[string]TerminalEvidence, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	file, exists, err := j.loadFile()
	if err != nil {
		return nil, nil, err
	}
	if !exists {
		j.revision = 0
		j.revisionKnown = true
		return nil, nil, nil
	}
	j.revision = file.Revision
	j.revisionKnown = true
	return file.Leases, copyTerminalEvidence(file.TerminalEvidence), nil
}

// Save replaces the journal atomically: write a temp file in the same
// directory, sync it, then rename over the target. A crash leaves either the
// old complete file or the new complete file, never a partial one. The
// existing epoch and next_seq are preserved; the journal revision advances by
// one. An existing journal that is unreadable, corrupt, or has an unknown
// version is an error: Save must not silently reset metadata by overwriting it.
//
// Save holds the same-host advisory writer lock as Store and compares the
// journal revision with the revision this Journal last loaded or saved (when
// known) before advancing it. A concurrent newer revision returns
// ErrStaleRevision instead of overwriting it. A fresh Journal without a prior
// Load/Save accepts the lock-protected on-disk revision as its baseline.
func (j *Journal) Save(leases []model.Lease) error {
	return j.withWriterLock(func() error {
		file, exists, err := j.loadFile()
		if err != nil {
			return err
		}
		epoch := uint64(0)
		revision := uint64(0)
		nextSeq := 0
		var tombstones []requestTombstone
		requireTerminalEvidence := false
		activePolicy := false
		if exists {
			epoch = file.Epoch
			revision = file.Revision
			nextSeq = file.NextSeq
			tombstones = file.Tombstones
			requireTerminalEvidence = file.RequireTerminalEvidence
			activePolicy = file.ActivePolicy
		}
		if j.revisionKnown && revision != j.revision {
			if !exists && j.revision != 0 {
				return fmt.Errorf("%w: journal disappeared at revision %d", ErrStaleRevision, j.revision)
			}
			return fmt.Errorf("%w: journal revision %d is newer than writer revision %d", ErrStaleRevision, revision, j.revision)
		}
		next := revision + 1
		preservedEvidence := filterTerminalEvidence(file.TerminalEvidence, leases)
		if err := validateStoredTerminalEvidenceForLeases(preservedEvidence, leases, activePolicy); err != nil {
			return err
		}
		if err := j.saveWithMetadata(leases, tombstones, preservedEvidence, epoch, nextSeq, next, requireTerminalEvidence, activePolicy); err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				j.revision = next
				j.revisionKnown = true
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				if reconcileErr := j.reconcileUnknownOutcomeLocked(); reconcileErr != nil {
					return fmt.Errorf("%w (backend reconcile failed: %v)", err, reconcileErr)
				}
			}
			return err
		}
		j.revision = next
		j.revisionKnown = true
		return nil
	})
}

// withWriterLock serializes Journal writes on the in-process mutex and the
// advisory writer lock shared with Store operations.
func (j *Journal) withWriterLock(fn func() error) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	lock, err := acquireWriterLock(j.Path)
	if err != nil {
		return err
	}
	defer func() {
		_ = lock.release()
	}()
	return fn()
}

// saveWithMetadata encodes and persists one complete journal snapshot. The
// caller must hold the Journal writer lock and have loaded the current
// revision. The backend path commits by compare-and-swap against the revision
// observed by the last load and records the returned revision; the file path
// writes a temp file, fsyncs it, renames, then fsyncs the directory. A failure
// after the rename returns ErrCommitUncertain because the new snapshot is
// visible even though directory durability is uncertain.
func (j *Journal) saveWithMetadata(leases []model.Lease, tombstones []requestTombstone, terminalEvidence map[string]TerminalEvidence, epoch uint64, nextSeq int, revision uint64, requireTerminalEvidence, activePolicy bool) error {
	data, err := json.Marshal(journalFile{
		Version: journalVersion, Epoch: epoch, Revision: revision, NextSeq: nextSeq,
		Leases: leases, Tombstones: tombstones, TerminalEvidence: terminalEvidence,
		RequireTerminalEvidence: requireTerminalEvidence, ActivePolicy: activePolicy,
	})
	if err != nil {
		return fmt.Errorf("lease: encode journal: %w", err)
	}
	if j.Backend != nil {
		next, err := j.Backend.CompareAndSwap(j.backendRevision, data)
		if err != nil {
			return fmt.Errorf("lease: persist backend journal: %w", err)
		}
		j.backendRevision = next
		return nil
	}
	if j.Path == "" {
		return fmt.Errorf("lease: journal path is empty")
	}
	dir := filepath.Dir(j.Path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("lease: create journal dir: %w", err)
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
	if err := journalRename(file.Name(), j.Path); err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("lease: replace journal: %w", err)
	}
	if err := journalSyncDir(dir); err != nil {
		// The rename already replaced the target, so the new snapshot is visible
		// on disk even though directory durability is uncertain. Callers must
		// keep the matching in-memory state and surface this as observably
		// different from a save that failed before the rename.
		return fmt.Errorf("%w: %v", ErrCommitUncertain, err)
	}
	return nil
}

// reconcileUnknownOutcomeLocked reloads the backend snapshot after an unknown
// commit outcome so the Journal's revision baseline matches backend truth. A
// failed reload leaves the previous baseline intact and returns the error.
func (j *Journal) reconcileUnknownOutcomeLocked() error {
	if j.Backend == nil {
		return nil
	}
	file, exists, err := j.loadFile()
	if err != nil {
		return err
	}
	if exists {
		j.revision = file.Revision
	} else {
		j.revision = 0
	}
	j.revisionKnown = true
	return nil
}

// ErrConflict reports a placement that would overcommit a card or duplicate a
// live pod. ErrCapacity reports a pod that cannot fit an empty card at all.
// ErrInvalidCreate reports create input that cannot produce a lease, such as a
// malformed scheduled window or hard end. It is returned before the journal is
// written and never advances the revision.
// ErrFenced reports a writer whose journal epoch was superseded by a takeover.
// ErrStaleRevision reports a writer whose expected journal revision was
// superseded by another writer at the same epoch.
var (
	ErrConflict          = errors.New("lease: placement conflicts with a live lease")
	ErrCapacity          = errors.New("lease: pod does not fit the card")
	ErrInvalidCreate     = errors.New("lease: invalid create request")
	ErrFenced            = errors.New("lease: writer epoch is stale")
	ErrStaleRevision     = errors.New("lease: journal revision is stale")
	ErrLeaseNotFound     = errors.New("lease: lease not found")
	ErrInvalidTransition = errors.New("lease: invalid lease transition")
	ErrBeforeWindow      = errors.New("lease: scheduled start has not been reached")
	ErrAfterWindow       = errors.New("lease: scheduled window has ended")
	ErrClockRegression   = errors.New("lease: timestamp moved backwards")
	ErrForbidden         = errors.New("lease: caller is not allowed to mutate this lease")
	ErrRequestCompacted  = errors.New("lease: request_id refers to a compacted lease")
	// ErrCommitUncertain reports a journal save whose atomic rename completed
	// but whose directory fsync failed. The new snapshot is already on disk and
	// callers must keep their committed in-memory state rather than rolling it
	// back; retrying or restoring from backup should verify the journal first.
	ErrCommitUncertain = errors.New("lease: journal committed but directory sync failed")
	// ErrOutcomeUnknown reports a backend transaction whose commit outcome
	// could not be determined. Unlike ErrCommitUncertain, callers must reconcile
	// the authoritative state before assuming commitment or retrying.
	ErrOutcomeUnknown = errors.New("lease: backend transaction outcome is unknown")
)

// Store couples a Manager with a journal for restart-safe admission. It is a
// single-writer store. Store operations use an advisory sibling lock file and
// a compare-and-swap revision check: concurrent writers sharing the journal on
// one host (or a filesystem that honors advisory locks) serialize, and a store
// whose in-memory state was superseded cannot overwrite a newer journal.
//
// The lock is not leader election or distributed fencing. Separate hosts or
// filesystems that do not honor advisory locks still require one writer.
//
// epoch is an ordered-handoff fencing guard: Takeover increments and persists
// it, and a stale store returns ErrFenced on its next operation. A caller that
// mutates Manager() directly must call Save afterwards; Save rejects a journal
// revision that changed since the store last loaded or wrote it.
type Store struct {
	mu                      sync.Mutex
	manager                 *Manager
	journal                 *Journal
	epoch                   uint64
	revision                uint64
	tombstones              []requestTombstone
	operationTimeoutNanos   atomic.Int64
	requireTerminalEvidence atomic.Bool
	// requireTerminalEvidencePinned marks a store opened under the active
	// contract: the strict policy can be enabled but never disabled.
	requireTerminalEvidencePinned atomic.Bool
	activePolicy                  atomic.Bool
	// activePolicyPinned marks a store that enabled the active identity policy:
	// the policy can never be downgraded by a runtime call or journal snapshot.
	activePolicyPinned atomic.Bool
	// journalPolicy records the strict-evidence policy last observed in or
	// written to the journal. Ordinary reloads apply a policy change made by
	// another writer without clobbering a local unsaved toggle.
	journalPolicy bool
	// journalActivePolicy records the active identity policy last observed in
	// or written to the journal.
	journalActivePolicy bool
	// needsReconcile marks a backend outcome that could not be reconciled
	// immediately; the next operation reloads backend truth before proceeding.
	needsReconcile bool
}

// SetRequireTerminalEvidence toggles strict release evidence enforcement for
// this store and its manager and persists the policy immediately. The default
// is false, preserving legacy behavior. When enabled, Complete and Abort reject
// active leases without complete evidence, and Reclaim skips active leases.
// Pending leases keep their legacy behavior. Persistent stores must call this
// before serving so a strict policy cannot be lost on reopen without a later
// mutation. Enabling is permanent: once true, a false call is ignored so a
// runtime caller or journal reload cannot downgrade the active evidence
// contract.
// LockRequireTerminalEvidence pins the strict terminal-evidence policy on this
// store. Active entry points call it so a later SetRequireTerminalEvidence(false)
// or a downgraded journal snapshot cannot weaken the policy.
func (s *Store) LockRequireTerminalEvidence() {
	s.requireTerminalEvidencePinned.Store(true)
}

// LockActivePolicy pins the active identity policy on this store. Active entry
// points call it before enabling the policy so a runtime call or a downgraded
// journal snapshot cannot remove the Pod identity rules.
func (s *Store) LockActivePolicy() {
	s.activePolicyPinned.Store(true)
}

// ActivePolicy reports whether the active identity policy is enabled.
func (s *Store) ActivePolicy() bool {
	return s.activePolicy.Load()
}

// SetEvidenceMaxAgeMillis configures the maximum age of the device-release
// observation accepted by a new terminal transition. Active stores require a
// positive bound; legacy stores may use zero to disable the age check.
func (s *Store) SetEvidenceMaxAgeMillis(maxAgeMillis int64) error {
	return s.manager.SetEvidenceMaxAgeMillis(maxAgeMillis)
}

// EvidenceMaxAgeMillis returns the configured maximum evidence age.
func (s *Store) EvidenceMaxAgeMillis() int64 {
	return s.manager.EvidenceMaxAgeMillis()
}

// SetActivePolicy toggles the active identity policy and persists it separately
// from strict terminal evidence. Enabling requires complete terminal evidence
// and is permanent: once pinned or enabled, a false call is ignored so a
// runtime caller or journal reload cannot remove the active identity rules.
func (s *Store) SetActivePolicy(active bool) error {
	if !active && (s.activePolicyPinned.Load() || s.ActivePolicy()) {
		return nil
	}
	return s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		if active {
			s.activePolicyPinned.Store(true)
		}
		if s.ActivePolicy() == active && s.journalActivePolicy == active && (!active || s.RequireTerminalEvidence()) {
			return nil
		}
		s.setActivePolicy(active)
		if active {
			s.setRequireTerminalEvidence(true)
			if err := validateStoredTerminalEvidenceForLeases(s.manager.terminalEvidenceSnapshot(), s.manager.Snapshot(), true); err != nil {
				return err
			}
		}
		err := s.saveJournalLocked(s.manager.Snapshot(), s.tombstones, s.manager.terminalEvidenceSnapshot(), s.epoch, s.manager.nextSequence(), s.revision+1)
		if err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				s.revision++
				return err
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				return s.wrapUnknownOutcomeLocked(err)
			}
			return err
		}
		s.revision++
		return nil
	})
}

func (s *Store) SetRequireTerminalEvidence(require bool) error {
	if !require && (s.requireTerminalEvidencePinned.Load() || s.ActivePolicy()) {
		return nil
	}
	return s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		if s.RequireTerminalEvidence() == require && s.journalPolicy == require {
			return nil
		}
		previousPolicy := s.RequireTerminalEvidence()
		previousJournalPolicy := s.journalPolicy
		s.setRequireTerminalEvidence(require)
		err := s.saveJournalLocked(s.manager.Snapshot(), s.tombstones, s.manager.terminalEvidenceSnapshot(), s.epoch, s.manager.nextSequence(), s.revision+1)
		if err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				s.revision++
				return err
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				return s.wrapUnknownOutcomeLocked(err)
			}
			s.setRequireTerminalEvidence(previousPolicy)
			s.journalPolicy = previousJournalPolicy
			return err
		}
		s.revision++
		return nil
	})
}

func (s *Store) setRequireTerminalEvidence(require bool) {
	if !require && (s.requireTerminalEvidencePinned.Load() || s.ActivePolicy()) {
		require = true
	}
	for {
		current := s.requireTerminalEvidence.Load()
		if current == require {
			s.manager.SetRequireTerminalEvidence(current)
			return
		}
		if s.requireTerminalEvidence.CompareAndSwap(current, require) {
			s.manager.SetRequireTerminalEvidence(require)
			return
		}
	}
}

func (s *Store) setActivePolicy(active bool) {
	if !active && (s.activePolicyPinned.Load() || s.ActivePolicy()) {
		active = true
	}
	for {
		current := s.activePolicy.Load()
		if current == active {
			s.manager.SetActivePolicy(current)
			return
		}
		if s.activePolicy.CompareAndSwap(current, active) {
			s.manager.SetActivePolicy(active)
			return
		}
	}
}

func (s *Store) applyJournalPolicyLocked(require, active bool) {
	s.setActivePolicy(active)
	if s.ActivePolicy() {
		s.setRequireTerminalEvidence(true)
	} else {
		s.setRequireTerminalEvidence(require)
	}
	s.journalPolicy = s.RequireTerminalEvidence()
	s.journalActivePolicy = s.ActivePolicy()
}

// saveJournalLocked writes the journal with the store's current strict-evidence
// and active identity policies and records them as the journal baseline after a
// definite or uncertain commit. Unknown backend outcomes are reconciled by the
// caller.
func (s *Store) saveJournalLocked(leases []model.Lease, tombstones []requestTombstone, terminalEvidence map[string]TerminalEvidence, epoch uint64, nextSeq int, revision uint64) error {
	policy := s.RequireTerminalEvidence()
	active := s.ActivePolicy()
	err := s.journal.saveWithMetadata(leases, tombstones, terminalEvidence, epoch, nextSeq, revision, policy, active)
	if err == nil || errors.Is(err, ErrCommitUncertain) {
		s.journalPolicy = policy
		s.journalActivePolicy = active
	}
	return err
}

// reconcileUnknownOutcomeLocked reloads backend truth after CompareAndSwap
// reported ErrOutcomeUnknown. The tentative in-memory mutation is never rolled
// back blindly; if the backend cannot be read, the store keeps the tentative
// state and marks needsReconcile so the next operation retries before acting.
func (s *Store) reconcileUnknownOutcomeLocked() error {
	if s.journal.Backend == nil {
		return nil
	}
	if err := s.reloadLocked(); err != nil {
		s.needsReconcile = true
		return err
	}
	s.needsReconcile = false
	return nil
}

func (s *Store) wrapUnknownOutcomeLocked(err error) error {
	if reconcileErr := s.reconcileUnknownOutcomeLocked(); reconcileErr != nil {
		return fmt.Errorf("%w (backend reconcile failed: %v)", err, reconcileErr)
	}
	return err
}

// RequireTerminalEvidence reports whether strict evidence enforcement is on.
func (s *Store) RequireTerminalEvidence() bool {
	return s.requireTerminalEvidence.Load() || s.ActivePolicy()
}

// TerminalEvidenceFor returns the persisted release evidence for a terminal
// lease. It does not reload the journal; call Snapshot or another store
// operation first when another writer may have advanced the journal.
func (s *Store) TerminalEvidenceFor(leaseID string) (TerminalEvidence, bool) {
	return s.manager.TerminalEvidenceFor(leaseID)
}

// SetOperationTimeout bounds how long Store operations wait for the in-process
// store mutex and the advisory writer lock before returning ErrWriterBusy. A
// zero timeout (the default) preserves the blocking behavior. It applies to
// ordinary Snapshot, mutation, reclaim, and compaction operations; the
// readiness probe keeps its own explicit CheckWritableWithin timeout.
func (s *Store) SetOperationTimeout(timeout time.Duration) error {
	if timeout < 0 {
		return fmt.Errorf("lease: operation timeout must be >= 0")
	}
	s.operationTimeoutNanos.Store(int64(timeout))
	return nil
}

// OperationTimeout returns the configured ordinary-operation lock timeout.
func (s *Store) OperationTimeout() time.Duration {
	return time.Duration(s.operationTimeoutNanos.Load())
}

// OpenStore loads the journal, if any, into a new manager. A missing file is
// an empty store; a corrupt or invalid journal is an error.
func OpenStore(path string) (*Store, error) {
	journal := &Journal{Path: path}
	manager := New()
	store := &Store{manager: manager, journal: journal}
	if path != "" {
		file, exists, err := journal.loadFile()
		if err != nil {
			return nil, err
		}
		if exists {
			store.epoch = file.Epoch
			store.revision = file.Revision
			store.applyJournalPolicyLocked(file.RequireTerminalEvidence, file.ActivePolicy)
			if err := restoreWithSequenceAndEvidence(manager, file.Leases, file.NextSeq, file.TerminalEvidence); err != nil {
				return nil, err
			}
			if err := validateTombstones(file.Tombstones, file.Leases); err != nil {
				return nil, err
			}
			store.tombstones = append([]requestTombstone(nil), file.Tombstones...)
		}
	}
	return store, nil
}

// OpenStoreWithBackend opens a store whose snapshot is loaded and committed
// through a linearizable backend. The backend must already hold current
// ownership; a lost or stale session returns ErrFenced on load and every save.
func OpenStoreWithBackend(backend SnapshotBackend) (*Store, error) {
	if backend == nil {
		return nil, fmt.Errorf("lease: snapshot backend is required")
	}
	store := &Store{manager: New(), journal: &Journal{Backend: backend}}
	if err := store.Reload(); err != nil {
		return nil, err
	}
	return store, nil
}

// OpenActiveStore opens an empty or existing journal under the active lease
// contract. Unlike OpenStore, the returned store always requires complete
// terminal evidence for active leases, skips active leases during idle
// reclaim, and cannot be downgraded to the legacy policy by a runtime call or
// a journal snapshot that omits or clears the policy. The strict policy is
// persisted before OpenActiveStore returns, so a later legacy open cannot
// timer-reclaim an existing active lease after a crash before the first save.
func OpenActiveStore(path string) (*Store, error) {
	store, err := OpenStore(path)
	if err != nil {
		return nil, err
	}
	store.LockActivePolicy()
	store.LockRequireTerminalEvidence()
	if err := store.SetActivePolicy(true); err != nil {
		return nil, err
	}
	if err := store.SetRequireTerminalEvidence(true); err != nil {
		return nil, err
	}
	return store, nil
}

// OpenActiveStoreWithBackend is OpenActiveStore for a transactional backend.
func OpenActiveStoreWithBackend(backend SnapshotBackend) (*Store, error) {
	store, err := OpenStoreWithBackend(backend)
	if err != nil {
		return nil, err
	}
	store.LockActivePolicy()
	store.LockRequireTerminalEvidence()
	if err := store.SetActivePolicy(true); err != nil {
		return nil, err
	}
	if err := store.SetRequireTerminalEvidence(true); err != nil {
		return nil, err
	}
	return store, nil
}

func restoreWithSequence(manager *Manager, leases []model.Lease, nextSeq int) error {
	return restoreWithSequenceAndEvidence(manager, leases, nextSeq, manager.terminalEvidenceSnapshot())
}

func restoreWithSequenceAndEvidence(manager *Manager, leases []model.Lease, nextSeq int, evidence map[string]TerminalEvidence) error {
	if err := manager.restore(leases, evidence); err != nil {
		return err
	}
	if nextSeq > 0 {
		manager.mu.Lock()
		if nextSeq > manager.seq {
			manager.seq = nextSeq
		}
		manager.mu.Unlock()
	}
	return nil
}

func (m *Manager) nextSequence() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seq
}

// Manager returns the underlying manager. Direct mutations are not persisted
// until Save. Admit reloads the journal first, so an unsaved direct mutation
// can be discarded; use Save before handing off to another writer.
func (s *Store) Manager() *Manager { return s.manager }

// Epoch returns the writer epoch loaded from the journal.
func (s *Store) Epoch() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch
}

// Revision returns the journal revision last loaded or written by this store.
func (s *Store) Revision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revision
}

// Snapshot is a consistent read of the journal position and lease records.
type Snapshot struct {
	Epoch    uint64
	Revision uint64
	Leases   []model.Lease
}

// Snapshot reloads the journal under the writer lock and returns its epoch,
// revision, and leases as one consistent view. A stale writer returns ErrFenced
// or ErrStaleRevision rather than reporting local stale state.
func (s *Store) Snapshot() (Snapshot, error) {
	var snap Snapshot
	err := s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		snap = Snapshot{Epoch: s.epoch, Revision: s.revision, Leases: s.manager.Snapshot()}
		return nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// LiveLeases returns pending and active leases sorted by ID with the same
// journal reload, epoch fencing, and revision checks as Snapshot. It avoids
// copying and sorting terminal lease history in memory, but it still reloads
// and restores the whole journal under the writer lock.
func (s *Store) LiveLeases() ([]model.Lease, error) {
	var leases []model.Lease
	err := s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		leases = s.manager.LiveLeases()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return leases, nil
}

// CheckWritable verifies that the journal is readable and the journal
// directory accepts an atomic temporary write, without changing lease state.
func (s *Store) CheckWritable() error {
	return s.withWriterLock(func() error {
		return s.checkWritableLocked()
	})
}

// CheckWritableWithin is CheckWritable with a bounded wait for the in-process
// and advisory writer locks. It is intended for readiness probes: a held lock
// returns ErrWriterBusy instead of blocking the probe indefinitely.
func (s *Store) CheckWritableWithin(timeout time.Duration) error {
	if timeout < 0 {
		return fmt.Errorf("lease: writer lock timeout must be >= 0")
	}
	return s.withWriterLockTimeout(timeout, func() error {
		return s.checkWritableLocked()
	})
}

func (s *Store) checkWritableLocked() error {
	if s.journal.Backend != nil {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		return s.journal.Backend.CheckWritable()
	}
	if s.journal.Path == "" {
		return fmt.Errorf("lease: journal path is empty")
	}
	if err := s.reloadLocked(); err != nil {
		return err
	}
	dir := filepath.Dir(s.journal.Path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("lease: create journal dir: %w", err)
	}
	file, err := os.CreateTemp(dir, ".lease-probe-*")
	if err != nil {
		return fmt.Errorf("lease: probe journal directory: %w", err)
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("lease: close journal probe: %w", err)
	}
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("lease: remove journal probe: %w", err)
	}
	return nil
}

// withWriterLock serializes Store operations and holds the advisory writer
// lock for their duration. The in-process mutex is acquired before the file
// lock so goroutines sharing one Store queue locally first.
func (s *Store) withWriterLock(fn func() error) error {
	if timeout := s.OperationTimeout(); timeout > 0 {
		return s.withWriterLockTimeout(timeout, fn)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.journal.Path == "" {
		return fn()
	}
	lock, lockErr := acquireWriterLock(s.journal.Path)
	if lockErr != nil {
		return lockErr
	}
	defer func() {
		// A release error after a committed write must not be reported as a
		// failed admission; the operation already returned its durable result.
		_ = lock.release()
	}()
	return fn()
}

// withWriterLockTimeout acquires the in-process store mutex and advisory file
// lock while the timeout bounds lock acquisition only, not fn execution. It
// uses the same lock order as withWriterLock and returns ErrWriterBusy when
// either lock cannot be acquired by the deadline.
func (s *Store) withWriterLockTimeout(timeout time.Duration, fn func() error) error {
	deadline := time.Now().Add(timeout)
	for !s.mu.TryLock() {
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: in-process store lock held for %s", ErrWriterBusy, timeout)
		}
		time.Sleep(time.Millisecond)
	}
	defer s.mu.Unlock()
	if s.journal.Path == "" {
		return fn()
	}
	remaining := time.Until(deadline)
	if remaining < 0 {
		remaining = 0
	}
	lock, err := acquireWriterLockWithin(s.journal.Path, remaining)
	if err != nil {
		return err
	}
	defer func() {
		_ = lock.release()
	}()
	return fn()
}

// Reload replaces the in-memory state with the journal under the writer lock.
// It is the handoff path when another writer takes over the same journal.
func (s *Store) Reload() error {
	return s.withWriterLock(func() error {
		return s.reloadLockedWithPolicy(true)
	})
}

// checkEpochLocked reads the journal under the writer lock and verifies the
// store's fencing position. A backend owns the monotonic term and exposes it
// through Term, so the store adopts that term. The file backend fails closed
// with ErrFenced when the journal epoch differs from the store epoch, or when
// a journal known to the store disappears; it returns the loaded file and
// whether it exists.
func (s *Store) checkEpochLocked() (journalFile, bool, error) {
	if s.journal.Path == "" && s.journal.Backend == nil {
		return journalFile{}, false, nil
	}
	file, exists, err := s.journal.loadFile()
	if err != nil {
		return journalFile{}, false, err
	}
	if s.journal.Backend != nil {
		// The backend owns the monotonic fencing term and rejects stale
		// sessions in Load; keep the store epoch aligned with that term.
		s.epoch = s.journal.Backend.Term()
		return file, exists, nil
	}
	if !exists {
		if s.epoch > 0 {
			return journalFile{}, false, fmt.Errorf("%w: journal disappeared at epoch %d", ErrFenced, s.epoch)
		}
		if s.revision > 0 {
			return journalFile{}, false, fmt.Errorf("%w: journal disappeared at revision %d", ErrStaleRevision, s.revision)
		}
		return file, false, nil
	}
	if file.Epoch > s.epoch {
		return journalFile{}, false, fmt.Errorf("%w: journal epoch %d is newer than writer epoch %d", ErrFenced, file.Epoch, s.epoch)
	}
	if file.Epoch < s.epoch {
		return journalFile{}, false, fmt.Errorf("%w: journal epoch %d is older than writer epoch %d", ErrFenced, file.Epoch, s.epoch)
	}
	return file, true, nil
}

func (s *Store) reloadLocked() error {
	return s.reloadLockedWithPolicy(false)
}

// reloadLockedWithPolicy reloads the journal into memory. When restorePolicy
// is true (open/reopen/explicit Reload), the persisted strict-evidence policy
// applies, with legacy journals decoding as false, but an already-enabled
// policy is never downgraded. Ordinary operation reloads apply a journal
// policy change made by another writer but do not clobber a local unsaved
// toggle when the journal is unchanged.
func (s *Store) reloadLockedWithPolicy(restorePolicy bool) error {
	if s.journal.Path == "" && s.journal.Backend == nil {
		s.needsReconcile = false
		return nil
	}
	file, exists, err := s.checkEpochLocked()
	if err != nil {
		return err
	}
	if !exists {
		if err := restoreWithSequenceAndEvidence(s.manager, nil, 0, nil); err != nil {
			return err
		}
		s.revision = 0
		s.tombstones = nil
		if restorePolicy {
			s.applyJournalPolicyLocked(false, false)
		}
		s.needsReconcile = false
		return nil
	}
	if file.Revision < s.revision {
		return fmt.Errorf("%w: journal revision %d is older than writer revision %d", ErrStaleRevision, file.Revision, s.revision)
	}
	if err := validateTombstones(file.Tombstones, file.Leases); err != nil {
		return err
	}
	if restorePolicy || file.RequireTerminalEvidence != s.journalPolicy || file.ActivePolicy != s.journalActivePolicy {
		s.applyJournalPolicyLocked(file.RequireTerminalEvidence, file.ActivePolicy)
	}
	if err := restoreWithSequenceAndEvidence(s.manager, file.Leases, file.NextSeq, file.TerminalEvidence); err != nil {
		return err
	}
	s.tombstones = append([]requestTombstone(nil), file.Tombstones...)
	s.revision = file.Revision
	s.needsReconcile = false
	return nil
}

func (s *Store) checkRevisionLocked() error {
	if s.needsReconcile {
		if err := s.reloadLocked(); err != nil {
			return err
		}
	}
	file, exists, err := s.checkEpochLocked()
	if err != nil {
		return err
	}
	if !exists {
		if s.revision != 0 {
			return fmt.Errorf("%w: journal disappeared at revision %d", ErrStaleRevision, s.revision)
		}
		return nil
	}
	if file.Revision != s.revision {
		return fmt.Errorf("%w: journal revision %d is newer than writer revision %d", ErrStaleRevision, file.Revision, s.revision)
	}
	return nil
}

// Save writes the current snapshot to the journal after checking that no newer
// takeover or revision has appeared on disk. A second writer that loaded the
// same journal before the first saved cannot overwrite the newer state. If the
// rename succeeds but the directory fsync fails, Save returns
// ErrCommitUncertain and advances the in-memory revision because the new
// snapshot is already on disk.
func (s *Store) Save() error {
	return s.withWriterLock(func() error {
		if err := s.checkRevisionLocked(); err != nil {
			return err
		}
		if err := s.saveJournalLocked(s.manager.Snapshot(), s.tombstones, s.manager.terminalEvidenceSnapshot(), s.epoch, s.manager.nextSequence(), s.revision+1); err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				s.revision++
				return err
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				return s.wrapUnknownOutcomeLocked(err)
			}
			return err
		}
		s.revision++
		return nil
	})
}

// CompactOptions configures tombstone retention during compaction. NowMillis
// timestamps newly removed leases; zero uses beforeMillis. TombstoneRetentionMillis
// removes tombstones removed strictly before nowMillis-retention; zero keeps
// all tombstones. Both zero values keep the legacy Compact behavior.
type CompactOptions struct {
	NowMillis                int64
	TombstoneRetentionMillis int64
}

// Compact removes terminal leases whose EndMillis is strictly before
// beforeMillis and rewrites the journal under the current epoch. Live leases
// and newer terminal leases remain. The lease sequence is preserved in the
// journal's next_seq field, so a later admission cannot reuse a removed ID.
// Create request IDs of removed leases become bounded tombstones, so a late
// retry returns ErrRequestCompacted instead of creating a second lease.
func (s *Store) Compact(beforeMillis int64) (int, error) {
	return s.CompactWithOptions(beforeMillis, CompactOptions{})
}

// CompactWithOptions is Compact with tombstone timestamp and retention
// settings for the serve maintenance loop.
func (s *Store) CompactWithOptions(beforeMillis int64, opts CompactOptions) (int, error) {
	if beforeMillis < 0 {
		return 0, fmt.Errorf("lease: compact cutoff must be >= 0")
	}
	if opts.NowMillis < 0 || opts.TombstoneRetentionMillis < 0 {
		return 0, fmt.Errorf("lease: compact options must be >= 0")
	}
	var result int
	err := s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		before := s.manager.Snapshot()
		beforeEvidence := s.manager.terminalEvidenceSnapshot()
		beforeTombstones := append([]requestTombstone(nil), s.tombstones...)
		kept := make([]model.Lease, 0, len(before))
		tombstones := append([]requestTombstone(nil), s.tombstones...)
		removedAt := opts.NowMillis
		if removedAt == 0 {
			removedAt = beforeMillis
		}
		removed := 0
		for _, l := range before {
			if isTerminal(l.State) && l.EndMillis < beforeMillis {
				removed++
				if l.RequestID != "" {
					tombstones = append(tombstones, tombstoneForLease(l, removedAt))
				}
				continue
			}
			kept = append(kept, l)
		}
		if opts.NowMillis > 0 && opts.TombstoneRetentionMillis > 0 {
			cutoff := opts.NowMillis - opts.TombstoneRetentionMillis
			if cutoff > 0 {
				tombstones = pruneTombstones(tombstones, cutoff)
			}
		}
		if removed == 0 && sameTombstones(beforeTombstones, tombstones) {
			return nil
		}
		if err := validateTombstones(tombstones, kept); err != nil {
			return err
		}
		seq := s.manager.nextSequence()
		keptEvidence := filterTerminalEvidence(beforeEvidence, kept)
		if err := restoreWithSequenceAndEvidence(s.manager, kept, seq, keptEvidence); err != nil {
			return err
		}
		if err := s.checkRevisionLocked(); err != nil {
			_ = restoreWithSequenceAndEvidence(s.manager, before, seq, beforeEvidence)
			return err
		}
		if err := s.saveJournalLocked(kept, tombstones, keptEvidence, s.epoch, seq, s.revision+1); err != nil {
			persistErr := fmt.Errorf("lease: persist compaction: %w", err)
			if errors.Is(err, ErrCommitUncertain) {
				s.tombstones = tombstones
				s.revision++
				result = removed
				return persistErr
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				result = removed
				return s.wrapUnknownOutcomeLocked(persistErr)
			}
			_ = restoreWithSequenceAndEvidence(s.manager, before, seq, beforeEvidence)
			return persistErr
		}
		s.tombstones = tombstones
		s.revision++
		result = removed
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCommitUncertain) || errors.Is(err, ErrOutcomeUnknown) {
			return result, err
		}
		return 0, err
	}
	return result, nil
}

// Takeover reloads the journal, increments the writer epoch, and persists the
// reloaded leases under the new epoch. An older Store sees the higher epoch and
// returns ErrFenced on its next Admit or Save. This is an ordered handoff
// guard, not leader election: use it when one writer stops and another takes
// over; separate hosts still need an external leader election.
func (s *Store) Takeover() (uint64, error) {
	var epoch uint64
	err := s.withWriterLock(func() error {
		if s.journal.Path == "" {
			return fmt.Errorf("lease: journal path is empty")
		}
		file, exists, err := s.checkEpochLocked()
		if err != nil {
			return err
		}
		beforeLeases := s.manager.Snapshot()
		beforeEvidence := s.manager.terminalEvidenceSnapshot()
		beforeSeq := s.manager.nextSequence()
		beforeRevision := s.revision
		beforeEpoch := s.epoch
		rollback := func() {
			_ = restoreWithSequenceAndEvidence(s.manager, beforeLeases, beforeSeq, beforeEvidence)
			s.revision = beforeRevision
			s.epoch = beforeEpoch
		}
		var revision uint64
		var tombstones []requestTombstone
		if exists {
			if file.Revision < s.revision {
				return fmt.Errorf("%w: journal revision %d is older than writer revision %d", ErrStaleRevision, file.Revision, s.revision)
			}
			if err := validateTombstones(file.Tombstones, file.Leases); err != nil {
				return err
			}
			s.applyJournalPolicyLocked(file.RequireTerminalEvidence, file.ActivePolicy)
			if err := restoreWithSequenceAndEvidence(s.manager, file.Leases, file.NextSeq, file.TerminalEvidence); err != nil {
				return err
			}
			revision = file.Revision
			tombstones = append([]requestTombstone(nil), file.Tombstones...)
		} else {
			if err := restoreWithSequenceAndEvidence(s.manager, nil, 0, nil); err != nil {
				return err
			}
			s.applyJournalPolicyLocked(false, false)
		}
		s.revision = revision
		if err := s.checkRevisionLocked(); err != nil {
			rollback()
			return err
		}
		next := s.epoch + 1
		if err := s.saveJournalLocked(s.manager.Snapshot(), tombstones, s.manager.terminalEvidenceSnapshot(), next, s.manager.nextSequence(), revision+1); err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				s.epoch = next
				s.revision = revision + 1
				s.tombstones = tombstones
				epoch = next
				return err
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				s.epoch = next
				epoch = next
				return s.wrapUnknownOutcomeLocked(err)
			}
			rollback()
			return err
		}
		s.epoch = next
		s.revision = revision + 1
		s.tombstones = tombstones
		epoch = next
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCommitUncertain) || errors.Is(err, ErrOutcomeUnknown) {
			return epoch, err
		}
		return 0, err
	}
	return epoch, nil
}

// CreateOptions carries optional metadata for a lease creation. RequestID is
// an idempotency key: replaying the same key with the same pod, placement, and
// resource request returns the existing lease (replayed=true) without writing
// the journal. Reusing the key with a different request fails with ErrConflict.
// Caller records the authenticated identity and is enforced by the *As
// transition methods. Admin is the shared-token compatibility path and may
// release or replay unowned legacy leases; named callers must match the owner.
// Check runs under the writer lock before capacity checks.
type CreateOptions struct {
	RequestID string
	Caller    string
	Admin     bool
	// DeviceID and PartitionID optionally bind the created lease to an exact
	// DRA device or partition identity. They are metadata checked on replay and
	// remain empty for legacy card-level leases.
	DeviceID    string
	PartitionID string
	// ClaimID optionally binds a preallocated DRA lease to a ResourceClaim
	// identity ("namespace/name").
	ClaimID string
	// AllocationID is the controller intent that owns this lease across
	// restarts. ClaimUID is normally bound after claim creation with Bind.
	AllocationID string
	ClaimUID     string
	// HardEndMillis is the optional enforceable end of occupancy.
	HardEndMillis int64
	// Source optionally identifies the lifecycle owner (for example "dra").
	// Empty keeps the legacy controller-owned semantics.
	Source string
	// ScheduledStartMillis and ScheduledEndMillis carry a reservation window.
	ScheduledStartMillis int64
	ScheduledEndMillis   int64
	// Check runs under the writer lock before capacity checks. It receives no
	// clock; CheckAt is preferred when a caller needs commit-time validation.
	Check func([]model.Lease) error
	// CheckAt runs under the writer lock with the commit timestamp chosen for
	// the lease. It is mutually exclusive with Check.
	CheckAt func([]model.Lease, int64) error
	// Now optionally supplies the commit clock while the writer lock is held.
	// When nil, nowMillis passed to the create call is used.
	Now func() int64
}

// Admit reloads the journal, checks that the placement fits the card's live
// occupancy, acquires an active lease, and persists it before returning. A
// failed persist leaves the lease failed, so a retry cannot double-count it.
//
// Reloading under the writer lock, then writing with the next journal revision
// only while disk state is unchanged, makes concurrent admissions sharing the
// journal on one host serialize: a restarted, new, or concurrent writer sees
// the previous admission and cannot re-admit saved capacity. Multi-host
// leader election and distributed fencing are still separate concerns.
//
// Admit manages leases only. It does not apply the measured gate or mutate the
// directory; the caller must still validate telemetry and bind the placement
// through the directory.
func (s *Store) Admit(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64) (model.Lease, error) {
	created, _, err := s.AdmitWithOptions(pod, placement, card, nowMillis, CreateOptions{})
	return created, err
}

// AdmitWithCheck is Admit with an additional validation callback that runs
// under the writer lock after the journal reload and before capacity checks and
// persistence. It lets a service make snapshot/free-capacity decisions atomic
// with the lease mutation across concurrent requests.
func (s *Store) AdmitWithCheck(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64, check func([]model.Lease) error) (model.Lease, error) {
	created, _, err := s.AdmitWithOptions(pod, placement, card, nowMillis, CreateOptions{Check: check})
	return created, err
}

// AdmitWithOptions creates an active lease with idempotency and caller
// metadata. The boolean result is true when an existing lease was replayed
// for RequestID instead of creating a new one.
func (s *Store) AdmitWithOptions(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64, opts CreateOptions) (model.Lease, bool, error) {
	return s.createLease(pod, placement, card, nowMillis, model.LeaseActive, opts)
}

// Reserve persists a pending lease for the same capacity checks as Admit.
// The lease is activated with Activate or released with Unreserve/Abort.
func (s *Store) Reserve(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64) (model.Lease, error) {
	created, _, err := s.ReserveWithOptions(pod, placement, card, nowMillis, CreateOptions{})
	return created, err
}

// ReserveWithCheck is Reserve with an atomic validation callback, matching
// AdmitWithCheck.
func (s *Store) ReserveWithCheck(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64, check func([]model.Lease) error) (model.Lease, error) {
	created, _, err := s.ReserveWithOptions(pod, placement, card, nowMillis, CreateOptions{Check: check})
	return created, err
}

// ReserveWithOptions creates a pending lease with idempotency and caller
// metadata, matching AdmitWithOptions.
func (s *Store) ReserveWithOptions(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64, opts CreateOptions) (model.Lease, bool, error) {
	return s.createLease(pod, placement, card, nowMillis, model.LeasePending, opts)
}

// LookupCreate checks whether opts.RequestID already owns a lease or tombstone
// without requiring the card snapshot and without mutating the journal. It
// lets callers replay a create response before resolving external card state.
// An exact match returns the existing lease with replayed=true; caller or
// payload mismatches return ErrForbidden/ErrConflict and a compacted request
// returns ErrRequestCompacted.
func (s *Store) LookupCreate(pod model.Pod, placement model.Placement, reserve bool, opts CreateOptions) (model.Lease, bool, error) {
	if opts.RequestID == "" {
		return model.Lease{}, false, nil
	}
	state := model.LeaseActive
	if reserve {
		state = model.LeasePending
	}
	var existing model.Lease
	var replayed bool
	err := s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		var err error
		existing, replayed, err = s.matchCreateReplay(s.manager.List(), pod, placement, state, opts)
		return err
	})
	if err != nil {
		return model.Lease{}, false, err
	}
	return existing, replayed, nil
}

// matchCreateReplay resolves an existing create request against the loaded
// lease set. It preserves the caller-before-payload error precedence used by
// createLease and handles compacted request tombstones.
func (s *Store) matchCreateReplay(leases []model.Lease, pod model.Pod, placement model.Placement, state model.LeaseState, opts CreateOptions) (model.Lease, bool, error) {
	createKind := "admit"
	if state == model.LeasePending {
		createKind = "reserve"
	}
	for _, existing := range leases {
		if existing.RequestID != opts.RequestID {
			continue
		}
		if opts.Caller != "" && !opts.Admin && existing.Caller != opts.Caller {
			return model.Lease{}, false, fmt.Errorf("%w: request_id %q belongs to another caller", ErrForbidden, opts.RequestID)
		}
		// PodUID and ClaimUID may be absent at creation and bound later. A
		// replay with no value for those fields matches the created payload;
		// an explicitly supplied value must still match exactly.
		podIdentityMatches := pod.PodUID == "" || existing.PodUID == pod.PodUID
		claimIdentityMatches := opts.ClaimUID == "" || existing.ClaimUID == opts.ClaimUID
		if existing.PodID != pod.ID || !podIdentityMatches ||
			existing.Placement != placement || existing.DurationMillis != pod.DurationMillis ||
			existing.DeviceID != opts.DeviceID || existing.PartitionID != opts.PartitionID ||
			existing.ClaimID != opts.ClaimID || existing.AllocationID != opts.AllocationID ||
			!claimIdentityMatches || existing.HardEndMillis != opts.HardEndMillis ||
			existing.Source != opts.Source || existing.ScheduledStartMillis != opts.ScheduledStartMillis ||
			existing.ScheduledEndMillis != opts.ScheduledEndMillis ||
			existing.Slices != pod.Slices || existing.MemoryMiB != pod.MemoryMiB ||
			existing.Tenant != pod.Tenant || existing.Sensitive != pod.Sensitive {
			return model.Lease{}, false, fmt.Errorf("%w: request_id %q was already used for a different request", ErrConflict, opts.RequestID)
		}
		if existing.CreateKind != "" {
			if existing.CreateKind != createKind ||
				existing.Priority != pod.Priority ||
				existing.DeadlineMillis != pod.DeadlineMillis {
				return model.Lease{}, false, fmt.Errorf("%w: request_id %q was already used for a different request", ErrConflict, opts.RequestID)
			}
		}
		return existing, true, nil
	}
	if tomb, ok := s.tombstoneLocked(opts.RequestID); ok {
		if opts.Caller != "" && !opts.Admin && tomb.Caller != opts.Caller {
			return model.Lease{}, false, fmt.Errorf("%w: request_id %q belongs to another caller", ErrForbidden, opts.RequestID)
		}
		return model.Lease{}, false, &RequestCompactedError{RequestID: opts.RequestID, LeaseID: tomb.LeaseID, State: tomb.State}
	}
	return model.Lease{}, false, nil
}

// createLease performs the shared create path under the writer lock: reload
// the journal, resolve an idempotent RequestID replay before capacity checks,
// sample opts.Now once as the commit clock, validate the scheduled window and
// hard end, run CheckAt/Check and admission checks against the reloaded leases,
// then persist the new lease. A malformed window, hard end, or manager-rejected
// create returns ErrInvalidCreate before persistence and never advances the
// revision. If the revision changes before persistence the lease is
// terminalized as failed and the conflict returned; a pre-persist save failure
// terminalizes the lease as failed, while ErrCommitUncertain/ErrOutcomeUnknown
// return the lease because the commit may already be durable.
func (s *Store) createLease(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64, state model.LeaseState, opts CreateOptions) (model.Lease, bool, error) {
	if nowMillis < 0 {
		return model.Lease{}, false, fmt.Errorf("lease: nowMillis must be >= 0")
	}
	if opts.Check != nil && opts.CheckAt != nil {
		return model.Lease{}, false, fmt.Errorf("lease: CreateOptions.Check and CheckAt are mutually exclusive")
	}
	if state == model.LeaseActive && s.ActivePolicy() && pod.PodUID == "" {
		return model.Lease{}, false, fmt.Errorf("%w: active create requires pod_uid", ErrPodUIDRequired)
	}
	var created model.Lease
	replayed := false
	err := s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		leases := s.manager.List()
		if opts.RequestID != "" {
			existing, replay, err := s.matchCreateReplay(leases, pod, placement, state, opts)
			if err != nil {
				return err
			}
			if replay {
				created = existing
				replayed = true
				return nil
			}
		}
		commitNow := nowMillis
		if opts.Now != nil {
			commitNow = opts.Now()
			if commitNow < 0 {
				return fmt.Errorf("lease: commit clock returned a negative timestamp")
			}
		}
		if !ValidLeaseWindow(commitNow, opts.ScheduledStartMillis, opts.ScheduledEndMillis) {
			return fmt.Errorf("%w: invalid scheduled_start_millis/scheduled_end_millis window", ErrInvalidCreate)
		}
		if !ValidHardEnd(commitNow, opts.ScheduledStartMillis, opts.ScheduledEndMillis, opts.HardEndMillis) {
			return fmt.Errorf("%w: invalid hard_end_millis", ErrInvalidCreate)
		}
		if opts.CheckAt != nil {
			if err := opts.CheckAt(leases, commitNow); err != nil {
				return err
			}
		} else if opts.Check != nil {
			if err := opts.Check(leases); err != nil {
				return err
			}
		}
		if err := checkAdmission(pod, placement, card, leases, opts.DeviceID, opts.PartitionID); err != nil {
			return err
		}
		if err := checkLiveLeaseIdentity(leases, opts.AllocationID, opts.ClaimID, opts.ClaimUID); err != nil {
			return err
		}
		created = s.manager.createWithDevice(pod, placement, state, commitNow, opts.RequestID, opts.Caller, opts.DeviceID, opts.PartitionID, opts.Source, opts.ClaimID, opts.AllocationID, opts.ClaimUID, opts.ScheduledStartMillis, opts.ScheduledEndMillis, opts.HardEndMillis)
		if created.ID == "" {
			return fmt.Errorf("%w: lease manager rejected the create request", ErrInvalidCreate)
		}
		if err := s.checkRevisionLocked(); err != nil {
			s.manager.Claim(created.ID, []model.LeaseState{state}, model.LeaseFailed, commitNow)
			return err
		}
		if err := s.saveJournalLocked(s.manager.Snapshot(), s.tombstones, s.manager.terminalEvidenceSnapshot(), s.epoch, s.manager.nextSequence(), s.revision+1); err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				s.revision++
				return fmt.Errorf("lease: persist admission: %w", err)
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				return fmt.Errorf("lease: persist admission: %w", s.wrapUnknownOutcomeLocked(err))
			}
			s.manager.Claim(created.ID, []model.LeaseState{state}, model.LeaseFailed, commitNow)
			return fmt.Errorf("lease: persist admission: %w", err)
		}
		s.revision++
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCommitUncertain) || errors.Is(err, ErrOutcomeUnknown) {
			return created, replayed, err
		}
		return model.Lease{}, false, err
	}
	return created, replayed, nil
}

func callerAllowed(current model.Lease, caller string, admin bool) bool {
	if caller == "" || admin {
		return true
	}
	return current.Caller == caller
}

// TransitionOptions configures an idempotent lifecycle transition. RequestID
// is optional; the most recent keyed transition on a lease is persisted and an
// identical retry with the same RequestID and Kind returns the resulting lease
// without writing the journal. Caller enforces lease ownership; Admin is the
// shared-token compatibility path for unowned legacy leases.
//
// RequireEvidence and Evidence opt into terminal evidence enforcement. The zero
// value keeps legacy behavior. RequireEvidence rejects an active lease's
// terminal transition unless Evidence contains both PodGone and DeviceReleased.
// Pending leases never require evidence. Supplied Evidence is always validated
// and persisted with a terminal transition; active leases require complete
// evidence whenever a payload is supplied, even if RequireEvidence is false.
// EnforceActivationWindow rejects activation at or after the lease's scheduled
// end or hard end when either bound is recorded; the zero value preserves the
// legacy behavior.
// EvidenceMaxAgeMillis optionally overrides the store's configured maximum age
// of the device-release observation at a terminal transition. Zero keeps the
// store policy; a negative value is rejected.
// Now optionally supplies the activation commit clock while the writer lock is
// held. When nil, nowMillis passed to the activation call is used. A replay
// returns before sampling Now. Other transition kinds ignore Now.
type TransitionOptions struct {
	Caller                  string
	RequestID               string
	Kind                    string
	Admin                   bool
	RequireEvidence         bool
	Evidence                *TerminalEvidence
	EvidenceMaxAgeMillis    int64
	EnforceActivationWindow bool
	Now                     func() int64
}

func (o TransitionOptions) withKind(kind string) (TransitionOptions, error) {
	if o.Kind == "" {
		o.Kind = kind
	}
	if o.Kind != kind {
		return o, fmt.Errorf("lease: transition kind %q does not match %s", o.Kind, kind)
	}
	if len(o.RequestID) > 128 {
		return o, fmt.Errorf("lease: request_id must be at most 128 bytes")
	}
	for _, r := range o.RequestID {
		if r < 0x21 || r > 0x7e {
			return o, fmt.Errorf("lease: request_id must contain printable non-space ASCII characters")
		}
	}
	if o.EvidenceMaxAgeMillis < 0 {
		return o, fmt.Errorf("lease: evidence max age must be >= 0")
	}
	return o, nil
}

func transitionReplay(current model.Lease, opts TransitionOptions) (bool, error) {
	if opts.RequestID == "" || current.LastTransitionRequestID != opts.RequestID {
		return false, nil
	}
	if current.LastTransition == opts.Kind {
		return true, nil
	}
	return false, fmt.Errorf("%w: request_id %q was already used for transition %q", ErrConflict, opts.RequestID, current.LastTransition)
}

func checkTransitionClock(current model.Lease, nowMillis int64) error {
	if nowMillis < current.StartMillis {
		return fmt.Errorf("%w: lease %q starts at %d, now is %d", ErrClockRegression, current.ID, current.StartMillis, nowMillis)
	}
	if nowMillis < current.LastActiveMillis {
		return fmt.Errorf("%w: lease %q last active at %d, now is %d", ErrClockRegression, current.ID, current.LastActiveMillis, nowMillis)
	}
	if current.ActivationMillis > 0 && nowMillis < current.ActivationMillis {
		return fmt.Errorf("%w: lease %q activates at %d, now is %d", ErrClockRegression, current.ID, current.ActivationMillis, nowMillis)
	}
	return nil
}

// Activate moves a pending lease to active and persists the journal under the
// writer lock. Unknown or non-pending leases and backwards clocks are rejected
// without changing state.
func (s *Store) Activate(leaseID string, nowMillis int64) (model.Lease, error) {
	return s.ActivateAs(leaseID, "", nowMillis)
}

// ActivateAs is Activate with caller ownership enforcement.
func (s *Store) ActivateAs(leaseID, caller string, nowMillis int64) (model.Lease, error) {
	lease, _, err := s.ActivateWithOptions(leaseID, nowMillis, TransitionOptions{Caller: caller})
	return lease, err
}

// ActivationCheck runs inside the store writer lock immediately before an
// activation mutation. It receives the current lease and a fresh lease
// snapshot, so callers can revalidate activation without a check-then-mutate
// race against another writer.
type ActivationCheck func(current model.Lease, leases []model.Lease) error

// ActivationCheckAt is ActivationCheck with the single commit timestamp
// sampled under the writer lock for the activation. Freshness, activation
// window, and transition timestamp checks all use that commitNow.
type ActivationCheckAt func(current model.Lease, leases []model.Lease, commitNow int64) error

// ActivateWithOptions activates a pending lease with caller ownership and
// optional idempotent replay. It honors opts.Now as the commit clock.
func (s *Store) ActivateWithOptions(leaseID string, nowMillis int64, opts TransitionOptions) (model.Lease, bool, error) {
	return s.activateWithCheck(leaseID, nowMillis, opts, nil)
}

// ActivateWithCheck is ActivateWithOptions with an activation check executed
// under the same writer lock and reloaded lease state as the mutation. It
// preserves the original ActivationCheck signature; callers that need the
// commit clock in their check should use ActivateWithCheckAt.
func (s *Store) ActivateWithCheck(leaseID string, nowMillis int64, opts TransitionOptions, check ActivationCheck) (model.Lease, bool, error) {
	var checkAt ActivationCheckAt
	if check != nil {
		checkAt = func(current model.Lease, leases []model.Lease, _ int64) error {
			return check(current, leases)
		}
	}
	return s.activateWithCheck(leaseID, nowMillis, opts, checkAt)
}

// ActivateWithCheckAt activates a pending lease with an activation check that
// receives the commit clock. The store samples opts.Now once inside the writer
// lock after replay handling, then uses that same commitNow for freshness,
// activation-window enforcement, clock validation, and the lease activation
// timestamp.
func (s *Store) ActivateWithCheckAt(leaseID string, nowMillis int64, opts TransitionOptions, checkAt ActivationCheckAt) (model.Lease, bool, error) {
	return s.activateWithCheck(leaseID, nowMillis, opts, checkAt)
}

// activateWithCheck implements the activation transition under the writer
// lock. Ownership and transition replay are resolved before sampling
// opts.Now; commitNow then drives clock validation, the optional CheckAt
// callback, scheduled-start and optional activation-window checks, activation
// metadata, and the persisted timestamp. A save failure that is not a commit
// uncertainty restores the prior lease snapshot and sequence.
func (s *Store) activateWithCheck(leaseID string, nowMillis int64, opts TransitionOptions, checkAt ActivationCheckAt) (model.Lease, bool, error) {
	opts, err := opts.withKind("activate")
	if err != nil {
		return model.Lease{}, false, err
	}
	if nowMillis < 0 {
		return model.Lease{}, false, fmt.Errorf("lease: nowMillis must be >= 0")
	}
	var result model.Lease
	replayed := false
	err = s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		current, ok := s.manager.Get(leaseID)
		if !ok {
			return fmt.Errorf("%w: %q", ErrLeaseNotFound, leaseID)
		}
		if !callerAllowed(current, opts.Caller, opts.Admin) {
			return fmt.Errorf("%w: lease %q", ErrForbidden, leaseID)
		}
		replay, err := transitionReplay(current, opts)
		if err != nil {
			return err
		}
		if replay {
			result = current
			replayed = true
			return nil
		}
		if current.State != model.LeasePending {
			return fmt.Errorf("%w: lease %q cannot move to %s", ErrInvalidTransition, leaseID, model.LeaseActive)
		}
		if s.ActivePolicy() && current.PodUID == "" {
			return fmt.Errorf("%w: lease %q has no bound pod_uid", ErrPodUIDRequired, leaseID)
		}
		commitNow := nowMillis
		if opts.Now != nil {
			commitNow = opts.Now()
			if commitNow < 0 {
				return fmt.Errorf("lease: commit clock returned a negative timestamp")
			}
		}
		if err := checkTransitionClock(current, commitNow); err != nil {
			return err
		}
		if checkAt != nil {
			if err := checkAt(current, s.manager.Snapshot(), commitNow); err != nil {
				return err
			}
		}
		if current.ScheduledStartMillis > 0 && commitNow < current.ScheduledStartMillis {
			return fmt.Errorf("%w: lease %q scheduled start %d, now %d", ErrBeforeWindow, leaseID, current.ScheduledStartMillis, commitNow)
		}
		if opts.EnforceActivationWindow {
			if current.ScheduledEndMillis > 0 && commitNow >= current.ScheduledEndMillis {
				return fmt.Errorf("%w: lease %q scheduled end %d, now %d", ErrAfterWindow, leaseID, current.ScheduledEndMillis, commitNow)
			}
			if current.HardEndMillis > 0 && commitNow >= current.HardEndMillis {
				return fmt.Errorf("%w: lease %q hard end %d, now %d", ErrAfterWindow, leaseID, current.HardEndMillis, commitNow)
			}
		}
		before := s.manager.Snapshot()
		seq := s.manager.nextSequence()
		if _, ok := s.manager.activateWithOperation(leaseID, commitNow, opts.Kind, opts.RequestID); !ok {
			return fmt.Errorf("%w: lease %q cannot move to %s", ErrInvalidTransition, leaseID, model.LeaseActive)
		}
		updated := s.manager.setTransitionMetadata(leaseID, opts.Kind, opts.RequestID)
		if err := s.checkRevisionLocked(); err != nil {
			_ = restoreWithSequence(s.manager, before, seq)
			return err
		}
		if err := s.saveJournalLocked(s.manager.Snapshot(), s.tombstones, s.manager.terminalEvidenceSnapshot(), s.epoch, s.manager.nextSequence(), s.revision+1); err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				s.revision++
				result = updated
				return fmt.Errorf("lease: persist activate: %w", err)
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				result = updated
				return fmt.Errorf("lease: persist activate: %w", s.wrapUnknownOutcomeLocked(err))
			}
			_ = restoreWithSequence(s.manager, before, seq)
			return fmt.Errorf("lease: persist activate: %w", err)
		}
		s.revision++
		result = updated
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCommitUncertain) || errors.Is(err, ErrOutcomeUnknown) {
			return result, replayed, err
		}
		return model.Lease{}, false, err
	}
	return result, replayed, nil
}

// Unreserve moves a pending lease to the failed terminal state.
func (s *Store) Unreserve(leaseID string, nowMillis int64) (model.Lease, error) {
	return s.UnreserveAs(leaseID, "", nowMillis)
}

// UnreserveAs is Unreserve with caller ownership enforcement.
func (s *Store) UnreserveAs(leaseID, caller string, nowMillis int64) (model.Lease, error) {
	lease, _, err := s.UnreserveWithOptions(leaseID, nowMillis, TransitionOptions{Caller: caller})
	return lease, err
}

// UnreserveWithOptions moves a pending lease to failed with optional
// idempotent replay.
func (s *Store) UnreserveWithOptions(leaseID string, nowMillis int64, opts TransitionOptions) (model.Lease, bool, error) {
	opts, err := opts.withKind("unreserve")
	if err != nil {
		return model.Lease{}, false, err
	}
	return s.transition(leaseID, []model.LeaseState{model.LeasePending}, model.LeaseFailed, nowMillis, opts)
}

// MarkActive records activity on an active or pending lease and persists the
// updated LastActiveMillis. Unknown or terminal leases and clocks that move
// backwards are rejected.
func (s *Store) MarkActive(leaseID string, nowMillis int64) (model.Lease, error) {
	return s.MarkActiveAs(leaseID, "", nowMillis)
}

// MarkActiveAs is MarkActive with caller ownership enforcement.
func (s *Store) MarkActiveAs(leaseID, caller string, nowMillis int64) (model.Lease, error) {
	lease, _, err := s.MarkActiveWithOptions(leaseID, nowMillis, TransitionOptions{Caller: caller})
	return lease, err
}

// MarkActiveWithOptions records activity with caller ownership and optional
// idempotent replay (a replay returns the prior lease without extending the
// activity timestamp).
func (s *Store) MarkActiveWithOptions(leaseID string, nowMillis int64, opts TransitionOptions) (model.Lease, bool, error) {
	opts, err := opts.withKind("heartbeat")
	if err != nil {
		return model.Lease{}, false, err
	}
	if nowMillis < 0 {
		return model.Lease{}, false, fmt.Errorf("lease: nowMillis must be >= 0")
	}
	var result model.Lease
	replayed := false
	err = s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		current, ok := s.manager.Get(leaseID)
		if !ok {
			return fmt.Errorf("%w: %q", ErrLeaseNotFound, leaseID)
		}
		if !callerAllowed(current, opts.Caller, opts.Admin) {
			return fmt.Errorf("%w: lease %q", ErrForbidden, leaseID)
		}
		replay, err := transitionReplay(current, opts)
		if err != nil {
			return err
		}
		if replay {
			result = current
			replayed = true
			return nil
		}
		if current.State != model.LeaseActive && current.State != model.LeasePending {
			return fmt.Errorf("%w: lease %q is terminal", ErrInvalidTransition, leaseID)
		}
		if err := checkTransitionClock(current, nowMillis); err != nil {
			return err
		}
		before := s.manager.Snapshot()
		seq := s.manager.nextSequence()
		if !s.manager.MarkActive(leaseID, nowMillis) {
			return fmt.Errorf("%w: lease %q cannot be marked active", ErrInvalidTransition, leaseID)
		}
		updated := s.manager.setTransitionMetadata(leaseID, opts.Kind, opts.RequestID)
		if err := s.checkRevisionLocked(); err != nil {
			_ = restoreWithSequence(s.manager, before, seq)
			return err
		}
		if err := s.saveJournalLocked(s.manager.Snapshot(), s.tombstones, s.manager.terminalEvidenceSnapshot(), s.epoch, s.manager.nextSequence(), s.revision+1); err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				s.revision++
				result = updated
				return fmt.Errorf("lease: persist activity: %w", err)
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				result = updated
				return fmt.Errorf("lease: persist activity: %w", s.wrapUnknownOutcomeLocked(err))
			}
			_ = restoreWithSequence(s.manager, before, seq)
			return fmt.Errorf("lease: persist activity: %w", err)
		}
		s.revision++
		result = updated
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCommitUncertain) || errors.Is(err, ErrOutcomeUnknown) {
			return result, replayed, err
		}
		return model.Lease{}, false, err
	}
	return result, replayed, nil
}

// Complete moves an active lease to the released terminal state and persists
// the journal under the writer lock. Unknown leases and non-active leases are
// rejected without changing state.
func (s *Store) Complete(leaseID string, nowMillis int64) (model.Lease, error) {
	return s.CompleteAs(leaseID, "", nowMillis)
}

// CompleteAs is Complete with caller ownership enforcement.
func (s *Store) CompleteAs(leaseID, caller string, nowMillis int64) (model.Lease, error) {
	lease, _, err := s.CompleteWithOptions(leaseID, nowMillis, TransitionOptions{Caller: caller})
	return lease, err
}

// CompleteWithOptions completes an active lease with optional idempotent
// replay.
func (s *Store) CompleteWithOptions(leaseID string, nowMillis int64, opts TransitionOptions) (model.Lease, bool, error) {
	opts, err := opts.withKind("complete")
	if err != nil {
		return model.Lease{}, false, err
	}
	return s.transition(leaseID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, nowMillis, opts)
}

// CompleteWithEvidence completes an active lease and requires both release
// facts. A missing or incomplete payload returns ErrTerminalEvidenceRequired;
// a negative or future observation timestamp returns ErrInvalidTerminalEvidence.
func (s *Store) CompleteWithEvidence(leaseID string, nowMillis int64, evidence TerminalEvidence) (model.Lease, error) {
	completed, _, err := s.CompleteWithOptions(leaseID, nowMillis, TransitionOptions{
		RequireEvidence: true, Evidence: &evidence,
	})
	return completed, err
}

// Abort moves an active or pending lease to the failed terminal state and
// persists the journal under the writer lock. Unknown leases and already
// terminal leases are rejected without changing state.
func (s *Store) Abort(leaseID string, nowMillis int64) (model.Lease, error) {
	return s.AbortAs(leaseID, "", nowMillis)
}

// AbortAs is Abort with caller ownership enforcement.
func (s *Store) AbortAs(leaseID, caller string, nowMillis int64) (model.Lease, error) {
	lease, _, err := s.AbortWithOptions(leaseID, nowMillis, TransitionOptions{Caller: caller})
	return lease, err
}

// AbortWithOptions fails an active or pending lease with optional idempotent
// replay.
func (s *Store) AbortWithOptions(leaseID string, nowMillis int64, opts TransitionOptions) (model.Lease, bool, error) {
	opts, err := opts.withKind("abort")
	if err != nil {
		return model.Lease{}, false, err
	}
	return s.transition(leaseID,
		[]model.LeaseState{model.LeaseActive, model.LeasePending},
		model.LeaseFailed,
		nowMillis,
		opts,
	)
}

// AbortWithEvidence fails an active or pending lease while requiring release
// evidence for an active or bound pending lease. Unbound pending leases do not
// require evidence and ignore an incomplete payload; an active or bound pending
// lease needs both facts.
func (s *Store) AbortWithEvidence(leaseID string, nowMillis int64, evidence TerminalEvidence) (model.Lease, error) {
	aborted, _, err := s.AbortWithOptions(leaseID, nowMillis, TransitionOptions{
		RequireEvidence: true, Evidence: &evidence,
	})
	return aborted, err
}

// transition implements lifecycle transitions under the writer lock. It reloads
// the journal, checks caller ownership, resolves idempotent replay (including
// matching persisted terminal evidence on a replay), validates the clock and
// evidence rules, then claims the terminal transition and persists metadata.
// Revision or save errors that occur before a definite commit restore the
// manager snapshot and terminal evidence; ErrCommitUncertain and
// ErrOutcomeUnknown return the updated lease because the mutation may be
// durable.
func (s *Store) transition(leaseID string, allowed []model.LeaseState, target model.LeaseState, nowMillis int64, opts TransitionOptions) (model.Lease, bool, error) {
	if nowMillis < 0 {
		return model.Lease{}, false, fmt.Errorf("lease: nowMillis must be >= 0")
	}
	var result model.Lease
	replayed := false
	err := s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		current, exists := s.manager.Get(leaseID)
		if !exists {
			return fmt.Errorf("%w: %q", ErrLeaseNotFound, leaseID)
		}
		if !callerAllowed(current, opts.Caller, opts.Admin) {
			return fmt.Errorf("%w: lease %q", ErrForbidden, leaseID)
		}
		replay, err := transitionReplay(current, opts)
		if err != nil {
			return err
		}
		requireEvidence := opts.RequireEvidence || s.requireTerminalEvidence.Load() || s.ActivePolicy()
		evidenceMaxAgeMillis := s.EvidenceMaxAgeMillis()
		if opts.EvidenceMaxAgeMillis > 0 {
			evidenceMaxAgeMillis = opts.EvidenceMaxAgeMillis
		}
		if replay {
			if opts.Evidence != nil {
				replayEvidence := *opts.Evidence
				normalizeTransitionEvidence(&replayEvidence)
				stored, hasStored := s.manager.TerminalEvidenceFor(leaseID)
				if !hasStored || stored != replayEvidence {
					return fmt.Errorf("%w: replay terminal evidence does not match the persisted record", ErrInvalidTerminalEvidence)
				}
			}
			result = current
			replayed = true
			return nil
		}
		if err := checkTransitionClock(current, nowMillis); err != nil {
			return err
		}
		if err := validateTransitionEvidence(current, nowMillis, opts.Evidence, requireEvidence, s.ActivePolicy(), evidenceMaxAgeMillis); err != nil {
			return err
		}
		before := s.manager.Snapshot()
		beforeEvidence := s.manager.terminalEvidenceSnapshot()
		seq := s.manager.nextSequence()
		if _, err := s.manager.claimWithEvidenceRules(leaseID, allowed, target, nowMillis, opts.Evidence, requireEvidence, evidenceMaxAgeMillis, opts.Kind, opts.RequestID); err != nil {
			return err
		}
		updated := s.manager.setTransitionMetadata(leaseID, opts.Kind, opts.RequestID)
		if err := s.checkRevisionLocked(); err != nil {
			_ = restoreWithSequenceAndEvidence(s.manager, before, seq, beforeEvidence)
			return err
		}
		if err := s.saveJournalLocked(s.manager.Snapshot(), s.tombstones, s.manager.terminalEvidenceSnapshot(), s.epoch, s.manager.nextSequence(), s.revision+1); err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				s.revision++
				result = updated
				return fmt.Errorf("lease: persist %s: %w", target, err)
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				result = updated
				return fmt.Errorf("lease: persist %s: %w", target, s.wrapUnknownOutcomeLocked(err))
			}
			_ = restoreWithSequenceAndEvidence(s.manager, before, seq, beforeEvidence)
			return fmt.Errorf("lease: persist %s: %w", target, err)
		}
		s.revision++
		result = updated
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCommitUncertain) || errors.Is(err, ErrOutcomeUnknown) {
			return result, replayed, err
		}
		return model.Lease{}, false, err
	}
	return result, replayed, nil
}

// Reclaim expires active or pending leases that have been idle for at least
// idleAfterMillis and persists the transition under the writer lock. A persist
// failure restores the in-memory manager and returns no leases.
func (s *Store) Reclaim(nowMillis, idleAfterMillis int64) ([]model.Lease, error) {
	if nowMillis < 0 {
		return nil, fmt.Errorf("lease: nowMillis must be >= 0")
	}
	if idleAfterMillis < 0 {
		return nil, fmt.Errorf("lease: idleAfterMillis must be >= 0")
	}
	var expired []model.Lease
	err := s.withWriterLock(func() error {
		if err := s.reloadLocked(); err != nil {
			return err
		}
		before := s.manager.Snapshot()
		seq := s.manager.nextSequence()
		expired = s.manager.ReclaimWithOptions(nowMillis, idleAfterMillis, ReclaimOptions{SkipActive: s.requireTerminalEvidence.Load() || s.ActivePolicy()})
		if len(expired) == 0 {
			return nil
		}
		if err := s.checkRevisionLocked(); err != nil {
			_ = restoreWithSequence(s.manager, before, seq)
			expired = nil
			return err
		}
		if err := s.saveJournalLocked(s.manager.Snapshot(), s.tombstones, s.manager.terminalEvidenceSnapshot(), s.epoch, s.manager.nextSequence(), s.revision+1); err != nil {
			if errors.Is(err, ErrCommitUncertain) {
				s.revision++
				return fmt.Errorf("lease: persist reclaim: %w", err)
			}
			if errors.Is(err, ErrOutcomeUnknown) {
				return fmt.Errorf("lease: persist reclaim: %w", s.wrapUnknownOutcomeLocked(err))
			}
			_ = restoreWithSequence(s.manager, before, seq)
			expired = nil
			return fmt.Errorf("lease: persist reclaim: %w", err)
		}
		s.revision++
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCommitUncertain) || errors.Is(err, ErrOutcomeUnknown) {
			return expired, err
		}
		return nil, err
	}
	return expired, nil
}

// checkLiveLeaseIdentity prevents two live preallocations from claiming the
// same controller intent, ResourceClaim name, or ResourceClaim UID. Terminal
// leases never block a later recreation.
func checkLiveLeaseIdentity(leases []model.Lease, allocationID, claimID, claimUID string) error {
	if claimUID != "" && claimID == "" {
		return fmt.Errorf("%w: claim_uid requires claim_id", ErrConflict)
	}
	for _, live := range leases {
		if live.State != model.LeaseActive && live.State != model.LeasePending {
			continue
		}
		if allocationID != "" && live.AllocationID == allocationID {
			return fmt.Errorf("%w: allocation %q already has live lease %q", ErrConflict, allocationID, live.ID)
		}
		if claimID != "" && live.ClaimID == claimID {
			return fmt.Errorf("%w: claim %q already has live lease %q", ErrConflict, claimID, live.ID)
		}
		if claimUID != "" && live.ClaimUID == claimUID {
			return fmt.Errorf("%w: claim UID %q already has live lease %q", ErrConflict, claimUID, live.ID)
		}
	}
	return nil
}

// samePodIdentity reports whether two recorded PodUID values describe the same
// pod. A missing UID keeps the legacy name-based behavior; two distinct
// non-empty UIDs may reuse a pod name after the predecessor terminates.
func samePodIdentity(a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	return a == b
}

// checkAdmission validates one create against the supplied card snapshot and
// live leases before a lease is created. Exact-device/partition leases cannot
// coexist with a legacy card-level lease on the same card, and a device or
// partition may have at most one live lease. An already overcommitted card
// yields zero free capacity so the create fails closed with ErrConflict instead
// of reusing capacity that live leases already hold.
func checkAdmission(pod model.Pod, placement model.Placement, card model.Card, leases []model.Lease, deviceID, partitionID string) error {
	if pod.ID == "" {
		return fmt.Errorf("%w: pod has no id", ErrCapacity)
	}
	if deviceID != "" {
		pool, _, ok := model.ParseDeviceIdentity(deviceID)
		if !ok || pool == "" {
			return fmt.Errorf("%w: device_id %q must be a canonical pool/device identity", ErrCapacity, deviceID)
		}
	}
	if partitionID != "" && deviceID == "" {
		return fmt.Errorf("%w: partition_id requires device_id", ErrCapacity)
	}
	if pod.Priority < 0 || pod.DeadlineMillis < 0 || pod.DurationMillis < 0 {
		return fmt.Errorf("%w: pod %q has negative priority, deadline, or duration", ErrCapacity, pod.ID)
	}
	if placement.CardID == "" || card.ID != placement.CardID {
		return fmt.Errorf("%w: placement card %q does not match card %q", ErrCapacity, placement.CardID, card.ID)
	}
	if placement.Node != "" && card.Node != "" && placement.Node != card.Node {
		return fmt.Errorf("%w: placement node %q does not match card %q node %q", ErrCapacity, placement.Node, card.ID, card.Node)
	}
	if card.SliceCount < 0 || card.MemoryMiB < 0 {
		return fmt.Errorf("%w: card %q has invalid capacity", ErrCapacity, card.ID)
	}
	if pod.Slices < 0 || pod.MemoryMiB < 0 {
		return fmt.Errorf("%w: pod %q has a negative request", ErrCapacity, pod.ID)
	}
	if pod.Slices > card.SliceCount || pod.MemoryMiB > card.MemoryMiB {
		return fmt.Errorf("%w: pod %q needs %d slices and %d MiB, card %q has %d and %d", ErrCapacity, pod.ID, pod.Slices, pod.MemoryMiB, card.ID, card.SliceCount, card.MemoryMiB)
	}
	usedSlices := 0
	usedMemory := int64(0)
	overcommitted := false
	for _, live := range leases {
		if live.State != model.LeaseActive && live.State != model.LeasePending {
			continue
		}
		if live.PodID == pod.ID && samePodIdentity(live.PodUID, pod.PodUID) {
			return fmt.Errorf("%w: pod %q already has a live lease", ErrConflict, pod.ID)
		}
		sameCard := live.Placement.CardID == placement.CardID
		if deviceID == "" && partitionID == "" {
			if sameCard && (live.DeviceID != "" || live.PartitionID != "") {
				return fmt.Errorf("%w: card %q has a live exact-device lease %q; legacy card-level leases cannot coexist with it", ErrConflict, card.ID, live.ID)
			}
		} else {
			if sameCard && live.DeviceID == "" && live.PartitionID == "" {
				return fmt.Errorf("%w: card %q has a live card-level lease %q; exact device %q cannot be admitted concurrently", ErrConflict, card.ID, live.ID, deviceID)
			}
			if deviceID != "" && live.DeviceID == deviceID {
				return fmt.Errorf("%w: device %q already has a live lease %q", ErrConflict, deviceID, live.ID)
			}
			if partitionID != "" && sameCard && live.PartitionID == partitionID {
				return fmt.Errorf("%w: partition %q on card %q already has a live lease %q", ErrConflict, partitionID, card.ID, live.ID)
			}
			if sameCard && partitionID == "" && live.PartitionID != "" && live.DeviceID != deviceID {
				return fmt.Errorf("%w: card %q has a live partition lease %q (%s); exact device %q requires an explicit partition", ErrConflict, card.ID, live.ID, live.PartitionID, deviceID)
			}
		}
		if !sameCard {
			continue
		}
		if live.Slices < 0 || live.MemoryMiB < 0 {
			return fmt.Errorf("%w: live lease %q has negative resources", ErrConflict, live.ID)
		}
		if !overcommitted {
			if live.Slices > card.SliceCount-usedSlices || live.MemoryMiB > card.MemoryMiB-usedMemory {
				overcommitted = true
			} else {
				usedSlices += live.Slices
				usedMemory += live.MemoryMiB
			}
		}
	}
	freeSlices := card.SliceCount - usedSlices
	freeMemory := card.MemoryMiB - usedMemory
	if overcommitted {
		freeSlices = 0
		freeMemory = 0
	}
	if overcommitted || pod.Slices > freeSlices || pod.MemoryMiB > freeMemory {
		return fmt.Errorf("%w: card %q has %d/%d slices and %d/%d MiB free, pod %q needs %d and %d", ErrConflict, card.ID, freeSlices, card.SliceCount, freeMemory, card.MemoryMiB, pod.ID, pod.Slices, pod.MemoryMiB)
	}
	return nil
}
