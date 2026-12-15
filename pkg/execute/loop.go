package execute

import (
	"context"
	"fmt"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Reclaimer drives Executor.Reclaim on a caller-controlled schedule. It is a
// library primitive: no shipped service starts it yet, and it does not persist
// leases or coordinate multiple writers. A service that owns a single-writer
// journal must restore/reconcile before starting this loop (G-27).
type Reclaimer struct {
	Executor        *Executor
	IdleAfterMillis int64
	// Now overrides the clock for tests; nil uses time.Now.
	Now func() int64
	// OnReclaim is called with the leases expired in a step when non-nil.
	OnReclaim func([]model.Lease)
}

// Step runs one reclaim pass with the configured clock. A nil executor or a
// negative idle window is a no-op that returns nil.
func (r Reclaimer) Step() []model.Lease {
	if r.Executor == nil || r.IdleAfterMillis < 0 {
		return nil
	}
	now := time.Now().UnixMilli()
	if r.Now != nil {
		now = r.Now()
	}
	reclaimed := r.Executor.Reclaim(now, r.IdleAfterMillis)
	if len(reclaimed) > 0 && r.OnReclaim != nil {
		r.OnReclaim(reclaimed)
	}
	return reclaimed
}

// Run calls Step on interval until ctx is cancelled, then returns nil. It
// validates the configuration before starting the ticker.
func (r Reclaimer) Run(ctx context.Context, interval time.Duration) error {
	if r.Executor == nil {
		return fmt.Errorf("execute: reclaimer executor is nil")
	}
	if r.IdleAfterMillis < 0 {
		return fmt.Errorf("execute: reclaimer idle-after must be >= 0")
	}
	if interval <= 0 {
		return fmt.Errorf("execute: reclaimer interval must be > 0")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			r.Step()
		}
	}
}
