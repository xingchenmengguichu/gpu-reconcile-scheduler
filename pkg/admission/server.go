package admission

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

// ServerOptions configures Run.
type ServerOptions struct {
	Addr    string
	Store   LeaseStore
	Gate    reconcile.Gate
	Checker feasibility.Checker
	Cards   CardSource
	// Devices optionally supplies the exact DRA device/partition inventory
	// required for requests that carry device_id or partition_id.
	Devices DeviceSource
	// NodeZones optionally maps node names to zone names for zone-filtered
	// /reserve-selection requests. Empty leaves zone filtering unconfigured.
	NodeZones         map[string]string
	AllowRequestCards bool
	// RequireFreshness opts into strict freshness validation: MaxAgeMillis must
	// be positive unless AllowNoMaxAge is set, and decision paths require a
	// positive clock. Default false preserves legacy behavior.
	RequireFreshness bool
	// AllowNoMaxAge explicitly permits MaxAgeMillis=0 under RequireFreshness.
	AllowNoMaxAge bool
	// RequireFreshActivation opts into revalidating pending leases against the
	// trusted card source and, when configured, exact device inventory at
	// /activate time. It requires Cards and returns activation_rejected (409) on
	// stale, future, declared-invalid, shortfall, infeasible, or device-mismatched
	// cards while leaving the pending lease unchanged.
	RequireFreshActivation bool
	// RequireActivationWindow opts into rejecting /activate at/after the lease
	// scheduled or hard end with 409 activation_window_elapsed while leaving
	// the pending lease unchanged. Default false preserves legacy behavior.
	RequireActivationWindow bool
	// RequireTerminalEvidence opts into requiring structured PodGone and
	// DeviceReleased evidence on /complete and /abort for active leases.
	// Pending leases keep legacy behavior; default false preserves legacy.
	RequireTerminalEvidence bool
	// EvidenceMaxAgeMillis bounds how old device_released_at_millis may be at a
	// terminal transition. The active contract requires a positive value.
	EvidenceMaxAgeMillis int64
	// MaxLiveLeasesPerCard bounds how many pending or active leases may occupy
	// one card at once. Zero keeps legacy unlimited behavior; activeLoop sets
	// one. It is enforced atomically during /admit and /reserve.
	MaxLiveLeasesPerCard int
	// Ownership optionally enforces the static ownership manifest for new
	// creates. It is mutually exclusive with AllowRequestCards and validated
	// before serving.
	Ownership *cardownership.Policy
	Token     string
	Callers   []Caller
	// RateLimit enables opt-in per-credential in-memory token-bucket rate
	// limiting. Zero values disable it; when enabled, Token or Callers
	// authentication is required.
	RateLimit RateLimit
	// Audit optionally persists append-only decision, lifecycle, reclaim, and
	// compaction events.
	Audit   *AuditLog
	TLSCert string
	TLSKey  string
	// ClientCA optionally points to a PEM CA bundle used to require and verify
	// a client certificate. It requires TLSCert and TLSKey. Empty preserves
	// server-only TLS behavior.
	ClientCA        string
	IdleAfterMillis int64
	// RetentionMillis enables terminal-lease compaction for leases whose
	// EndMillis is strictly before now - RetentionMillis. Zero disables it.
	RetentionMillis int64
	Interval        time.Duration
	// ReadyTimeout bounds the journal writability probe used by /readyz. Zero
	// uses a short default; the probe returns 503 instead of blocking when a
	// writer holds the store locks.
	ReadyTimeout time.Duration
	// OperationTimeout bounds ordinary Store operations (admission, status,
	// transitions, reclaim, compaction) and maps a held lock to HTTP 503.
	// Zero leaves Store operations blocking until the lock is available.
	OperationTimeout time.Duration
	// Registry is shared with the handler so maintenance audit failures use
	// the same metric as request audit failures. Nil creates a private one.
	Registry *metrics.Registry
	// Holder is optional operator-supplied ownership metadata exposed on
	// /status and the journal holder gauge.
	Holder string
	// Now overrides the clock for tests; nil uses time.Now.
	Now func() int64
}

// ValidateActive checks that server options satisfy the active contract.
// Request-supplied cards, AllowNoMaxAge, shared-token or open authentication,
// missing creator/observer named callers, and a disabled or zero-age gate are
// rejected; RequireFreshActivation and RequireTerminalEvidence are enabled
// unconditionally by RunActive.
func (o ServerOptions) ValidateActive() error {
	if err := o.Gate.ValidateActive(); err != nil {
		return fmt.Errorf("admission: %w", err)
	}
	if o.AllowNoMaxAge {
		return fmt.Errorf("admission: AllowNoMaxAge is not allowed on the active contract")
	}
	if o.AllowRequestCards {
		return fmt.Errorf("admission: request-supplied cards are not allowed on the active contract; use Run for explicit legacy development mode")
	}
	if o.Cards == nil {
		return fmt.Errorf("admission: a trusted card source is required on the active contract")
	}
	if o.Token != "" {
		return fmt.Errorf("admission: shared bearer token authentication is not allowed on the active contract; configure named callers")
	}
	if err := ValidateActiveCallers(o.Callers); err != nil {
		return err
	}
	if o.EvidenceMaxAgeMillis <= 0 {
		return fmt.Errorf("admission: active contract requires EvidenceMaxAgeMillis > 0")
	}
	return nil
}

// validate rejects inconsistent options before the server starts or the store
// is mutated; it includes TLS pairs, auth modes, strict flag combinations,
// ownership manifest validation, checker policy, and non-negative maintenance
// intervals/timeouts.
func (o ServerOptions) validate() error {
	if o.Store == nil {
		return fmt.Errorf("admission: store is required")
	}
	if o.AllowRequestCards && o.Ownership != nil {
		return fmt.Errorf("admission: ownership cannot be combined with request-supplied cards")
	}
	if o.Ownership != nil {
		if err := o.Ownership.Validate(); err != nil {
			return fmt.Errorf("admission: ownership: %w", err)
		}
	}
	if err := ValidateNodeZones(o.NodeZones); err != nil {
		return fmt.Errorf("admission: %w", err)
	}
	if (o.TLSCert == "") != (o.TLSKey == "") {
		return fmt.Errorf("admission: TLS certificate and key are required together")
	}
	if o.ClientCA != "" && o.TLSCert == "" {
		return fmt.Errorf("admission: -client-ca requires -tls-cert and -tls-key")
	}
	if o.Token != "" && len(o.Callers) > 0 {
		return fmt.Errorf("admission: token and callers are mutually exclusive")
	}
	if err := validateRateLimitAuth(o.RateLimit, o.Token, o.Callers); err != nil {
		return err
	}
	if o.Gate.MarginMiB < 0 {
		return fmt.Errorf("admission: margin must be >= 0")
	}
	if o.Gate.MaxAgeMillis < 0 {
		return fmt.Errorf("admission: max age must be >= 0")
	}
	if o.Gate.DeclaredMaxAgeMillis < 0 {
		return fmt.Errorf("admission: declared max age must be >= 0")
	}
	if o.EvidenceMaxAgeMillis < 0 {
		return fmt.Errorf("admission: evidence max age must be >= 0")
	}
	if o.MaxLiveLeasesPerCard < 0 {
		return fmt.Errorf("admission: MaxLiveLeasesPerCard must be >= 0")
	}
	if o.RequireFreshness && o.Gate.MaxAgeMillis <= 0 && !o.AllowNoMaxAge {
		return fmt.Errorf("admission: RequireFreshness requires max age > 0 unless AllowNoMaxAge is true")
	}
	if o.RequireFreshActivation && o.Cards == nil {
		return fmt.Errorf("admission: RequireFreshActivation requires a trusted card source")
	}
	if o.IdleAfterMillis < 0 {
		return fmt.Errorf("admission: idle-after must be >= 0")
	}
	if o.RetentionMillis < 0 {
		return fmt.Errorf("admission: retention must be >= 0")
	}
	if o.Interval <= 0 {
		return fmt.Errorf("admission: reclaim interval must be > 0")
	}
	if o.ReadyTimeout < 0 {
		return fmt.Errorf("admission: readiness timeout must be >= 0")
	}
	if o.OperationTimeout < 0 {
		return fmt.Errorf("admission: operation timeout must be >= 0")
	}
	if err := o.Checker.Validate(); err != nil {
		return fmt.Errorf("admission: %w", err)
	}
	return nil
}

func (o ServerOptions) readyTimeout() time.Duration {
	if o.ReadyTimeout > 0 {
		return o.ReadyTimeout
	}
	return 2 * time.Second
}

// readiness reports whether the server can serve admission decisions. After
// the initial maintenance pass it requires a bounded writable-journal probe,
// healthy audit log when configured, a positive strict-freshness clock, and at
// least one fresh card (and one fresh lease-owned card when ownership is
// enforced) from the trusted card source.
func (o ServerOptions) readiness(ready bool) error {
	if !ready {
		return fmt.Errorf("admission: not ready")
	}
	if err := o.Store.CheckWritableWithin(o.readyTimeout()); err != nil {
		return err
	}
	if o.Audit != nil {
		if err := o.Audit.Health(); err != nil {
			return err
		}
	}
	now := o.nowMillis()
	if o.RequireFreshness && now <= 0 {
		return fmt.Errorf("admission: strict freshness requires a positive decision clock")
	}
	if o.Cards != nil {
		cards, err := o.Cards.Cards(now)
		if err != nil {
			return fmt.Errorf("admission: card source: %w", err)
		}
		if len(cards) == 0 {
			return fmt.Errorf("admission: card source returned no cards")
		}
		gate := o.Gate
		gate.NowMillis = now
		fresh := make([]model.Card, 0, len(cards))
		for _, card := range cards {
			if cardFreshForGate(card, gate) {
				fresh = append(fresh, card)
			}
		}
		if len(fresh) == 0 {
			return fmt.Errorf("admission: card source has no fresh cards for the configured gate")
		}
		if o.Ownership != nil {
			owned := 0
			for _, card := range fresh {
				if o.Ownership.Check(card, cardownership.CardOwnerLease) == nil {
					owned++
				}
			}
			if owned == 0 {
				return fmt.Errorf("admission: card source has no fresh lease-owned cards matching the ownership manifest")
			}
		}
	}
	return nil
}

// cardFreshForGate mirrors the staleness predicates of reconcile.Gate.Check
// without requiring request capacity. When the gate is Disabled, Gate.Check
// admits every card regardless of timestamps, so readiness treats all cards as
// fresh and aligns with admission behavior.
func cardFreshForGate(card model.Card, gate reconcile.Gate) bool {
	if gate.Disabled {
		return true
	}
	if card.Stale {
		return false
	}
	if gate.NowMillis > 0 && card.MeasuredAtMillis > gate.NowMillis {
		return false
	}
	if gate.MaxAgeMillis > 0 {
		if gate.NowMillis <= 0 || card.MeasuredAtMillis <= 0 || gate.NowMillis-card.MeasuredAtMillis > gate.MaxAgeMillis {
			return false
		}
	}
	if gate.DeclaredMaxAgeMillis > 0 && card.DeclaredSource != model.DeclaredSourceStaticCapacity {
		if gate.NowMillis <= 0 || card.DeclaredSampledAtMillis <= 0 ||
			card.DeclaredSampledAtMillis > gate.NowMillis ||
			gate.NowMillis-card.DeclaredSampledAtMillis > gate.DeclaredMaxAgeMillis {
			return false
		}
	}
	return true
}

func (o ServerOptions) nowMillis() int64 {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now().UnixMilli()
}

// writeTimeout keeps the HTTP write deadline beyond an allowed Store
// operation wait plus response encoding time. A shorter fixed deadline can
// truncate a mutation that committed after the client timed out.
func (o ServerOptions) writeTimeout() time.Duration {
	const base = 15 * time.Second
	const grace = 5 * time.Second
	if o.OperationTimeout > 0 && o.OperationTimeout < time.Duration(1<<62) {
		if candidate := o.OperationTimeout + grace; candidate > base {
			return candidate
		}
	}
	return base
}

func (o ServerOptions) recordAudit(event AuditEvent) {
	if o.Audit == nil {
		return
	}
	if err := o.Audit.Append(event); err != nil {
		log.Printf("admission: audit append failed: %v", err)
		if o.Registry != nil {
			o.Registry.Add("admission_audit_write_errors_total", nil, 1)
		}
	}
}

// maintain runs one maintenance pass at now: optional idle reclaim emits
// reclaim audit events, and optional retention compacts terminal leases whose
// end precedes now-RetentionMillis while retaining request tombstones for the
// same window. A held writer lock is reported as ErrWriterBusy to the caller.
func (o ServerOptions) maintain(now int64) error {
	if now < 0 {
		return fmt.Errorf("admission: clock returned a negative timestamp")
	}
	if o.IdleAfterMillis > 0 {
		expired, err := o.Store.Reclaim(now, o.IdleAfterMillis)
		if err != nil {
			return fmt.Errorf("admission: reclaim: %w", err)
		}
		for _, l := range expired {
			o.recordAudit(AuditEvent{
				AtMillis: now, Kind: "reclaim", Outcome: "ok", Method: "reclaim",
				PodID: l.PodID, CardID: l.Placement.CardID, Node: l.Placement.Node,
				LeaseID: l.ID, State: string(l.State), Reason: "idle",
			})
		}
	}
	if o.RetentionMillis > 0 {
		cutoff := now - o.RetentionMillis
		if cutoff < 0 {
			cutoff = 0
		}
		removed, err := o.Store.CompactWithOptions(cutoff, lease.CompactOptions{
			NowMillis:                now,
			TombstoneRetentionMillis: o.RetentionMillis,
		})
		if err != nil {
			return fmt.Errorf("admission: retention compaction: %w", err)
		}
		if removed > 0 {
			o.recordAudit(AuditEvent{
				AtMillis: now, Kind: "compact", Outcome: "ok", Method: "compact",
				Detail: fmt.Sprintf("removed=%d cutoff=%d", removed, cutoff),
			})
		}
	}
	return nil
}

// runReclaimLoop ticks maintenance at opts.Interval until ctx is cancelled.
// Transient ErrWriterBusy lock contention skips the tick and keeps serving;
// any other maintenance error is sent once on errCh and ends the loop.
func runReclaimLoop(ctx context.Context, opts ServerOptions, errCh chan<- error) {
	ticker := time.NewTicker(opts.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := opts.maintain(opts.nowMillis()); err != nil {
				// A held journal lock is transient contention, not a reason to
				// terminate the single writer. Ordinary operations remain
				// bounded by OperationTimeout and /readyz reports busy; keep
				// the loop alive and try again on the next tick.
				if errors.Is(err, lease.ErrWriterBusy) {
					log.Printf("admission: maintenance skipped: %v", err)
					continue
				}
				errCh <- err
				return
			}
		}
	}
}

// Run serves the admission API on the legacy compatibility path until ctx is
// cancelled or the server or reclaim loop fails. It validates options, applies
// OperationTimeout, persists strict evidence only when RequireTerminalEvidence
// is true (false never downgrades a journal that already requires it), checks
// writability, runs an initial reclaim/compaction pass before listening, and
// then serves HTTP (optionally TLS/mTLS) alongside the reclaim loop. It
// returns nil after a graceful context-driven shutdown. Active deployments
// must use RunActive.
func Run(ctx context.Context, opts ServerOptions) error {
	return serve(ctx, opts, false)
}

// RunActive serves the admission API under the active contract. It rejects
// request-supplied cards, shared-token or open authentication, missing
// creator/observer named callers, and disabled freshness, forces fresh
// activation and terminal evidence enforcement, and switches the store to the
// permanent active identity policy before the initial maintenance pass.
func RunActive(ctx context.Context, opts ServerOptions) error {
	return serve(ctx, opts, true)
}

func serve(ctx context.Context, opts ServerOptions, active bool) error {
	if opts.Addr == "" {
		opts.Addr = ":8080"
	}
	if active {
		if err := opts.ValidateActive(); err != nil {
			return err
		}
		opts.RequireFreshness = true
		opts.RequireFreshActivation = true
		opts.RequireTerminalEvidence = true
		opts.AllowNoMaxAge = false
	}
	if err := opts.validate(); err != nil {
		return err
	}
	var tlsConfig *tls.Config
	if opts.TLSCert != "" {
		loaded, err := serverTLSConfig(opts.TLSCert, opts.TLSKey, opts.ClientCA)
		if err != nil {
			return fmt.Errorf("admission: %w", err)
		}
		tlsConfig = loaded
	}
	if err := opts.Store.SetOperationTimeout(opts.OperationTimeout); err != nil {
		return err
	}
	// Apply strict enforcement before the initial maintenance pass so strict
	// mode reclaim cannot expire active leases. A true option enables the
	// sticky policy; false leaves the policy loaded from the journal untouched
	// so a restart cannot silently downgrade a previously strict journal.
	if active {
		if locker, ok := opts.Store.(interface{ LockRequireTerminalEvidence() }); ok {
			locker.LockRequireTerminalEvidence()
		}
	}
	if opts.RequireTerminalEvidence {
		if err := opts.Store.SetRequireTerminalEvidence(true); err != nil {
			return fmt.Errorf("admission: persist strict evidence policy: %w", err)
		}
	}
	if err := opts.Store.CheckWritable(); err != nil {
		return fmt.Errorf("admission: journal not writable: %w", err)
	}
	if opts.Registry == nil {
		opts.Registry = metrics.New()
	}
	var ready atomic.Bool
	handlerConfig := Config{
		Store:                   opts.Store,
		Gate:                    opts.Gate,
		Checker:                 opts.Checker,
		Cards:                   opts.Cards,
		Devices:                 opts.Devices,
		NodeZones:               opts.NodeZones,
		AllowRequestCards:       opts.AllowRequestCards,
		RequireFreshness:        opts.RequireFreshness,
		AllowNoMaxAge:           opts.AllowNoMaxAge,
		RequireFreshActivation:  opts.RequireFreshActivation,
		RequireActivationWindow: opts.RequireActivationWindow,
		RequireTerminalEvidence: opts.RequireTerminalEvidence,
		EvidenceMaxAgeMillis:    opts.EvidenceMaxAgeMillis,
		MaxLiveLeasesPerCard:    opts.MaxLiveLeasesPerCard,
		Ownership:               opts.Ownership,
		Token:                   opts.Token,
		Callers:                 opts.Callers,
		RateLimit:               opts.RateLimit,
		Audit:                   opts.Audit,
		Registry:                opts.Registry,
		Holder:                  opts.Holder,
		Ready: func() error {
			return opts.readiness(ready.Load())
		},
		Now: opts.Now,
	}
	var (
		handler *Handler
		err     error
	)
	if active {
		handler, err = NewActiveHandler(handlerConfig)
	} else {
		handler, err = NewHandler(handlerConfig)
	}
	if err != nil {
		return err
	}
	if err := opts.maintain(opts.nowMillis()); err != nil {
		return err
	}
	ready.Store(true)

	loopCtx, stopLoop := context.WithCancel(ctx)
	defer stopLoop()
	loopErr := make(chan error, 1)
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		runReclaimLoop(loopCtx, opts, loopErr)
	}()

	srv := &http.Server{
		Addr:              opts.Addr,
		Handler:           handler.Mux(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      opts.writeTimeout(),
		IdleTimeout:       60 * time.Second,
		TLSConfig:         tlsConfig,
	}
	serveErr := make(chan error, 1)
	go func() {
		var err error
		if tlsConfig != nil {
			log.Printf("admission listening on %s (TLS)", opts.Addr)
			err = srv.ListenAndServeTLS("", "")
		} else {
			log.Printf("admission listening on %s", opts.Addr)
			err = srv.ListenAndServe()
		}
		if err == http.ErrServerClosed {
			err = nil
		}
		serveErr <- err
	}()

	shutdown := func() error {
		ready.Store(false)
		stopLoop()
		select {
		case <-loopDone:
		case <-time.After(5 * time.Second):
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
			return err
		}
		return nil
	}

	select {
	case <-ctx.Done():
		return shutdown()
	case err := <-serveErr:
		_ = shutdown()
		return err
	case err := <-loopErr:
		_ = shutdown()
		return err
	}
}
