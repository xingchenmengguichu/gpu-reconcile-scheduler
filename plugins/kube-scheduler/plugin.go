//go:build k8s

// Package kubescheduler is the kube-scheduler framework adapter.
//
// The build tag keeps the core module dependency-free. The adapter converts
// Kubernetes Pod/NodeInfo values to the shared model and delegates the
// lifecycle to pkg/plugin. Card telemetry enters through an explicit
// CardSource; a missing source fails closed for GPU pods instead of treating
// the node as CPU-only.
package kubescheduler

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	v1 "k8s.io/api/core/v1"
	"k8s.io/kube-scheduler/framework"

	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/plugin"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

// PluginName is the framework plugin name.
const PluginName = "GpuReconcileScheduler"

const (
	stateKey    framework.StateKey = PluginName + "/lease"
	podStateKey framework.StateKey = PluginName + "/pod"

	defaultRemoteLifecycleTimeout = 5 * time.Second
)

var defaultWeights = scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}

// ErrRemoteAdmissionLeases reports a local-only lease lifecycle call made while
// Config.Admission delegates lease ownership to the HTTP admission service.
var ErrRemoteAdmissionLeases = errors.New("kubescheduler: lease lifecycle is delegated to Config.Admission")

// errCardOwnership marks a node or placement rejected because the card is not
// assigned to owner "lease" in the configured ownership manifest.
var errCardOwnership = errors.New("kubescheduler: card_ownership")

// errRemoteProtocol marks a remote admission response that violates the lease
// lifecycle contract. It is always returned as a framework.Error, never as a
// scheduling rejection.
var errRemoteProtocol = errors.New("kubescheduler: remote admission protocol violation")

// Config configures the adapter. The clock defaults to time.Now, weights
// default to the reference weights, and a nil CardSource makes GPU pods fail
// closed. MarginMiB defaults to zero. MaxAgeMillis must be positive unless
// DisableFreshnessCheck is explicitly set: a zero MaxAgeMillis disables the
// telemetry age check in reconcile.Gate, so silently accepting the zero value
// would admit arbitrarily old measurements. Negative MarginMiB or
// MaxAgeMillis values fail closed at construction.
type Config struct {
	MarginMiB    int64
	MaxAgeMillis int64
	// DeclaredMaxAgeMillis enables the opt-in declared-channel freshness check
	// in reconcile.Gate. Zero (default) disables it and preserves legacy results.
	DeclaredMaxAgeMillis int64
	// DisableFreshnessCheck explicitly opts out of the telemetry freshness age
	// check while preserving the stale flag and future-timestamp checks. It is
	// the only way to configure MaxAgeMillis == 0; leave it false and set a
	// positive MaxAgeMillis for normal scheduling.
	DisableFreshnessCheck bool
	// AllowNoMaxAge is an explicit unsafe opt-out that also permits
	// MaxAgeMillis == 0. It has no effect when MaxAgeMillis is positive.
	AllowNoMaxAge bool
	// RequireFreshness opts into strict freshness validation: decision hooks
	// fail closed when the decision clock is missing or non-positive.
	RequireFreshness bool
	// RequireFreshActivation opts into revalidating a pending lease against
	// the CardSource, gate, and feasibility checker at PreBind/activation time
	// in local and direct modes. It requires Cards. Stale, future, declared-
	// stale, measured-shortfall, or infeasible cards reject activation and
	// leave the pending lease unchanged. Default false preserves legacy
	// behavior. Remote admission mode applies its own RequireFreshActivation.
	RequireFreshActivation bool
	// RequireActivationWindow opts into rejecting activation at or after the
	// lease scheduled or hard end in local and direct modes (direct mode passes
	// TransitionOptions.EnforceActivationWindow). Default false preserves
	// legacy activation timing.
	RequireActivationWindow bool
	// RequireSliceAccounting opts into the measured-slice fail-closed check in
	// reconcile.Gate. Default false preserves legacy behavior.
	RequireSliceAccounting bool
	Cards                  CardSource
	Now                    func() time.Time
	BindFunc               plugin.BindFunc
	Weights                scoring.Weights
	// Admission optionally delegates Reserve/PreBind/Unreserve lease ownership
	// to the single-writer admission service. Nil keeps the in-process manager.
	Admission AdmissionClient
	// Direct optionally delegates lease ownership to an external transactional
	// store. Use NewWithDirectConfig; Direct and Admission are mutually exclusive.
	Direct *DirectConfig
	// Topology, TopologyFile, FragmentationWeight, and TopologyWeight opt into
	// the deterministic fragmentation/topology scoring policy for Score and
	// Reserve selection. Set at most one of Topology and TopologyFile. When both
	// weights are zero the legacy scoring.Scorer path is used exactly; positive
	// weights without a valid topology fail closed.
	Topology            *topology.Topology
	TopologyFile        string
	FragmentationWeight float64
	TopologyWeight      float64
	// HydrateLeases opts into refreshing pending/active lease summaries for a
	// node before Filter/Score/Reserve capacity overlay. It is disabled by
	// default, making no refresh calls and leaving legacy behavior unchanged.
	// In remote mode Admission must implement LiveLeaseSource; in direct mode
	// the authoritative store snapshot is read without HTTP. Local mode does
	// not support hydration.
	HydrateLeases bool
	// LeaseRefresh is how long a per-node hydrated live-lease snapshot is reused
	// before refreshing. Zero uses defaultLeaseRefresh when HydrateLeases is
	// enabled; negative values are rejected. It is ignored when HydrateLeases
	// is false.
	LeaseRefresh time.Duration
	// FormPolicy optionally enforces model.Card.Form. Zero and legacy preserve
	// existing aggregate behavior; strict enforces exclusive full-card
	// whole/vgpu leases and fails closed on empty/unknown forms.
	FormPolicy feasibility.FormPolicy
	// Ownership optionally enforces a static card ownership manifest. Node
	// card selection, Filter, Score, and local/direct/remote Reserve consider
	// only cards owned by "lease" with matching node/card_id/UUID/PCI identity;
	// a node with no lease-owned card is unschedulable before any lease
	// mutation. Remote admission remains authoritative for its own creates and
	// idempotent replays. Nil preserves legacy behavior. It is a static
	// configuration agreement, not a shared atomic occupancy authority.
	Ownership *cardownership.Policy
}

// cycleData is stored in the framework CycleState between Filter/Reserve and
// PreBind/Unreserve/Bind.
type cycleData struct {
	LeaseID   string
	Placement model.Placement
	// RequestID is the bounded create attempt key written before a remote
	// Reserve call so a same-cycle transport retry replays the same attempt.
	RequestID string
	// ActivateRequestID is the transition key written before a remote PreBind
	// activation so a retry after a lost response or 409 replays it.
	ActivateRequestID string
	// AbortRequestID is the transition key written before a remote abort so a
	// retry after a lost response or 409 replays the same abort.
	AbortRequestID string
}

// Clone implements framework.StateData.
func (d *cycleData) Clone() framework.StateData {
	if d == nil {
		return nil
	}
	copied := *d
	return &copied
}

// podState caches the converted pod for the scheduling cycle. PreFilter writes
// it once; Filter, Score, and Reserve read it instead of reconverting v1.Pod.
// unmanaged marks a DRA-claim pod that this lease adapter does not own: every
// hook passes it through without creating or mutating a lease, leaving the DRA
// scheduler and driver to handle its device claims.
type podState struct {
	pod       model.Pod
	unmanaged bool
}

// Clone implements framework.StateData.
func (s *podState) Clone() framework.StateData {
	if s == nil {
		return nil
	}
	copied := *s
	return &copied
}

// Plugin implements the kube-scheduler framework hooks over the shared
// pkg/plugin lifecycle. Filter and Score are stateless; Reserve, PreBind,
// Unreserve, and Bind use the shared lease Manager and the CycleState lease.
type Plugin struct {
	marginMiB               int64
	maxAgeMillis            int64
	declaredMaxAgeMillis    int64
	requireFreshness        bool
	requireFreshActivation  bool
	requireActivationWindow bool
	requireSliceAccounting  bool
	cards                   CardSource
	now                     func() time.Time
	bindFunc                plugin.BindFunc
	weights                 scoring.Weights
	policyWeights           scheduling.Weights
	policyTopology          *topology.Topology
	formPolicy              feasibility.FormPolicy
	ownership               *cardownership.Policy
	leases                  *lease.Manager
	admission               AdmissionClient
	direct                  *directAuthority
	initErr                 error

	remoteTimeout   time.Duration
	remotePendingMu sync.Mutex
	remotePending   map[string]model.Lease

	hydrateLeases       bool
	leaseRefresh        time.Duration
	hydrationMu         sync.Mutex
	hydrationEntries    map[string]*liveLeaseCacheEntry
	hydrationGeneration map[string]uint64

	// localReserveMu serializes local-mode Reserve cycles. Local mode rebuilds
	// a directory from telemetry on every call, so concurrent cycles would
	// otherwise each filter against the same pre-lease capacity and oversubscribe
	// a card. It is never acquired in remote/direct mode.
	localReserveMu sync.Mutex
}

// New creates a plugin with the reconciliation margin and no card source. It
// is kept for interface conformance and CPU-only pods; use NewWithConfig for
// a card source and lifecycle wiring. Because this legacy constructor has no
// freshness parameter, it explicitly disables the age check rather than
// silently relying on the zero MaxAgeMillis value.
func New(marginMiB int64) *Plugin {
	return NewWithConfig(Config{MarginMiB: marginMiB, DisableFreshnessCheck: true})
}

// ValidateActiveConfig checks that a configuration satisfies the active
// contract: MaxAgeMillis is positive, freshness cannot be disabled with
// DisableFreshnessCheck or AllowNoMaxAge, a trusted CardSource is configured
// so fresh activation can run, and remote and direct lease ownership are not
// enabled together.
func ValidateActiveConfig(cfg Config) error {
	if cfg.MaxAgeMillis <= 0 {
		return fmt.Errorf("kubescheduler: MaxAgeMillis must be > 0 on the active contract")
	}
	if cfg.DisableFreshnessCheck {
		return fmt.Errorf("kubescheduler: DisableFreshnessCheck is not allowed on the active contract")
	}
	if cfg.AllowNoMaxAge {
		return fmt.Errorf("kubescheduler: AllowNoMaxAge is not allowed on the active contract")
	}
	if cfg.MarginMiB < 0 {
		return fmt.Errorf("kubescheduler: MarginMiB must be >= 0 on the active contract")
	}
	if cfg.DeclaredMaxAgeMillis < 0 {
		return fmt.Errorf("kubescheduler: DeclaredMaxAgeMillis must be >= 0 on the active contract")
	}
	if cfg.Cards == nil {
		return fmt.Errorf("kubescheduler: active contract requires a trusted card source for RequireFreshActivation")
	}
	if cfg.Admission != nil && cfg.Direct != nil {
		return fmt.Errorf("%w: Admission and Direct lease ownership are mutually exclusive", ErrDirectConfig)
	}
	return nil
}

// NewActiveWithConfig creates an active-contract framework adapter. The
// returned plugin always requires freshness and fresh activation, rejects any
// configuration that disables them, and uses the active lease manager so an
// active local lease cannot be reclaimed by an idle timer or completed without
// complete release evidence. Local mode (Admission and Direct both nil) is
// in-process only: its leases are not persisted across adapter restarts. Use
// Admission for one durable admission authority or NewActiveWithDirectConfig
// for a transactional backend.
func NewActiveWithConfig(cfg Config) *Plugin {
	if cfg.Direct != nil {
		p := newPluginWithMode(cfg, false, false)
		p.initErr = fmt.Errorf("%w: use NewActiveWithDirectConfig", ErrDirectConfig)
		return p
	}
	if err := ValidateActiveConfig(cfg); err != nil {
		return &Plugin{initErr: err}
	}
	cfg.RequireFreshness = true
	cfg.RequireFreshActivation = true
	return newPluginWithMode(cfg, false, true)
}

// NewWithConfig creates a configured framework adapter for the legacy
// compatibility path. Active-path callers must use NewActiveWithConfig or
// NewActiveWithDirectConfig.
func NewWithConfig(cfg Config) *Plugin {
	if cfg.Direct != nil {
		p := newPlugin(cfg)
		p.initErr = fmt.Errorf("%w: use NewWithDirectConfig", ErrDirectConfig)
		return p
	}
	return newPlugin(cfg)
}

func newPlugin(cfg Config) *Plugin {
	return newPluginWithMode(cfg, false, false)
}

func newPluginWithMode(cfg Config, directMode bool, active bool) *Plugin {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Weights == (scoring.Weights{}) {
		cfg.Weights = defaultWeights
	}
	leases := lease.New()
	if active {
		leases = lease.NewActive()
	}
	p := &Plugin{
		marginMiB:               cfg.MarginMiB,
		maxAgeMillis:            cfg.MaxAgeMillis,
		declaredMaxAgeMillis:    cfg.DeclaredMaxAgeMillis,
		requireFreshness:        cfg.RequireFreshness,
		requireFreshActivation:  cfg.RequireFreshActivation,
		requireActivationWindow: cfg.RequireActivationWindow,
		requireSliceAccounting:  cfg.RequireSliceAccounting,
		cards:                   cfg.Cards,
		now:                     cfg.Now,
		bindFunc:                cfg.BindFunc,
		weights:                 cfg.Weights,
		formPolicy:              cfg.FormPolicy,
		leases:                  leases,
		admission:               cfg.Admission,
		remoteTimeout:           defaultRemoteLifecycleTimeout,
		remotePending:           make(map[string]model.Lease),
		hydrationEntries:        make(map[string]*liveLeaseCacheEntry),
		hydrationGeneration:     make(map[string]uint64),
	}
	if err := cfg.FormPolicy.Validate(); err != nil {
		p.initErr = fmt.Errorf("kubescheduler: form policy: %w", err)
	}
	if cfg.Ownership != nil {
		if err := cfg.Ownership.Validate(); err != nil {
			if p.initErr == nil {
				p.initErr = fmt.Errorf("kubescheduler: ownership policy: %w", err)
			}
		} else {
			p.ownership = cfg.Ownership
		}
	}
	if err := p.configureHydration(cfg, directMode); err != nil && p.initErr == nil {
		p.initErr = err
	}
	if err := p.configureScoringPolicy(cfg); err != nil && p.initErr == nil {
		p.initErr = err
	}
	if err := p.validateGateConfig(cfg); err != nil && p.initErr == nil {
		p.initErr = err
	}
	return p
}

// validateGateConfig makes the freshness policy explicit. Zero MaxAgeMillis
// disables the age check in reconcile.Gate, so it is accepted only with the
// explicit DisableFreshnessCheck override; negative margins or ages fail
// closed as well.
func (p *Plugin) validateGateConfig(cfg Config) error {
	if cfg.MarginMiB < 0 {
		return fmt.Errorf("kubescheduler: MarginMiB must be >= 0")
	}
	if cfg.MaxAgeMillis < 0 {
		return fmt.Errorf("kubescheduler: MaxAgeMillis must be >= 0")
	}
	if cfg.DeclaredMaxAgeMillis < 0 {
		return fmt.Errorf("kubescheduler: DeclaredMaxAgeMillis must be >= 0")
	}
	if cfg.MaxAgeMillis == 0 && !cfg.DisableFreshnessCheck && !cfg.AllowNoMaxAge {
		return fmt.Errorf("kubescheduler: MaxAgeMillis must be > 0 unless DisableFreshnessCheck or AllowNoMaxAge is true")
	}
	if cfg.RequireFreshActivation && cfg.Cards == nil {
		return fmt.Errorf("kubescheduler: RequireFreshActivation requires a trusted card source")
	}
	return nil
}

func (p *Plugin) configureHydration(cfg Config, directMode bool) error {
	if cfg.LeaseRefresh < 0 {
		return fmt.Errorf("kubescheduler: LeaseRefresh must be >= 0")
	}
	if !cfg.HydrateLeases {
		return nil
	}
	p.hydrateLeases = true
	p.leaseRefresh = cfg.LeaseRefresh
	if p.leaseRefresh == 0 {
		p.leaseRefresh = defaultLeaseRefresh
	}
	switch {
	case cfg.Admission != nil:
		if _, ok := cfg.Admission.(LiveLeaseSource); !ok {
			return fmt.Errorf("kubescheduler: HydrateLeases requires Admission to implement LiveLeaseSource")
		}
	case directMode:
		// Direct mode hydrates from the authoritative store snapshot.
	default:
		return fmt.Errorf("kubescheduler: HydrateLeases requires Admission or Direct mode")
	}
	return nil
}

// configureScoringPolicy resolves and validates the opt-in topology policy.
// Zero weights with no topology leave the plugin on the legacy scoring path.
func (p *Plugin) configureScoringPolicy(cfg Config) error {
	if cfg.Topology != nil && cfg.TopologyFile != "" {
		return fmt.Errorf("kubescheduler: set only one of Topology and TopologyFile")
	}
	var topo *topology.Topology
	if cfg.Topology != nil {
		if !cfg.Topology.Valid() {
			return fmt.Errorf("kubescheduler: topology is invalid")
		}
		topo = cfg.Topology
	}
	if cfg.TopologyFile != "" {
		spec, err := topology.LoadSpec(cfg.TopologyFile)
		if err != nil {
			return fmt.Errorf("kubescheduler: topology file: %w", err)
		}
		loaded, err := topology.New(spec)
		if err != nil {
			return fmt.Errorf("kubescheduler: topology file: %w", err)
		}
		topo = loaded
	}
	weights := scheduling.Weights{
		Fragmentation: cfg.FragmentationWeight,
		Topology:      cfg.TopologyWeight,
	}
	if err := weights.Validate(); err != nil {
		return fmt.Errorf("kubescheduler: topology policy: %w", err)
	}
	if weights.Enabled() && (topo == nil || !topo.Valid()) {
		return fmt.Errorf("kubescheduler: topology is required when fragmentation or topology weight is positive")
	}
	p.policyWeights = weights
	p.policyTopology = topo
	return nil
}

func (p *Plugin) policyEnabled() bool { return p.policyWeights.Enabled() }

// policyInventory builds the complete cluster card inventory required by the
// topology/fragmentation policy. The current node's cards are replaced with
// their effective (lease-overlaid) values, other nodes come from the optional
// ClusterCardSource, and ownership filtering keeps only lease-owned cards when
// a manifest is active. A CardSource without AllCards fails closed instead of
// silently scoring against the node-local subset.
func (p *Plugin) policyInventory(nodeName string, effective []model.Card) ([]model.Card, error) {
	cluster, ok := p.cards.(ClusterCardSource)
	if !ok {
		return nil, fmt.Errorf("kubescheduler: topology policy requires a CardSource implementing AllCards (got %T)", p.cards)
	}
	all, err := cluster.AllCards()
	if err != nil {
		return nil, fmt.Errorf("kubescheduler: cluster inventory: %w", err)
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("kubescheduler: cluster inventory is empty")
	}
	if err := model.ValidateCardIdentities(all); err != nil {
		return nil, fmt.Errorf("kubescheduler: cluster inventory: %w", err)
	}
	if p.ownership != nil {
		all = p.ownership.Filter(all, cardownership.CardOwnerLease)
		if len(all) == 0 {
			return nil, fmt.Errorf("%w: cluster inventory has no lease-owned cards", errCardOwnership)
		}
	}
	effectiveIDs := make(map[string]struct{}, len(effective))
	for _, card := range effective {
		if card.ID == "" {
			return nil, fmt.Errorf("kubescheduler: effective card has no id")
		}
		effectiveIDs[card.ID] = struct{}{}
	}
	merged := make([]model.Card, 0, len(all)+len(effective))
	for _, card := range all {
		if _, replaced := effectiveIDs[card.ID]; replaced {
			continue
		}
		if card.Node == nodeName {
			continue
		}
		merged = append(merged, card)
	}
	merged = append(merged, effective...)
	if err := model.ValidateCardIdentities(merged); err != nil {
		return nil, fmt.Errorf("kubescheduler: merged cluster inventory: %w", err)
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Node != merged[j].Node {
			return merged[i].Node < merged[j].Node
		}
		return merged[i].ID < merged[j].ID
	})
	return merged, nil
}

func (p *Plugin) scoringPolicy() scheduling.Policy {
	return scheduling.Policy{
		Base:       scoring.Scorer{Weights: p.weights, FormPolicy: p.formPolicy},
		Weights:    p.policyWeights,
		Topology:   p.policyTopology,
		FormPolicy: p.formPolicy,
	}
}

// remoteLifecycleContext returns an independent bounded context for remote
// rollback work that must finish even when the scheduling caller is canceled.
func (p *Plugin) remoteLifecycleContext() (context.Context, context.CancelFunc) {
	timeout := p.remoteTimeout
	if timeout <= 0 {
		timeout = defaultRemoteLifecycleTimeout
	}
	return context.WithTimeout(context.Background(), timeout)
}

// Name returns the plugin name.
func (p *Plugin) Name() string { return PluginName }

func (p *Plugin) nowMillis() int64 { return p.now().UnixMilli() }

func (p *Plugin) strictClockError(nowMillis int64) error {
	if nowMillis < 0 {
		return fmt.Errorf("kubescheduler: clock returned a negative timestamp")
	}
	if p.requireFreshness && nowMillis <= 0 {
		return fmt.Errorf("kubescheduler: strict freshness requires a positive decision clock")
	}
	return nil
}

func (p *Plugin) gate(nowMillis int64) reconcile.Gate {
	return reconcile.Gate{
		MarginMiB:              p.marginMiB,
		MaxAgeMillis:           p.maxAgeMillis,
		DeclaredMaxAgeMillis:   p.declaredMaxAgeMillis,
		NowMillis:              nowMillis,
		RequireSliceAccounting: p.requireSliceAccounting,
	}
}

// activationLeaseContext returns the pending lease being activated and the
// other authoritative leases used for effective-card capacity overlay. Direct
// mode reads the transactional store snapshot; local mode reads the in-memory
// manager. found is false when the lease is absent; callers let the activation
// mutation report that contract error themselves.
func (p *Plugin) activationLeaseContext(leaseID string) (model.Lease, []model.Lease, bool, error) {
	if p.direct != nil {
		snap, err := p.direct.store.Snapshot()
		if err != nil {
			return model.Lease{}, nil, false, err
		}
		for _, current := range snap.Leases {
			if current.ID != leaseID {
				continue
			}
			others := make([]model.Lease, 0, len(snap.Leases)-1)
			for _, other := range snap.Leases {
				if other.ID != leaseID {
					others = append(others, other)
				}
			}
			return current, others, true, nil
		}
		return model.Lease{}, nil, false, nil
	}
	current, ok := p.leases.Get(leaseID)
	if !ok {
		return model.Lease{}, nil, false, nil
	}
	all := p.leases.List()
	others := make([]model.Lease, 0, len(all))
	for _, other := range all {
		if other.ID != leaseID {
			others = append(others, other)
		}
	}
	return current, others, true, nil
}

// revalidateActivation re-reads the trusted CardSource and re-runs the gate and
// feasibility checker against the effective card at activation time. Pending
// replay or non-pending leases are skipped so request-key replay semantics
// are unchanged; the activating lease itself is excluded from the overlay.
func (p *Plugin) revalidateActivation(leaseID, requestID string, pod model.Pod, placement model.Placement, nowMillis int64) error {
	current, others, found, err := p.activationLeaseContext(leaseID)
	if err != nil {
		return fmt.Errorf("kubescheduler: activation revalidation: %w", err)
	}
	if !found || current.State != model.LeasePending {
		return nil
	}
	if requestID != "" && current.LastTransition == "activate" && current.LastTransitionRequestID == requestID {
		return nil
	}
	if placement.Node == "" || placement.CardID == "" {
		return fmt.Errorf("kubescheduler: activation: placement is incomplete")
	}
	card, err := p.cardForPlacement(placement)
	if err != nil {
		return fmt.Errorf("kubescheduler: activation: %w", err)
	}
	effective := lease.EffectiveCard(card, others)
	if decision := p.gate(nowMillis).Check(pod, effective); !decision.Admit {
		return fmt.Errorf("kubescheduler: activation: gate: %s", decision.Reason)
	}
	if fit := (feasibility.Checker{FormPolicy: p.formPolicy}).Check(pod, effective); !fit.Admit {
		return fmt.Errorf("kubescheduler: activation: feasibility: %s", fit.Reason)
	}
	return nil
}

// revalidateRemoteActivation applies the local trusted CardSource to the gate
// and feasibility check before a remote activation call. The admission service
// remains the lease/capacity authority; this check closes the stale-card
// window on the adapter side when the peer does not enforce fresh activation.
func (p *Plugin) revalidateRemoteActivation(pod model.Pod, placement model.Placement, nowMillis int64) error {
	if placement.Node == "" || placement.CardID == "" {
		return fmt.Errorf("kubescheduler: activation: placement is incomplete")
	}
	card, err := p.cardForPlacement(placement)
	if err != nil {
		return fmt.Errorf("kubescheduler: activation: %w", err)
	}
	if decision := p.gate(nowMillis).Check(pod, card); !decision.Admit {
		return fmt.Errorf("kubescheduler: activation: gate: %s", decision.Reason)
	}
	if fit := (feasibility.Checker{FormPolicy: p.formPolicy}).Check(pod, card); !fit.Admit {
		return fmt.Errorf("kubescheduler: activation: feasibility: %s", fit.Reason)
	}
	return nil
}

// checkLocalActivationWindow mirrors the store's activation-window contract for
// local in-memory leases when RequireActivationWindow is enabled.
func (p *Plugin) checkLocalActivationWindow(leaseID string, nowMillis int64) error {
	current, ok := p.leases.Get(leaseID)
	if !ok || current.State != model.LeasePending {
		return nil
	}
	if current.ScheduledStartMillis > 0 && nowMillis < current.ScheduledStartMillis {
		return fmt.Errorf("%w: lease %q scheduled start %d, now %d", lease.ErrBeforeWindow, leaseID, current.ScheduledStartMillis, nowMillis)
	}
	if current.ScheduledEndMillis > 0 && nowMillis >= current.ScheduledEndMillis {
		return fmt.Errorf("%w: lease %q scheduled end %d, now %d", lease.ErrAfterWindow, leaseID, current.ScheduledEndMillis, nowMillis)
	}
	if current.HardEndMillis > 0 && nowMillis >= current.HardEndMillis {
		return fmt.Errorf("%w: lease %q hard end %d, now %d", lease.ErrAfterWindow, leaseID, current.HardEndMillis, nowMillis)
	}
	return nil
}

// activateDirectLease activates a pending direct-mode lease, forwarding the
// opt-in activation-window flag to the transactional store. The default path
// calls the existing directActivate without changing its behavior.
func (p *Plugin) activateDirectLease(leaseID, requestID string, enforceActivationWindow bool) (model.Lease, error) {
	if !enforceActivationWindow {
		return p.directActivate(leaseID, requestID)
	}
	if err := p.directAuthorityError(); err != nil {
		return model.Lease{}, err
	}
	activated, _, err := p.direct.store.ActivateWithOptions(leaseID, p.nowMillis(), lease.TransitionOptions{
		RequestID:               requestID,
		Caller:                  p.direct.caller,
		EnforceActivationWindow: true,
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

func (p *Plugin) allNodeCards(nodeName string) ([]model.Card, error) {
	if p.cards == nil {
		return nil, fmt.Errorf("kubescheduler: no card source configured for node %q", nodeName)
	}
	cards, err := p.cards.NodeCards(nodeName)
	if err != nil {
		return nil, err
	}
	if len(cards) == 0 {
		return nil, fmt.Errorf("kubescheduler: node %q has no cards", nodeName)
	}
	return cards, nil
}

// nodeCards returns the cards on nodeName eligible for lease decisions. When
// an ownership policy is active only cards assigned to "lease" with matching
// identity are returned; a node left with no eligible cards fails closed.
func (p *Plugin) nodeCards(nodeName string) ([]model.Card, error) {
	cards, err := p.allNodeCards(nodeName)
	if err != nil {
		return nil, err
	}
	if p.ownership == nil {
		return cards, nil
	}
	if err := model.ValidateCardIdentities(cards); err != nil {
		return nil, fmt.Errorf("kubescheduler: node %q: %w", nodeName, err)
	}
	allowed := make([]model.Card, 0, len(cards))
	var firstRejection error
	for _, card := range cards {
		if err := p.ownership.Check(card, cardownership.CardOwnerLease); err != nil {
			if firstRejection == nil {
				firstRejection = err
			}
			continue
		}
		allowed = append(allowed, card)
	}
	if len(allowed) == 0 {
		if firstRejection != nil {
			return nil, fmt.Errorf("%w: node %q has no lease-owned cards: %v", errCardOwnership, nodeName, firstRejection)
		}
		return nil, fmt.Errorf("%w: node %q has no lease-owned cards", errCardOwnership, nodeName)
	}
	return allowed, nil
}

// cardForPlacement resolves a placement against the node's published cards and
// enforces ownership before a direct-mode reserve can mutate the store.
func (p *Plugin) cardForPlacement(placement model.Placement) (model.Card, error) {
	if placement.Node == "" || placement.CardID == "" {
		return model.Card{}, fmt.Errorf("kubescheduler: placement is missing a node or card id")
	}
	cards, err := p.allNodeCards(placement.Node)
	if err != nil {
		return model.Card{}, err
	}
	card, ok := findCard(cards, placement.CardID)
	if !ok {
		return model.Card{}, fmt.Errorf("kubescheduler: card %q not found on node %q", placement.CardID, placement.Node)
	}
	if p.ownership != nil {
		if err := model.ValidateCardIdentities(cards); err != nil {
			return model.Card{}, fmt.Errorf("kubescheduler: node %q: %w", placement.Node, err)
		}
		if err := p.ownership.Check(card, cardownership.CardOwnerLease); err != nil {
			return model.Card{}, fmt.Errorf("%w: node %q card %q: %v", errCardOwnership, placement.Node, placement.CardID, err)
		}
	}
	return card, nil
}

// effectiveCardsContext subtracts live leases that are not yet reflected in
// the telemetry snapshot. Pending leases always need overlay; an active lease
// is already reflected when it started before the card sample and otherwise
// must be subtracted from the snapshot's free capacity. Local, remotePending,
// and optionally hydrated leases are merged and deduplicated by lease ID
// through this single point.
func (p *Plugin) effectiveCardsContext(ctx context.Context, nodeName string, cards []model.Card) ([]model.Card, error) {
	dir, err := directory.NewChecked(cards)
	if err != nil {
		return nil, fmt.Errorf("kubescheduler: node %q invalid card snapshot: %w", nodeName, err)
	}
	cardByID := make(map[string]model.Card, len(cards))
	for _, card := range cards {
		cardByID[card.ID] = card
	}
	var hydrated []model.Lease
	if p.hydrateLeases {
		fetched, err := p.hydratedLeases(ctx, nodeName)
		if err != nil {
			return nil, err
		}
		hydrated = fetched
	}
	for _, l := range p.mergedLiveLeases(nodeName, cardByID, hydrated) {
		if l.State != model.LeasePending && l.State != model.LeaseActive {
			continue
		}
		card, ok := cardByID[l.Placement.CardID]
		if !ok {
			return nil, fmt.Errorf("kubescheduler: live lease %q references unknown card %q on node %q", l.ID, l.Placement.CardID, nodeName)
		}
		if !lease.OverlaysCardSnapshot(l, card.MeasuredAtMillis) {
			continue
		}
		pod := model.Pod{
			ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB,
			Tenant: l.Tenant, Sensitive: l.Sensitive,
		}
		if _, ok := dir.TryBind(l.Placement.CardID, pod); !ok {
			return nil, fmt.Errorf("kubescheduler: live lease %q no longer fits node %q", l.ID, nodeName)
		}
	}
	p.pruneRemoteReflected(nodeName, cardByID)
	return dir.Snapshot().Cards, nil
}

func (p *Plugin) pruneRemoteReflected(nodeName string, cardByID map[string]model.Card) {
	p.remotePendingMu.Lock()
	removed := false
	for id, l := range p.remotePending {
		if l.State != model.LeasePending && l.State != model.LeaseActive {
			delete(p.remotePending, id)
			removed = true
			continue
		}
		if l.State != model.LeaseActive || l.Placement.Node != nodeName {
			continue
		}
		if card, ok := cardByID[l.Placement.CardID]; ok && !lease.OverlaysCardSnapshot(l, card.MeasuredAtMillis) {
			delete(p.remotePending, id)
			removed = true
		}
	}
	p.remotePendingMu.Unlock()
	if removed {
		p.invalidateHydration(nodeName)
	}
}

func (p *Plugin) trackRemotePending(l model.Lease) {
	if (p.admission == nil && p.direct == nil) || l.ID == "" || (l.State != model.LeasePending && l.State != model.LeaseActive) {
		return
	}
	p.remotePendingMu.Lock()
	if p.remotePending == nil {
		p.remotePending = make(map[string]model.Lease)
	}
	p.remotePending[l.ID] = l
	p.remotePendingMu.Unlock()
	p.invalidateHydration(l.Placement.Node)
}

func (p *Plugin) clearRemotePending(leaseID string) {
	p.remotePendingMu.Lock()
	nodeName := ""
	if l, ok := p.remotePending[leaseID]; ok {
		nodeName = l.Placement.Node
	}
	delete(p.remotePending, leaseID)
	p.remotePendingMu.Unlock()
	if nodeName != "" {
		p.invalidateHydration(nodeName)
	}
}

func (p *Plugin) remotePendingLeases() []model.Lease {
	p.remotePendingMu.Lock()
	defer p.remotePendingMu.Unlock()
	out := make([]model.Lease, 0, len(p.remotePending))
	for _, l := range p.remotePending {
		out = append(out, l)
	}
	return out
}

// remoteReserveFailureStatus maps a remote admission error to a framework
// status. Definitive rejections (capacity, conflict, gate, feasibility/form,
// ownership, invalid request, unknown card) are Unschedulable; transport,
// timeout, authentication/authorization, server, commit_uncertain, and
// protocol/response-validation errors are Error so scheduling retries or
// resolves the operational problem instead of treating it as a capacity fact.
func remoteReserveFailureStatus(err error) *framework.Status {
	if admissionclient.IsRejection(err) {
		return framework.NewStatus(framework.Unschedulable, err.Error())
	}
	return framework.NewStatus(framework.Error, err.Error())
}

func validateRemoteReserveLease(created model.Lease, pod model.Pod, placement model.Placement) error {
	if created.ID == "" {
		return fmt.Errorf("%w: reserve returned a lease with no id", errRemoteProtocol)
	}
	if created.PodID == "" || created.PodID != pod.ID {
		return fmt.Errorf("%w: reserve lease %q belongs to pod %q, want %q", errRemoteProtocol, created.ID, created.PodID, pod.ID)
	}
	if created.Placement != placement {
		return fmt.Errorf("%w: reserve lease %q placement %+v does not match requested %+v", errRemoteProtocol, created.ID, created.Placement, placement)
	}
	if created.State != model.LeasePending && created.State != model.LeaseActive {
		return fmt.Errorf("%w: reserve lease %q has unexpected state %q", errRemoteProtocol, created.ID, created.State)
	}
	if created.Slices != pod.Slices || created.MemoryMiB != pod.MemoryMiB ||
		created.Tenant != pod.Tenant || created.Sensitive != pod.Sensitive {
		return fmt.Errorf("%w: reserve lease %q resources/tenant %d slices/%d MiB/%q/sensitive=%v do not match request %d/%d/%q/%v", errRemoteProtocol, created.ID, created.Slices, created.MemoryMiB, created.Tenant, created.Sensitive, pod.Slices, pod.MemoryMiB, pod.Tenant, pod.Sensitive)
	}
	if created.StartMillis < 0 || created.EndMillis < 0 || created.LastActiveMillis < 0 ||
		created.Slices < 0 || created.MemoryMiB < 0 {
		return fmt.Errorf("%w: reserve lease %q has a negative resource or timestamp", errRemoteProtocol, created.ID)
	}
	return nil
}

func (p *Plugin) completeRemoteReserve(ctx context.Context, state framework.CycleState, pod model.Pod, placement model.Placement, requestID string) *framework.Status {
	created, err := p.admission.ReservePod(ctx, pod, placement.Node, placement.CardID, requestID)
	if err != nil {
		return remoteReserveFailureStatus(err)
	}
	if err := validateRemoteReserveLease(created, pod, placement); err != nil {
		return framework.NewStatus(framework.Error, err.Error())
	}
	if state != nil {
		state.Write(stateKey, &cycleData{LeaseID: created.ID, Placement: placement, RequestID: requestID})
	}
	p.trackRemotePending(created)
	p.invalidateHydration(placement.Node)
	return framework.NewStatus(framework.Success)
}

func (p *Plugin) newCore(cards []model.Card, nowMillis int64) *plugin.Plugin {
	dir := directory.New(cards)
	return &plugin.Plugin{
		Directory: dir,
		Executor: &execute.Executor{
			Directory: dir,
			Leases:    p.leases,
			Recorder:  &evaluate.Recorder{},
		},
		Gate:     p.gate(nowMillis),
		Checker:  feasibility.Checker{FormPolicy: p.formPolicy},
		Scorer:   scoring.Scorer{Weights: p.weights, FormPolicy: p.formPolicy},
		BindFunc: p.bindFunc,
	}
}

func nodeNameOf(nodeInfo framework.NodeInfo) (string, error) {
	if nodeInfo == nil || nodeInfo.Node() == nil {
		return "", fmt.Errorf("kubescheduler: node info is empty")
	}
	name := nodeInfo.Node().Name
	if name == "" {
		return "", fmt.Errorf("kubescheduler: node has no name")
	}
	return name, nil
}

func readCycleData(state framework.CycleState) *cycleData {
	if state == nil {
		return nil
	}
	data, err := state.Read(stateKey)
	if err != nil || data == nil {
		return nil
	}
	leaseData, ok := data.(*cycleData)
	if !ok {
		return nil
	}
	return leaseData
}

func nodeFromCycleData(state framework.CycleState) string {
	if data := readCycleData(state); data != nil {
		return data.Placement.Node
	}
	return ""
}

func podStateFor(state framework.CycleState, pod *v1.Pod) (podState, error) {
	if state != nil {
		if data, err := state.Read(podStateKey); err == nil && data != nil {
			if cached, ok := data.(*podState); ok && cached != nil {
				return *cached, nil
			}
		}
	}
	if hasResourceClaims(pod) {
		return podState{unmanaged: true}, nil
	}
	converted, err := fromKubePod(pod)
	if err != nil {
		return podState{}, err
	}
	return podState{pod: converted}, nil
}

func modelPodFor(state framework.CycleState, pod *v1.Pod) (model.Pod, error) {
	ps, err := podStateFor(state, pod)
	if err != nil {
		return model.Pod{}, err
	}
	if ps.unmanaged {
		return model.Pod{}, fmt.Errorf("kubescheduler: pod is unmanaged by the lease adapter")
	}
	return ps.pod, nil
}

// PreFilter validates the pod conversion once per scheduling cycle and caches
// the shared model for Filter, Score, and Reserve. DRA-claim pods are marked
// unmanaged and pass through every lease hook untouched. It deliberately does
// not prune nodes: card availability and freshness are per-node facts, so
// Filter reports them against each node instead of rejecting the whole pod.
func (p *Plugin) PreFilter(ctx context.Context, state framework.CycleState, pod *v1.Pod, nodes []framework.NodeInfo) (*framework.PreFilterResult, *framework.Status) {
	_ = ctx
	_ = nodes
	if p.initErr != nil {
		return nil, framework.NewStatus(framework.UnschedulableAndUnresolvable, p.initErr.Error())
	}
	if hasResourceClaims(pod) {
		if state != nil {
			state.Write(podStateKey, &podState{unmanaged: true})
		}
		return nil, framework.NewStatus(framework.Success)
	}
	modelPod, err := fromKubePod(pod)
	if err != nil {
		return nil, framework.NewStatus(framework.UnschedulableAndUnresolvable, err.Error())
	}
	if state != nil {
		state.Write(podStateKey, &podState{pod: modelPod})
	}
	return nil, framework.NewStatus(framework.Success)
}

// PreFilterExtensions returns nil: this plugin does not maintain incremental
// add/remove pod state for preemption.
func (p *Plugin) PreFilterExtensions() framework.PreFilterExtensions { return nil }

// Filter rejects nodes whose measured cards cannot satisfy a GPU pod after the
// reconciliation gate and hard feasibility checks.
func (p *Plugin) Filter(ctx context.Context, state framework.CycleState, pod *v1.Pod, nodeInfo framework.NodeInfo) *framework.Status {
	if p.initErr != nil {
		return framework.NewStatus(framework.Error, p.initErr.Error())
	}
	ps, err := podStateFor(state, pod)
	if err != nil {
		return framework.NewStatus(framework.UnschedulableAndUnresolvable, err.Error())
	}
	if ps.unmanaged {
		return framework.NewStatus(framework.Success)
	}
	modelPod := ps.pod
	if modelPod.Slices == 0 && modelPod.MemoryMiB == 0 {
		return framework.NewStatus(framework.Success)
	}
	nodeName, err := nodeNameOf(nodeInfo)
	if err != nil {
		return framework.NewStatus(framework.UnschedulableAndUnresolvable, err.Error())
	}
	cards, err := p.nodeCards(nodeName)
	if err != nil {
		return framework.NewStatus(framework.Unschedulable, err.Error())
	}
	effective, err := p.effectiveCardsContext(ctx, nodeName, cards)
	if err != nil {
		return framework.NewStatus(framework.Unschedulable, err.Error())
	}
	nowMillis := p.nowMillis()
	if err := p.strictClockError(nowMillis); err != nil {
		return framework.NewStatus(framework.Error, err.Error())
	}
	ids, reason := p.newCore(effective, nowMillis).Filter(modelPod, effective, nowMillis)
	if len(ids) == 0 {
		if reason == "" {
			reason = "no_cards"
		}
		return framework.NewStatus(framework.Unschedulable, reason)
	}
	return framework.NewStatus(framework.Success)
}

// Score ranks a node by the best feasible card score (0..100).
func (p *Plugin) Score(ctx context.Context, state framework.CycleState, pod *v1.Pod, nodeInfo framework.NodeInfo) (int64, *framework.Status) {
	if p.initErr != nil {
		return 0, framework.NewStatus(framework.Error, p.initErr.Error())
	}
	ps, err := podStateFor(state, pod)
	if err != nil {
		return 0, framework.NewStatus(framework.UnschedulableAndUnresolvable, err.Error())
	}
	if ps.unmanaged {
		return 0, framework.NewStatus(framework.Success)
	}
	modelPod := ps.pod
	if modelPod.Slices == 0 && modelPod.MemoryMiB == 0 {
		return 0, framework.NewStatus(framework.Success)
	}
	nodeName, err := nodeNameOf(nodeInfo)
	if err != nil {
		return 0, framework.NewStatus(framework.UnschedulableAndUnresolvable, err.Error())
	}
	cards, err := p.nodeCards(nodeName)
	if err != nil {
		return 0, framework.NewStatus(framework.Unschedulable, err.Error())
	}
	effective, err := p.effectiveCardsContext(ctx, nodeName, cards)
	if err != nil {
		return 0, framework.NewStatus(framework.Unschedulable, err.Error())
	}
	nowMillis := p.nowMillis()
	if err := p.strictClockError(nowMillis); err != nil {
		return 0, framework.NewStatus(framework.Error, err.Error())
	}
	core := p.newCore(effective, nowMillis)
	ids, reason := core.Filter(modelPod, effective, nowMillis)
	if len(ids) == 0 {
		if reason == "" {
			reason = "no_cards"
		}
		return 0, framework.NewStatus(framework.Unschedulable, reason)
	}
	passing := make([]model.Card, 0, len(ids))
	for _, card := range effective {
		for _, id := range ids {
			if card.ID == id {
				passing = append(passing, card)
				break
			}
		}
	}
	best := 0.0
	if p.policyEnabled() {
		inventory, err := p.policyInventory(nodeName, effective)
		if err != nil {
			return 0, framework.NewStatus(framework.Error, err.Error())
		}
		ranked, err := p.scoringPolicy().Score(scheduling.Request{
			Pod:          modelPod,
			Inventory:    inventory,
			CandidateIDs: ids,
		})
		if err != nil {
			return 0, framework.NewStatus(framework.Error, err.Error())
		}
		for _, scored := range ranked {
			if scored.Score > best {
				best = scored.Score
			}
		}
	} else {
		for _, scored := range core.Score(modelPod, passing) {
			if scored.Score > best {
				best = scored.Score
			}
		}
	}
	score := int64(math.Round(best))
	if score < 0 {
		score = 0
	}
	if score > framework.MaxNodeScore {
		score = framework.MaxNodeScore
	}
	return score, framework.NewStatus(framework.Success)
}

// ScoreExtensions returns the normalizer.
func (p *Plugin) ScoreExtensions() framework.ScoreExtensions { return p }

// NormalizeScore clamps scores into the framework 0..100 range.
func (p *Plugin) NormalizeScore(ctx context.Context, state framework.CycleState, pod *v1.Pod, scores framework.NodeScoreList) *framework.Status {
	_ = ctx
	_ = state
	_ = pod
	for i := range scores {
		if scores[i].Score < 0 {
			scores[i].Score = 0
		}
		if scores[i].Score > framework.MaxNodeScore {
			scores[i].Score = framework.MaxNodeScore
		}
	}
	return framework.NewStatus(framework.Success)
}

// Reserve selects the best feasible card on nodeName, holds its capacity with
// a pending lease, and stores the lease and placement in CycleState.
func (p *Plugin) Reserve(ctx context.Context, state framework.CycleState, pod *v1.Pod, nodeName string) *framework.Status {
	_ = ctx
	if p.initErr != nil {
		return framework.NewStatus(framework.Error, p.initErr.Error())
	}
	ps, err := podStateFor(state, pod)
	if err != nil {
		return framework.NewStatus(framework.UnschedulableAndUnresolvable, err.Error())
	}
	if ps.unmanaged {
		return framework.NewStatus(framework.Success)
	}
	modelPod := ps.pod
	if modelPod.Slices == 0 && modelPod.MemoryMiB == 0 {
		return framework.NewStatus(framework.Success)
	}
	// A framework retry within the same scheduling cycle must reuse the lease
	// already recorded in CycleState instead of creating a second pending
	// reservation. This applies to both local and remote admission ownership.
	if data := readCycleData(state); data != nil && data.Placement.Node == nodeName {
		if data.LeaseID != "" {
			if p.admission != nil {
				return framework.NewStatus(framework.Success)
			}
			if p.direct != nil {
				return p.directCheckReserved(data.LeaseID)
			}
			if existing, ok := p.leases.Get(data.LeaseID); ok && existing.State == model.LeasePending {
				return framework.NewStatus(framework.Success)
			}
		} else if data.RequestID != "" && data.Placement.CardID != "" {
			// Retry the same create attempt after a transport error with the
			// request_id already recorded in CycleState.
			if p.admission != nil {
				return p.completeRemoteReserve(ctx, state, modelPod, data.Placement, data.RequestID)
			}
			if p.direct != nil {
				return p.completeDirectReserve(state, modelPod, data.Placement, data.RequestID)
			}
		}
	}
	cards, err := p.nodeCards(nodeName)
	if err != nil {
		return framework.NewStatus(framework.Unschedulable, err.Error())
	}
	// In local mode every cycle rebuilds its own directory from telemetry, so
	// two concurrent cycles could both see the same free capacity before either
	// pending lease exists. Serialize the rebuild, filter, score, and reserve
	// critical section under a plugin-level mutex. Remote/direct modes own lease
	// commitment outside this process and must not hold this lock across their
	// network calls.
	if p.admission == nil && p.direct == nil {
		p.localReserveMu.Lock()
		defer p.localReserveMu.Unlock()
	}
	effective, err := p.effectiveCardsContext(ctx, nodeName, cards)
	if err != nil {
		return framework.NewStatus(framework.Unschedulable, err.Error())
	}
	nowMillis := p.nowMillis()
	if err := p.strictClockError(nowMillis); err != nil {
		return framework.NewStatus(framework.Error, err.Error())
	}
	core := p.newCore(effective, nowMillis)
	ids, reason := core.Filter(modelPod, effective, nowMillis)
	if len(ids) == 0 {
		if reason == "" {
			reason = "no_cards"
		}
		return framework.NewStatus(framework.Unschedulable, reason)
	}
	passing := make([]model.Card, 0, len(ids))
	for _, card := range effective {
		for _, id := range ids {
			if card.ID == id {
				passing = append(passing, card)
				break
			}
		}
	}
	var scored []plugin.ScoredCard
	if p.policyEnabled() {
		inventory, err := p.policyInventory(nodeName, effective)
		if err != nil {
			return framework.NewStatus(framework.Error, err.Error())
		}
		ranked, err := p.scoringPolicy().Score(scheduling.Request{
			Pod:          modelPod,
			Inventory:    inventory,
			CandidateIDs: ids,
		})
		if err != nil {
			return framework.NewStatus(framework.Error, err.Error())
		}
		scored = make([]plugin.ScoredCard, 0, len(ranked))
		for _, item := range ranked {
			scored = append(scored, plugin.ScoredCard{CardID: item.CardID, Score: item.Score})
		}
	} else {
		scored = core.Score(modelPod, passing)
	}
	if len(scored) == 0 {
		return framework.NewStatus(framework.Unschedulable, "no_cards")
	}
	selectedID := scored[0].CardID
	var selected model.Card
	selectedFound := false
	for _, card := range effective {
		if card.ID == selectedID {
			selected = card
			selectedFound = true
			break
		}
	}
	if !selectedFound {
		return framework.NewStatus(framework.Unschedulable, "no_cards")
	}
	if p.ownership != nil {
		if err := p.ownership.Check(selected, cardownership.CardOwnerLease); err != nil {
			return framework.NewStatus(framework.Unschedulable, errCardOwnership.Error()+": "+err.Error())
		}
	}
	placement := model.Placement{Node: nodeName, CardID: selectedID}
	if p.admission != nil || p.direct != nil {
		podName := modelPod.ID
		if pod != nil && pod.UID != "" {
			podName = string(pod.UID)
		}
		requestID := requestIDFor(podName, nodeName, placement.CardID, nowMillis)
		if state != nil {
			state.Write(stateKey, &cycleData{Placement: placement, RequestID: requestID})
		}
		if p.admission != nil {
			return p.completeRemoteReserve(ctx, state, modelPod, placement, requestID)
		}
		return p.completeDirectReserve(state, modelPod, placement, requestID)
	}
	created, err := core.Reserve(modelPod, placement, nowMillis)
	if err != nil {
		return framework.NewStatus(framework.Unschedulable, err.Error())
	}
	if state != nil {
		state.Write(stateKey, &cycleData{LeaseID: created.ID, Placement: placement})
	}
	return framework.NewStatus(framework.Success)
}

// failLease releases a pending or active lease after a failed bind or an
// unreserve. The adapter's directory view is rebuilt from telemetry on every
// call, so lease state is the durable local fact; it must be released even when
// the card source is temporarily unavailable.
func (p *Plugin) failLease(state framework.CycleState, leaseID string, nowMillis int64) bool {
	if p.admission != nil || p.direct != nil {
		requestID := ""
		if data := readCycleData(state); data != nil && data.LeaseID == leaseID {
			updated := *data
			if updated.AbortRequestID == "" {
				updated.AbortRequestID = transitionRequestIDFor("abort", leaseID)
				if state != nil {
					state.Write(stateKey, &updated)
				}
			}
			requestID = updated.AbortRequestID
		}
		if requestID == "" {
			requestID = transitionRequestIDFor("abort", leaseID)
		}
		if p.direct != nil {
			_, err := p.directAbort(leaseID, requestID)
			if err == nil {
				p.clearRemotePending(leaseID)
				p.invalidateHydration(nodeFromCycleData(state))
			}
			return err == nil
		}
		callCtx, cancel := p.remoteLifecycleContext()
		defer cancel()
		_, err := p.admission.AbortLeaseWithRequestID(callCtx, leaseID, requestID)
		if err == nil {
			p.clearRemotePending(leaseID)
			p.invalidateHydration(nodeFromCycleData(state))
		}
		return err == nil
	}
	_, ok := p.leases.Claim(
		leaseID,
		[]model.LeaseState{model.LeasePending, model.LeaseActive},
		model.LeaseFailed,
		nowMillis,
	)
	if ok {
		p.clearRemotePending(leaseID)
		p.invalidateHydration(nodeFromCycleData(state))
	}
	return ok
}

// Unreserve rolls back a pending reservation or aborts an active one. The
// framework may call it even when Reserve was not called, so it is idempotent.
// It does not require the node's card source to be available.
func (p *Plugin) Unreserve(ctx context.Context, state framework.CycleState, pod *v1.Pod, nodeName string) {
	_ = ctx
	_ = nodeName
	if p.initErr != nil {
		return
	}
	if hasResourceClaims(pod) {
		return
	}
	data := readCycleData(state)
	if data == nil {
		return
	}
	if data.LeaseID == "" {
		if (p.admission == nil && p.direct == nil) || data.RequestID == "" || data.Placement.CardID == "" {
			return
		}
		// The remote/direct Reserve may have committed while its response was
		// lost. Replay the same request_id to learn the lease, persist it in
		// CycleState, and abort it so the live reservation does not leak until
		// idle reclaim.
		podModel, err := modelPodFor(state, pod)
		if err != nil {
			return
		}
		var created model.Lease
		if p.direct != nil {
			if err := p.directAuthorityError(); err != nil {
				return
			}
			// LookupCreate recovers a committed reservation by request ID
			// without requiring card telemetry or mutating the store. A
			// definite miss or compacted tombstone means no live lease to abort.
			foundLease, found, lookupErr := p.direct.store.LookupCreate(podModel, data.Placement, true, lease.CreateOptions{
				RequestID: data.RequestID,
				Caller:    p.direct.caller,
			})
			if lookupErr != nil {
				if errors.Is(lookupErr, lease.ErrRequestCompacted) {
					if state != nil {
						state.Delete(stateKey)
					}
					return
				}
				p.direct.noteError(lookupErr)
				return
			}
			if !found {
				if state != nil {
					state.Delete(stateKey)
				}
				return
			}
			created = foundLease
		} else {
			// Use an independent bounded context: the scheduling caller may
			// already be canceled, and dropping the replay would leak the
			// committed lease.
			callCtx, cancel := p.remoteLifecycleContext()
			created, err = p.admission.ReservePod(callCtx, podModel, data.Placement.Node, data.Placement.CardID, data.RequestID)
			cancel()
			if err != nil || created.ID == "" {
				return
			}
		}
		updated := *data
		updated.LeaseID = created.ID
		if state != nil {
			state.Write(stateKey, &updated)
		}
		data = &updated
		if created.State == model.LeasePending || created.State == model.LeaseActive {
			if created.PodID == "" {
				created.PodID = podModel.ID
			}
			p.trackRemotePending(created)
		}
	}
	if data.LeaseID == "" {
		return
	}
	if p.failLease(state, data.LeaseID, p.nowMillis()) && state != nil {
		state.Delete(stateKey)
	}
}

// PreBindPreFlight reports whether this plugin reserved a lease for the pod.
func (p *Plugin) PreBindPreFlight(ctx context.Context, state framework.CycleState, pod *v1.Pod, nodeName string) *framework.Status {
	_ = ctx
	_ = pod
	_ = nodeName
	if data := readCycleData(state); data == nil || data.LeaseID == "" {
		return framework.NewStatus(framework.Skip)
	}
	return framework.NewStatus(framework.Success)
}

// validateRemoteActivatedLease verifies an activate response before the
// adapter reports PreBind success. A short or empty response is never
// patched into a synthetic active lease.
func validateRemoteActivatedLease(activated model.Lease, data *cycleData) error {
	if activated.ID == "" || activated.ID != data.LeaseID {
		return fmt.Errorf("%w: activate returned lease %q, want %q", errRemoteProtocol, activated.ID, data.LeaseID)
	}
	if activated.State != model.LeaseActive {
		return fmt.Errorf("%w: activate lease %q returned state %q, want %q", errRemoteProtocol, activated.ID, activated.State, model.LeaseActive)
	}
	if (activated.Placement.Node != "" || activated.Placement.CardID != "") && activated.Placement != data.Placement {
		return fmt.Errorf("%w: activate lease %q placement %+v does not match %+v", errRemoteProtocol, activated.ID, activated.Placement, data.Placement)
	}
	if activated.StartMillis < 0 || activated.EndMillis < 0 || activated.LastActiveMillis < 0 ||
		activated.Slices < 0 || activated.MemoryMiB < 0 {
		return fmt.Errorf("%w: activate lease %q has a negative resource or timestamp", errRemoteProtocol, activated.ID)
	}
	return nil
}

// PreBind activates the pending lease created by Reserve.
func (p *Plugin) PreBind(ctx context.Context, state framework.CycleState, pod *v1.Pod, nodeName string) *framework.Status {
	_ = ctx
	_ = pod
	_ = nodeName
	if p.initErr != nil {
		return framework.NewStatus(framework.Error, p.initErr.Error())
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" {
		return framework.NewStatus(framework.Skip)
	}
	nowMillis := p.nowMillis()
	if err := p.strictClockError(nowMillis); err != nil {
		return framework.NewStatus(framework.Error, err.Error())
	}
	if p.admission != nil || p.direct != nil {
		updated := *data
		if updated.ActivateRequestID == "" {
			updated.ActivateRequestID = transitionRequestIDFor("activate", updated.LeaseID)
			if state != nil {
				state.Write(stateKey, &updated)
			}
		}
		var activated model.Lease
		var err error
		if p.direct != nil && p.requireFreshActivation {
			modelPod, convErr := modelPodFor(state, pod)
			if convErr != nil {
				return framework.NewStatus(framework.Error, convErr.Error())
			}
			if err := p.revalidateActivation(updated.LeaseID, updated.ActivateRequestID, modelPod, updated.Placement, nowMillis); err != nil {
				return framework.NewStatus(framework.Error, err.Error())
			}
		} else if p.admission != nil && p.requireFreshActivation {
			modelPod, convErr := modelPodFor(state, pod)
			if convErr != nil {
				return framework.NewStatus(framework.Error, convErr.Error())
			}
			if err := p.revalidateRemoteActivation(modelPod, updated.Placement, nowMillis); err != nil {
				return framework.NewStatus(framework.Error, err.Error())
			}
		}
		if p.direct != nil {
			activated, err = p.activateDirectLease(updated.LeaseID, updated.ActivateRequestID, p.requireActivationWindow)
		} else {
			activated, err = p.admission.ActivateLeaseWithRequestID(ctx, updated.LeaseID, updated.ActivateRequestID)
		}
		if err != nil {
			return framework.NewStatus(framework.Error, err.Error())
		}
		if err := validateRemoteActivatedLease(activated, data); err != nil {
			return framework.NewStatus(framework.Error, err.Error())
		}
		// The server always returns placement; tolerate an admission client
		// double that omitted it while keeping the activation state strict.
		if activated.Placement == (model.Placement{}) {
			activated.Placement = data.Placement
		}
		p.trackRemotePending(activated)
		p.invalidateHydration(data.Placement.Node)
		return framework.NewStatus(framework.Success)
	}
	exec := &execute.Executor{Leases: p.leases, Recorder: &evaluate.Recorder{}}
	if p.requireFreshActivation {
		modelPod, convErr := modelPodFor(state, pod)
		if convErr != nil {
			return framework.NewStatus(framework.Error, convErr.Error())
		}
		if err := p.revalidateActivation(data.LeaseID, "", modelPod, data.Placement, nowMillis); err != nil {
			return framework.NewStatus(framework.Error, err.Error())
		}
	}
	if p.requireActivationWindow {
		if err := p.checkLocalActivationWindow(data.LeaseID, nowMillis); err != nil {
			return framework.NewStatus(framework.Error, err.Error())
		}
	}
	core := &plugin.Plugin{Executor: exec}
	if err := core.PreBind(data.LeaseID, nowMillis); err != nil {
		return framework.NewStatus(framework.Error, err.Error())
	}
	return framework.NewStatus(framework.Success)
}

func (p *Plugin) bindVerifyContext(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := p.remoteTimeout
	if timeout <= 0 {
		timeout = defaultRemoteLifecycleTimeout
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, timeout)
}

func (p *Plugin) verifyRemoteLeaseActive(ctx context.Context, source LiveLeaseSource, data *cycleData) error {
	callCtx, cancel := p.bindVerifyContext(ctx)
	defer cancel()
	leases, err := source.LiveLeases(callCtx, data.Placement.Node)
	if err != nil {
		return fmt.Errorf("kubescheduler: verify active lease %q: %w", data.LeaseID, err)
	}
	for _, live := range leases {
		if live.ID != data.LeaseID {
			continue
		}
		if live.State != model.LeaseActive {
			return fmt.Errorf("%w: lease %q is %s, not active", errRemoteProtocol, data.LeaseID, live.State)
		}
		if (live.Placement.Node != "" || live.Placement.CardID != "") && live.Placement != data.Placement {
			return fmt.Errorf("%w: lease %q placement %+v does not match cycle placement %+v", errRemoteProtocol, data.LeaseID, live.Placement, data.Placement)
		}
		return nil
	}
	return fmt.Errorf("%w: lease %q is not in the admission live lease list", errRemoteProtocol, data.LeaseID)
}

// Bind calls the injected BindFunc when configured. Returning Skip leaves the
// actual API bind to the scheduler's configured bind plugin. In remote mode a
// CycleState lease must be active: an optional LiveLeaseSource verification is
// bounded by remoteTimeout, and PreBind's validated activation remains the
// minimum check when the admission implementation has no read API.
func (p *Plugin) Bind(ctx context.Context, state framework.CycleState, pod *v1.Pod, nodeName string) *framework.Status {
	if p.initErr != nil {
		return framework.NewStatus(framework.Error, p.initErr.Error())
	}
	if p.bindFunc == nil {
		return framework.NewStatus(framework.Skip, "bind_owned_by_scheduler")
	}
	data := readCycleData(state)
	if data == nil || data.LeaseID == "" {
		return framework.NewStatus(framework.Skip, "no_adapter_lease")
	}
	if hasResourceClaims(pod) {
		return framework.NewStatus(framework.Skip, "unmanaged_pod")
	}
	if data.Placement.Node == "" || data.Placement.CardID == "" {
		return framework.NewStatus(framework.Error, fmt.Errorf("%w: lease %q cycle state has an incomplete placement", errRemoteProtocol, data.LeaseID).Error())
	}
	if nodeName != "" && data.Placement.Node != nodeName {
		return framework.NewStatus(framework.Error, fmt.Errorf("%w: lease %q placement node %q does not match bind node %q", errRemoteProtocol, data.LeaseID, data.Placement.Node, nodeName).Error())
	}
	ps, err := podStateFor(state, pod)
	if err != nil {
		return framework.NewStatus(framework.Error, err.Error())
	}
	if ps.unmanaged {
		return framework.NewStatus(framework.Skip, "unmanaged_pod")
	}
	modelPod := ps.pod
	if p.direct != nil {
		if err := p.directVerifyActive(data.LeaseID); err != nil {
			return framework.NewStatus(framework.Error, err.Error())
		}
	} else if p.admission != nil {
		if source, ok := p.admission.(LiveLeaseSource); ok {
			if err := p.verifyRemoteLeaseActive(ctx, source, data); err != nil {
				return framework.NewStatus(framework.Error, err.Error())
			}
		}
	} else if p.leases.RequireTerminalEvidence() {
		current, ok := p.leases.Get(data.LeaseID)
		if !ok {
			return framework.NewStatus(framework.Error, fmt.Sprintf("kubescheduler: lease %q is missing", data.LeaseID))
		}
		if current.State != model.LeaseActive {
			return framework.NewStatus(framework.Error, fmt.Sprintf("kubescheduler: lease %q is %s, not active", data.LeaseID, current.State))
		}
	}
	if err := p.bindFunc(modelPod, data.Placement); err != nil {
		if p.failLease(state, data.LeaseID, p.nowMillis()) && state != nil {
			state.Delete(stateKey)
		}
		return framework.NewStatus(framework.Error, err.Error())
	}
	return framework.NewStatus(framework.Success)
}

// LocalLeases returns a copy of the adapter's in-memory local lease records in
// ID order. It returns nil when Config.Admission owns lease state through the
// admission service. Local leases are not persisted across adapter restarts.
func (p *Plugin) LocalLeases() []model.Lease {
	if p.initErr != nil || p.admission != nil || p.direct != nil {
		return nil
	}
	return p.leases.List()
}

// CompleteLocalLease releases an active local lease after its workload
// finishes, mirroring the admission service's /complete route. Completing an
// already released local lease is idempotent. The adapter's card view is
// rebuilt from the CardSource on each scheduling cycle, so local completion
// only updates the in-memory lease record; kube-scheduler has no completion
// hook, so a workload controller must call this method or use the remote
// admission client's CompleteLeaseWithRequestID. Under the active contract an
// active lease requires complete terminal evidence; use
// CompleteLocalLeaseWithEvidence for that path.
func (p *Plugin) CompleteLocalLease(leaseID string, nowMillis int64) error {
	if p.initErr != nil {
		return p.initErr
	}
	if p.admission != nil || p.direct != nil {
		return ErrRemoteAdmissionLeases
	}
	current, ok := p.leases.Get(leaseID)
	if !ok {
		return fmt.Errorf("kubescheduler: lease %q not found", leaseID)
	}
	if current.State == model.LeaseReleased {
		return nil
	}
	if _, ok := p.leases.Claim(leaseID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, nowMillis); !ok {
		if current.State == model.LeaseActive && p.leases.RequireTerminalEvidence() {
			return fmt.Errorf("%w: lease %q is active", lease.ErrTerminalEvidenceRequired, leaseID)
		}
		return fmt.Errorf("kubescheduler: lease %q in state %q cannot be completed", leaseID, current.State)
	}
	return nil
}

// CompleteLocalLeaseWithEvidence releases an active local lease after checking
// complete PodGone and DeviceReleased evidence. A rejected completion leaves
// the lease unchanged.
func (p *Plugin) CompleteLocalLeaseWithEvidence(leaseID string, nowMillis int64, evidence lease.TerminalEvidence) error {
	if p.initErr != nil {
		return p.initErr
	}
	if p.admission != nil || p.direct != nil {
		return ErrRemoteAdmissionLeases
	}
	current, ok := p.leases.Get(leaseID)
	if !ok {
		return fmt.Errorf("kubescheduler: lease %q not found", leaseID)
	}
	if current.State == model.LeaseReleased {
		return nil
	}
	if _, err := p.leases.ClaimWithEvidence(leaseID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, nowMillis, evidence); err != nil {
		return err
	}
	return nil
}

// ReclaimLocalLeases expires local pending or active leases idle for at least
// idleAfterMillis and returns them, mirroring Executor.Reclaim for an embedded
// controller. It is local-mode only: the adapter rebuilds its card view from
// the CardSource on each call, so no persistent directory capacity is released.
// With Config.Admission set, the admission service owns fixed-window reclaim.
func (p *Plugin) ReclaimLocalLeases(nowMillis, idleAfterMillis int64) ([]model.Lease, error) {
	if p.initErr != nil {
		return nil, p.initErr
	}
	if p.admission != nil || p.direct != nil {
		return nil, ErrRemoteAdmissionLeases
	}
	if nowMillis < 0 {
		return nil, fmt.Errorf("kubescheduler: negative reclaim timestamp")
	}
	if idleAfterMillis < 0 {
		return nil, fmt.Errorf("kubescheduler: idle duration must be >= 0")
	}
	return p.leases.Reclaim(nowMillis, idleAfterMillis), nil
}

var (
	_ framework.FilterPlugin    = (*Plugin)(nil)
	_ framework.ScorePlugin     = (*Plugin)(nil)
	_ framework.ScoreExtensions = (*Plugin)(nil)
	_ framework.ReservePlugin   = (*Plugin)(nil)
	_ framework.PreBindPlugin   = (*Plugin)(nil)
	_ framework.BindPlugin      = (*Plugin)(nil)
)
