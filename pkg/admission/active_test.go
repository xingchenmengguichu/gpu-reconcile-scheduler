package admission

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestActiveHandlerRejectsUnsafeLegacyOptions(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{activationCard()}}
	base := Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: source,
		Now:   func() int64 { return 1500 },
	}
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{name: "zero max age", mutate: func(c *Config) { c.Gate.MaxAgeMillis = 0 }, want: "MaxAgeMillis"},
		{name: "negative max age", mutate: func(c *Config) { c.Gate.MaxAgeMillis = -1 }, want: "MaxAgeMillis"},
		{name: "allow no max age", mutate: func(c *Config) { c.AllowNoMaxAge = true }, want: "AllowNoMaxAge"},
		{name: "request supplied cards", mutate: func(c *Config) { c.AllowRequestCards = true }, want: "request-supplied cards"},
		{name: "disabled gate", mutate: func(c *Config) { c.Gate.Disabled = true }, want: "disabled"},
		{name: "missing trusted card source", mutate: func(c *Config) { c.Cards = nil }, want: "card source"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			if _, err := NewActiveHandler(cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("NewActiveHandler error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestActiveHandlerEnforcesFreshActivationAndTerminalEvidence(t *testing.T) {
	now := int64(1500)
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{activationCard()}}
	handler, err := NewActiveHandler(Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: source,
		Now:   func() int64 { return now },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	if !handler.requireFreshness || !handler.requireFreshActivation || !handler.requireTerminalEvidence {
		t.Fatalf("active handler flags freshness=%v freshActivation=%v terminalEvidence=%v, want all true",
			handler.requireFreshness, handler.requireFreshActivation, handler.requireTerminalEvidence)
	}
	if !store.RequireTerminalEvidence() {
		t.Fatal("active handler did not enable strict terminal evidence on the store")
	}

	rec := doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-request-card", Slices: 1, MemoryMiB: 1024},
		Card: testCard(),
	}, "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "request-supplied cards") {
		t.Fatalf("request-supplied card admit = %d %s, want 400", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-active-path", Slices: 1, MemoryMiB: 1024},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "create-active-path",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve = %d %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}

	stale := activationCard()
	stale.MeasuredAtMillis = 100
	source.set([]model.Card{stale})
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-stale",
	}, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale activation = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if body := decodeErrorResponse(t, rec.Body.Bytes()); body.Code != ErrorCodeActivationRejected {
		t.Fatalf("stale activation code = %q, want %q", body.Code, ErrorCodeActivationRejected)
	}

	source.set([]model.Card{activationCard()})
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-fresh",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("fresh activation = %d %s", rec.Code, rec.Body.String())
	}

	now = 1600
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-without-evidence",
	}, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("active complete without evidence = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if body := decodeErrorResponse(t, rec.Body.Bytes()); body.Code != ErrorCodeTerminalEvidenceRequired {
		t.Fatalf("active complete code = %q, want %q", body.Code, ErrorCodeTerminalEvidenceRequired)
	}

	evidence := lease.TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1500}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-with-evidence", TerminalEvidence: &evidence,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("active complete with evidence = %d %s", rec.Code, rec.Body.String())
	}
}

func TestActiveServerRejectsLegacyOptions(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{activationCard()}}
	base := ServerOptions{
		Addr:     "127.0.0.1:0",
		Store:    store,
		Gate:     reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:    source,
		Interval: time.Hour,
	}
	cases := []struct {
		name   string
		mutate func(*ServerOptions)
		want   string
	}{
		{name: "zero max age", mutate: func(o *ServerOptions) { o.Gate.MaxAgeMillis = 0 }, want: "MaxAgeMillis"},
		{name: "negative max age", mutate: func(o *ServerOptions) { o.Gate.MaxAgeMillis = -1 }, want: "MaxAgeMillis"},
		{name: "allow no max age", mutate: func(o *ServerOptions) { o.AllowNoMaxAge = true }, want: "AllowNoMaxAge"},
		{name: "request supplied cards", mutate: func(o *ServerOptions) { o.AllowRequestCards = true }, want: "request-supplied cards"},
		{name: "disabled gate", mutate: func(o *ServerOptions) { o.Gate.Disabled = true }, want: "disabled"},
		{name: "missing trusted card source", mutate: func(o *ServerOptions) { o.Cards = nil }, want: "card source"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := base
			tc.mutate(&opts)
			if err := RunActive(context.Background(), opts); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("RunActive error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestRunActiveKeepsActiveLeaseAndReclaimsPending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	active, err := store.Admit(model.Pod{ID: "pod-active", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := store.Reserve(model.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{activationCard()}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunActive(ctx, ServerOptions{
			Addr:            "127.0.0.1:0",
			Store:           store,
			Gate:            reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			Cards:           source,
			IdleAfterMillis: 1000,
			Interval:        time.Hour,
			Now:             func() int64 { return 100_000 },
		})
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunActive returned %v after cancel, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunActive did not shut down within 5s")
	}
	if !store.RequireTerminalEvidence() {
		t.Fatal("RunActive did not keep strict terminal evidence enabled")
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	states := make(map[string]model.LeaseState, len(snap.Leases))
	for _, item := range snap.Leases {
		states[item.ID] = item.State
	}
	if states[active.ID] != model.LeaseActive {
		t.Fatalf("active lease after RunActive = %q, want active", states[active.ID])
	}
	if states[pending.ID] != model.LeaseExpired {
		t.Fatalf("pending lease after RunActive = %q, want expired", states[pending.ID])
	}
}

func TestActiveHandlerConcurrentReserveAndAdmitSerializeCapacity(t *testing.T) {
	for _, route := range []string{"/reserve", "/admit"} {
		t.Run(route, func(t *testing.T) {
			store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
			if err != nil {
				t.Fatal(err)
			}
			source := &mutableCardSource{cards: []model.Card{activationCard()}}
			handler, err := NewActiveHandler(Config{
				Store: store,
				Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
				Cards: source,
				Now:   func() int64 { return 1500 },
			})
			if err != nil {
				t.Fatalf("NewActiveHandler: %v", err)
			}
			const workers = 6
			start := make(chan struct{})
			codes := make(chan int, workers)
			var wg sync.WaitGroup
			for index := 0; index < workers; index++ {
				body, err := json.Marshal(AdmitRequest{
					Pod:       protocol.Pod{ID: fmt.Sprintf("pod-race-%d", index), Slices: 1, MemoryMiB: 3072},
					CardID:    "card-a",
					Node:      "node-a",
					RequestID: fmt.Sprintf("race-create-%d", index),
				})
				if err != nil {
					t.Fatal(err)
				}
				wg.Add(1)
				go func(payload []byte) {
					defer wg.Done()
					req := httptest.NewRequest(http.MethodPost, route, bytes.NewReader(payload))
					rec := httptest.NewRecorder()
					<-start
					handler.Mux().ServeHTTP(rec, req)
					codes <- rec.Code
				}(body)
			}
			close(start)
			wg.Wait()
			close(codes)
			outcomes := map[int]int{}
			for code := range codes {
				outcomes[code]++
			}
			if outcomes[http.StatusOK] != 1 || outcomes[http.StatusConflict] != workers-1 {
				t.Fatalf("%s outcomes = %v, want 1 OK and %d conflict", route, outcomes, workers-1)
			}
			snap, err := store.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			var winner model.Lease
			live := 0
			for _, item := range snap.Leases {
				if item.State == model.LeasePending || item.State == model.LeaseActive {
					live++
					winner = item
				}
			}
			if live != 1 {
				t.Fatalf("live leases after concurrent %s = %d (%+v), want 1", route, live, snap.Leases)
			}
			if route == "/reserve" {
				if winner.State != model.LeasePending {
					t.Fatalf("reserve winner state = %q, want pending", winner.State)
				}
				rec := doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
					LeaseID: winner.ID, RequestID: "race-activate",
				}, "")
				if rec.Code != http.StatusOK {
					t.Fatalf("activate winner = %d %s", rec.Code, rec.Body.String())
				}
			} else if winner.State != model.LeaseActive {
				t.Fatalf("admit winner state = %q, want active", winner.State)
			}
			evidence := lease.TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1500}
			rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
				LeaseID: winner.ID, RequestID: "race-complete", TerminalEvidence: &evidence,
			}, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("complete winner = %d %s", rec.Code, rec.Body.String())
			}
			rec = doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
				Pod:    protocol.Pod{ID: "pod-after-release", Slices: 1, MemoryMiB: 3072},
				CardID: "card-a", Node: "node-a", RequestID: "after-release",
			}, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("reserve after capacity return = %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}
