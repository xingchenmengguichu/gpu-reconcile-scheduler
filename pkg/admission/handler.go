// Package admission serves the admission API.
//
// It validates a pod request against a supplied card snapshot, applies the
// measured-memory gate (with optional freshness) and declared slice/memory
// feasibility checks, and persists active leases through a LeaseStore. The
// default gate checks measured free memory and declared feasibility; measured
// slice occupancy is checked only when the opt-in RequireSliceAccounting gate
// option is enabled and cards carry the measured-slice fields, otherwise hidden
// slice occupancy is outside what the default path can observe. The default
// file-backed store is single-writer; an external linearizable backend can
// implement the same contract with distributed fencing. It enforces exact
// device/partition inventory rules when a DeviceSource is configured, and
// opt-in freshness, ownership, activation-window, and terminal-evidence rules
// when those options are enabled; it never chooses a placement itself.
package admission

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

const maxBodyBytes = 1 << 20

const (
	maxIdentifierBytes  = 1024
	maxAuditReasonBytes = 4096
)

// Config configures an admission Handler.
type Config struct {
	Store LeaseStore
	// Gate applies the pre-bind reconciliation gate to admitted pods. Negative
	// MarginMiB, MaxAgeMillis, or DeclaredMaxAgeMillis values are rejected at
	// construction. A zero MaxAgeMillis disables only the age check (matching
	// reconcile.Gate); Gate.Disabled is the explicit override that bypasses the
	// gate entirely. The gate checks measured free-memory headroom and sample
	// freshness; declared slice/memory feasibility is checked by Checker.
	// Measured slice occupancy is checked only when Gate.RequireSliceAccounting
	// is enabled and the supplied cards carry measured-slice fields; otherwise it
	// is outside the default gate's observation.
	Gate    reconcile.Gate
	Checker feasibility.Checker
	// RequireFreshness opts into strict freshness validation: MaxAgeMillis must
	// be positive unless AllowNoMaxAge is set, and decision paths require a
	// positive clock. Default false preserves the legacy behavior where
	// MaxAgeMillis=0 disables the age check.
	RequireFreshness bool
	// AllowNoMaxAge explicitly permits MaxAgeMillis=0 under RequireFreshness.
	// It is an unsafe opt-out and has no effect when RequireFreshness is false.
	AllowNoMaxAge bool
	// RequireFreshActivation opts into rechecking the pending lease's card,
	// freshness, gate, feasibility, and exact device binding (when a DeviceSource
	// is configured) against the trusted sources at /activate time. Rejections
	// return 409 with code activation_rejected and leave the pending lease
	// unchanged. Default false preserves legacy activation behavior.
	RequireFreshActivation bool
	// RequireActivationWindow opts into passing EnforceActivationWindow on
	// /activate so the store rejects activation at/after the lease scheduled or
	// hard end with 409 activation_window_elapsed. The pending lease is left
	// unchanged. Default false preserves legacy activation behavior.
	RequireActivationWindow bool
	// RequireTerminalEvidence opts into requiring structured PodGone and
	// DeviceReleased evidence on /complete and /abort for active leases.
	// Pending leases keep legacy behavior and default false preserves legacy
	// active completion/abort behavior.
	RequireTerminalEvidence bool
	// EvidenceMaxAgeMillis bounds how old device_released_at_millis may be at a
	// terminal transition. Active handlers require a positive value; zero
	// disables the age check only on the legacy handler.
	EvidenceMaxAgeMillis int64
	// MaxLiveLeasesPerCard bounds how many pending or active leases may occupy
	// one card at once. Zero keeps the legacy unlimited behavior; a positive
	// value is enforced atomically under the store writer lock on /admit and
	// /reserve after replay resolution, rejecting a new create with 409
	// card_occupied. Idempotent replays are unaffected.
	MaxLiveLeasesPerCard int
	// Cards is the authoritative card source for admission decisions. It is
	// required unless AllowRequestCards is explicitly enabled for trusted
	// development callers.
	Cards CardSource
	// Devices optionally supplies the exact DRA device/partition inventory.
	// When a request carries device_id or partition_id, admission requires
	// this source and rejects a device that is unknown or does not belong to
	// the resolved card/partition.
	Devices DeviceSource
	// NodeZones optionally maps node names to availability-zone names. When a
	// /reserve-selection request carries a zone, only cards whose node maps to
	// that zone are candidates; an empty map rejects zone-filtered selections
	// fail-closed instead of ignoring the constraint.
	NodeZones map[string]string
	// AllowRequestCards accepts cards from the request body. This is an explicit
	// insecure development mode: callers can forge capacity and measurements.
	// It is rejected at startup when Ownership is configured because the
	// ownership manifest binds trusted node/card_id/UUID/PCI identity.
	AllowRequestCards bool
	// Ownership optionally enforces a static card ownership manifest for new
	// create admissions. A resolved card must be owned by the caller's expected
	// owner ("lease" by default, or Caller.Owner such as "dra") with matching
	// node/card_id/UUID/PCI identity; cards owned by another path, unlisted, or
	// identity-conflicting are rejected with ErrorCodeCardOwnership before any
	// lease/journal mutation. Idempotent replays, lifecycle transitions, reclaim,
	// and completion are intentionally unaffected. This is a static configuration
	// agreement, not a shared atomic occupancy authority, and cannot be combined
	// with AllowRequestCards.
	Ownership *cardownership.Policy
	// Token enables a single shared bearer token on the admission, status, and
	// live-leases routes when non-empty. Health, readiness, and metrics probes
	// stay unauthenticated. When neither Token nor Callers is configured, those
	// routes keep the legacy open mode and require no Authorization header.
	Token string
	// Callers replaces Token with named bearer identities, optional tenant
	// allow-lists, per-lease caller ownership, and audit attribution. Token and
	// Callers are mutually exclusive. /live-leases is limited to full-visibility
	// identities: the shared token, a named caller with no tenant allow-list, or
	// the legacy open mode; a named caller with a non-empty tenant allow-list
	// receives 403.
	Callers []Caller
	// RateLimit enables opt-in in-memory token-bucket rate limiting keyed by
	// the authenticated credential identity. Zero values disable it. When
	// enabled, Token or Callers authentication is required.
	RateLimit RateLimit
	// Audit optionally persists append-only decision and lifecycle events.
	Audit *AuditLog
	// Registry receives admission metrics; nil creates a private registry.
	Registry *metrics.Registry
	// Holder is an optional operator-supplied identity for the active
	// single-writer process, exposed on /status and the
	// admission_journal_holder_info gauge. It is observability metadata, not a
	// leader-election or distributed fencing token.
	Holder string
	// Ready returns a non-nil error when /readyz should return 503.
	Ready func() error
	// Now overrides the clock for tests; nil uses time.Now.
	Now func() int64
}

// Handler serves the admission HTTP API.
type Handler struct {
	store                   LeaseStore
	gate                    reconcile.Gate
	checker                 feasibility.Checker
	cards                   CardSource
	devices                 DeviceSource
	nodeZones               map[string]string
	allowRequestCards       bool
	ownership               *cardownership.Policy
	requireFreshness        bool
	requireFreshActivation  bool
	requireActivationWindow bool
	requireTerminalEvidence bool
	evidenceMaxAgeMillis    int64
	maxLiveLeasesPerCard    int
	active                  bool
	token                   string
	callers                 []Caller
	rateLimiter             *rateLimiter
	audit                   *AuditLog
	registry                *metrics.Registry
	holder                  string
	ready                   func() error
	now                     func() int64
}

// AdmitRequest is the /admit or /reserve request body. Normal callers provide
// pod, card_id, and node resolved through the configured CardSource; the
// legacy card body field is rejected unless AllowRequestCards is explicitly
// enabled, in which case a supplied card is validated and used instead of the
// source.
type AdmitRequest struct {
	Pod                  protocol.Pod  `json:"pod"`
	CardID               string        `json:"card_id,omitempty"`
	Node                 string        `json:"node,omitempty"`
	DeviceID             string        `json:"device_id,omitempty"`
	PartitionID          string        `json:"partition_id,omitempty"`
	ClaimID              string        `json:"claim_id,omitempty"`
	AllocationID         string        `json:"allocation_id,omitempty"`
	ClaimUID             string        `json:"claim_uid,omitempty"`
	Source               string        `json:"source,omitempty"`
	ScheduledStartMillis int64         `json:"scheduled_start_millis,omitempty"`
	ScheduledEndMillis   int64         `json:"scheduled_end_millis,omitempty"`
	HardEndMillis        int64         `json:"hard_end_millis,omitempty"`
	Card                 protocol.Card `json:"card,omitempty"`
	RequestID            string        `json:"request_id,omitempty"`
}

// BindRequest binds immutable claim/Pod identity fields to a live lease after
// the Kubernetes objects exist. At least one field is required.
type BindRequest struct {
	LeaseID   string `json:"lease_id"`
	ClaimID   string `json:"claim_id,omitempty"`
	ClaimUID  string `json:"claim_uid,omitempty"`
	PodUID    string `json:"pod_uid,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// LeaseIDRequest is the lifecycle transition request body. RequestID is an
// optional idempotency key for the most recent transition on the lease.
// TerminalEvidence is optional structured release evidence for /complete and
// /abort; when the handler requires terminal evidence, active leases must
// include a complete payload with PodGone and DeviceReleased.
type LeaseIDRequest struct {
	LeaseID          string                  `json:"lease_id"`
	RequestID        string                  `json:"request_id,omitempty"`
	TerminalEvidence *lease.TerminalEvidence `json:"terminal_evidence,omitempty"`
}

// LeaseView is the wire representation of a lease.
type LeaseView struct {
	ID                   string `json:"id"`
	PodID                string `json:"pod_id"`
	PodUID               string `json:"pod_uid,omitempty"`
	PodBoundMillis       int64  `json:"pod_bound_millis,omitempty"`
	CardID               string `json:"card_id"`
	Node                 string `json:"node"`
	DeviceID             string `json:"device_id,omitempty"`
	PartitionID          string `json:"partition_id,omitempty"`
	ClaimID              string `json:"claim_id,omitempty"`
	AllocationID         string `json:"allocation_id,omitempty"`
	ClaimUID             string `json:"claim_uid,omitempty"`
	Source               string `json:"source,omitempty"`
	ScheduledStartMillis int64  `json:"scheduled_start_millis,omitempty"`
	ScheduledEndMillis   int64  `json:"scheduled_end_millis,omitempty"`
	HardEndMillis        int64  `json:"hard_end_millis,omitempty"`
	State                string `json:"state"`
	DurationMillis       int64  `json:"duration_millis,omitempty"`
	StartMillis          int64  `json:"start_millis"`
	ActivationMillis     int64  `json:"activation_millis,omitempty"`
	EndMillis            int64  `json:"end_millis"`
	LastActiveMillis     int64  `json:"last_active_millis"`
	MemoryMiB            int64  `json:"memory_mib"`
	Slices               int    `json:"slices"`
	Tenant               string `json:"tenant"`
	Sensitive            bool   `json:"sensitive"`
	RequestID            string `json:"request_id,omitempty"`
	Caller               string `json:"caller,omitempty"`
	// TransitionHistory is the persisted state-change history for the lease.
	// It is copied from the store so callers cannot mutate internal state.
	TransitionHistory []model.LeaseTransition `json:"transition_history,omitempty"`
}

// LeaseResponse wraps one lease in a response. Replayed is true when a create
// or lifecycle transition with a previously used request_id returned the
// already-applied lease.
type LeaseResponse struct {
	Lease    LeaseView `json:"lease"`
	Replayed bool      `json:"replayed,omitempty"`
}

// StatusResponse reports the journal position and lease counts.
type StatusResponse struct {
	Epoch         uint64      `json:"epoch"`
	Revision      uint64      `json:"revision"`
	Holder        string      `json:"holder,omitempty"`
	AuditSequence uint64      `json:"audit_sequence,omitempty"`
	Live          int         `json:"live"`
	Terminal      int         `json:"terminal"`
	Leases        []LeaseView `json:"leases"`
}

// LiveLeaseView is the minimized lease summary returned by GET /live-leases.
// It carries the identity fields needed for capacity hydration and observer
// recovery (pod_id, bound pod_uid, pod_bound_millis, claim_uid, device and
// source metadata) while omitting tenant, caller, request id, and terminal
// lifecycle history.
type LiveLeaseView struct {
	ID               string `json:"id"`
	PodID            string `json:"pod_id,omitempty"`
	PodUID           string `json:"pod_uid,omitempty"`
	PodBoundMillis   int64  `json:"pod_bound_millis,omitempty"`
	Node             string `json:"node"`
	CardID           string `json:"card_id"`
	DeviceID         string `json:"device_id,omitempty"`
	PartitionID      string `json:"partition_id,omitempty"`
	ClaimUID         string `json:"claim_uid,omitempty"`
	Source           string `json:"source,omitempty"`
	State            string `json:"state"`
	StartMillis      int64  `json:"start_millis"`
	ActivationMillis int64  `json:"activation_millis"`
	Slices           int    `json:"slices"`
	MemoryMiB        int64  `json:"memory_mib"`
}

// LiveLeasesResponse is the GET /live-leases response wrapper. Leases contains
// only pending and active leases, filtered by the optional exact node query
// parameter and sorted by lease ID.
type LiveLeasesResponse struct {
	Leases []LiveLeaseView `json:"leases"`
}

// ErrorCodeCommitUncertain marks a mutation whose journal rename completed but
// whose directory fsync failed. The lease state is committed in memory and on
// disk, but durability across a crash is uncertain; callers must not roll back
// or blindly retry without checking the journal or replaying an idempotency key.
const ErrorCodeCommitUncertain = "commit_uncertain"

// ErrorCodeCardOwnership marks a new create rejection because the resolved
// card is not assigned to the caller's expected owner ("lease" by default, or
// Caller.Owner such as "dra") in the configured ownership manifest, or its
// published identity conflicts with the manifest entry. The lease journal is
// not mutated for such a rejection.
const ErrorCodeCardOwnership = "card_ownership"

// ErrorCodeActivationRejected marks an opt-in activation-time revalidation
// rejection (stale/future sample, declared-channel freshness failure, measured
// shortfall, infeasibility, or exact device-binding mismatch). The pending
// lease is left unchanged.
const ErrorCodeActivationRejected = "activation_rejected"

// ErrorCodeActivationCardSource marks an activation-time card source failure.
// The pending lease is left unchanged.
const ErrorCodeActivationCardSource = "activation_card_source_unavailable"

// ErrorCodeActivationWindowElapsed marks an opt-in activation-window rejection
// at or after the lease's scheduled or hard end. The pending lease is left
// unchanged.
const ErrorCodeActivationWindowElapsed = "activation_window_elapsed"

// ErrorCodeTerminalEvidenceRequired marks an active-lease completion/abort
// rejected because required PodGone and DeviceReleased evidence was missing.
const ErrorCodeTerminalEvidenceRequired = "terminal_evidence_required"

// ErrorCodeInvalidTerminalEvidence marks malformed or impossible terminal
// evidence (negative/future timestamp or incomplete required flags).
const ErrorCodeInvalidTerminalEvidence = "invalid_terminal_evidence"

// ErrorCodeCardOccupied marks a create rejection because the card already has
// the configured maximum number of pending or active leases. The journal is
// not mutated for such a rejection and idempotent replays are unaffected.
const ErrorCodeCardOccupied = "card_occupied"

// ErrorCodeRequestCompacted marks a create replay whose terminal lease was
// removed by retention compaction. ErrorResponse.LeaseID carries the removed
// lease identity when known so a controller can derive its next request ID.
const ErrorCodeRequestCompacted = "request_compacted"

// ErrorResponse is a JSON error body. Code is an optional machine-readable
// error kind; LeaseID optionally carries the compacted lease identity; both
// are omitted for compatibility with callers that only read Error.
type ErrorResponse struct {
	Error   string `json:"error"`
	Code    string `json:"code,omitempty"`
	LeaseID string `json:"lease_id,omitempty"`
}

// ValidateActiveConfig checks that an admission configuration satisfies the
// active contract. The active entry keeps the measured gate enabled with a
// positive MaxAgeMillis, never accepts AllowNoMaxAge, requires a trusted card
// source instead of request-supplied cards, requires named callers with at
// least one creator and one evidence_observer, rejects shared-token and open
// authentication, and always enables fresh activation, terminal evidence, and
// active identity enforcement.
func ValidateActiveConfig(cfg Config) error {
	if err := cfg.Gate.ValidateActive(); err != nil {
		return fmt.Errorf("admission: %w", err)
	}
	if cfg.AllowNoMaxAge {
		return fmt.Errorf("admission: AllowNoMaxAge is not allowed on the active contract")
	}
	if cfg.AllowRequestCards {
		return fmt.Errorf("admission: request-supplied cards are not allowed on the active contract; use the explicit legacy handler for development")
	}
	if cfg.Cards == nil {
		return fmt.Errorf("admission: a trusted card source is required on the active contract")
	}
	if cfg.Token != "" {
		return fmt.Errorf("admission: shared bearer token authentication is not allowed on the active contract; configure named callers")
	}
	if err := ValidateActiveCallers(cfg.Callers); err != nil {
		return err
	}
	if cfg.EvidenceMaxAgeMillis <= 0 {
		return fmt.Errorf("admission: active contract requires EvidenceMaxAgeMillis > 0")
	}
	if cfg.MaxLiveLeasesPerCard < 0 {
		return fmt.Errorf("admission: MaxLiveLeasesPerCard must be >= 0")
	}
	return nil
}

// NewActiveHandler creates an admission handler under the active contract.
// Freshness cannot be disabled, RequireFreshActivation and
// RequireTerminalEvidence are always enabled, request-supplied cards are
// rejected, and the backing store is switched to the permanent strict
// terminal-evidence policy. Use NewHandler only for an explicit legacy path.
func NewActiveHandler(cfg Config) (*Handler, error) {
	if err := ValidateActiveConfig(cfg); err != nil {
		return nil, err
	}
	cfg.RequireFreshness = true
	cfg.RequireFreshActivation = true
	cfg.RequireTerminalEvidence = true
	cfg.AllowNoMaxAge = false
	handler, err := newHandler(cfg)
	if err != nil {
		return nil, err
	}
	policyStore, ok := handler.store.(interface {
		LockActivePolicy()
		SetActivePolicy(active bool) error
	})
	if !ok {
		return nil, fmt.Errorf("admission: active contract requires a lease store with active identity policy support")
	}
	policyStore.LockActivePolicy()
	if err := policyStore.SetActivePolicy(true); err != nil {
		return nil, err
	}
	if locker, ok := handler.store.(interface{ LockRequireTerminalEvidence() }); ok {
		locker.LockRequireTerminalEvidence()
	}
	if err := handler.store.SetRequireTerminalEvidence(true); err != nil {
		return nil, err
	}
	handler.active = true
	return handler, nil
}

// NewHandler creates an admission handler for the legacy compatibility path.
// Active-path callers must use NewActiveHandler.
func NewHandler(cfg Config) (*Handler, error) {
	return newHandler(cfg)
}

func newHandler(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("admission: store is required")
	}
	if cfg.Gate.MarginMiB < 0 {
		return nil, fmt.Errorf("admission: margin must be >= 0")
	}
	if cfg.Gate.MaxAgeMillis < 0 {
		return nil, fmt.Errorf("admission: max age must be >= 0")
	}
	if cfg.Gate.DeclaredMaxAgeMillis < 0 {
		return nil, fmt.Errorf("admission: declared max age must be >= 0")
	}
	if cfg.EvidenceMaxAgeMillis < 0 {
		return nil, fmt.Errorf("admission: evidence max age must be >= 0")
	}
	if cfg.MaxLiveLeasesPerCard < 0 {
		return nil, fmt.Errorf("admission: MaxLiveLeasesPerCard must be >= 0")
	}
	if cfg.Gate.Disabled && (cfg.RequireFreshness || cfg.RequireFreshActivation || cfg.RequireActivationWindow || cfg.Gate.RequireSliceAccounting) {
		return nil, fmt.Errorf("admission: Gate.Disabled cannot be combined with RequireFreshness, RequireFreshActivation, RequireActivationWindow, or RequireSliceAccounting")
	}
	if cfg.RequireFreshness && cfg.Gate.MaxAgeMillis <= 0 && !cfg.AllowNoMaxAge {
		return nil, fmt.Errorf("admission: RequireFreshness requires max age > 0 unless AllowNoMaxAge is true")
	}
	if cfg.RequireFreshActivation && cfg.Cards == nil {
		return nil, fmt.Errorf("admission: RequireFreshActivation requires a trusted card source")
	}
	if cfg.AllowRequestCards && cfg.Ownership != nil {
		return nil, fmt.Errorf("admission: ownership cannot be combined with request-supplied cards")
	}
	if err := ValidateNodeZones(cfg.NodeZones); err != nil {
		return nil, fmt.Errorf("admission: %w", err)
	}
	if cfg.Cards == nil && !cfg.AllowRequestCards {
		return nil, fmt.Errorf("admission: a card source is required unless request cards are explicitly allowed")
	}
	if cfg.Ownership != nil {
		if err := cfg.Ownership.Validate(); err != nil {
			return nil, fmt.Errorf("admission: ownership: %w", err)
		}
	}
	if cfg.Token != "" && len(cfg.Callers) > 0 {
		return nil, fmt.Errorf("admission: token and callers are mutually exclusive")
	}
	if len(cfg.Callers) > 0 {
		if err := ValidateCallers(cfg.Callers); err != nil {
			return nil, err
		}
	}
	if err := validateRateLimitAuth(cfg.RateLimit, cfg.Token, cfg.Callers); err != nil {
		return nil, err
	}
	if err := cfg.Checker.Validate(); err != nil {
		return nil, fmt.Errorf("admission: %w", err)
	}
	if cfg.Now == nil {
		cfg.Now = func() int64 { return time.Now().UnixMilli() }
	}
	if cfg.EvidenceMaxAgeMillis > 0 {
		if configurer, ok := cfg.Store.(interface{ SetEvidenceMaxAgeMillis(int64) error }); ok {
			if err := configurer.SetEvidenceMaxAgeMillis(cfg.EvidenceMaxAgeMillis); err != nil {
				return nil, fmt.Errorf("admission: evidence max age: %w", err)
			}
		}
	}
	registry := cfg.Registry
	if registry == nil {
		registry = metrics.New()
	}
	var limiter *rateLimiter
	if cfg.RateLimit.Enabled() {
		names := make([]string, 0, len(cfg.Callers))
		for _, caller := range cfg.Callers {
			names = append(names, caller.Name)
		}
		limiter = newRateLimiter(cfg.RateLimit, names)
	}
	return &Handler{
		store:                   cfg.Store,
		gate:                    cfg.Gate,
		checker:                 cfg.Checker,
		cards:                   cfg.Cards,
		devices:                 cfg.Devices,
		nodeZones:               copyNodeZones(cfg.NodeZones),
		allowRequestCards:       cfg.AllowRequestCards,
		ownership:               cfg.Ownership,
		requireFreshness:        cfg.RequireFreshness,
		requireFreshActivation:  cfg.RequireFreshActivation,
		requireActivationWindow: cfg.RequireActivationWindow,
		requireTerminalEvidence: cfg.RequireTerminalEvidence,
		evidenceMaxAgeMillis:    cfg.EvidenceMaxAgeMillis,
		maxLiveLeasesPerCard:    cfg.MaxLiveLeasesPerCard,
		active:                  false,
		token:                   cfg.Token,
		callers:                 append([]Caller(nil), cfg.Callers...),
		rateLimiter:             limiter,
		audit:                   cfg.Audit,
		registry:                registry,
		holder:                  cfg.Holder,
		ready:                   cfg.Ready,
		now:                     cfg.Now,
	}, nil
}

// Mux returns the admission routes. Mutation routes are POST /admit, /reserve,
// /reserve-selection, /activate, /unreserve, /heartbeat, /bind, /complete, and
// /abort; GET /status, /live-leases, /cards, /catalog, and /events expose
// lease, card, reconciliation, and audit state. /healthz, /readyz, and
// /metrics are unauthenticated probes. Other routes authorize before rate
// limiting; handler errors are mapped to HTTP statuses and machine-readable
// codes by writeLeaseError and the explicit activation/ownership paths.
func (h *Handler) Mux() *http.ServeMux {
	mux := http.NewServeMux()
	// Authentication runs before rate limiting so unauthenticated requests
	// never consume or create caller bucket state. Health, readiness, and
	// metrics probes stay unauthenticated and exempt.
	mux.HandleFunc("/admit", h.instrument("admit", h.authorize(h.denyEvidenceObserver(h.denyReadOnly(h.rateLimit("admit", h.admit))))))
	mux.HandleFunc("/reserve", h.instrument("reserve", h.authorize(h.denyEvidenceObserver(h.denyReadOnly(h.rateLimit("reserve", h.reserve))))))
	mux.HandleFunc("/reserve-selection", h.instrument("reserve-selection", h.authorize(h.denyEvidenceObserver(h.denyReadOnly(h.rateLimit("reserve-selection", h.reserveSelection))))))
	mux.HandleFunc("/complete", h.instrument("complete", h.authorize(h.denyReadOnly(h.rateLimit("complete", h.complete)))))
	mux.HandleFunc("/abort", h.instrument("abort", h.authorize(h.denyReadOnly(h.rateLimit("abort", h.abort)))))
	mux.HandleFunc("/activate", h.instrument("activate", h.authorize(h.denyEvidenceObserver(h.denyReadOnly(h.rateLimit("activate", h.activate))))))
	mux.HandleFunc("/unreserve", h.instrument("unreserve", h.authorize(h.denyEvidenceObserver(h.denyReadOnly(h.rateLimit("unreserve", h.unreserve))))))
	mux.HandleFunc("/heartbeat", h.instrument("heartbeat", h.authorize(h.denyEvidenceObserver(h.denyReadOnly(h.rateLimit("heartbeat", h.heartbeat))))))
	mux.HandleFunc("/bind", h.instrument("bind", h.authorize(h.denyEvidenceObserver(h.denyReadOnly(h.rateLimit("bind", h.bind))))))
	mux.HandleFunc("/status", h.instrument("status", h.authorize(h.denyEvidenceObserver(h.rateLimit("status", h.status)))))
	mux.HandleFunc("/live-leases", h.instrument("live-leases", h.authorize(h.denyEvidenceObserver(h.rateLimit("live-leases", h.liveLeases)))))
	mux.HandleFunc("/cards", h.instrument("cards", h.authorize(h.denyEvidenceObserver(h.rateLimit("cards", h.cardsView)))))
	mux.HandleFunc("/catalog", h.instrument("catalog", h.authorize(h.denyEvidenceObserver(h.rateLimit("catalog", h.catalogView)))))
	mux.HandleFunc("/events", h.instrument("events", h.authorize(h.denyEvidenceObserver(h.rateLimit("events", h.eventsView)))))
	mux.HandleFunc("/metrics", h.metrics)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", h.readyz)
	return mux
}

func (h *Handler) readyz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if h.ready != nil {
		if err := h.ready(); err != nil {
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(body)
}

func (h *Handler) instrument(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		h.registry.Add("admission_requests_total", metrics.Labels{"method": method}, 1)
		rec := &statusWriter{ResponseWriter: w}
		next(rec, r)
		h.registry.Observe("admission_request_duration_seconds", metrics.Labels{"method": method}, time.Since(start).Seconds())
		if rec.status >= 400 {
			h.registry.Add("admission_errors_total", metrics.Labels{
				"method": method,
				"code":   statusCodeName(rec.status),
			}, 1)
		}
	}
}

func statusCodeName(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusConflict:
		return "conflict"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusServiceUnavailable:
		return "unavailable"
	case http.StatusInternalServerError:
		return "internal"
	default:
		return "other"
	}
}

func (h *Handler) metrics(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if err := h.updateGauges(); err != nil {
		h.writeLeaseError(w, "metrics", err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	if err := h.registry.WritePrometheus(w); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (h *Handler) updateGauges() error {
	snap, err := h.store.Snapshot()
	if err != nil {
		return err
	}
	counts := map[model.LeaseState]int{
		model.LeasePending: 0, model.LeaseActive: 0, model.LeaseReleased: 0,
		model.LeaseExpired: 0, model.LeaseFailed: 0,
	}
	for _, l := range snap.Leases {
		counts[l.State]++
	}
	states := []model.LeaseState{
		model.LeasePending, model.LeaseActive, model.LeaseReleased,
		model.LeaseExpired, model.LeaseFailed,
	}
	series := make([]metrics.Series, 0, len(states))
	for _, state := range states {
		series = append(series, metrics.Series{
			Labels: metrics.Labels{"state": string(state)},
			Value:  float64(counts[state]),
		})
	}
	h.registry.ReplaceGauge("admission_leases", series)
	h.registry.Set("admission_journal_epoch", nil, float64(snap.Epoch))
	h.registry.Set("admission_journal_revision", nil, float64(snap.Revision))
	h.registry.ReplaceGauge("admission_journal_holder_info", []metrics.Series{{
		Labels: metrics.Labels{"holder": h.holder},
		Value:  1,
	}})
	ready := 1.0
	if h.ready != nil {
		if err := h.ready(); err != nil {
			ready = 0
		}
	}
	h.registry.Set("admission_ready", nil, ready)
	return nil
}

type callerIdentity struct {
	Name    string
	Tenants []string
	// Owner is the static card-ownership owner this identity may create for.
	// Empty keeps the legacy lease owner.
	Owner string
	// Admin marks the shared-token compatibility mode. Named callers still
	// own only the leases they created.
	Admin bool
	// EvidenceObserver marks a named caller allowed to submit terminal release
	// evidence in strict mode.
	EvidenceObserver bool
	// ReadOnly marks a named caller restricted to GET /status and
	// GET /live-leases.
	ReadOnly bool
}

type callerContextKey struct{}

func identityFrom(r *http.Request) callerIdentity {
	if r == nil {
		return callerIdentity{}
	}
	identity, _ := r.Context().Value(callerContextKey{}).(callerIdentity)
	return identity
}

func (id callerIdentity) allowsTenant(tenant string) bool {
	return Caller{Name: id.Name, Tenants: id.Tenants}.allowsTenant(tenant)
}

func bearerToken(r *http.Request) (string, bool) {
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	if len(auth) <= len(prefix) || !strings.HasPrefix(auth, prefix) {
		return "", false
	}
	return auth[len(prefix):], true
}

func (h *Handler) authorize(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		identity := callerIdentity{}
		switch {
		case len(h.callers) > 0:
			token, ok := bearerToken(r)
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			matched := false
			for _, caller := range h.callers {
				if subtle.ConstantTimeCompare([]byte(token), []byte(caller.Token)) == 1 {
					identity = callerIdentity{Name: caller.Name, Tenants: append([]string(nil), caller.Tenants...), Owner: caller.Owner, EvidenceObserver: caller.EvidenceObserver, ReadOnly: caller.ReadOnly}
					matched = true
				}
			}
			if !matched {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		case h.token != "":
			token, ok := bearerToken(r)
			if !ok || subtle.ConstantTimeCompare([]byte(token), []byte(h.token)) != 1 {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			identity = callerIdentity{Name: "default", Admin: true}
		}
		if identity.Name != "" {
			r = r.WithContext(context.WithValue(r.Context(), callerContextKey{}, identity))
		}
		next(w, r)
	}
}

// denyEvidenceObserver rejects an evidence_observer credential on every route
// except /complete and /abort so it cannot create, activate, bind, reset, or
// read leases. The terminal routes still require complete evidence.
func (h *Handler) denyEvidenceObserver(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if identityFrom(r).EvidenceObserver {
			writeError(w, http.StatusForbidden, "evidence_observer callers may only call /complete")
			return
		}
		next(w, r)
	}
}

// denyReadOnly rejects a read_only credential on every route except the
// read-only status, live-leases, cards, catalog, and events views. Read-only
// callers cannot select, create, or mutate leases through any lifecycle route.
func (h *Handler) denyReadOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if identityFrom(r).ReadOnly {
			writeError(w, http.StatusForbidden, "read_only callers may only call GET /status, GET /live-leases, GET /cards, GET /catalog, and GET /events")
			return
		}
		next(w, r)
	}
}

func boundedAuditString(value string, limit int) string {
	if len(value) > limit {
		return ""
	}
	return value
}

func truncatedAuditReason(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}

func (h *Handler) recordAudit(event AuditEvent) {
	if h.audit == nil {
		return
	}
	event.Caller = boundedAuditString(event.Caller, maxIdentifierBytes)
	event.RequestID = boundedAuditString(event.RequestID, 128)
	event.PodID = boundedAuditString(event.PodID, maxIdentifierBytes)
	event.CardID = boundedAuditString(event.CardID, maxIdentifierBytes)
	event.Node = boundedAuditString(event.Node, maxIdentifierBytes)
	event.LeaseID = boundedAuditString(event.LeaseID, maxIdentifierBytes)
	event.Reason = truncatedAuditReason(event.Reason, maxAuditReasonBytes)
	if err := h.audit.Append(event); err != nil {
		log.Printf("admission: audit append failed: %v", err)
		h.registry.Add("admission_audit_write_errors_total", nil, 1)
	}
}

func (h *Handler) rejectAdmit(now int64, method string, identity callerIdentity, req AdmitRequest, cardID, node, reason string) {
	h.recordAudit(AuditEvent{
		AtMillis: now, Kind: "reject", Outcome: "error", Method: method,
		Caller: identity.Name, RequestID: req.RequestID, PodID: req.Pod.ID,
		CardID: cardID, Node: node, Reason: reason,
	})
}

// decisionClockError validates the handler clock: negative timestamps are an
// internal 500, while strict freshness also requires a positive decision clock
// and returns 503.
func (h *Handler) decisionClockError(now int64) (int, string) {
	if now < 0 {
		return http.StatusInternalServerError, "admission: clock returned a negative timestamp"
	}
	if h.requireFreshness && now <= 0 {
		return http.StatusServiceUnavailable, "admission: strict freshness requires a positive decision clock"
	}
	return 0, ""
}

func (h *Handler) admit(w http.ResponseWriter, r *http.Request) {
	h.admitRequest(w, r, false)
}

func (h *Handler) reserve(w http.ResponseWriter, r *http.Request) {
	h.admitRequest(w, r, true)
}

// admitRequest handles /admit (reserve=false) and /reserve (reserve=true). It
// validates request fields, resolves the authoritative card and optional device
// binding unless request cards are explicitly allowed, looks up an idempotent
// create replay before card resolution, enforces ownership only for new creates,
// and runs gate/feasibility atomically with lease creation under the store's
// commit clock.
func (h *Handler) admitRequest(w http.ResponseWriter, r *http.Request, reserve bool) {
	method := "admit"
	if reserve {
		method = "reserve"
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req AdmitRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	identity := identityFrom(r)
	now := h.now()
	if status, message := h.decisionClockError(now); status != 0 {
		writeError(w, status, message)
		return
	}
	if err := validatePod(req.Pod); err != nil {
		h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !reserve && h.active && req.Pod.PodUID == "" {
		message := "pod_uid is required for /admit on the active path"
		h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
		writeError(w, http.StatusBadRequest, message)
		return
	}
	if err := validateRequestID(req.RequestID); err != nil {
		h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateIdentifier("card_id", req.CardID); err != nil {
		h.rejectAdmit(now, method, identity, req, "", "", err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateIdentifier("node", req.Node); err != nil {
		h.rejectAdmit(now, method, identity, req, "", "", err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateOptionalToken("device_id", req.DeviceID); err != nil {
		h.rejectAdmit(now, method, identity, req, "", "", err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	nodeForDevice := req.Node
	if nodeForDevice == "" {
		nodeForDevice = req.Card.Node
	}
	canonicalDevice, err := canonicalRequestDeviceID(nodeForDevice, req.DeviceID)
	if err != nil {
		h.rejectAdmit(now, method, identity, req, "", "", err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.DeviceID = canonicalDevice
	if err := validateOptionalToken("partition_id", req.PartitionID); err != nil {
		h.rejectAdmit(now, method, identity, req, "", "", err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.PartitionID != "" && req.DeviceID == "" {
		message := "partition_id requires device_id"
		h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
		writeError(w, http.StatusBadRequest, message)
		return
	}
	if err := validateOptionalToken("claim_id", req.ClaimID); err != nil {
		h.rejectAdmit(now, method, identity, req, "", "", err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateOptionalToken("allocation_id", req.AllocationID); err != nil {
		h.rejectAdmit(now, method, identity, req, "", "", err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateOptionalToken("claim_uid", req.ClaimUID); err != nil {
		h.rejectAdmit(now, method, identity, req, "", "", err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.ClaimUID != "" && req.ClaimID == "" {
		message := "claim_uid requires claim_id"
		h.rejectAdmit(now, method, identity, req, "", "", message)
		writeError(w, http.StatusBadRequest, message)
		return
	}
	if err := validateOptionalToken("source", req.Source); err != nil {
		h.rejectAdmit(now, method, identity, req, "", "", err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Replays must be allowed after the original scheduled window has passed;
	// this structural check uses reference clock 0 and the strict "not in the
	// past" check runs only for new creates after the idempotent replay lookup.
	if !lease.ValidLeaseWindow(0, req.ScheduledStartMillis, req.ScheduledEndMillis) {
		message := "invalid scheduled_start_millis/scheduled_end_millis window"
		h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
		writeError(w, http.StatusBadRequest, message)
		return
	}
	if !lease.ValidHardEnd(0, req.ScheduledStartMillis, req.ScheduledEndMillis, req.HardEndMillis) {
		message := "invalid hard_end_millis"
		h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
		writeError(w, http.StatusBadRequest, message)
		return
	}
	if identity.Name != "" && !identity.allowsTenant(req.Pod.Tenant) {
		message := fmt.Sprintf("caller %q is not allowed to admit tenant %q", identity.Name, req.Pod.Tenant)
		h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
		writeError(w, http.StatusForbidden, message)
		return
	}
	pod := toPod(req.Pod)
	opts := lease.CreateOptions{
		RequestID: req.RequestID, Caller: identity.Name, Admin: identity.Admin, Now: h.now,
		DeviceID: req.DeviceID, PartitionID: req.PartitionID, ClaimID: req.ClaimID, Source: req.Source,
		AllocationID: req.AllocationID, ClaimUID: req.ClaimUID,
		ScheduledStartMillis: req.ScheduledStartMillis, ScheduledEndMillis: req.ScheduledEndMillis,
		HardEndMillis: req.HardEndMillis,
	}
	var card model.Card
	var created model.Lease
	replayed := false
	replayedEarly := false
	lookupReplay := func(placement model.Placement) (model.Lease, bool, bool) {
		if req.RequestID == "" {
			return model.Lease{}, false, true
		}
		replayLease, found, lookupErr := h.store.LookupCreate(pod, placement, reserve, opts)
		if lookupErr != nil {
			h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, lookupErr.Error())
			h.writeLeaseError(w, method, lookupErr)
			return model.Lease{}, false, false
		}
		return replayLease, found, true
	}
	switch {
	case req.Card != (protocol.Card{}):
		if !h.allowRequestCards {
			message := "request-supplied cards are disabled; use card_id and node"
			h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
			writeError(w, http.StatusBadRequest, message)
			return
		}
		if err := validateCard(req.Card); err != nil {
			h.rejectAdmit(now, method, identity, req, req.Card.ID, req.Card.Node, err.Error())
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		card = toCard(req.Card)
		replayLease, found, ok := lookupReplay(model.Placement{Node: card.Node, CardID: card.ID})
		if !ok {
			return
		}
		if found {
			created = replayLease
			replayed = true
			replayedEarly = true
		}
	case h.cards == nil:
		message := "card_id and node are required"
		h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
		writeError(w, http.StatusBadRequest, message)
		return
	default:
		if req.CardID == "" || req.Node == "" {
			message := "card_id and node are required"
			h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
			writeError(w, http.StatusBadRequest, message)
			return
		}
		// Resolve an idempotent create replay before loading the snapshot so a
		// temporary card-source outage does not hide an already-committed lease.
		replayLease, found, ok := lookupReplay(model.Placement{Node: req.Node, CardID: req.CardID})
		if !ok {
			return
		}
		if found {
			created = replayLease
			replayed = true
			replayedEarly = true
		}
		if !replayedEarly {
			cardList, err := h.cards.Cards(now)
			if err != nil {
				h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, err.Error())
				writeError(w, http.StatusServiceUnavailable, err.Error())
				return
			}
			resolved, ok := findCard(cardList, req.Node, req.CardID)
			if !ok {
				message := fmt.Sprintf("card %q was not found on node %q", req.CardID, req.Node)
				h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
				writeError(w, http.StatusNotFound, message)
				return
			}
			card = resolved
		}
	}
	if !replayedEarly {
		if !lease.ValidLeaseWindow(now, req.ScheduledStartMillis, req.ScheduledEndMillis) {
			message := "invalid scheduled_start_millis/scheduled_end_millis window"
			h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
			writeError(w, http.StatusBadRequest, message)
			return
		}
		if !lease.ValidHardEnd(now, req.ScheduledStartMillis, req.ScheduledEndMillis, req.HardEndMillis) {
			message := "invalid hard_end_millis"
			h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
			writeError(w, http.StatusBadRequest, message)
			return
		}
		if status, message := h.validateDeviceBinding(now, card, toPod(req.Pod), req.DeviceID, req.PartitionID); status != 0 {
			h.rejectAdmit(now, method, identity, req, card.ID, card.Node, message)
			writeError(w, status, message)
			return
		}
		// Ownership is enforced only for new creates after authoritative card
		// resolution and before any store mutation. Early replays have already
		// returned the committed lease above, so an ownership change or snapshot
		// outage cannot hide an idempotent replay.
		if h.ownership != nil {
			owner := cardownership.CardOwnerLease
			if identity.Owner != "" {
				owner = cardownership.CardOwner(identity.Owner)
			}
			if ownershipErr := h.ownership.Check(card, owner); ownershipErr != nil {
				message := ErrorCodeCardOwnership + ": " + ownershipErr.Error()
				h.rejectAdmit(now, method, identity, req, card.ID, card.Node, ErrorCodeCardOwnership)
				writeJSON(w, http.StatusConflict, ErrorResponse{
					Error: message,
					Code:  ErrorCodeCardOwnership,
				})
				return
			}
		}
		placement := model.Placement{Node: card.Node, CardID: card.ID}
		// The store invokes checkAt under the writer lock with the same commit
		// clock used for the lease, so the gate, feasibility, and effective-card
		// overlay observe the reloaded lease set rather than a pre-lock snapshot.
		checkAt := func(leases []model.Lease, commitNow int64) error {
			if commitNow < 0 {
				return &requestError{status: http.StatusInternalServerError, message: "admission: clock returned a negative timestamp"}
			}
			if h.maxLiveLeasesPerCard > 0 {
				if live := countLiveLeasesOnCard(leases, placement.CardID); live >= h.maxLiveLeasesPerCard {
					message := fmt.Sprintf("card_occupied: card %q already has %d live lease(s) (limit %d)", placement.CardID, live, h.maxLiveLeasesPerCard)
					return &requestError{status: http.StatusConflict, message: message, code: ErrorCodeCardOccupied}
				}
			}
			effective := effectiveCard(card, leases)
			gate := h.gate
			gate.NowMillis = commitNow
			if decision := gate.Check(pod, effective); !decision.Admit {
				return &requestError{status: http.StatusConflict, message: "gate: " + decision.Reason}
			}
			if fit := h.checker.Check(pod, effective); !fit.Admit {
				return &requestError{status: http.StatusConflict, message: "feasibility: " + fit.Reason}
			}
			return nil
		}
		opts.CheckAt = checkAt
		var err error
		if reserve {
			created, replayed, err = h.store.ReserveWithOptions(pod, placement, card, now, opts)
		} else {
			created, replayed, err = h.store.AdmitWithOptions(pod, placement, card, now, opts)
		}
		if err != nil {
			h.rejectAdmit(now, method, identity, req, card.ID, card.Node, err.Error())
			h.writeLeaseError(w, method, err)
			return
		}
	}
	if created.ID == "" {
		message := "invalid create request: lease manager returned an empty lease"
		h.rejectAdmit(now, method, identity, req, req.CardID, req.Node, message)
		writeError(w, http.StatusBadRequest, message)
		return
	}
	outcome := "ok"
	if replayed {
		outcome = "replay"
	}
	h.recordAudit(AuditEvent{
		AtMillis: now, Kind: method, Outcome: outcome, Method: method,
		Caller: identity.Name, RequestID: created.RequestID, PodID: created.PodID,
		CardID: created.Placement.CardID, Node: created.Placement.Node,
		LeaseID: created.ID, State: string(created.State),
	})
	writeJSON(w, http.StatusOK, LeaseResponse{Lease: toLeaseView(created), Replayed: replayed})
}

type activationCommitStore interface {
	ActivateWithCheckAt(leaseID string, nowMillis int64, opts lease.TransitionOptions, check lease.ActivationCheckAt) (model.Lease, bool, error)
}

func (h *Handler) complete(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, "complete", func(leaseID string, now int64, opts lease.TransitionOptions, _ lease.ActivationCheckAt) (model.Lease, bool, error) {
		return h.store.CompleteWithOptions(leaseID, now, opts)
	})
}

func (h *Handler) abort(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, "abort", func(leaseID string, now int64, opts lease.TransitionOptions, _ lease.ActivationCheckAt) (model.Lease, bool, error) {
		return h.store.AbortWithOptions(leaseID, now, opts)
	})
}

func (h *Handler) activate(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, "activate", func(leaseID string, now int64, opts lease.TransitionOptions, check lease.ActivationCheckAt) (model.Lease, bool, error) {
		if check != nil {
			store, ok := h.store.(activationCommitStore)
			if !ok {
				return model.Lease{}, false, fmt.Errorf("admission: store does not support commit-time activation checks")
			}
			return store.ActivateWithCheckAt(leaseID, now, opts, check)
		}
		return h.store.ActivateWithOptions(leaseID, now, opts)
	})
}

func (h *Handler) unreserve(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, "unreserve", func(leaseID string, now int64, opts lease.TransitionOptions, _ lease.ActivationCheckAt) (model.Lease, bool, error) {
		return h.store.UnreserveWithOptions(leaseID, now, opts)
	})
}

func (h *Handler) heartbeat(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, "heartbeat", func(leaseID string, now int64, opts lease.TransitionOptions, _ lease.ActivationCheckAt) (model.Lease, bool, error) {
		return h.store.MarkActiveWithOptions(leaseID, now, opts)
	})
}

// bind applies POST /bind, forwarding immutable claim and Pod identity fields
// to the store. Repeated identical bindings are successful no-ops; unknown or
// foreign leases are reported as forbidden to named non-admin callers so the
// endpoint cannot enumerate lease IDs.
func (h *Handler) bind(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req BindRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	identity := identityFrom(r)
	now := h.now()
	if status, message := h.decisionClockError(now); status != 0 {
		writeError(w, status, message)
		return
	}
	if req.LeaseID == "" {
		writeError(w, http.StatusBadRequest, "lease_id is required")
		return
	}
	if err := validateIdentifier("lease_id", req.LeaseID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateRequestID(req.RequestID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, field := range []struct{ name, value string }{
		{"claim_id", req.ClaimID}, {"claim_uid", req.ClaimUID}, {"pod_uid", req.PodUID},
	} {
		if err := validateOptionalToken(field.name, field.value); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if req.ClaimID == "" && req.ClaimUID == "" && req.PodUID == "" {
		writeError(w, http.StatusBadRequest, "at least one of claim_id, claim_uid, or pod_uid is required")
		return
	}
	updated, replayed, err := h.store.BindWithOptions(req.LeaseID, now, lease.BindOptions{
		ClaimID: req.ClaimID, ClaimUID: req.ClaimUID, PodUID: req.PodUID,
		RequestID: req.RequestID, Caller: identity.Name, Admin: identity.Admin,
	})
	if err != nil {
		h.recordAudit(AuditEvent{AtMillis: now, Kind: "bind", Outcome: "error", Method: "bind", Caller: identity.Name, RequestID: req.RequestID, LeaseID: req.LeaseID, Reason: err.Error()})
		responseErr := err
		if identity.Name != "" && !identity.Admin && errors.Is(err, lease.ErrLeaseNotFound) {
			responseErr = fmt.Errorf("%w: lease %q", lease.ErrForbidden, req.LeaseID)
		}
		h.writeLeaseError(w, "bind", responseErr)
		return
	}
	outcome := "ok"
	if replayed {
		outcome = "replay"
	}
	h.recordAudit(AuditEvent{
		AtMillis: now, Kind: "bind", Outcome: outcome, Method: "bind", Caller: identity.Name, RequestID: req.RequestID,
		LeaseID: updated.ID, State: string(updated.State),
	})
	writeJSON(w, http.StatusOK, LeaseResponse{Lease: toLeaseView(updated), Replayed: replayed})
}

type activationRejection struct {
	rejected bool
	status   int
	code     string
	message  string
	lease    model.Lease
}

type activationRejectionError struct {
	rejection activationRejection
}

func (e *activationRejectionError) Error() string { return e.rejection.message }

// checkFreshActivationAt revalidates the pending lease against the trusted card
// and device sources using the store snapshot captured under the activation
// writer lock. The activating lease is excluded from the effective-card overlay
// because its own pending hold is what is being checked.
func (h *Handler) checkFreshActivationAt(now int64, current model.Lease, leases []model.Lease) activationRejection {
	if h.cards == nil {
		return activationRejection{
			rejected: true, status: http.StatusServiceUnavailable,
			code: ErrorCodeActivationCardSource, message: "activation: card source is unavailable", lease: current,
		}
	}
	cards, err := h.cards.Cards(now)
	if err != nil {
		return activationRejection{
			rejected: true, status: http.StatusServiceUnavailable,
			code: ErrorCodeActivationCardSource, message: "activation: card source: " + err.Error(), lease: current,
		}
	}
	card, ok := findCard(cards, current.Placement.Node, current.Placement.CardID)
	if !ok {
		return activationRejection{
			rejected: true, status: http.StatusConflict, code: ErrorCodeActivationRejected,
			message: fmt.Sprintf("activation: card %q was not found on node %q", current.Placement.CardID, current.Placement.Node),
			lease:   current,
		}
	}
	otherLeases := make([]model.Lease, 0, len(leases))
	for _, item := range leases {
		if item.ID == current.ID {
			continue
		}
		otherLeases = append(otherLeases, item)
	}
	effective := effectiveCard(card, otherLeases)
	pod := model.Pod{
		ID: current.PodID, PodUID: current.PodUID, Slices: current.Slices, MemoryMiB: current.MemoryMiB,
		DurationMillis: current.DurationMillis, DeadlineMillis: current.DeadlineMillis,
		Priority: current.Priority, Tenant: current.Tenant, Sensitive: current.Sensitive,
	}
	gate := h.gate
	gate.NowMillis = now
	if decision := gate.Check(pod, effective); !decision.Admit {
		return activationRejection{
			rejected: true, status: http.StatusConflict, code: ErrorCodeActivationRejected,
			message: "activation: gate: " + decision.Reason, lease: current,
		}
	}
	if fit := h.checker.Check(pod, effective); !fit.Admit {
		return activationRejection{
			rejected: true, status: http.StatusConflict, code: ErrorCodeActivationRejected,
			message: "activation: feasibility: " + fit.Reason, lease: current,
		}
	}
	if status, message := h.validateDeviceBinding(now, card, pod, current.DeviceID, current.PartitionID); status != 0 {
		code := ErrorCodeActivationRejected
		responseStatus := http.StatusConflict
		if status == http.StatusServiceUnavailable {
			code = ErrorCodeActivationCardSource
			responseStatus = http.StatusServiceUnavailable
		}
		return activationRejection{
			rejected: true, status: responseStatus, code: code,
			message: "activation: device: " + message, lease: current,
		}
	}
	return activationRejection{}
}

// transition applies one identity-bound lease transition. Unknown or foreign
// lease IDs are reported as forbidden for named non-admin callers to avoid
// enumeration. For /activate it resamples h.now inside the store writer lock
// via opts.Now, applies the opt-in activation-window and freshness/device
// checks, and maps revalidation rejection to activation_rejected,
// activation_card_source_unavailable, or activation_window_elapsed. Terminal
// evidence is accepted only for /complete and /abort; when required, active
// and bound pending leases must supply complete evidence, while unbound pending
// leases keep legacy behavior.
func (h *Handler) transition(w http.ResponseWriter, r *http.Request, method string, apply func(string, int64, lease.TransitionOptions, lease.ActivationCheckAt) (model.Lease, bool, error)) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req LeaseIDRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	identity := identityFrom(r)
	caller := identity.Name
	now := h.now()
	if status, message := h.decisionClockError(now); status != 0 {
		writeError(w, status, message)
		return
	}
	if req.LeaseID == "" {
		h.recordAudit(AuditEvent{AtMillis: now, Kind: method, Outcome: "error", Method: method, Caller: caller, RequestID: req.RequestID, Reason: "lease_id is required"})
		writeError(w, http.StatusBadRequest, "lease_id is required")
		return
	}
	if err := validateIdentifier("lease_id", req.LeaseID); err != nil {
		h.recordAudit(AuditEvent{AtMillis: now, Kind: method, Outcome: "error", Method: method, Caller: caller, RequestID: req.RequestID, Reason: err.Error()})
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateRequestID(req.RequestID); err != nil {
		h.recordAudit(AuditEvent{AtMillis: now, Kind: method, Outcome: "error", Method: method, Caller: caller, RequestID: req.RequestID, LeaseID: req.LeaseID, Reason: err.Error()})
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.TerminalEvidence != nil && method != "complete" && method != "abort" {
		h.recordAudit(AuditEvent{AtMillis: now, Kind: method, Outcome: "error", Method: method, Caller: caller, RequestID: req.RequestID, LeaseID: req.LeaseID, Reason: "terminal_evidence is only valid for complete or abort"})
		writeError(w, http.StatusBadRequest, "terminal_evidence is only valid for complete or abort")
		return
	}
	hasCompleteEvidence := req.TerminalEvidence != nil && req.TerminalEvidence.Complete()
	if identity.EvidenceObserver {
		if method != "complete" && method != "abort" {
			h.recordAudit(AuditEvent{AtMillis: now, Kind: method, Outcome: "error", Method: method, Caller: caller, RequestID: req.RequestID, LeaseID: req.LeaseID, Reason: "evidence_observer callers may only call /complete or /abort"})
			writeError(w, http.StatusForbidden, "evidence_observer callers may only call /complete or /abort")
			return
		}
		if !hasCompleteEvidence {
			h.recordAudit(AuditEvent{AtMillis: now, Kind: method, Outcome: "error", Method: method, Caller: caller, RequestID: req.RequestID, LeaseID: req.LeaseID, Reason: "evidence observer requires complete terminal evidence"})
			writeJSON(w, http.StatusConflict, ErrorResponse{
				Error: "terminal_evidence_required: evidence observer callers must supply complete terminal evidence",
				Code:  ErrorCodeTerminalEvidenceRequired,
			})
			return
		}
	}
	opts := lease.TransitionOptions{
		Caller: caller, RequestID: req.RequestID, Kind: method,
		Admin: identity.Admin || (identity.EvidenceObserver && (method == "complete" || method == "abort") && hasCompleteEvidence),
	}
	if method == "activate" {
		// Resample the clock inside the store writer lock so freshness, window,
		// and the activation timestamp share one commit time even if the request
		// waited on the lock. Replays return before this clock is sampled.
		opts.Now = h.now
	}
	if method == "activate" && h.requireActivationWindow {
		opts.EnforceActivationWindow = true
	}
	if req.TerminalEvidence != nil {
		if len(h.callers) > 0 && !identity.EvidenceObserver {
			writeError(w, http.StatusForbidden, "terminal evidence requires an evidence observer caller")
			return
		}
		evidence := *req.TerminalEvidence
		if len(h.callers) > 0 {
			if evidence.ObservedBy != "" && evidence.ObservedBy != identity.Name {
				h.recordAudit(AuditEvent{AtMillis: now, Kind: method, Outcome: "error", Method: method, Caller: caller, RequestID: req.RequestID, LeaseID: req.LeaseID, Reason: "observed_by does not match authenticated caller"})
				writeError(w, http.StatusForbidden, fmt.Sprintf("observed_by %q must match authenticated caller %q", evidence.ObservedBy, identity.Name))
				return
			}
			evidence.ObservedBy = identity.Name
		} else if evidence.ObservedBy == "" {
			evidence.ObservedBy = identity.Name
		}
		opts.Evidence = &evidence
	}
	if h.requireTerminalEvidence && (method == "complete" || method == "abort") {
		opts.RequireEvidence = true
	}
	if h.evidenceMaxAgeMillis > 0 && (method == "complete" || method == "abort") {
		opts.EvidenceMaxAgeMillis = h.evidenceMaxAgeMillis
	}
	var activationCheck lease.ActivationCheckAt
	if method == "activate" && h.requireFreshActivation {
		activationCheck = func(current model.Lease, leases []model.Lease, commitNow int64) error {
			rejection := h.checkFreshActivationAt(commitNow, current, leases)
			if rejection.rejected {
				return &activationRejectionError{rejection: rejection}
			}
			return nil
		}
	}
	updated, replayed, err := apply(req.LeaseID, now, opts, activationCheck)
	if err != nil {
		var rejectionErr *activationRejectionError
		if errors.As(err, &rejectionErr) {
			check := rejectionErr.rejection
			h.recordAudit(AuditEvent{
				AtMillis: now, Kind: method, Outcome: "error", Method: method,
				Caller: caller, RequestID: req.RequestID, LeaseID: req.LeaseID,
				PodID: check.lease.PodID, CardID: check.lease.Placement.CardID, Node: check.lease.Placement.Node,
				Reason: check.message,
			})
			writeJSON(w, check.status, ErrorResponse{Error: check.message, Code: check.code})
			return
		}
		h.recordAudit(AuditEvent{AtMillis: now, Kind: method, Outcome: "error", Method: method, Caller: caller, RequestID: req.RequestID, LeaseID: req.LeaseID, Reason: err.Error()})
		responseErr := err
		if identity.Name != "" && !identity.Admin && errors.Is(err, lease.ErrLeaseNotFound) {
			// Named callers get the same 403 for an unknown or foreign lease ID
			// so the transition endpoints cannot be used to enumerate leases.
			responseErr = fmt.Errorf("%w: lease %q", lease.ErrForbidden, req.LeaseID)
		}
		h.writeLeaseError(w, method, responseErr)
		return
	}
	outcome := "ok"
	if replayed {
		outcome = "replay"
	}
	h.recordAudit(AuditEvent{
		AtMillis: now, Kind: method, Outcome: outcome, Method: method, Caller: caller, RequestID: req.RequestID,
		PodID: updated.PodID, CardID: updated.Placement.CardID, Node: updated.Placement.Node,
		LeaseID: updated.ID, State: string(updated.State),
	})
	writeJSON(w, http.StatusOK, LeaseResponse{Lease: toLeaseView(updated), Replayed: replayed})
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if r.ContentLength > 0 {
		writeError(w, http.StatusBadRequest, "status does not accept a request body")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "status does not accept query parameters")
		return
	}
	snap, err := h.store.Snapshot()
	if err != nil {
		h.writeLeaseError(w, "status", err)
		return
	}
	resp := StatusResponse{
		Epoch:         snap.Epoch,
		Revision:      snap.Revision,
		Holder:        h.holder,
		AuditSequence: h.audit.LastSequence(),
	}
	identity := identityFrom(r)
	tenantScoped := len(identity.Tenants) > 0
	views := make([]LeaseView, 0, len(snap.Leases))
	for _, l := range snap.Leases {
		if tenantScoped && !identity.allowsTenant(l.Tenant) {
			continue
		}
		views = append(views, toLeaseView(l))
		if l.State == model.LeaseActive || l.State == model.LeasePending {
			resp.Live++
		} else {
			resp.Terminal++
		}
	}
	resp.Leases = views
	writeJSON(w, http.StatusOK, resp)
}

// liveLeases serves GET /live-leases: a minimized, read-only view of pending
// and active leases for cross-replica or restart hydration. Only full-visibility
// identities may read it; tenant-scoped named callers receive 403 because the
// response cannot be tenant-filtered without disclosing fields this route
// intentionally omits.
func (h *Handler) liveLeases(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	identity := identityFrom(r)
	if len(identity.Tenants) > 0 {
		writeError(w, http.StatusForbidden, fmt.Sprintf("caller %q is not allowed to read all live leases", identity.Name))
		return
	}
	if r.ContentLength > 0 {
		writeError(w, http.StatusBadRequest, "live-leases does not accept a request body")
		return
	}
	node, err := parseLiveLeasesQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var leases []model.Lease
	if liveStore, ok := h.store.(LiveLeaseStore); ok {
		loaded, err := liveStore.LiveLeases()
		if err != nil {
			h.writeLeaseError(w, "live-leases", err)
			return
		}
		leases = loaded
	} else {
		snap, err := h.store.Snapshot()
		if err != nil {
			h.writeLeaseError(w, "live-leases", err)
			return
		}
		leases = snap.Leases
	}
	views := make([]LiveLeaseView, 0, len(leases))
	for _, l := range leases {
		if l.State != model.LeasePending && l.State != model.LeaseActive {
			continue
		}
		if node != "" && l.Placement.Node != node {
			continue
		}
		views = append(views, LiveLeaseView{
			ID:               l.ID,
			PodID:            l.PodID,
			PodUID:           l.PodUID,
			PodBoundMillis:   l.PodBoundMillis,
			Node:             l.Placement.Node,
			CardID:           l.Placement.CardID,
			DeviceID:         l.DeviceID,
			PartitionID:      l.PartitionID,
			ClaimUID:         l.ClaimUID,
			Source:           l.Source,
			State:            string(l.State),
			StartMillis:      l.StartMillis,
			ActivationMillis: l.ActivationMillis,
			Slices:           l.Slices,
			MemoryMiB:        l.MemoryMiB,
		})
	}
	sort.Slice(views, func(i, j int) bool { return views[i].ID < views[j].ID })
	writeJSON(w, http.StatusOK, LiveLeasesResponse{Leases: views})
}

func parseLiveLeasesQuery(rawQuery string) (string, error) {
	if rawQuery == "" {
		return "", nil
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", fmt.Errorf("invalid query: %w", err)
	}
	for key, entries := range values {
		if key != "node" {
			return "", fmt.Errorf("unknown query parameter %q", key)
		}
		if len(entries) != 1 {
			return "", fmt.Errorf("query parameter %q must be specified once", key)
		}
	}
	entries, ok := values["node"]
	if !ok {
		return "", nil
	}
	node := entries[0]
	if node == "" {
		return "", fmt.Errorf("node must not be empty")
	}
	if err := validateIdentifier("node", node); err != nil {
		return "", err
	}
	return node, nil
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	return false
}

func decodeJSON(w http.ResponseWriter, r *http.Request, out any) error {
	if r.Body == nil {
		return fmt.Errorf("request body is required")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	return strictjson.Decode(data, out)
}

type requestError struct {
	status  int
	message string
	code    string
}

func (e *requestError) Error() string { return e.message }

// writeLeaseError writes a lease error response and updates the G-26
// observability counters. Fenced and stale-writer rejections, and commit
// uncertainties, get dedicated counters in addition to the HTTP error code.
//
// Status mapping: malformed create input and terminal evidence are 400;
// conflicts, window bounds, and missing required evidence are 409; forbidden is
// 403; unknown leases are 404; fenced, stale, busy, or unknown-outcome errors
// are 503; and commit_uncertain is 500. Activation-specific and ownership
// errors are written by their call sites with explicit codes.
func (h *Handler) writeLeaseError(w http.ResponseWriter, method string, err error) {
	if h != nil && h.registry != nil {
		labels := metrics.Labels{"method": method}
		if errors.Is(err, lease.ErrFenced) {
			h.registry.Add("admission_fenced_total", labels, 1)
		}
		if errors.Is(err, lease.ErrStaleRevision) {
			h.registry.Add("admission_stale_writer_total", labels, 1)
		}
		if errors.Is(err, lease.ErrCommitUncertain) {
			h.registry.Add("admission_commit_uncertain_total", labels, 1)
		}
		if errors.Is(err, lease.ErrOutcomeUnknown) {
			h.registry.Add("admission_outcome_unknown_total", labels, 1)
		}
	}
	writeLeaseError(w, err)
}

func writeLeaseError(w http.ResponseWriter, err error) {
	var reqErr *requestError
	if errors.As(err, &reqErr) {
		if reqErr.code != "" {
			writeJSON(w, reqErr.status, ErrorResponse{Error: reqErr.message, Code: reqErr.code})
			return
		}
		writeError(w, reqErr.status, reqErr.message)
		return
	}
	switch {
	case errors.Is(err, lease.ErrLeaseNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, lease.ErrForbidden):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, lease.ErrInvalidTransition), errors.Is(err, lease.ErrConflict), errors.Is(err, lease.ErrCapacity),
		errors.Is(err, lease.ErrClockRegression), errors.Is(err, lease.ErrBeforeWindow),
		errors.Is(err, lease.ErrPodUIDRequired):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, lease.ErrRequestCompacted):
		response := ErrorResponse{Error: err.Error(), Code: ErrorCodeRequestCompacted}
		var compacted *lease.RequestCompactedError
		if errors.As(err, &compacted) && compacted != nil {
			response.LeaseID = compacted.LeaseID
		}
		writeJSON(w, http.StatusConflict, response)
	case errors.Is(err, lease.ErrInvalidCreate):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, lease.ErrInvalidTerminalEvidence):
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: err.Error(), Code: ErrorCodeInvalidTerminalEvidence})
	case errors.Is(err, lease.ErrTerminalEvidenceRequired):
		writeJSON(w, http.StatusConflict, ErrorResponse{Error: err.Error(), Code: ErrorCodeTerminalEvidenceRequired})
	case errors.Is(err, lease.ErrAfterWindow):
		writeJSON(w, http.StatusConflict, ErrorResponse{Error: err.Error(), Code: ErrorCodeActivationWindowElapsed})
	case errors.Is(err, lease.ErrFenced), errors.Is(err, lease.ErrStaleRevision), errors.Is(err, lease.ErrWriterBusy):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, lease.ErrOutcomeUnknown):
		writeJSON(w, http.StatusServiceUnavailable, ErrorResponse{
			Error: err.Error(),
			Code:  "outcome_unknown",
		})
	case errors.Is(err, lease.ErrCommitUncertain):
		// The journal rename committed; only directory durability is uncertain.
		// Keep the 500 status for compatibility but expose an explicit code so
		// clients do not treat it as a generic uncommitted failure.
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{
			Error: err.Error(),
			Code:  ErrorCodeCommitUncertain,
		})
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, ErrorResponse{Error: message})
}

func validatePod(p protocol.Pod) error {
	if p.ID == "" {
		return fmt.Errorf("pod has no id")
	}
	if err := validateIdentifier("pod id", p.ID); err != nil {
		return err
	}
	if err := validateIdentifier("pod tenant", p.Tenant); err != nil {
		return err
	}
	if p.Slices < 0 {
		return fmt.Errorf("pod %q has a negative slice count", p.ID)
	}
	if p.MemoryMiB < 0 {
		return fmt.Errorf("pod %q has a negative memory request", p.ID)
	}
	if p.DeadlineMillis < 0 {
		return fmt.Errorf("pod %q has a negative deadline", p.ID)
	}
	if p.DurationMillis < 0 {
		return fmt.Errorf("pod %q has a negative duration", p.ID)
	}
	if p.Priority < 0 {
		return fmt.Errorf("pod %q has a negative priority", p.ID)
	}
	if err := validateOptionalToken("pod uid", p.PodUID); err != nil {
		return fmt.Errorf("pod %q: %w", p.ID, err)
	}
	return nil
}

func validateOptionalToken(label, value string) error {
	if len(value) > maxIdentifierBytes {
		return fmt.Errorf("%s must be at most %d bytes", label, maxIdentifierBytes)
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("%s must contain printable non-space ASCII characters", label)
		}
	}
	return nil
}

func validateIdentifier(label, value string) error {
	if len(value) > maxIdentifierBytes {
		return fmt.Errorf("%s must be at most %d bytes", label, maxIdentifierBytes)
	}
	return nil
}

func validateRequestID(requestID string) error {
	if requestID == "" {
		return nil
	}
	if len(requestID) > 128 {
		return fmt.Errorf("request_id must be at most 128 bytes")
	}
	for _, r := range requestID {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("request_id must contain printable non-space ASCII characters")
		}
	}
	return nil
}

func countLiveLeasesOnCard(leases []model.Lease, cardID string) int {
	count := 0
	for _, lease := range leases {
		if lease.State != model.LeasePending && lease.State != model.LeaseActive {
			continue
		}
		if lease.Placement.CardID != cardID {
			continue
		}
		count++
	}
	return count
}

func validateCard(c protocol.Card) error {
	if c.ID == "" {
		return fmt.Errorf("card has no id")
	}
	if err := validateIdentifier("card id", c.ID); err != nil {
		return err
	}
	if c.Node == "" {
		return fmt.Errorf("card %q has no node", c.ID)
	}
	if err := validateIdentifier("card node", c.Node); err != nil {
		return fmt.Errorf("card %q: %w", c.ID, err)
	}
	if len(c.Form) > 32 {
		return fmt.Errorf("card %q has an unknown form", c.ID)
	}
	switch model.Form(c.Form) {
	case "", model.FormTimeSlice, model.FormVGPU, model.FormWhole:
	default:
		return fmt.Errorf("card %q has unknown form %q", c.ID, c.Form)
	}
	if c.SliceCount < 0 || c.UsedSlices < 0 || c.UsedSlices > c.SliceCount {
		return fmt.Errorf("card %q has an invalid slice count", c.ID)
	}
	if c.MeasuredUsedSlices < 0 || c.MeasuredUsedSlices > c.SliceCount {
		return fmt.Errorf("card %q has an invalid measured slice count", c.ID)
	}
	if !c.MeasuredSliceKnown && c.MeasuredUsedSlices != 0 {
		return fmt.Errorf("card %q measured used slices %d conflicts with measured_slice_known=false", c.ID, c.MeasuredUsedSlices)
	}
	if c.MemoryMiB < 0 || c.DeclaredFreeMiB < 0 || c.MeasuredFreeMiB < 0 || c.MeasuredUsedMiB < 0 || c.MeasuredAtMillis < 0 || c.DeclaredSampledAtMillis < 0 {
		return fmt.Errorf("card %q has a negative memory or timestamp value", c.ID)
	}
	if c.DeclaredFreeMiB > c.MemoryMiB || !model.ValidMemorySplit(c.MemoryMiB, c.MeasuredFreeMiB, c.MeasuredUsedMiB) {
		return fmt.Errorf("card %q has an inconsistent memory view", c.ID)
	}
	if c.SensitiveUsedMiB < 0 || c.SensitiveUsedMiB > c.MeasuredUsedMiB || c.SensitiveUsedMiB > c.MemoryMiB {
		return fmt.Errorf("card %q has an invalid sensitive used value", c.ID)
	}
	if err := model.ValidateCardIdentity(model.Card{ID: c.ID, UUID: c.UUID, PCIAddress: c.PCIAddress}); err != nil {
		return err
	}
	if err := model.ValidateCardDeclared(model.Card{
		ID: c.ID, DeclaredSource: c.DeclaredSource,
		AllocatorID: c.AllocatorID, AllocatorEpoch: c.AllocatorEpoch,
		AllocatorSequence: c.AllocatorSequence, DeclaredSampledAtMillis: c.DeclaredSampledAtMillis,
	}); err != nil {
		return err
	}
	return nil
}

func toPod(p protocol.Pod) model.Pod {
	return model.Pod{
		ID: p.ID, PodUID: p.PodUID, Slices: p.Slices, MemoryMiB: p.MemoryMiB,
		DurationMillis: p.DurationMillis, DeadlineMillis: p.DeadlineMillis, Priority: p.Priority,
		Tenant: p.Tenant, Sensitive: p.Sensitive,
	}
}

func toCard(c protocol.Card) model.Card {
	return model.Card{
		ID: c.ID, Node: c.Node, UUID: c.UUID, PCIAddress: c.PCIAddress, Form: model.Form(c.Form),
		SliceCount: c.SliceCount, UsedSlices: c.UsedSlices,
		MeasuredUsedSlices: c.MeasuredUsedSlices, MeasuredSliceKnown: c.MeasuredSliceKnown,
		MemoryMiB:       c.MemoryMiB,
		DeclaredFreeMiB: c.DeclaredFreeMiB, DeclaredSampledAtMillis: c.DeclaredSampledAtMillis,
		DeclaredSource: c.DeclaredSource, AllocatorID: c.AllocatorID,
		AllocatorEpoch: c.AllocatorEpoch, AllocatorSequence: c.AllocatorSequence,
		MeasuredFreeMiB: c.MeasuredFreeMiB,
		MeasuredUsedMiB: c.MeasuredUsedMiB, SensitiveUsedMiB: c.SensitiveUsedMiB,
		MeasuredAtMillis: c.MeasuredAtMillis, Stale: c.Stale,
	}
}

func toLeaseView(l model.Lease) LeaseView {
	var history []model.LeaseTransition
	if len(l.TransitionHistory) > 0 {
		history = make([]model.LeaseTransition, len(l.TransitionHistory))
		copy(history, l.TransitionHistory)
	}
	return LeaseView{
		ID: l.ID, PodID: l.PodID, PodUID: l.PodUID, PodBoundMillis: l.PodBoundMillis,
		CardID: l.Placement.CardID, Node: l.Placement.Node,
		DeviceID: l.DeviceID, PartitionID: l.PartitionID, ClaimID: l.ClaimID, AllocationID: l.AllocationID,
		ClaimUID: l.ClaimUID, Source: l.Source,
		ScheduledStartMillis: l.ScheduledStartMillis, ScheduledEndMillis: l.ScheduledEndMillis,
		HardEndMillis: l.HardEndMillis,
		State:         string(l.State), DurationMillis: l.DurationMillis,
		StartMillis: l.StartMillis, ActivationMillis: l.ActivationMillis,
		EndMillis: l.EndMillis, LastActiveMillis: l.LastActiveMillis, MemoryMiB: l.MemoryMiB, Slices: l.Slices,
		Tenant: l.Tenant, Sensitive: l.Sensitive,
		RequestID: l.RequestID, Caller: l.Caller,
		TransitionHistory: history,
	}
}
