package execute

import (
	"fmt"
	"math"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// IdleDecision is the outcome of one idle-detection observation.
type IdleDecision string

const (
	// IdleNone means the lease stays active and the statistic is below alarm.
	IdleNone IdleDecision = "none"
	// IdleBuffered means the alarm fired and the cleanup buffer holds the
	// lease before expiry.
	IdleBuffered IdleDecision = "buffered"
	// IdleCancelled means a busy sample cancelled a buffered lease.
	IdleCancelled IdleDecision = "cancelled"
	// IdleExpired means the lease expired and its capacity was returned.
	IdleExpired IdleDecision = "expired"
)

// IdleCUSUMConfig configures the opt-in sequential idle detector. Zero values
// select the defaults: busy mean 0.8, idle mean 0.02, six effective low
// samples, immediate expiry, and a busy threshold of 0.05.
type IdleCUSUMConfig struct {
	MuHigh              float64
	MuLow               float64
	Samples             int
	CleanupBufferMillis int64
	BusyThreshold       float64
}

type idleState struct {
	score         float64
	buffered      bool
	bufferedSince int64
	lastSeen      int64
}

// IdleCUSUM is an opt-in sequential idle detector over a normalized activity
// sample in [0,1]. It implements the archived CUSUM form:
//
//	kappa = (MuHigh + MuLow) / 2
//	h     = Samples * kappa
//	S     = min(h, max(0, S + kappa - sample))
//
// A low sample accumulates, a high sample decays the statistic, and an alarm
// enters a cleanup buffer of CleanupBufferMillis. A busy sample in the buffer
// cancels it; buffer expiry or a zero buffer expires the lease and returns its
// capacity. The fixed-window Executor.Reclaim path remains the default; this
// detector is not wired into a shipped service and has no real SM source.
type IdleCUSUM struct {
	exec         *Executor
	mu           sync.Mutex
	cfg          IdleCUSUMConfig
	kappa        float64
	threshold    float64
	states       map[string]*idleState
	observations uint64
}

// NewIdleCUSUM creates an opt-in idle detector over exec. The caller must
// pass a complete executor (directory and lease manager) because detection can
// return capacity when it expires a lease.
func NewIdleCUSUM(exec *Executor, cfg IdleCUSUMConfig) (*IdleCUSUM, error) {
	if exec == nil || exec.Directory == nil || exec.Leases == nil {
		return nil, fmt.Errorf("execute: idle CUSUM requires a complete executor")
	}
	if math.IsNaN(cfg.MuHigh) || math.IsInf(cfg.MuHigh, 0) ||
		math.IsNaN(cfg.MuLow) || math.IsInf(cfg.MuLow, 0) ||
		math.IsNaN(cfg.BusyThreshold) || math.IsInf(cfg.BusyThreshold, 0) {
		return nil, fmt.Errorf("execute: idle CUSUM parameters must be finite")
	}
	if cfg.MuHigh == 0 && cfg.MuLow == 0 {
		cfg.MuHigh, cfg.MuLow = 0.8, 0.02
	}
	if cfg.MuLow < 0 || cfg.MuHigh > 1 || cfg.MuHigh <= cfg.MuLow {
		return nil, fmt.Errorf("execute: idle CUSUM requires 0 <= MuLow < MuHigh <= 1")
	}
	if cfg.Samples == 0 {
		cfg.Samples = 6
	}
	if cfg.Samples < 0 {
		return nil, fmt.Errorf("execute: idle CUSUM Samples must be >= 0")
	}
	if cfg.CleanupBufferMillis < 0 {
		return nil, fmt.Errorf("execute: idle CUSUM CleanupBufferMillis must be >= 0")
	}
	if cfg.BusyThreshold == 0 {
		cfg.BusyThreshold = 0.05
	}
	if cfg.BusyThreshold < 0 || cfg.BusyThreshold > 1 {
		return nil, fmt.Errorf("execute: idle CUSUM BusyThreshold must be within 0..1")
	}
	kappa := (cfg.MuHigh + cfg.MuLow) / 2
	return &IdleCUSUM{
		exec:      exec,
		cfg:       cfg,
		kappa:     kappa,
		threshold: float64(cfg.Samples) * kappa,
		states:    make(map[string]*idleState),
	}, nil
}

// Score returns the current CUSUM statistic for a lease; a missing or terminal
// lease has score zero.
func (r *IdleCUSUM) Score(leaseID string) float64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.liveLease(leaseID) {
		delete(r.states, leaseID)
		return 0
	}
	if state := r.states[leaseID]; state != nil {
		return state.score
	}
	return 0
}

// Buffered reports whether a lease is currently held in the cleanup buffer.
func (r *IdleCUSUM) Buffered(leaseID string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.liveLease(leaseID) {
		delete(r.states, leaseID)
		return false
	}
	state := r.states[leaseID]
	return state != nil && state.buffered
}

// liveLease reports whether leaseID is still active or pending. The caller
// holds r.mu; lease.Manager has its own lock and never calls back into the
// detector, so this lock order is safe.
func (r *IdleCUSUM) liveLease(leaseID string) bool {
	if r.exec == nil || r.exec.Leases == nil || leaseID == "" {
		return false
	}
	l, ok := r.exec.Leases.Get(leaseID)
	return ok && (l.State == model.LeaseActive || l.State == model.LeasePending)
}

// pruneLocked drops detector state for leases that are no longer live. The
// caller holds r.exec.mu and r.mu.
func (r *IdleCUSUM) pruneLocked() {
	if len(r.states) == 0 || r.exec == nil || r.exec.Leases == nil {
		return
	}
	live := make(map[string]struct{})
	for _, l := range r.exec.Leases.List() {
		if l.State == model.LeaseActive || l.State == model.LeasePending {
			live[l.ID] = struct{}{}
		}
	}
	for leaseID := range r.states {
		if _, ok := live[leaseID]; !ok {
			delete(r.states, leaseID)
		}
	}
}

// Observe advances the detector for one lease with one normalized activity
// sample. Unknown or terminal leases return IdleNone and clear any state.
// Observe is the only mutating entry point. It holds the executor transaction
// mutex alongside its own state lock so an expiry cannot race another
// Executor mutation (for example a concurrent preemption rollback).
func (r *IdleCUSUM) Observe(leaseID string, sample float64, nowMillis int64) (IdleDecision, error) {
	if r == nil || r.exec == nil || r.exec.Directory == nil || r.exec.Leases == nil {
		return IdleNone, fmt.Errorf("execute: idle CUSUM requires a complete executor")
	}
	if leaseID == "" {
		return IdleNone, fmt.Errorf("execute: idle CUSUM requires a lease id")
	}
	if nowMillis < 0 {
		return IdleNone, fmt.Errorf("execute: idle CUSUM requires nowMillis >= 0")
	}
	if math.IsNaN(sample) || math.IsInf(sample, 0) || sample < 0 || sample > 1 {
		return IdleNone, fmt.Errorf("execute: idle CUSUM sample %v outside 0..1", sample)
	}
	// Match the executor transaction lock order: mutations and WithTransaction
	// callbacks hold exec.mu before any detector read (for example Score).
	r.exec.mu.Lock()
	defer r.exec.mu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.observations++
	if r.observations%256 == 0 {
		r.pruneLocked()
	}
	lease, ok := r.exec.Leases.Get(leaseID)
	if !ok || (lease.State != model.LeaseActive && lease.State != model.LeasePending) {
		delete(r.states, leaseID)
		return IdleNone, nil
	}
	if nowMillis < lease.StartMillis || nowMillis < lease.LastActiveMillis {
		return IdleNone, fmt.Errorf("execute: idle CUSUM clock %d precedes lease %q activity", nowMillis, leaseID)
	}
	state := r.states[leaseID]
	if state == nil {
		state = &idleState{lastSeen: nowMillis}
		r.states[leaseID] = state
	} else {
		if nowMillis < state.lastSeen {
			return IdleNone, fmt.Errorf("execute: idle CUSUM clock %d regressed from %d", nowMillis, state.lastSeen)
		}
		state.lastSeen = nowMillis
	}
	if state.buffered {
		if sample >= r.cfg.BusyThreshold {
			state.buffered = false
			state.bufferedSince = 0
			r.advance(state, sample)
			return IdleCancelled, nil
		}
		r.advance(state, sample)
		if nowMillis-state.bufferedSince >= r.cfg.CleanupBufferMillis {
			if !r.expireLocked(leaseID, nowMillis) {
				delete(r.states, leaseID)
				return IdleNone, nil
			}
			delete(r.states, leaseID)
			return IdleExpired, nil
		}
		return IdleBuffered, nil
	}
	r.advance(state, sample)
	if state.score < r.threshold {
		return IdleNone, nil
	}
	if r.cfg.CleanupBufferMillis > 0 {
		state.buffered = true
		state.bufferedSince = nowMillis
		return IdleBuffered, nil
	}
	if !r.expireLocked(leaseID, nowMillis) {
		delete(r.states, leaseID)
		return IdleNone, nil
	}
	delete(r.states, leaseID)
	return IdleExpired, nil
}

func (r *IdleCUSUM) advance(state *idleState, sample float64) {
	state.score += r.kappa - sample
	if state.score < 0 {
		state.score = 0
	}
	if state.score > r.threshold {
		state.score = r.threshold
	}
}

func (r *IdleCUSUM) expireLocked(leaseID string, nowMillis int64) bool {
	allowed := []model.LeaseState{model.LeaseActive, model.LeasePending}
	if r.exec.terminalEvidenceRequired() {
		// Strict mode never returns active capacity from an idle timer: elapsed
		// time is not pod-gone or device-release evidence. Pending leases never
		// bound a pod or device and keep their legacy expiry behavior.
		allowed = []model.LeaseState{model.LeasePending}
	}
	l, ok := r.exec.Leases.Claim(leaseID, allowed, model.LeaseExpired, nowMillis)
	if !ok {
		return false
	}
	r.exec.releaseCapacity(l)
	r.exec.recordReclaimed()
	r.exec.recordEvent(model.Event{
		Kind: "reclaim", PodID: l.PodID, CardID: l.Placement.CardID,
		AtMillis: nowMillis, Detail: "idle_cusum",
	})
	return true
}
