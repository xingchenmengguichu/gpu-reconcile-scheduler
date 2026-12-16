package admission

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestAdmissionOperationTimeoutReturnsServiceUnavailable(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetOperationTimeout(30 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0},
		AllowRequestCards: true,
		Now:               func() int64 { return 1000 },
	})
	if err != nil {
		t.Fatal(err)
	}
	release, err := lease.TryLockWriter(journal)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Errorf("release writer lock: %v", err)
		}
	}()

	body := `{"pod":{"id":"pod-busy","slices":1,"memory_mib":1024},"card":{"id":"card-a","node":"node-a","slice_count":4,"memory_mib":4096,"declared_free_mib":4096,"measured_free_mib":4096,"measured_at_millis":1000},"request_id":"busy-1"}`
	req := httptest.NewRequest(http.MethodPost, "/admit", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	start := time.Now()
	handler.Mux().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/admit while lock held status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("bounded /admit took %s", elapsed)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("writer lock is busy")) {
		t.Fatalf("/admit busy body = %s", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/status", nil)
	rec = httptest.NewRecorder()
	handler.Mux().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/status while lock held status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if _, err := store.Snapshot(); !errors.Is(err, lease.ErrWriterBusy) {
		t.Fatalf("store Snapshot with held lock err = %v, want ErrWriterBusy", err)
	}
}

func TestServerRejectsNegativeOperationTimeout(t *testing.T) {
	opts := ServerOptions{Store: &lease.Store{}, Interval: time.Second, OperationTimeout: -time.Millisecond}
	if err := opts.validate(); err == nil {
		t.Fatal("validate accepted a negative operation timeout")
	}
}

func TestReclaimLoopSkipsBusyWriter(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetOperationTimeout(20 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	release, err := lease.TryLockWriter(journal)
	if err != nil {
		t.Fatal(err)
	}
	opts := ServerOptions{
		Store:           store,
		Interval:        10 * time.Millisecond,
		IdleAfterMillis: 1000,
		Now:             func() int64 { return 2000 },
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runReclaimLoop(ctx, opts, errCh)
	}()
	time.Sleep(60 * time.Millisecond)
	select {
	case err := <-errCh:
		t.Fatalf("reclaim loop exited on transient busy lock: %v", err)
	default:
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-done
}
