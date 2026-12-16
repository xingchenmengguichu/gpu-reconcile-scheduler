package admission

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestAuditHealthTracksBrokenAndTransientErrors(t *testing.T) {
	audit, err := OpenAuditLog(filepath.Join(t.TempDir(), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := audit.Health(); err != nil {
		t.Fatalf("fresh audit health = %v", err)
	}
	audit.mu.Lock()
	audit.broken = errors.New("latched")
	audit.mu.Unlock()
	if err := audit.Health(); err == nil || !strings.Contains(err.Error(), "latched") {
		t.Fatalf("broken health = %v", err)
	}
	audit.mu.Lock()
	audit.broken = nil
	audit.lastErr = errors.New("transient")
	audit.mu.Unlock()
	if err := audit.Health(); err == nil || !strings.Contains(err.Error(), "transient") {
		t.Fatalf("transient health = %v", err)
	}
	if err := audit.Append(AuditEvent{AtMillis: 1000, Kind: "admit"}); err != nil {
		t.Fatal(err)
	}
	if err := audit.Health(); err != nil {
		t.Fatalf("health after successful append = %v", err)
	}
	if err := audit.Close(); err != nil {
		t.Fatal(err)
	}
	if err := audit.Health(); err == nil {
		t.Fatal("closed audit reported healthy")
	}
}

func TestServerReadinessChecksJournalAndAuditHealth(t *testing.T) {
	t.Run("journal corruption", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "leases.json")
		store, err := lease.OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		opts := ServerOptions{Store: store, ReadyTimeout: 20 * time.Millisecond, Now: func() int64 { return 1500 }}
		if err := opts.readiness(true); err != nil {
			t.Fatalf("initial readiness: %v", err)
		}
		if err := os.WriteFile(path, []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := opts.readiness(true); err == nil {
			t.Fatal("readiness accepted a corrupt journal after startup")
		}
	})
	t.Run("audit broken", func(t *testing.T) {
		store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
		if err != nil {
			t.Fatal(err)
		}
		audit, err := OpenAuditLog(filepath.Join(t.TempDir(), "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = audit.Close() })
		audit.mu.Lock()
		audit.broken = errors.New("audit broken")
		audit.mu.Unlock()
		opts := ServerOptions{Store: store, Audit: audit, ReadyTimeout: 20 * time.Millisecond}
		if err := opts.readiness(true); err == nil || !strings.Contains(err.Error(), "audit broken") {
			t.Fatalf("readiness with broken audit = %v", err)
		}
		if err := opts.readiness(false); err == nil {
			t.Fatal("not-ready state reported ready")
		}
	})
}

func TestServerReadinessTimesOutWhenWriterLockHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	opts := ServerOptions{Store: store, ReadyTimeout: 30 * time.Millisecond}
	release, err := lease.TryLockWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	err = opts.readiness(true)
	if !errors.Is(err, lease.ErrWriterBusy) {
		t.Fatalf("readiness while lock held = %v, want ErrWriterBusy", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := opts.readiness(true); err != nil {
		t.Fatalf("readiness after lock release: %v", err)
	}
}

func TestServerMaintenanceAuditFailureIncrementsMetric(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
	if _, err := store.Admit(model.Pod{ID: "pod-idle", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000); err != nil {
		t.Fatal(err)
	}
	audit, err := OpenAuditLog(filepath.Join(t.TempDir(), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := audit.Close(); err != nil {
		t.Fatal(err)
	}
	registry := metrics.New()
	opts := ServerOptions{
		Store:           store,
		Audit:           audit,
		Registry:        registry,
		IdleAfterMillis: 1,
	}
	if err := opts.maintain(2000); err != nil {
		t.Fatalf("maintain: %v", err)
	}
	var out bytes.Buffer
	if err := registry.WritePrometheus(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "admission_audit_write_errors_total 1") {
		t.Fatalf("maintenance audit failure not counted:\n%s", out.String())
	}
}

func TestAdmissionReadyEndpointReturns503WhenJournalCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Ready: func() error {
			return (&ServerOptions{Store: store, ReadyTimeout: 20 * time.Millisecond}).readiness(true)
		},
		Now: func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(t, handler.Mux(), http.MethodGet, "/readyz", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("readyz before corruption = %d", rec.Code)
	}
	if err := os.WriteFile(path, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(t, handler.Mux(), http.MethodGet, "/readyz", nil, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz after corruption = %d, body = %s", rec.Code, rec.Body.String())
	}
}
