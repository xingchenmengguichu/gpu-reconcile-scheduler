package execute

import (
	"context"
	"fmt"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// RecoveryService couples a restored single-writer executor/store with a
// periodic reclaim pass that persists terminal lease state after reclaiming.
// It backs the `recover -watch` command. Optional terminal retention compacts
// terminal leases whose EndMillis is older than the retention window on each
// pass. It does not serve admissions, elect a leader, or provide multi-host
// coordination; another writer must not use the same journal while the loop
// runs.
type RecoveryService struct {
	Executor        *Executor
	Store           *lease.Store
	IdleAfterMillis int64
	// TerminalRetentionMillis enables compaction of terminal leases whose
	// EndMillis is strictly before now - TerminalRetentionMillis. Zero disables
	// compaction.
	TerminalRetentionMillis int64
	// Now overrides the clock for tests; nil uses time.Now.
	Now func() int64
	// OnReclaim is called after a successful journal save when leases expired.
	OnReclaim func([]model.Lease)
}

func (s *RecoveryService) validate() error {
	if s == nil || s.Executor == nil {
		return fmt.Errorf("execute: recovery service executor is nil")
	}
	if s.Store == nil {
		return fmt.Errorf("execute: recovery service store is nil")
	}
	if s.IdleAfterMillis < 0 {
		return fmt.Errorf("execute: recovery service idle-after must be >= 0")
	}
	if s.TerminalRetentionMillis < 0 {
		return fmt.Errorf("execute: recovery service terminal retention must be >= 0")
	}
	return nil
}

// ReclaimOnce runs one reclaim pass, saves the journal if any lease expired,
// invokes OnReclaim after a successful save, and optionally compacts terminal
// leases older than the retention window. A save or compaction error is
// returned with the expired leases so the caller can stop the loop and
// reconcile.
func (s *RecoveryService) ReclaimOnce(nowMillis int64) ([]model.Lease, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	if nowMillis < 0 {
		return nil, fmt.Errorf("execute: recovery service nowMillis must be >= 0")
	}
	var reclaimed []model.Lease
	if s.IdleAfterMillis > 0 {
		reclaimed = s.Executor.Reclaim(nowMillis, s.IdleAfterMillis)
	}
	if len(reclaimed) > 0 {
		if err := s.Store.Save(); err != nil {
			return reclaimed, fmt.Errorf("execute: persist reclaim: %w", err)
		}
		if s.OnReclaim != nil {
			s.OnReclaim(reclaimed)
		}
	}
	if s.TerminalRetentionMillis > 0 {
		cutoff := nowMillis - s.TerminalRetentionMillis
		if cutoff < 0 {
			cutoff = 0
		}
		if _, err := s.Store.CompactWithOptions(cutoff, lease.CompactOptions{
			NowMillis:                nowMillis,
			TombstoneRetentionMillis: s.TerminalRetentionMillis,
		}); err != nil {
			return reclaimed, fmt.Errorf("execute: compact terminal leases: %w", err)
		}
	}
	return reclaimed, nil
}

// Run calls ReclaimOnce on interval until ctx is cancelled, then returns nil.
// It validates configuration before starting the ticker.
func (s *RecoveryService) Run(ctx context.Context, interval time.Duration) error {
	if err := s.validate(); err != nil {
		return err
	}
	if interval <= 0 {
		return fmt.Errorf("execute: recovery service interval must be > 0")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			now := time.Now().UnixMilli()
			if s.Now != nil {
				now = s.Now()
			}
			if _, err := s.ReclaimOnce(now); err != nil {
				return err
			}
		}
	}
}
