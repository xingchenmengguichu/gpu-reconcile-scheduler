package extender

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/runtimeconfig"
)

//go:embed ui/*
var uiFS embed.FS

const maxAdminBodyBytes = 64 * 1024

// AdminMux returns the operator endpoints. The bearer token is required for
// every /admin path; /ui only serves static assets and contains no secret.
func (h *Handler) AdminMux(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/admin/config", h.adminAuth(token, h.adminConfig))
	mux.HandleFunc("/admin/audit", h.adminAuth(token, h.adminAudit))
	mux.HandleFunc("/ui", h.ui)
	mux.HandleFunc("/ui/", h.ui)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return mux
}

func (h *Handler) adminAuth(token string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("Authorization")
		want := "Bearer " + token
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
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
		r.Body = http.MaxBytesReader(w, r.Body, maxAdminBodyBytes)
		var patch runtimeconfig.Patch
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&patch); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		actor := strings.TrimSpace(r.Header.Get("X-Operator"))
		if actor == "" {
			actor = "admin"
		}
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
	name := "ui/index.html"
	contentType := "text/html; charset=utf-8"
	switch r.URL.Path {
	case "/ui/app.js":
		name = "ui/app.js"
		contentType = "text/javascript; charset=utf-8"
	case "/ui/style.css":
		name = "ui/style.css"
		contentType = "text/css; charset=utf-8"
	}
	data, err := uiFS.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}
