package extender

import (
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/runtimeconfig"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

//go:embed ui/*
var uiFS embed.FS

const (
	maxAdminBodyBytes     = 64 * 1024
	maxTelemetryBodyBytes = 16 << 20
)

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
	ingestTokens := []string{adminToken}
	if ingestToken != "" {
		ingestTokens = append(ingestTokens, ingestToken)
	}
	mux.HandleFunc("/admin/telemetry", h.adminAuth(ingestTokens, h.adminTelemetry))
	mux.HandleFunc("/ui", h.ui)
	mux.HandleFunc("/ui/", h.ui)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return mux
}

func (h *Handler) adminAuth(tokens []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

func (h *Handler) adminConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, h.store.Snapshot())
	case http.MethodPut:
		var patch runtimeconfig.Patch
		if err := decodeAdminJSON(w, r, maxAdminBodyBytes, &patch); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		actor := "admin"
		state, err := h.store.Update(patch, actor, time.Now().UnixMilli())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.publishConfigMetrics(state)
		writeJSON(w, state)
	default:
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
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
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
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
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("request body must contain one JSON object")
		}
		return err
	}
	return nil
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
