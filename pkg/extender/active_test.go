package extender

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/runtimeconfig"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func TestValidateActiveOptions(t *testing.T) {
	valid := Options{MarginMiB: 512, MaxAge: 10 * time.Second}
	if err := ValidateActiveOptions(valid); err != nil {
		t.Fatalf("valid active options rejected: %v", err)
	}
	disabled := false
	cases := []struct {
		name string
		opts Options
		want string
	}{
		{name: "zero max age", opts: Options{}, want: "max age"},
		{name: "negative max age", opts: Options{MaxAge: -time.Second}, want: "max age"},
		{name: "sub-millisecond max age", opts: Options{MaxAge: 500 * time.Microsecond}, want: "max age"},
		{name: "allow no max age", opts: Options{MaxAge: time.Second, AllowNoMaxAge: true}, want: "AllowNoMaxAge"},
		{name: "negative margin", opts: Options{MarginMiB: -1, MaxAge: time.Second}, want: "margin"},
		{name: "negative declared max age", opts: Options{MaxAge: time.Second, DeclaredMaxAgeMillis: -1}, want: "declared max age"},
		{name: "disabled reconcile", opts: Options{MaxAge: time.Second, ReconcileEnabled: &disabled}, want: "reconcile"},
		{name: "require lease without url", opts: Options{MaxAge: time.Second, RequireLease: true}, want: "lease admission URL"},
		{name: "require lease without token", opts: Options{MaxAge: time.Second, RequireLease: true, LeaseAdmissionURL: "http://127.0.0.1:8080"}, want: "lease admission token"},
		{name: "require lease without declared max age", opts: Options{MaxAge: time.Second, RequireLease: true, LeaseAdmissionURL: "http://127.0.0.1:8080", LeaseAdmissionToken: "lease-token"}, want: "DeclaredMaxAgeMillis"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateActiveOptions(tc.opts); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidateActiveOptions error = %v, want substring %q", err, tc.want)
			}
		})
	}
	leaseAware := Options{
		MarginMiB: 512, MaxAge: 10 * time.Second,
		LeaseAdmissionURL: "http://127.0.0.1:8080", LeaseAdmissionToken: "lease-token",
		RequireLease: true, DeclaredMaxAgeMillis: 1000,
	}
	if err := ValidateActiveOptions(leaseAware); err != nil {
		t.Fatalf("valid lease-aware active options rejected: %v", err)
	}
}

func TestRunActiveRejectsPersistedDisabledState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	state := runtimeconfig.State{
		ReconcileEnabled: false, MarginMiB: 0, MaxAgeMillis: 10_000,
		Weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	}
	if _, err := runtimeconfig.Open(path, state); err != nil {
		t.Fatalf("Open: %v", err)
	}
	err := RunActive(Options{
		Addr:              "127.0.0.1:0",
		RuntimeConfigFile: path,
		MaxAge:            5 * time.Second,
	})
	if err == nil || !strings.Contains(err.Error(), "reconcile_enabled") {
		t.Fatalf("RunActive error = %v, want persisted disabled-state rejection", err)
	}
}

func TestRunActiveRejectsPersistedZeroMaxAge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	state := runtimeconfig.State{
		ReconcileEnabled: true, MarginMiB: 0, MaxAgeMillis: 0,
		Weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	}
	if _, err := runtimeconfig.Open(path, state); err != nil {
		t.Fatalf("Open: %v", err)
	}
	err := RunActive(Options{
		Addr:              "127.0.0.1:0",
		RuntimeConfigFile: path,
		MaxAge:            5 * time.Second,
	})
	if err == nil || !strings.Contains(err.Error(), "max age") {
		t.Fatalf("RunActive error = %v, want persisted zero max-age rejection", err)
	}
}

func TestActiveAdminRejectsZeroMaxAge(t *testing.T) {
	handler := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	handler.requireFreshness = true
	mux := handler.AdminMux("secret")
	req := httptest.NewRequest(http.MethodPut, "/admin/config", strings.NewReader(`{"max_age_ms":0}`))
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "max age") {
		t.Fatalf("active zero max-age PUT = %d %s, want 400 max age", rec.Code, rec.Body.String())
	}
	if state := handler.store.Snapshot(); state.MaxAgeMillis != 1000 || state.Revision != 1 {
		t.Fatalf("rejected PUT changed state: %+v", state)
	}
	if entries := handler.store.Audit(); len(entries) != 0 {
		t.Fatalf("rejected PUT appended audit: %+v", entries)
	}
}
