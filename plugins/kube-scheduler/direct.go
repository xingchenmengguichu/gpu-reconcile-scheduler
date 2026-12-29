//go:build k8s

package kubescheduler

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"k8s.io/kube-scheduler/framework"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// LeadershipBackend is the minimal transactional backend contract accepted by
// direct adapter mode. backends/etcd.Backend satisfies it without requiring the
// plugin module to import the etcd client.
type LeadershipBackend interface {
	lease.SnapshotBackend
	Done() <-chan struct{}
}

// DirectConfig selects direct store-backed lease ownership for the adapter.
// Backend must already hold leadership (for example from etcd.New); Caller is
// the stable logical owner shared by replicas across failover.
type DirectConfig struct {
	Backend LeadershipBackend
	Caller  string
}

var (
	// ErrDirectConfig reports an invalid direct etcd configuration.
	ErrDirectConfig = errors.New("kubescheduler: invalid direct admission configuration")
	// ErrDirectAuthorityLost reports that direct etcd ownership was lost and
	// the adapter refuses further mutations until a new backend/session is built.
	ErrDirectAuthorityLost = errors.New("kubescheduler: direct admission authority is lost")
	errDirectInfeasible    = errors.New("kubescheduler: direct admission infeasible")
)

type directAuthority struct {
	store   *lease.Store
	backend LeadershipBackend
	caller  string
	lost    atomic.Bool
}

func newDirectAuthority(backend LeadershipBackend, caller string, active bool) (*directAuthority, error) {
	if backend == nil {
		return nil, fmt.Errorf("%w: Backend is required", ErrDirectConfig)
	}
	caller = strings.TrimSpace(caller)
	if caller == "" {
		return nil, fmt.Errorf("%w: Caller is required", ErrDirectConfig)
	}
	var (
		store *lease.Store
		err   error
	)
	if active {
		store, err = lease.OpenActiveStoreWithBackend(backend)
	} else {
		store, err = lease.OpenStoreWithBackend(backend)
	}
	if err != nil {
		return nil, fmt.Errorf("kubescheduler: open direct admission store: %w", err)
	}
	return &directAuthority{store: store, backend: backend, caller: caller}, nil
}

func (d *directAuthority) check() error {
	if d.lost.Load() {
		return ErrDirectAuthorityLost
	}
	select {
	case <-d.backend.Done():
		d.lost.Store(true)
		return ErrDirectAuthorityLost
	default:
		return nil
	}
}

func (d *directAuthority) noteError(err error) {
	if err == nil {
		return
	}
	if errors.Is(err, lease.ErrFenced) || errors.Is(err, lease.ErrOutcomeUnknown) {
		d.lost.Store(true)
	}
}

// NewWithDirectConfig creates an adapter whose lease lifecycle is backed by an
// already-elected LeadershipBackend. Direct mode is mutually exclusive with
// Config.Admission and requires a CardSource.
func NewWithDirectConfig(cfg Config) (*Plugin, error) {
	if cfg.Direct == nil {
		return nil, fmt.Errorf("%w: Direct is required", ErrDirectConfig)
	}
	if cfg.Admission != nil {
		return nil, fmt.Errorf("%w: Direct and Admission are mutually exclusive", ErrDirectConfig)
	}
	if cfg.Cards == nil {
		return nil, fmt.Errorf("%w: Cards is required in direct mode", ErrDirectConfig)
	}
	direct := *cfg.Direct
	if direct.Backend == nil {
		return nil, fmt.Errorf("%w: Backend is required", ErrDirectConfig)
	}
	if strings.TrimSpace(direct.Caller) == "" {
		return nil, fmt.Errorf("%w: Caller is required", ErrDirectConfig)
	}
	cfg.Direct = nil
	p := newPluginWithMode(cfg, true, false)
	if p.initErr != nil {
		return nil, p.initErr
	}
	authority, err := newDirectAuthority(direct.Backend, direct.Caller, false)
	if err != nil {
		return nil, err
	}
	p.direct = authority
	return p, nil
}

// NewActiveWithDirectConfig creates an active-contract direct-mode adapter.
// It enforces the same freshness, trusted card source, fresh activation, and
// single-authority rules as the active local/remote entries, and opens the
// direct store under the permanent strict terminal-evidence policy.
func NewActiveWithDirectConfig(cfg Config) (*Plugin, error) {
	if cfg.Direct == nil {
		return nil, fmt.Errorf("%w: Direct is required", ErrDirectConfig)
	}
	if cfg.Admission != nil {
		return nil, fmt.Errorf("%w: Direct and Admission are mutually exclusive", ErrDirectConfig)
	}
	if cfg.Cards == nil {
		return nil, fmt.Errorf("%w: Cards is required in direct mode", ErrDirectConfig)
	}
	direct := *cfg.Direct
	if direct.Backend == nil {
		return nil, fmt.Errorf("%w: Backend is required", ErrDirectConfig)
	}
	if strings.TrimSpace(direct.Caller) == "" {
		return nil, fmt.Errorf("%w: Caller is required", ErrDirectConfig)
	}
	if err := ValidateActiveConfig(cfg); err != nil {
		return nil, err
	}
	cfg.Direct = nil
	cfg.RequireFreshness = true
	cfg.RequireFreshActivation = true
	p := newPluginWithMode(cfg, true, true)
	if p.initErr != nil {
		return nil, p.initErr
	}
	authority, err := newDirectAuthority(direct.Backend, direct.Caller, true)
	if err != nil {
		return nil, err
	}
	p.direct = authority
	return p, nil
}

func (p *Plugin) directAuthorityError() error {
	if p.direct == nil {
		return ErrDirectConfig
	}
	return p.direct.check()
}

func findCard(cards []model.Card, id string) (model.Card, bool) {
	for _, card := range cards {
		if card.ID == id {
			return card, true
		}
	}
	return model.Card{}, false
}

func (p *Plugin) directReserve(pod model.Pod, placement model.Placement, requestID string, card model.Card, nowMillis int64) (model.Lease, bool, error) {
	if err := p.directAuthorityError(); err != nil {
		return model.Lease{}, false, err
	}
	if card.ID != placement.CardID {
		return model.Lease{}, false, fmt.Errorf("%w: card %q does not match placement card %q", lease.ErrCapacity, card.ID, placement.CardID)
	}
	if p.ownership != nil {
		if err := p.ownership.Check(card, cardownership.CardOwnerLease); err != nil {
			return model.Lease{}, false, fmt.Errorf("%w: node %q card %q: %v", errCardOwnership, placement.Node, placement.CardID, err)
		}
	}
	opts := lease.CreateOptions{
		RequestID: requestID,
		Caller:    p.direct.caller,
		Now:       p.nowMillis,
		CheckAt: func(leases []model.Lease, commitNow int64) error {
			if commitNow < 0 {
				return fmt.Errorf("kubescheduler: negative commit timestamp")
			}
			effective := admission.EffectiveCard(card, leases)
			gate := p.gate(commitNow)
			if decision := gate.Check(pod, effective); !decision.Admit {
				return fmt.Errorf("%w: gate: %s", errDirectInfeasible, decision.Reason)
			}
			if fit := (feasibility.Checker{FormPolicy: p.formPolicy}).Check(pod, effective); !fit.Admit {
				return fmt.Errorf("%w: feasibility: %s", errDirectInfeasible, fit.Reason)
			}
			return nil
		},
	}
	created, replayed, err := p.direct.store.ReserveWithOptions(pod, placement, card, nowMillis, opts)
	if err != nil {
		if errors.Is(err, lease.ErrOutcomeUnknown) {
			existing, found, lookupErr := p.direct.store.LookupCreate(pod, placement, true, lease.CreateOptions{
				RequestID: requestID,
				Caller:    p.direct.caller,
			})
			if lookupErr == nil && found {
				return existing, true, nil
			}
			p.direct.lost.Store(true)
			return model.Lease{}, false, fmt.Errorf("%w: %v", ErrDirectAuthorityLost, err)
		}
		p.direct.noteError(err)
		return model.Lease{}, false, err
	}
	return created, replayed, nil
}

func directUnschedulable(err error) bool {
	return errors.Is(err, lease.ErrCapacity) || errors.Is(err, lease.ErrConflict) ||
		errors.Is(err, errDirectInfeasible) || errors.Is(err, errCardOwnership)
}

func (p *Plugin) directReserveForPlacement(pod model.Pod, placement model.Placement, requestID string) (model.Lease, bool, error) {
	card, err := p.cardForPlacement(placement)
	if err != nil {
		return model.Lease{}, false, err
	}
	return p.directReserve(pod, placement, requestID, card, p.nowMillis())
}

func (p *Plugin) completeDirectReserve(state framework.CycleState, pod model.Pod, placement model.Placement, requestID string) *framework.Status {
	created, _, err := p.directReserveForPlacement(pod, placement, requestID)
	if err != nil {
		if directUnschedulable(err) {
			return framework.NewStatus(framework.Unschedulable, err.Error())
		}
		return framework.NewStatus(framework.Error, err.Error())
	}
	if state != nil {
		state.Write(stateKey, &cycleData{LeaseID: created.ID, Placement: placement, RequestID: requestID})
	}
	if created.State == model.LeasePending || created.State == model.LeaseActive {
		if created.PodID == "" {
			created.PodID = pod.ID
		}
		p.trackRemotePending(created)
	}
	p.invalidateHydration(placement.Node)
	return framework.NewStatus(framework.Success)
}

func (p *Plugin) directCheckReserved(leaseID string) *framework.Status {
	if err := p.directAuthorityError(); err != nil {
		return framework.NewStatus(framework.Error, err.Error())
	}
	snap, err := p.direct.store.Snapshot()
	if err != nil {
		p.direct.noteError(err)
		return framework.NewStatus(framework.Error, err.Error())
	}
	for _, existing := range snap.Leases {
		if existing.ID != leaseID {
			continue
		}
		if existing.State == model.LeasePending || existing.State == model.LeaseActive {
			return framework.NewStatus(framework.Success)
		}
		return framework.NewStatus(framework.Error, fmt.Sprintf("kubescheduler: lease %q is %s", leaseID, existing.State))
	}
	return framework.NewStatus(framework.Error, fmt.Sprintf("kubescheduler: lease %q is missing", leaseID))
}

// directReconcileTransition resolves an ambiguous compare-and-swap outcome by
// reloading authoritative state. A matching transition key confirms commit; a
// state still compatible with an unapplied transition returns the original
// error without latching so the caller can retry with the same key. Anything
// else latches authority lost and refuses further mutations.
func (p *Plugin) directReconcileTransition(leaseID, requestID, kind string, target model.LeaseState, cause error) (model.Lease, error) {
	snap, err := p.direct.store.Snapshot()
	if err != nil {
		p.direct.lost.Store(true)
		return model.Lease{}, fmt.Errorf("%w: %v (reconcile %s: %v)", ErrDirectAuthorityLost, cause, kind, err)
	}
	for _, existing := range snap.Leases {
		if existing.ID != leaseID {
			continue
		}
		if existing.LastTransition == kind && existing.LastTransitionRequestID == requestID {
			if existing.State == target {
				return existing, nil
			}
			break
		}
		switch kind {
		case "activate":
			if existing.State == model.LeasePending {
				return model.Lease{}, cause
			}
		case "abort":
			if existing.State == model.LeasePending || existing.State == model.LeaseActive {
				return model.Lease{}, cause
			}
		case "complete":
			if existing.State == model.LeaseActive {
				return model.Lease{}, cause
			}
		}
		break
	}
	p.direct.lost.Store(true)
	return model.Lease{}, fmt.Errorf("%w: %v (lease %q reconcile state not found)", ErrDirectAuthorityLost, cause, leaseID)
}

func (p *Plugin) directActivate(leaseID, requestID string) (model.Lease, error) {
	if err := p.directAuthorityError(); err != nil {
		return model.Lease{}, err
	}
	activated, _, err := p.direct.store.ActivateWithOptions(leaseID, p.nowMillis(), lease.TransitionOptions{
		RequestID: requestID,
		Caller:    p.direct.caller,
	})
	if err != nil {
		if errors.Is(err, lease.ErrOutcomeUnknown) {
			return p.directReconcileTransition(leaseID, requestID, "activate", model.LeaseActive, err)
		}
		p.direct.noteError(err)
		return model.Lease{}, err
	}
	return activated, nil
}

func (p *Plugin) directAbort(leaseID, requestID string) (model.Lease, error) {
	if err := p.directAuthorityError(); err != nil {
		return model.Lease{}, err
	}
	aborted, _, err := p.direct.store.AbortWithOptions(leaseID, p.nowMillis(), lease.TransitionOptions{
		RequestID: requestID,
		Caller:    p.direct.caller,
	})
	if err != nil {
		if errors.Is(err, lease.ErrOutcomeUnknown) {
			return p.directReconcileTransition(leaseID, requestID, "abort", model.LeaseFailed, err)
		}
		p.direct.noteError(err)
		return model.Lease{}, err
	}
	return aborted, nil
}

func (p *Plugin) directVerifyActive(leaseID string) error {
	if err := p.directAuthorityError(); err != nil {
		return err
	}
	snap, err := p.direct.store.Snapshot()
	if err != nil {
		p.direct.noteError(err)
		return err
	}
	for _, existing := range snap.Leases {
		if existing.ID == leaseID {
			if existing.State == model.LeaseActive {
				return nil
			}
			return fmt.Errorf("kubescheduler: lease %q is %s, not active", leaseID, existing.State)
		}
	}
	return fmt.Errorf("kubescheduler: lease %q is missing", leaseID)
}

// CompleteDirectLease completes a direct-mode lease after the workload ends.
// kube-scheduler has no completion hook, so an embedding controller must call
// this explicitly. An empty requestID derives a stable per-lease key; replays
// with the same key are idempotent through the Store. Under the active
// contract an active lease requires complete release evidence; use
// CompleteDirectLeaseWithEvidence for that path.
func (p *Plugin) CompleteDirectLease(leaseID, requestID string, nowMillis int64) (model.Lease, error) {
	return p.completeDirectLease(leaseID, requestID, nowMillis, nil)
}

// CompleteDirectLeaseWithEvidence completes an active direct-mode lease after
// checking complete PodGone and DeviceReleased evidence. A rejected completion
// leaves the lease unchanged.
func (p *Plugin) CompleteDirectLeaseWithEvidence(leaseID, requestID string, nowMillis int64, evidence lease.TerminalEvidence) (model.Lease, error) {
	return p.completeDirectLease(leaseID, requestID, nowMillis, &evidence)
}

func (p *Plugin) completeDirectLease(leaseID, requestID string, nowMillis int64, evidence *lease.TerminalEvidence) (model.Lease, error) {
	if p.direct == nil {
		return model.Lease{}, ErrDirectConfig
	}
	if err := p.directAuthorityError(); err != nil {
		return model.Lease{}, err
	}
	if requestID == "" {
		requestID = transitionRequestIDFor("complete", leaseID)
	}
	opts := lease.TransitionOptions{
		RequestID: requestID,
		Caller:    p.direct.caller,
	}
	if evidence != nil {
		opts.RequireEvidence = true
		opts.Evidence = evidence
	}
	completed, _, err := p.direct.store.CompleteWithOptions(leaseID, nowMillis, opts)
	if err != nil {
		if errors.Is(err, lease.ErrOutcomeUnknown) {
			reconciled, recErr := p.directReconcileTransition(leaseID, requestID, "complete", model.LeaseReleased, err)
			if recErr != nil {
				return model.Lease{}, recErr
			}
			p.clearRemotePending(leaseID)
			p.invalidateHydration(reconciled.Placement.Node)
			return reconciled, nil
		}
		p.direct.noteError(err)
		return model.Lease{}, err
	}
	p.clearRemotePending(leaseID)
	p.invalidateHydration(completed.Placement.Node)
	return completed, nil
}

// ReclaimDirectLeases runs fenced fixed-window reclaim for direct-mode leases.
// The embedding process owns the reclaim ticker and must stop it when Done
// closes; kube-scheduler itself has no reclaim hook.
func (p *Plugin) ReclaimDirectLeases(nowMillis, idleAfterMillis int64) ([]model.Lease, error) {
	if p.direct == nil {
		return nil, ErrDirectConfig
	}
	if err := p.directAuthorityError(); err != nil {
		return nil, err
	}
	if nowMillis < 0 || idleAfterMillis < 0 {
		return nil, fmt.Errorf("kubescheduler: negative reclaim input")
	}
	expired, err := p.direct.store.Reclaim(nowMillis, idleAfterMillis)
	if err != nil {
		p.direct.noteError(err)
		return nil, err
	}
	for _, l := range expired {
		p.clearRemotePending(l.ID)
		p.invalidateHydration(l.Placement.Node)
	}
	return expired, nil
}
