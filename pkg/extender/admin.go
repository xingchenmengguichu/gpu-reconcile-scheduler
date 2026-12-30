package extender

import (
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/version"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/runtimeconfig"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

//go:embed ui/*
var uiFS embed.FS

const (
	maxAdminBodyBytes     = 64 * 1024
	maxTelemetryBodyBytes = 16 << 20
	maxOverviewErrorBytes = 240
)

// processStartedAt is captured once when the process loads the package and
// reported in UTC RFC3339 form by the read-only overview endpoint.
var processStartedAt = time.Now().UTC()

// AdminMux returns the operator endpoints with one admin bearer token. It is
// the compatibility form of AdminMuxWithIngestToken.
func (h *Handler) AdminMux(token string) http.Handler {
	return h.AdminMuxWithIngestToken(token, "")
}

// AdminMuxWithIngestToken returns the operator endpoints. Config and audit
// require the admin token; telemetry ingestion accepts the ingest token when
// configured or the admin token. An empty ingest token keeps the single-token
// behavior. /ui only serves static assets and contains no secret.
func (h *Handler) AdminMuxWithIngestToken(adminToken, ingestToken string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/admin/config", h.adminAuth([]string{adminToken}, h.adminConfig))
	mux.HandleFunc("/admin/audit", h.adminAuth([]string{adminToken}, h.adminAudit))
	mux.HandleFunc("/admin/overview", h.adminAuth([]string{adminToken}, h.adminOverview))
	ingestTokens := []string{adminToken}
	if ingestToken != "" {
		ingestTokens = append(ingestTokens, ingestToken)
	}
	mux.HandleFunc("/admin/telemetry", h.adminAuth(ingestTokens, h.adminTelemetry))
	mux.HandleFunc("/ui", h.ui)
	mux.HandleFunc("/ui/", h.ui)
	mux.HandleFunc("/healthz", h.adminHealthz)
	return mux
}

func (h *Handler) adminHealthz(w http.ResponseWriter, r *http.Request) {
	setAdminSecurityHeaders(w, r)
	w.WriteHeader(http.StatusOK)
}

func setAdminSecurityHeaders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	// HSTS is only valid over TLS; plain HTTP admin listeners keep working for
	// backward compatibility and must not emit it.
	if r != nil && r.TLS != nil {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
	}
}

func (h *Handler) adminAuth(tokens []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		setAdminSecurityHeaders(w, r)
		got := r.Header.Get("Authorization")
		matched := 0
		for _, token := range tokens {
			if token == "" {
				continue
			}
			want := "Bearer " + token
			matched |= subtle.ConstantTimeCompare([]byte(got), []byte(want))
		}
		if matched != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (h *Handler) adminConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		state := h.store.Snapshot()
		w.Header().Set("ETag", `"`+strconv.FormatInt(state.Revision, 10)+`"`)
		writeJSON(w, state)
	case http.MethodPut:
		expected, err := parseIfMatch(r.Header.Get("If-Match"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var patch runtimeconfig.Patch
		if err := decodeAdminJSON(w, r, maxAdminBodyBytes, &patch); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if h.requireFreshness {
			current := h.store.Snapshot()
			enabled := current.ReconcileEnabled
			if patch.ReconcileEnabled != nil {
				enabled = *patch.ReconcileEnabled
			}
			if !enabled {
				http.Error(w, "strict freshness requires reconcile enabled; refusing to disable the gate", http.StatusBadRequest)
				return
			}
			maxAgeMillis := current.MaxAgeMillis
			if patch.MaxAgeMillis != nil {
				maxAgeMillis = *patch.MaxAgeMillis
			}
			if maxAgeMillis <= 0 && !h.allowNoMaxAge {
				http.Error(w, "strict freshness requires max age > 0; refusing to disable freshness", http.StatusBadRequest)
				return
			}
		}
		actor := "admin"
		if principal, ok := AdminPrincipalFromContext(r.Context()); ok {
			actor = principal.Name
		}
		state, err := h.store.UpdateWithOptions(patch, actor, time.Now().UnixMilli(), runtimeconfig.UpdateOptions{
			ExpectedRevision: expected,
			Reason:           r.Header.Get("X-Audit-Reason"),
		})
		if err != nil {
			if errors.Is(err, runtimeconfig.ErrRevisionConflict) {
				current := h.store.Snapshot()
				w.Header().Set("ETag", `"`+strconv.FormatInt(current.Revision, 10)+`"`)
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			if errors.Is(err, runtimeconfig.ErrPersistence) {
				http.Error(w, "runtime configuration persistence failed", http.StatusInternalServerError)
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.publishConfigMetrics(state)
		w.Header().Set("ETag", `"`+strconv.FormatInt(state.Revision, 10)+`"`)
		writeJSON(w, state)
	default:
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// parseIfMatch accepts an optional revision precondition in ETag form
// ("3", W/"3", or 3). An empty header or "*" means no revision check.
func parseIfMatch(header string) (*int64, error) {
	header = strings.TrimSpace(header)
	if header == "" || header == "*" {
		return nil, nil
	}
	value := strings.TrimPrefix(header, "W/")
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	revision, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || revision < 0 {
		return nil, fmt.Errorf("invalid If-Match revision %q", header)
	}
	return &revision, nil
}

// overviewResponse is the read-only operator status payload. It contains only
// effective runtime settings and load state; it never includes tokens.
type overviewResponse struct {
	Config         runtimeconfig.State  `json:"config"`
	Revision       int64                `json:"revision"`
	Version        string               `json:"version"`
	StartedAt      string               `json:"started_at"`
	ProcessLocal   bool                 `json:"process_local"`
	Persistence    string               `json:"persistence"`
	Capabilities   overviewCapabilities `json:"capabilities"`
	Health         overviewHealth       `json:"health"`
	Readiness      overviewReadiness    `json:"readiness"`
	Telemetry      overviewTelemetry    `json:"telemetry"`
	Inventory      overviewInventory    `json:"inventory"`
	TopologyPolicy any                  `json:"topology_policy,omitempty"`
	FormPolicy     string               `json:"form_policy"`
	Access         overviewAccess       `json:"access"`
	Flow           *flowOverview        `json:"flow,omitempty"`
}

// overviewCapabilities reports which runtime mutations the current listener
// permits. The values mirror the PUT /admin/config validation in adminConfig.
type overviewCapabilities struct {
	RequireFreshness bool `json:"require_freshness"`
	CanDisableGate   bool `json:"can_disable_gate"`
	CanZeroMaxAge    bool `json:"can_zero_max_age"`
}

func (h *Handler) overviewCapabilities() overviewCapabilities {
	return overviewCapabilities{
		RequireFreshness: h.requireFreshness,
		CanDisableGate:   !h.requireFreshness,
		CanZeroMaxAge:    !h.requireFreshness || h.allowNoMaxAge,
	}
}

// overviewAccess reports the authenticated caller's static role. It contains
// no identity token or credential material.
type overviewAccess struct {
	Role     string `json:"role"`
	CanWrite bool   `json:"can_write"`
}

type overviewHealth struct {
	Status string `json:"status"`
}

type overviewReadiness struct {
	Ready  bool   `json:"ready"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type overviewTelemetry struct {
	Configured bool   `json:"configured"`
	State      string `json:"state"`
	Source     string `json:"source"`
	AgeMillis  *int64 `json:"age_ms,omitempty"`
	FreshCards int    `json:"fresh_cards"`
	StaleCards int    `json:"stale_cards"`
	LastError  string `json:"last_error,omitempty"`
}

type overviewInventory struct {
	Configured bool   `json:"configured"`
	State      string `json:"state"`
	Pods       int    `json:"pods"`
	LastError  string `json:"last_error,omitempty"`
}

func (h *Handler) adminOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	state := h.store.Snapshot()
	now := time.Now().UnixMilli()
	role := AdminRoleAdmin
	if principal, ok := AdminPrincipalFromContext(r.Context()); ok {
		role = principal.Role
	}
	processLocal := true
	persistence := "process-local; resets on restart"
	if h.store.FileBacked() {
		processLocal = false
		persistence = "file-backed; same-host advisory lock + revision check; not replicated across replicas"
	}
	overview := overviewResponse{
		Config:         state,
		Revision:       state.Revision,
		Version:        version.Version,
		StartedAt:      processStartedAt.Format(time.RFC3339),
		ProcessLocal:   processLocal,
		Persistence:    persistence,
		Capabilities:   h.overviewCapabilities(),
		Health:         overviewHealth{Status: "ok"},
		Telemetry:      overviewTelemetry{State: "disabled", Source: "none"},
		Inventory:      overviewInventory{Configured: h.inventoryPath != "", State: "disabled"},
		TopologyPolicy: h.topologyPolicy,
		FormPolicy:     h.formPolicyName(),
		Access: overviewAccess{
			Role:     string(role),
			CanWrite: adminRoleAllows(role, adminPermissionWriteConfig),
		},
	}

	ready := true
	reason := ""
	var overviewCards []model.Card
	switch {
	case h.snapshotPath != "" && h.snapshotDir != "":
		ready = false
		reason = "telemetry snapshot and directory are both configured"
		overview.Telemetry.Configured = true
		overview.Telemetry.State = "error"
		overview.Telemetry.Source = "ambiguous"
		overview.Telemetry.LastError = reason
	case h.snapshotPath != "":
		overview.Telemetry.Configured = true
		overview.Telemetry.Source = "snapshot"
	case h.snapshotDir != "":
		overview.Telemetry.Configured = true
		overview.Telemetry.Source = "directory"
	}
	if !overview.Telemetry.Configured {
		if h.requireTelemetry {
			ready = false
			reason = "no telemetry source configured"
		}
	} else if ready {
		cards, err := h.standardCards()
		if err != nil {
			ready = false
			reason = err.Error()
			overview.Telemetry.State = "error"
			overview.Telemetry.LastError = boundedOverviewError(err.Error(), h.snapshotPath, h.snapshotDir)
		} else {
			overview.Telemetry.State = "ok"
			overviewCards = cards
			gate := h.standardGate()
			var newest int64
			for _, card := range cards {
				if cardStaleForGate(card, gate) {
					overview.Telemetry.StaleCards++
				} else {
					overview.Telemetry.FreshCards++
				}
				if card.MeasuredAtMillis > newest {
					newest = card.MeasuredAtMillis
				}
			}
			if newest > 0 && now >= newest {
				age := now - newest
				overview.Telemetry.AgeMillis = &age
			}
		}
	}

	if h.inventoryPath != "" {
		entries, err := loadInventory(h.inventoryPath, now, state.MaxAgeMillis)
		if err != nil {
			overview.Inventory.State = "error"
			overview.Inventory.LastError = boundedOverviewError(err.Error(), h.inventoryPath)
		} else {
			overview.Inventory.State = "ok"
			overview.Inventory.Pods = len(entries)
		}
	}

	overview.Readiness = overviewReadiness{Ready: ready, State: "ready"}
	if !ready {
		overview.Readiness.State = "not_ready"
		overview.Readiness.Reason = boundedOverviewError(reason, h.snapshotPath, h.snapshotDir, h.inventoryPath)
	}
	overview.Flow = h.flowOverview(r.Context(), overviewCards, now)
	overview.Health = overviewHealth{Status: "ok"}
	if !overview.Readiness.Ready || overview.Telemetry.State == "error" || overview.Inventory.State == "error" ||
		(overview.Flow != nil && overview.Flow.State == "degraded") {
		overview.Health.Status = "degraded"
	}
	writeJSON(w, overview)
}

func boundedOverviewError(message string, paths ...string) string {
	message = redactFlowPaths(message, paths...)
	message = strings.Join(strings.Fields(message), " ")
	if len(message) <= maxOverviewErrorBytes {
		return message
	}
	cut := 0
	for i, r := range message {
		size := utf8.RuneLen(r)
		if size < 0 {
			size = 1
		}
		if i+size > maxOverviewErrorBytes {
			break
		}
		cut = i + size
	}
	return strings.TrimSpace(message[:cut])
}

func (h *Handler) adminAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]any{"entries": h.store.Audit()})
}

func (h *Handler) publishConfigMetrics(state runtimeconfig.State) {
	h.registry.Set("config_revision", nil, float64(state.Revision))
	enabled := 0.0
	if state.ReconcileEnabled {
		enabled = 1
	}
	h.registry.Set("feature_enabled", metrics.Labels{"feature": "reconcile"}, enabled)
}

func (h *Handler) ui(w http.ResponseWriter, r *http.Request) {
	setAdminSecurityHeaders(w, r)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name, contentType, ok := uiAsset(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, err := uiFS.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'")
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		return
	}
	_, _ = w.Write(data)
}

// uiAsset maps the public console paths to embedded assets. Unknown paths get
// a 404 instead of silently falling back to index.html.
func uiAsset(path string) (name, contentType string, ok bool) {
	switch path {
	case "/ui", "/ui/", "/ui/index.html":
		return "ui/index.html", "text/html; charset=utf-8", true
	case "/ui/app.js":
		return "ui/app.js", "text/javascript; charset=utf-8", true
	case "/ui/style.css":
		return "ui/style.css", "text/css; charset=utf-8", true
	default:
		return "", "", false
	}
}

// adminTelemetry accepts one node's snapshot and writes it atomically to the
// telemetry directory. A collector DaemonSet can push each node's file here
// instead of requiring a shared ReadWriteMany volume.
func (h *Handler) adminTelemetry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.snapshotDir == "" {
		http.Error(w, "telemetry directory is not configured", http.StatusConflict)
		return
	}
	node := strings.TrimSpace(r.URL.Query().Get("node"))
	if !validNodeName(node) {
		h.registry.Add("telemetry_ingest_total", metrics.Labels{"result": "rejected"}, 1)
		http.Error(w, "invalid or missing node name", http.StatusBadRequest)
		return
	}
	if principal, ok := AdminPrincipalFromContext(r.Context()); ok && !adminPrincipalAllowsNode(principal, node) {
		h.registry.Add("telemetry_ingest_total", metrics.Labels{"result": "rejected"}, 1)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var snapshot telemetry.Snapshot
	if err := decodeAdminJSON(w, r, maxTelemetryBodyBytes, &snapshot); err != nil {
		h.registry.Add("telemetry_ingest_total", metrics.Labels{"result": "rejected"}, 1)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validateTelemetrySnapshot(snapshot, node, time.Now().UnixMilli()); err != nil {
		h.registry.Add("telemetry_ingest_total", metrics.Labels{"result": "rejected"}, 1)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.telemetryMu.Lock()
	defer h.telemetryMu.Unlock()
	path := filepath.Join(h.snapshotDir, nodeFileName(node))
	if existingData, err := os.ReadFile(path); err == nil {
		_, existing, parseErr := telemetry.ParseSnapshot(existingData, 0, 0)
		if parseErr != nil {
			h.registry.Add("telemetry_ingest_total", metrics.Labels{"result": "rejected"}, 1)
			http.Error(w, "stored telemetry snapshot is unreadable", http.StatusInternalServerError)
			return
		}
		if snapshot.SampledAtMillis <= existing.SampledAtMillis {
			h.registry.Add("telemetry_ingest_total", metrics.Labels{"result": "rejected"}, 1)
			http.Error(w, "snapshot is not newer than the stored sample", http.StatusConflict)
			return
		}
	} else if !os.IsNotExist(err) {
		h.registry.Add("telemetry_ingest_total", metrics.Labels{"result": "rejected"}, 1)
		http.Error(w, "read stored telemetry snapshot failed", http.StatusInternalServerError)
		return
	}
	if err := telemetry.WriteFile(path, snapshot); err != nil {
		h.registry.Add("telemetry_ingest_total", metrics.Labels{"result": "rejected"}, 1)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.registry.Add("telemetry_ingest_total", metrics.Labels{"result": "ok"}, 1)
	writeJSON(w, map[string]any{"node": node, "cards": len(snapshot.Cards)})
}

func decodeAdminJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, out any) error {
	if r.Body == nil {
		return fmt.Errorf("request body is required")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	return strictjson.Decode(data, out)
}

func validateTelemetrySnapshot(snapshot telemetry.Snapshot, node string, nowMillis int64) error {
	if snapshot.SampledAtMillis <= 0 {
		return fmt.Errorf("snapshot has no sampled_at_millis")
	}
	if snapshot.SampledAtMillis > nowMillis {
		return fmt.Errorf("snapshot timestamp is in the future")
	}
	if len(snapshot.Cards) == 0 {
		return fmt.Errorf("snapshot has no cards")
	}
	seen := make(map[string]bool, len(snapshot.Cards))
	for i, card := range snapshot.Cards {
		if strings.TrimSpace(card.ID) == "" {
			return fmt.Errorf("card %d has no id", i)
		}
		if card.ID != strings.TrimSpace(card.ID) {
			return fmt.Errorf("card %d id has leading or trailing whitespace", i)
		}
		if seen[card.ID] {
			return fmt.Errorf("duplicate card id %q", card.ID)
		}
		seen[card.ID] = true
		if err := model.ValidateCardIdentity(model.Card{
			ID: card.ID, Node: card.Node, UUID: card.UUID, PCIAddress: card.PCIAddress,
		}); err != nil {
			return err
		}
		if card.Node != node {
			return fmt.Errorf("card %q belongs to node %q, not %q", card.ID, card.Node, node)
		}
		if card.MemoryMiB <= 0 || card.FreeMiB < 0 || card.UsedMiB < 0 {
			return fmt.Errorf("card %q has an invalid memory value", card.ID)
		}
		if !model.ValidMemorySplit(card.MemoryMiB, card.FreeMiB, card.UsedMiB) {
			return fmt.Errorf("card %q free and used exceed total", card.ID)
		}
		if card.SensitiveUsedMiB < 0 || card.SensitiveUsedMiB > card.UsedMiB || card.SensitiveUsedMiB > card.MemoryMiB {
			return fmt.Errorf("card %q has an invalid sensitive used value", card.ID)
		}
		if card.SliceCount < 0 || card.UsedSlices < 0 || card.UsedSlices > card.SliceCount {
			return fmt.Errorf("card %q has an invalid slice count", card.ID)
		}
		if card.MeasuredUsedSlices < 0 || card.MeasuredUsedSlices > card.SliceCount {
			return fmt.Errorf("card %q has an invalid measured slice count", card.ID)
		}
		if !card.MeasuredSliceKnown && card.MeasuredUsedSlices != 0 {
			return fmt.Errorf("card %q measured used slices %d conflicts with measured_slice_known=false", card.ID, card.MeasuredUsedSlices)
		}
		form := card.Form
		if form == "" {
			form = string(model.FormTimeSlice)
		}
		switch model.Form(form) {
		case model.FormTimeSlice, model.FormVGPU, model.FormWhole:
		default:
			return fmt.Errorf("card %q has unknown form %q", card.ID, card.Form)
		}
		if card.DeclaredFreeMiB != nil && (*card.DeclaredFreeMiB < 0 || *card.DeclaredFreeMiB > card.MemoryMiB) {
			return fmt.Errorf("card %q has an invalid declared free value", card.ID)
		}
		if card.SampledAtMillis < 0 {
			return fmt.Errorf("card %q timestamp is negative", card.ID)
		}
		if card.DeclaredSampledAtMillis < 0 {
			return fmt.Errorf("card %q declared sample timestamp is negative", card.ID)
		}
		stamp := card.SampledAtMillis
		if stamp == 0 {
			stamp = snapshot.SampledAtMillis
		}
		if stamp > nowMillis {
			return fmt.Errorf("card %q timestamp is in the future", card.ID)
		}
	}
	models := make([]model.Card, len(snapshot.Cards))
	for i, card := range snapshot.Cards {
		models[i] = model.Card{
			ID: card.ID, Node: card.Node, UUID: card.UUID, PCIAddress: card.PCIAddress,
		}
	}
	if err := model.ValidateCardIdentities(models); err != nil {
		return err
	}
	return nil
}

func validNodeName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for i, r := range label {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				continue
			}
			if r == '-' && i > 0 && i < len(label)-1 {
				continue
			}
			return false
		}
	}
	return true
}

// nodeFileName derives a filesystem name from a hash, so the path does not
// contain the request value. Cards still carry the node name, and the standard
// catalog groups by that field, not by the file name.
func nodeFileName(node string) string {
	sum := sha256.Sum256([]byte(node))
	return "node-" + hex.EncodeToString(sum[:16]) + ".json"
}
