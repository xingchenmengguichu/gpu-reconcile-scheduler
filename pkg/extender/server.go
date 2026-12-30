// Package extender implements the HTTP decision service: filter, prioritize,
// and preempt over a card-based protocol. It never binds; the scheduler owns
// the bind.
package extender

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/cardownership"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/runtimeconfig"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

const maxBodyBytes = 1 << 20

const (
	adminReadTimeout  = 10 * time.Second
	adminWriteTimeout = 15 * time.Second
)

// newAdminServer builds the admin listener server with the shared timeouts.
// Flow reads must leave a response margin below adminWriteTimeout; see flow.go.
func newAdminServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       adminReadTimeout,
		WriteTimeout:      adminWriteTimeout,
		IdleTimeout:       60 * time.Second,
	}
}

// Options configures Run.
type Options struct {
	Addr      string
	MarginMiB int64
	MaxAge    time.Duration
	// BuildVersion is the build version reported in the read-only overview.
	// Empty reports "unknown" so library callers do not depend on internal
	// packages; command entry points inject the generated version.
	BuildVersion string
	// DeclaredMaxAgeMillis enables the opt-in declared-channel freshness check
	// in reconcile.Gate. Zero (default) disables it and preserves legacy results.
	DeclaredMaxAgeMillis int64
	// RequireFreshness opts into strict freshness validation: MaxAge must be
	// positive unless AllowNoMaxAge is set, and decision paths require a
	// positive clock. Default false preserves legacy behavior.
	RequireFreshness bool
	// AllowNoMaxAge explicitly permits MaxAge=0 under RequireFreshness. It is an
	// unsafe opt-out and has no effect when RequireFreshness is false.
	AllowNoMaxAge bool
	// Now overrides the decision clock for tests; nil uses time.Now.
	Now        func() int64
	TLSCert    string
	TLSKey     string
	AuthToken  string
	AdminAddr  string
	AdminToken string
	// AdminIngestToken optionally limits telemetry ingestion to a token that
	// cannot read audit or change configuration. Empty keeps AdminToken for
	// ingestion as well. It requires AdminAddr.
	AdminIngestToken string
	// AdminAuthConfig optionally points to a strict JSON file with static named
	// admin identities: {"identities":[{"name":"ops","role":"operator","token":"..."}]}.
	// It requires AdminAddr and allows AdminToken to be empty. When legacy
	// tokens are also set, the credentials form an additive union; duplicate
	// tokens across the union fail startup. The file is read at startup and
	// reloaded atomically on content change; corrupt, missing, or duplicate
	// reloads log a rejection and keep the previous identities.
	AdminAuthConfig string
	// AdminTLSCert/AdminTLSKey optionally serve the admin listener over TLS.
	// They are required together and valid only when AdminAddr is set.
	AdminTLSCert string
	AdminTLSKey  string
	// AdminClientCA optionally points to a PEM CA bundle used to require and
	// verify a client certificate on the admin TLS listener. It requires
	// AdminAddr, AdminTLSCert, and AdminTLSKey. Empty preserves server-only TLS.
	AdminClientCA string
	// RuntimeConfigFile optionally persists runtime configuration to a JSON
	// file. Empty keeps process-local behavior. An existing file is loaded at
	// startup and takes precedence over startup weight/gate overrides; corrupt
	// or invalid files fail startup. File access takes a same-host advisory
	// lock and checks the persisted revision before writing, so cooperating
	// local processes cannot silently overwrite a newer revision; stale
	// in-memory stores must Reload before writing. It is not replicated across
	// hosts or replicas.
	RuntimeConfigFile string
	// TelemetrySnapshot enables the standard kube-scheduler extender protocol
	// under /extender. The file is the snapshot written by the telemetry
	// collector; it is re-read on every standard request.
	TelemetrySnapshot string
	// TelemetryDir merges every *.json snapshot in a directory. Set either the
	// file or the directory, not both. One file per node is the usual layout
	// when collectors share a volume.
	TelemetryDir string
	// RequireTelemetry makes /readyz return 503 when no telemetry source is
	// configured. The card API can run without one; a deployment that points
	// kube-scheduler at /extender should set this so a green readiness probe
	// cannot hide a path that rejects every GPU pod.
	RequireTelemetry bool
	// PodInventory is an optional UID-to-card view used to evaluate meta
	// victims in the standard preempt request. Without it, meta victims pass
	// through unchanged.
	PodInventory string
	// Weights overrides the default scoring weights at startup. A zero value
	// keeps the defaults.
	Weights scoring.Weights
	// ReconcileEnabled overrides the gate's enabled state at startup. Nil keeps
	// the value derived from the gate (enabled by default).
	ReconcileEnabled *bool
	// TopologyPolicy is an optional read-only summary reported by
	// /admin/overview. Nil omits the field; when a topology policy is loaded
	// and this is nil, a default endpoint summary is published automatically.
	TopologyPolicy any
	// Topology enables the opt-in fragmentation/topology scoring policy when
	// FragmentationWeight or TopologyWeight is positive. Set at most one of
	// Topology and TopologyFile. When both weights are zero the existing
	// scoring.Scorer path is used exactly.
	Topology *topology.Topology
	// TopologyFile loads a strict topology JSON declaration at startup. The
	// file is validated even when both opt-in weights are zero.
	TopologyFile string
	// FragmentationWeight and TopologyWeight are the opt-in policy weights.
	// Zero keeps the policy disabled.
	FragmentationWeight float64
	TopologyWeight      float64
	// RequireSliceAccounting opts into the measured-slice fail-closed check in
	// reconcile.Gate. Default false preserves legacy behavior.
	RequireSliceAccounting bool
	// FormPolicy optionally enforces Card.Form. Zero and legacy preserve the
	// existing aggregate behavior; strict enforces exclusive full-card leases.
	FormPolicy feasibility.FormPolicy
	// Flow optionally adds read-only lease, reservation, notification, and
	// topology sources to /admin/overview. Nil leaves the overview unchanged.
	Flow *FlowConfig
	// LeaseAdmissionURL enables the lease-aware standard extender. Live pending
	// and active leases are read from this admission base URL and overlaid on
	// card snapshots before gate and feasibility evaluation. Empty preserves the
	// default gate-only behavior.
	LeaseAdmissionURL string
	// LeaseAdmissionToken is the bearer token for the read-only admission
	// caller used to read GET /live-leases. It is required when RequireLease is
	// set and optional otherwise.
	LeaseAdmissionToken string
	// RequireLease rejects a GPU Pod unless a live lease matching its Pod UID
	// exists on the target node. It requires LeaseAdmissionURL and
	// LeaseAdmissionToken.
	RequireLease bool
	// Ownership optionally enforces a static card ownership manifest. Standard
	// snapshot paths keep only cards owned by "lease"; legacy card API requests
	// reject caller-supplied cards owned by another path, unlisted, or with a
	// conflicting identity. Nil preserves legacy behavior. It is a static
	// configuration agreement, not a shared atomic occupancy authority.
	Ownership *cardownership.Policy
	Registry  *metrics.Registry
}

// validateFreshnessOptions validates the gate and strict freshness options
// shared by Run and tests. Default zero values preserve legacy behavior.
func validateFreshnessOptions(opts Options) error {
	if opts.MaxAge < 0 {
		return fmt.Errorf("extender: max age must be >= 0")
	}
	if opts.MaxAge > 0 && opts.MaxAge.Milliseconds() == 0 {
		return fmt.Errorf("extender: max age must be 0 or at least 1ms")
	}
	if opts.MarginMiB < 0 {
		return fmt.Errorf("extender: margin must be >= 0")
	}
	if opts.DeclaredMaxAgeMillis < 0 {
		return fmt.Errorf("extender: declared max age must be >= 0")
	}
	if opts.RequireFreshness && opts.MaxAge <= 0 && !opts.AllowNoMaxAge {
		return fmt.Errorf("extender: RequireFreshness requires max age > 0 unless AllowNoMaxAge is true")
	}
	if opts.RequireFreshness && opts.ReconcileEnabled != nil && !*opts.ReconcileEnabled {
		return fmt.Errorf("extender: RequireFreshness requires reconcile enabled; refusing to disable the gate")
	}
	if opts.RequireSliceAccounting && opts.ReconcileEnabled != nil && !*opts.ReconcileEnabled {
		return fmt.Errorf("extender: RequireSliceAccounting requires reconcile enabled; refusing to disable the gate")
	}
	if err := validateLeaseOptions(opts); err != nil {
		return err
	}
	return nil
}

// validateFreshnessState fails closed when strict freshness is configured
// with a runtime state that disables reconciliation. RequireFreshness cannot
// be bypassed by persisted or admin runtime configuration.
func (h *Handler) validateFreshnessState(state runtimeconfig.State) error {
	if h.requireFreshness && !state.ReconcileEnabled {
		return fmt.Errorf("extender: strict freshness requires reconcile enabled; refusing disabled runtime state")
	}
	if h.requireFreshness && state.MaxAgeMillis <= 0 && !h.allowNoMaxAge {
		return fmt.Errorf("extender: strict freshness requires runtime max age > 0 unless allow-no-max-age is enabled")
	}
	if h.gate.RequireSliceAccounting && !state.ReconcileEnabled {
		return fmt.Errorf("extender: strict slice accounting requires reconcile enabled; refusing disabled runtime state")
	}
	return nil
}

// Run starts the HTTP server on the legacy compatibility path and blocks until
// it fails. Active-path callers must use RunActive.
func Run(opts Options) error {
	return run(opts)
}

func run(opts Options) error {
	if opts.Addr == "" {
		opts.Addr = ":8080"
	}
	if err := validateFreshnessOptions(opts); err != nil {
		return err
	}
	if opts.Registry == nil {
		opts.Registry = metrics.New()
	}
	gate := reconcile.Gate{
		MarginMiB:              opts.MarginMiB,
		MaxAgeMillis:           opts.MaxAge.Milliseconds(),
		DeclaredMaxAgeMillis:   opts.DeclaredMaxAgeMillis,
		RequireSliceAccounting: opts.RequireSliceAccounting,
	}
	initialState := runtimeconfig.State{
		ReconcileEnabled: !gate.Disabled,
		MarginMiB:        gate.MarginMiB,
		MaxAgeMillis:     gate.MaxAgeMillis,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	}
	var store *runtimeconfig.Store
	runtimeConfigLoaded := false
	if opts.RuntimeConfigFile != "" {
		opened, err := runtimeconfig.Open(opts.RuntimeConfigFile, initialState)
		if err != nil {
			return fmt.Errorf("extender: runtime config file: %w", err)
		}
		store = opened
		runtimeConfigLoaded = opened.LoadedFromFile()
	} else {
		created, err := runtimeconfig.New(initialState)
		if err != nil {
			return fmt.Errorf("extender: runtime config: %w", err)
		}
		store = created
	}
	if opts.RequireFreshness && !opts.AllowNoMaxAge && store.Snapshot().MaxAgeMillis <= 0 {
		return fmt.Errorf("extender: RequireFreshness requires runtime max age > 0 unless AllowNoMaxAge is true")
	}
	if opts.RequireFreshness && !store.Snapshot().ReconcileEnabled {
		return fmt.Errorf("extender: RequireFreshness requires reconcile_enabled=true in runtime state; refusing persisted disabled state")
	}
	handler := NewHandlerWithStore(gate, opts.Registry, store)
	if opts.BuildVersion != "" {
		handler.buildVersion = opts.BuildVersion
	}
	handler.requireFreshness = opts.RequireFreshness
	handler.allowNoMaxAge = opts.AllowNoMaxAge
	if err := handler.validateFreshnessState(store.Snapshot()); err != nil {
		return err
	}
	if opts.Now != nil {
		handler.now = opts.Now
	}
	handler.token = opts.AuthToken
	handler.snapshotPath = opts.TelemetrySnapshot
	handler.snapshotDir = opts.TelemetryDir
	handler.requireTelemetry = opts.RequireTelemetry
	handler.inventoryPath = opts.PodInventory
	if opts.Topology != nil && opts.TopologyFile != "" {
		return fmt.Errorf("extender: set only one of Topology and TopologyFile")
	}
	policyTopology := opts.Topology
	if opts.TopologyFile != "" {
		spec, err := topology.LoadSpec(opts.TopologyFile)
		if err != nil {
			return fmt.Errorf("extender: topology file: %w", err)
		}
		loaded, err := topology.New(spec)
		if err != nil {
			return fmt.Errorf("extender: topology file: %w", err)
		}
		policyTopology = loaded
	}
	if err := handler.ConfigurePolicy(policyTopology, scheduling.Weights{
		Fragmentation: opts.FragmentationWeight,
		Topology:      opts.TopologyWeight,
	}); err != nil {
		return fmt.Errorf("extender: topology policy: %w", err)
	}
	if err := handler.ConfigureFormPolicy(opts.FormPolicy); err != nil {
		return fmt.Errorf("extender: form policy: %w", err)
	}
	if err := handler.ConfigureOwnership(opts.Ownership); err != nil {
		return fmt.Errorf("extender: ownership policy: %w", err)
	}
	handler.ConfigureFlow(opts.Flow)
	if opts.LeaseAdmissionURL != "" {
		leaseClient, err := admissionclient.NewWithConfig(admissionclient.Config{
			BaseURL: opts.LeaseAdmissionURL,
			Token:   opts.LeaseAdmissionToken,
			HTTPClient: &http.Client{
				Timeout: defaultLeaseAdmissionTimeout,
			},
		})
		if err != nil {
			return fmt.Errorf("extender: lease admission client: %w", err)
		}
		if err := handler.ConfigureLease(leaseClient, opts.RequireLease); err != nil {
			return err
		}
	}
	if opts.TopologyPolicy != nil {
		handler.topologyPolicy = opts.TopologyPolicy
	} else if policyTopology != nil && policyTopology.Valid() {
		handler.topologyPolicy = map[string]any{
			"configured":           true,
			"endpoints":            policyTopology.Len(),
			"fragmentation_weight": opts.FragmentationWeight,
			"topology_weight":      opts.TopologyWeight,
		}
	}
	if !runtimeConfigLoaded {
		if opts.Weights != (scoring.Weights{}) {
			weights := runtimeconfig.WeightsJSON{
				Interference: opts.Weights.Interference,
				Gap:          opts.Weights.Gap,
				Packing:      opts.Weights.Packing,
			}
			if _, err := handler.store.Update(runtimeconfig.Patch{Weights: &weights}, "startup", time.Now().UnixMilli()); err != nil {
				return fmt.Errorf("extender: scoring weights: %w", err)
			}
		}
		if opts.ReconcileEnabled != nil {
			if _, err := handler.store.Update(runtimeconfig.Patch{ReconcileEnabled: opts.ReconcileEnabled}, "startup", time.Now().UnixMilli()); err != nil {
				return fmt.Errorf("extender: reconcile switch: %w", err)
			}
		}
	}
	handler.publishConfigMetrics(handler.store.Snapshot())
	if opts.TelemetrySnapshot != "" && opts.TelemetryDir != "" {
		return fmt.Errorf("extender: -telemetry-snapshot and -telemetry-dir are mutually exclusive")
	}

	if opts.AdminAddr == "" && opts.AdminToken != "" {
		return fmt.Errorf("extender: -admin-addr and -admin-token are required together")
	}
	if opts.AdminAddr == "" && opts.AdminAuthConfig != "" {
		return fmt.Errorf("extender: -admin-auth-config requires -admin-addr")
	}
	if opts.AdminAddr != "" && opts.AdminToken == "" && opts.AdminAuthConfig == "" {
		return fmt.Errorf("extender: -admin-addr requires -admin-token or -admin-auth-config")
	}
	if opts.AdminIngestToken != "" && opts.AdminAddr == "" {
		return fmt.Errorf("extender: -admin-ingest-token requires -admin-addr")
	}
	if (opts.AdminTLSCert == "") != (opts.AdminTLSKey == "") {
		return fmt.Errorf("extender: -admin-tls-cert and -admin-tls-key are required together")
	}
	if opts.AdminTLSCert != "" && opts.AdminAddr == "" {
		return fmt.Errorf("extender: -admin-tls-cert and -admin-tls-key require -admin-addr")
	}
	if opts.AdminClientCA != "" && opts.AdminAddr == "" {
		return fmt.Errorf("extender: -admin-client-ca requires -admin-addr")
	}
	if opts.AdminClientCA != "" && (opts.AdminTLSCert == "" || opts.AdminTLSKey == "") {
		return fmt.Errorf("extender: -admin-client-ca requires -admin-tls-cert and -admin-tls-key")
	}
	var adminHandler http.Handler
	var adminAuthReload *adminAuthReloader
	if opts.AdminAddr != "" {
		if opts.AdminAuthConfig != "" {
			reloader, err := newAdminAuthReloader(opts.AdminAuthConfig, opts.AdminToken, opts.AdminIngestToken)
			if err != nil {
				return fmt.Errorf("extender: admin auth config: %w", err)
			}
			adminAuthReload = reloader
			adminHandler = handler.adminMuxWithReloadableAuthConfig(reloader)
		} else {
			adminHandler = handler.AdminMuxWithIngestToken(opts.AdminToken, opts.AdminIngestToken)
		}
	}
	var admin *http.Server
	var adminListener net.Listener
	if opts.AdminAddr != "" {
		admin = newAdminServer(opts.AdminAddr, adminHandler)
		listener, err := net.Listen("tcp", opts.AdminAddr)
		if err != nil {
			return fmt.Errorf("extender: listen admin %s: %w", opts.AdminAddr, err)
		}
		if opts.AdminTLSCert != "" {
			tlsConfig, err := adminTLSConfig(opts.AdminTLSCert, opts.AdminTLSKey, opts.AdminClientCA)
			if err != nil {
				_ = listener.Close()
				return fmt.Errorf("extender: %w", err)
			}
			listener = tls.NewListener(listener, tlsConfig)
		}
		adminListener = listener
	}

	server := &http.Server{
		Addr:              opts.Addr,
		Handler:           handler.Mux(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errCh := make(chan error, 2)
	if admin != nil {
		go func() {
			if opts.AdminTLSCert != "" {
				log.Printf("extender admin listening on %s (TLS)", opts.AdminAddr)
			} else {
				log.Printf("extender admin listening on %s", opts.AdminAddr)
			}
			if err := admin.Serve(adminListener); err != nil && err != http.ErrServerClosed {
				errCh <- fmt.Errorf("extender admin: %w", err)
			}
		}()
	}
	go func() {
		if opts.TLSCert != "" {
			log.Printf("extender listening on %s (TLS)", opts.Addr)
			errCh <- server.ListenAndServeTLS(opts.TLSCert, opts.TLSKey)
			return
		}
		log.Printf("extender listening on %s", opts.Addr)
		errCh <- server.ListenAndServe()
	}()

	if adminAuthReload != nil {
		reloadCtx, reloadCancel := context.WithCancel(context.Background())
		reloadDone := make(chan struct{})
		go func() {
			defer close(reloadDone)
			watchAdminAuthConfig(reloadCtx, adminAuthReload, defaultAdminAuthReloadInterval)
		}()
		defer func() {
			reloadCancel()
			<-reloadDone
		}()
	}

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	select {
	case err := <-errCh:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if admin != nil {
			_ = admin.Shutdown(ctx)
		}
		_ = server.Shutdown(ctx)
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	case <-signals:
		log.Printf("extender shutting down")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if admin != nil {
			_ = admin.Shutdown(ctx)
		}
		return server.Shutdown(ctx)
	}
}

func serveAdmin(server *http.Server, tlsCert, tlsKey string) error {
	if tlsCert != "" {
		return server.ListenAndServeTLS(tlsCert, tlsKey)
	}
	return server.ListenAndServe()
}

// Handler is the HTTP decision service.
type Handler struct {
	gate             reconcile.Gate
	checker          feasibility.Checker
	registry         *metrics.Registry
	store            *runtimeconfig.Store
	buildVersion     string
	token            string
	snapshotPath     string
	snapshotDir      string
	requireTelemetry bool
	requireFreshness bool
	allowNoMaxAge    bool
	now              func() int64
	inventoryPath    string
	topologyPolicy   any
	catalog          catalogCache
	telemetryMu      sync.Mutex
	policyTopology   *topology.Topology
	policyWeights    scheduling.Weights
	// Ownership is the optional compiled static card ownership policy. Nil
	// leaves legacy card-API and standard snapshot behavior unchanged.
	Ownership *cardownership.Policy
	flow      *FlowConfig
	// leaseReader is the optional read-only admission live-lease feed.
	leaseReader LiveLeaseReader
	// requireLease requires a matching live lease for GPU Pods on the target
	// node. It is only active when leaseReader is configured.
	requireLease bool
}

// ConfigureFlow attaches optional read-only lease/reservation/notification
// sources to /admin/overview. Nil removes the flow section.
func (h *Handler) ConfigureFlow(cfg *FlowConfig) {
	h.flow = cfg
}

// ConfigurePolicy sets the opt-in fragmentation/topology policy. Zero weights
// disable the policy and leave the existing scoring path untouched. Invalid
// weights, an invalid topology pointer, or positive weights without a topology
// fail closed.
func (h *Handler) ConfigurePolicy(topo *topology.Topology, weights scheduling.Weights) error {
	if err := weights.Validate(); err != nil {
		return err
	}
	if topo != nil && !topo.Valid() {
		return fmt.Errorf("extender: topology is invalid")
	}
	if weights.Enabled() && (topo == nil || !topo.Valid()) {
		return fmt.Errorf("extender: topology is required when fragmentation or topology weight is positive")
	}
	h.policyTopology = topo
	h.policyWeights = weights
	return nil
}

// ConfigureFormPolicy validates and sets the card form policy for all card
// API and standard protocol decisions. Zero and legacy preserve existing
// behavior; invalid values fail closed.
func (h *Handler) ConfigureFormPolicy(policy feasibility.FormPolicy) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	h.checker.FormPolicy = policy
	return nil
}

// ConfigureOwnership validates and sets the optional static card ownership
// policy for all card API and standard protocol decisions. Nil disables the
// policy and preserves legacy behavior. Changing the policy invalidates the
// cached standard catalog.
func (h *Handler) ConfigureOwnership(policy *cardownership.Policy) error {
	if policy != nil {
		if err := policy.Validate(); err != nil {
			return err
		}
	}
	h.Ownership = policy
	h.catalog.mu.Lock()
	h.catalog.cards = nil
	h.catalog.key = ""
	h.catalog.ownership = policy
	h.catalog.mu.Unlock()
	return nil
}

// checkCardOwnership rejects caller-supplied protocol cards that are not
// owned by the lease path when ownership enforcement is active. Snapshot
// cards are filtered instead of rejected because a snapshot legitimately
// contains both DRA- and lease-owned cards.
func (h *Handler) checkCardOwnership(cards []protocol.Card) error {
	if h.Ownership == nil {
		return nil
	}
	for _, card := range cards {
		if err := h.Ownership.Check(toCard(card), cardownership.CardOwnerLease); err != nil {
			return fmt.Errorf("card_ownership: %w", err)
		}
	}
	return nil
}

// validateOwnedCards validates protocol cards and, when ownership enforcement
// is active, rejects caller-supplied cards that are not lease-owned.
func (h *Handler) validateOwnedCards(cards []protocol.Card) error {
	if err := validateCards(cards); err != nil {
		return err
	}
	return h.checkCardOwnership(cards)
}

// formPolicyName reports the effective startup card form policy for read-only
// overview output. Zero and legacy both use the legacy behavior.
func (h *Handler) formPolicyName() string {
	if h.checker.FormPolicy == feasibility.FormPolicyStrict {
		return string(feasibility.FormPolicyStrict)
	}
	return string(feasibility.FormPolicyLegacy)
}

func (h *Handler) policyEnabled() bool { return h.policyWeights.Enabled() }

func (h *Handler) scoringPolicy(base scoring.Weights) scheduling.Policy {
	return scheduling.Policy{
		Base:       scoring.Scorer{Weights: base, FormPolicy: h.checker.FormPolicy},
		Weights:    h.policyWeights,
		Topology:   h.policyTopology,
		FormPolicy: h.checker.FormPolicy,
	}
}

// defaultRuntimeStore builds the process-local store for a handler gate.
// NewHandler and NewHandlerWithStore predate runtimeconfig.New's error return
// and cannot return an error without changing their public signatures; an
// invalid gate is a programming error, so fail loudly rather than keeping an
// invalid state that the admin API would later reject.
func defaultRuntimeStore(gate reconcile.Gate) (*runtimeconfig.Store, error) {
	return runtimeconfig.New(runtimeconfig.State{
		ReconcileEnabled: !gate.Disabled,
		MarginMiB:        gate.MarginMiB,
		MaxAgeMillis:     gate.MaxAgeMillis,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	})
}

// NewHandlerChecked creates a handler with the default feasibility checker and
// score weights after validating the supplied gate. Unlike NewHandler it
// returns an error instead of panicking on an invalid gate.
func NewHandlerChecked(gate reconcile.Gate, registry *metrics.Registry) (*Handler, error) {
	if gate.MarginMiB < 0 {
		return nil, fmt.Errorf("extender: margin must be >= 0")
	}
	if gate.MaxAgeMillis < 0 {
		return nil, fmt.Errorf("extender: max age must be >= 0")
	}
	if gate.DeclaredMaxAgeMillis < 0 {
		return nil, fmt.Errorf("extender: declared max age must be >= 0")
	}
	if registry == nil {
		registry = metrics.New()
	}
	store, err := defaultRuntimeStore(gate)
	if err != nil {
		return nil, fmt.Errorf("extender: invalid handler runtime config: %w", err)
	}
	return NewHandlerWithStore(gate, registry, store), nil
}

// NewHandler creates a handler with the default feasibility checker and score
// weights. The runtime store starts from the supplied gate. It preserves the
// historical no-error constructor signature and panics on an invalid gate;
// new callers that may receive untrusted configuration should use
// NewHandlerChecked.
func NewHandler(gate reconcile.Gate, registry *metrics.Registry) *Handler {
	handler, err := NewHandlerChecked(gate, registry)
	if err != nil {
		panic(err.Error())
	}
	return handler
}

// NewHandlerWithStore creates a handler over an existing runtime store.
func NewHandlerWithStore(gate reconcile.Gate, registry *metrics.Registry, store *runtimeconfig.Store) *Handler {
	if registry == nil {
		registry = metrics.New()
	}
	if store == nil {
		created, err := defaultRuntimeStore(gate)
		if err != nil {
			panic(fmt.Sprintf("extender: invalid handler runtime config: %v", err))
		}
		store = created
	}
	handler := &Handler{
		gate:         gate,
		checker:      feasibility.Checker{},
		registry:     registry,
		store:        store,
		buildVersion: "unknown",
		now:          func() int64 { return time.Now().UnixMilli() },
	}
	handler.publishConfigMetrics(store.Snapshot())
	return handler
}

func (h *Handler) nowMillis() int64 {
	if h.now != nil {
		return h.now()
	}
	return time.Now().UnixMilli()
}

// gateForState builds the effective decision gate from runtime state and
// applies opt-in strict freshness checks. It fails closed on a negative or
// (under RequireFreshness) non-positive clock and on a non-positive runtime
// max age unless AllowNoMaxAge is explicitly set.
func (h *Handler) gateForState(state runtimeconfig.State, nowMillis int64) (reconcile.Gate, error) {
	if nowMillis < 0 {
		return reconcile.Gate{}, fmt.Errorf("extender: clock returned a negative timestamp")
	}
	if h.requireFreshness {
		if nowMillis <= 0 {
			return reconcile.Gate{}, fmt.Errorf("extender: strict freshness requires a positive decision clock")
		}
		if state.MaxAgeMillis <= 0 && !h.allowNoMaxAge {
			return reconcile.Gate{}, fmt.Errorf("extender: strict freshness requires max age > 0 unless allow-no-max-age is enabled")
		}
		if !state.ReconcileEnabled {
			return reconcile.Gate{}, fmt.Errorf("extender: strict freshness requires reconcile enabled; refusing disabled runtime state")
		}
	}
	if h.gate.RequireSliceAccounting && !state.ReconcileEnabled {
		return reconcile.Gate{}, fmt.Errorf("extender: strict slice accounting requires reconcile enabled; refusing disabled runtime state")
	}
	return reconcile.Gate{
		MarginMiB:              state.MarginMiB,
		MaxAgeMillis:           state.MaxAgeMillis,
		DeclaredMaxAgeMillis:   h.gate.DeclaredMaxAgeMillis,
		NowMillis:              nowMillis,
		RequireSliceAccounting: h.gate.RequireSliceAccounting,
		Disabled:               !state.ReconcileEnabled,
	}, nil
}

// Mux returns the HTTP routes. The metrics and probe endpoints stay outside
// the optional bearer token so a scrape does not need API credentials.
func (h *Handler) Mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/filter", h.instrument("filter", h.authorize(h.filter)))
	mux.HandleFunc("/prioritize", h.instrument("prioritize", h.authorize(h.prioritize)))
	mux.HandleFunc("/preempt", h.instrument("preempt", h.authorize(h.preempt)))
	// The standard kube-scheduler extender protocol. A scheduler configuration
	// sets urlPrefix to /extender, so the card-based paths stay unchanged.
	mux.HandleFunc("/extender/filter", h.instrument("standard_filter", h.authorize(h.standardFilter)))
	mux.HandleFunc("/extender/prioritize", h.instrument("standard_prioritize", h.authorize(h.standardPrioritize)))
	mux.HandleFunc("/extender/preempt", h.instrument("standard_preempt", h.authorize(h.standardPreempt)))
	mux.HandleFunc("/metrics", h.metrics)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", h.ready)
	return mux
}

func decodeExtenderBody(reader io.Reader, out any) error {
	data, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	return strictjson.Decode(data, out)
}

// decodeStandardExtenderBody validates duplicate keys and trailing data while
// tolerating unknown Kubernetes fields in the upstream wire request. The
// standard extender intentionally decodes only the fields it needs, so unknown
// fields must not turn a valid scheduler request into HTTP 400.
func decodeStandardExtenderBody(reader io.Reader, out any) error {
	data, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	if err := strictjson.Validate(data); err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return err
	}
	return nil
}

func (h *Handler) filter(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req protocol.FilterRequest
	if err := decodeExtenderBody(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validatePod(req.Pod); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.validateOwnedCards(req.Cards); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pod := toPod(req.Pod)
	managedGPU := pod.Slices > 0 || pod.MemoryMiB > 0
	cards := make([]string, 0, len(req.Cards))
	firstReason := ""
	state := h.store.Snapshot()
	gate, err := h.gateForState(state, h.nowMillis())
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	rawCards := make([]model.Card, len(req.Cards))
	for index, card := range req.Cards {
		rawCards[index] = toCard(card)
	}
	var leases []model.Lease
	if managedGPU && h.leaseAware() {
		loaded, loadErr := h.liveLeaseSnapshot(r.Context())
		if loadErr != nil {
			writeJSON(w, protocol.FilterResponse{Cards: []string{}, Reason: ReasonLeaseUnavailable})
			return
		}
		leases = loaded
	}
	effectiveCards := rawCards
	if len(leases) > 0 {
		effectiveCards = applyLiveLeaseOverlay(rawCards, leases, pod.PodUID)
	}
	leasesByNode := groupLiveLeasesByNode(leases)
	h.registry.Set("config_revision", nil, float64(state.Revision))
	reconcileEnabled := 0.0
	if state.ReconcileEnabled {
		reconcileEnabled = 1
	}
	h.registry.Set("feature_enabled", metrics.Labels{"feature": "reconcile"}, reconcileEnabled)
	// Per-card gauges describe the raw cards in the most recent filter request.
	// Build the families first and swap them atomically; counters are cumulative.
	staleSeries := make([]metrics.Series, 0, len(req.Cards))
	gapSeries := make([]metrics.Series, 0, len(req.Cards))
	for index, raw := range rawCards {
		card := effectiveCards[index]
		stale := 0.0
		if cardStaleForGate(raw, gate) {
			stale = 1
		}
		labels := metrics.Labels{"node": raw.Node, "card": raw.ID}
		staleSeries = append(staleSeries, metrics.Series{Labels: labels, Value: stale})
		gapSeries = append(gapSeries, metrics.Series{Labels: labels, Value: float64(raw.GapMiB())})

		if managedGPU && h.requireLease && !hasMatchingLiveLease(leasesByNode[raw.Node], pod.PodUID) {
			firstReason = betterReason(firstReason, ReasonLeaseMissing)
			continue
		}
		if declaredReason := h.strictDeclaredReason(card); declaredReason != "" {
			firstReason = betterReason(firstReason, declaredReason)
			continue
		}
		decision := gate.Check(pod, card)
		h.registry.Add("reconcile_decisions_total", metrics.Labels{
			"decision": decisionName(decision.Admit),
			"reason":   decision.Reason,
			"node":     card.Node,
			"card":     card.ID,
		}, 1)
		if !decision.Admit {
			firstReason = betterReason(firstReason, decision.Reason)
			continue
		}
		fit := h.checker.Check(pod, card)
		if !fit.Admit {
			h.registry.Add("feasibility_rejections_total", metrics.Labels{
				"reason": fit.Reason,
				"node":   card.Node,
				"card":   card.ID,
			}, 1)
			firstReason = betterReason(firstReason, fit.Reason)
			continue
		}
		cards = append(cards, card.ID)
	}
	h.registry.ReplaceGauge("directory_stale_cards", staleSeries)
	h.registry.ReplaceGauge("reconcile_gap_mib", gapSeries)
	resp := protocol.FilterResponse{Cards: cards}
	if len(cards) == 0 {
		resp.Reason = firstReason
	}
	writeJSON(w, resp)
}

func (h *Handler) prioritize(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req protocol.PrioritizeRequest
	if err := decodeExtenderBody(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validatePod(req.Pod); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.validateOwnedCards(req.Cards); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pod := toPod(req.Pod)
	managedGPU := pod.Slices > 0 || pod.MemoryMiB > 0
	state := h.store.Snapshot()
	gate, err := h.gateForState(state, h.nowMillis())
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	rawCards := make([]model.Card, len(req.Cards))
	for index, card := range req.Cards {
		rawCards[index] = toCard(card)
	}
	var leases []model.Lease
	if managedGPU && h.leaseAware() {
		loaded, loadErr := h.liveLeaseSnapshot(r.Context())
		if loadErr != nil {
			h.registry.Add("extender_errors_total", metrics.Labels{"method": "prioritize"}, 1)
			http.Error(w, loadErr.Error(), http.StatusServiceUnavailable)
			return
		}
		leases = loaded
	}
	effectiveCards := rawCards
	if len(leases) > 0 {
		effectiveCards = applyLiveLeaseOverlay(rawCards, leases, pod.PodUID)
	}
	leasesByNode := groupLiveLeasesByNode(leases)
	scorer := scoring.Scorer{Weights: state.Weights}
	feasible := make([]model.Card, 0, len(effectiveCards))
	for index, card := range effectiveCards {
		raw := rawCards[index]
		if managedGPU && h.requireLease && !hasMatchingLiveLease(leasesByNode[raw.Node], pod.PodUID) {
			continue
		}
		if h.strictDeclaredReason(card) != "" {
			continue
		}
		if decision := gate.Check(pod, card); !decision.Admit {
			continue
		}
		if decision := h.checker.Check(pod, card); !decision.Admit {
			continue
		}
		feasible = append(feasible, card)
	}
	if len(feasible) == 0 {
		writeJSON(w, protocol.PrioritizeResponse{Scores: []protocol.CardScore{}})
		return
	}
	if h.policyEnabled() {
		inventory := append([]model.Card(nil), effectiveCards...)
		candidateIDs := make([]string, 0, len(feasible))
		for _, card := range feasible {
			candidateIDs = append(candidateIDs, card.ID)
		}
		ranked, err := h.scoringPolicy(state.Weights).Score(scheduling.Request{
			Pod:          pod,
			Inventory:    inventory,
			CandidateIDs: candidateIDs,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		scores := make([]protocol.CardScore, 0, len(ranked))
		for _, scored := range ranked {
			scores = append(scores, protocol.CardScore{CardID: scored.CardID, Score: scored.Score})
		}
		writeJSON(w, protocol.PrioritizeResponse{Scores: scores})
		return
	}
	scores := make([]protocol.CardScore, 0, len(feasible))
	for _, card := range feasible {
		scores = append(scores, protocol.CardScore{CardID: card.ID, Score: scorer.Score(pod, card)})
	}
	sort.SliceStable(scores, func(i, j int) bool {
		if scores[i].Score == scores[j].Score {
			return scores[i].CardID < scores[j].CardID
		}
		return scores[i].Score > scores[j].Score
	})
	writeJSON(w, protocol.PrioritizeResponse{Scores: scores})
}

func (h *Handler) preempt(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req protocol.PreemptRequest
	if err := decodeExtenderBody(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Pod.ID != "" || req.Card.ID != "" {
		if req.Pod.ID == "" || req.Card.ID == "" {
			http.Error(w, "preempt: pod and card must be provided together", http.StatusBadRequest)
			return
		}
		if err := validatePod(req.Pod); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := validateCard(req.Card); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := h.checkCardOwnership([]protocol.Card{req.Card}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	for _, victim := range req.Victims {
		if err := validateVictim(victim); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	victims := append([]protocol.Victim(nil), req.Victims...)
	if req.Pod.ID == "" && req.Card.ID == "" {
		// Legacy payload: keep the sort-only response. There is no card budget
		// to test, so the response reports feasible with no reason.
		sort.SliceStable(victims, func(i, j int) bool {
			if victims[i].Priority != victims[j].Priority {
				return victims[i].Priority < victims[j].Priority
			}
			return victims[i].RestartCost < victims[j].RestartCost
		})
		order := make([]string, 0, len(victims))
		for _, v := range victims {
			order = append(order, v.PodID)
		}
		reason := "sort_only"
		if len(order) == 0 {
			reason = "no_victims"
		}
		writeJSON(w, protocol.PreemptResponse{Order: order, Feasible: len(order) > 0, Reason: reason})
		return
	}

	pod := toPod(req.Pod)
	if h.strictPreemptUnsupported(pod) {
		h.recordPreemptionRejection("preempt")
		writeJSON(w, protocol.PreemptResponse{
			Order: []string{}, Feasible: false, Reason: ReasonLeasePreemptUnsupported,
		})
		return
	}
	candidates := make([]preempt.Victim, 0, len(req.Victims))
	for _, v := range req.Victims {
		candidates = append(candidates, preempt.Victim{
			LeaseID:     v.LeaseID,
			PodID:       v.PodID,
			CardID:      v.CardID,
			Priority:    v.Priority,
			RestartCost: v.RestartCost,
			MemoryMiB:   v.MemoryMiB,
			Slices:      v.Slices,
		})
	}
	state := h.store.Snapshot()
	gate, err := h.gateForState(state, h.nowMillis())
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	plan := preempt.Plan(preempt.Request{
		Pod: pod, Card: toCard(req.Card), Victims: candidates,
		Gate: gate, PrioritySet: req.Pod.PrioritySet,
		FormPolicy: h.checker.FormPolicy,
	})
	writeJSON(w, protocol.PreemptResponse{Order: plan.Order, Feasible: plan.Feasible, Reason: plan.Reason})
}

func (h *Handler) metrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	if err := h.registry.WritePrometheus(w); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *Handler) authorize(next http.HandlerFunc) http.HandlerFunc {
	if h.token == "" {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("Authorization")
		want := "Bearer " + h.token
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (h *Handler) instrument(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		h.registry.Add("extender_requests_total", metrics.Labels{"method": method}, 1)
		next(sw, r)
		if sw.status >= http.StatusBadRequest {
			h.registry.Add("extender_errors_total", metrics.Labels{"method": method}, 1)
		}
		h.registry.Observe("extender_request_duration_seconds", metrics.Labels{"method": method}, time.Since(start).Seconds())
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func requirePost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodPost {
		return true
	}
	w.Header().Set("Allow", http.MethodPost)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	return false
}

func decisionName(admit bool) string {
	if admit {
		return "admit"
	}
	return "reject"
}

// betterReason keeps the most specific rejection reason independent of the
// order in which the client sends cards.
func betterReason(current, candidate string) string {
	if current == "" || reasonRank(candidate) < reasonRank(current) {
		return candidate
	}
	return current
}

func reasonRank(reason string) int {
	switch reason {
	case reconcile.ReasonStale, reconcile.ReasonDeclaredStale, ReasonDeclaredUnavailable:
		return 0
	case reconcile.ReasonMeasuredSliceUnknown, reconcile.ReasonMeasuredSliceInvalid, reconcile.ReasonMeasuredSliceShortfall:
		return 1
	case reconcile.ReasonMeasuredShortfall:
		return 2
	case feasibility.ReasonSlices:
		return 3
	case feasibility.ReasonDeclaredMemory:
		return 4
	default:
		return 5
	}
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func validatePod(p protocol.Pod) error {
	if p.Slices < 0 {
		return fmt.Errorf("pod %q has a negative slice count", p.ID)
	}
	if p.MemoryMiB < 0 {
		return fmt.Errorf("pod %q has a negative memory request", p.ID)
	}
	if p.DeadlineMillis < 0 {
		return fmt.Errorf("pod %q has a negative deadline", p.ID)
	}
	if p.Priority < 0 {
		return fmt.Errorf("pod %q has a negative priority", p.ID)
	}
	return nil
}

func validateCards(cards []protocol.Card) error {
	seen := make(map[string]struct{}, len(cards))
	models := make([]model.Card, 0, len(cards))
	for _, card := range cards {
		if _, duplicate := seen[card.ID]; duplicate {
			return fmt.Errorf("duplicate card id %q", card.ID)
		}
		seen[card.ID] = struct{}{}
		if err := validateCard(card); err != nil {
			return err
		}
		models = append(models, toCard(card))
	}
	if err := model.ValidateCardIdentities(models); err != nil {
		return err
	}
	return nil
}

func validateCard(c protocol.Card) error {
	if c.ID == "" {
		return fmt.Errorf("card has no id")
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

func validateVictim(v protocol.Victim) error {
	if v.MemoryMiB < 0 || v.Slices < 0 {
		return fmt.Errorf("victim %q has a negative memory or slice value", v.PodID)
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
		SliceCount: c.SliceCount, UsedSlices: c.UsedSlices, MemoryMiB: c.MemoryMiB,
		MeasuredUsedSlices: c.MeasuredUsedSlices, MeasuredSliceKnown: c.MeasuredSliceKnown,
		// Protocol cards carry declared_free_mib as an explicit wire field, so
		// conversion marks declared provenance known; a missing declared sample
		// timestamp still fails strict availability.
		DeclaredFreeMiB: c.DeclaredFreeMiB, DeclaredKnown: true,
		DeclaredSampledAtMillis: c.DeclaredSampledAtMillis,
		DeclaredSource:          c.DeclaredSource,
		AllocatorID:             c.AllocatorID,
		AllocatorEpoch:          c.AllocatorEpoch,
		AllocatorSequence:       c.AllocatorSequence,
		MeasuredFreeMiB:         c.MeasuredFreeMiB,
		MeasuredUsedMiB:         c.MeasuredUsedMiB, SensitiveUsedMiB: c.SensitiveUsedMiB,
		MeasuredAtMillis: c.MeasuredAtMillis, Stale: c.Stale,
	}
}
