package admission

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func formPolicyProtocolCard(form string, slices int, memory int64) protocol.Card {
	return protocol.Card{
		ID: "card-a", Node: "node-a", Form: form, SliceCount: slices, UsedSlices: 0,
		MemoryMiB: memory, DeclaredFreeMiB: memory, MeasuredFreeMiB: memory,
		MeasuredUsedMiB: 0, MeasuredAtMillis: 1000,
	}
}

func newStrictAdmissionHandler(t *testing.T, policy feasibility.FormPolicy) (*Handler, *lease.Store) {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{Disabled: true, MarginMiB: 0, MaxAgeMillis: 1000},
		Checker:           feasibility.Checker{FormPolicy: policy},
		AllowRequestCards: true,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, store
}

func TestNewHandlerRejectsInvalidFormPolicy(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewHandler(Config{
		Store:             store,
		AllowRequestCards: true,
		Checker:           feasibility.Checker{FormPolicy: feasibility.FormPolicy("bogus")},
	}); err == nil || !strings.Contains(err.Error(), "form policy") {
		t.Fatalf("invalid form policy err = %v", err)
	}
}

func TestAdmissionStrictFormPolicyCommit(t *testing.T) {
	handler, _ := newStrictAdmissionHandler(t, feasibility.FormPolicyStrict)
	mux := handler.Mux()
	whole := formPolicyProtocolCard(string("whole"), 4, 8192)
	fullPod := protocol.Pod{ID: "full", Slices: 4, MemoryMiB: 8192}
	partialPod := protocol.Pod{ID: "partial", Slices: 3, MemoryMiB: 4096}

	rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{Pod: partialPod, Card: whole}, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), feasibility.ReasonFormPolicy) {
		t.Fatalf("partial whole admit = %d %s, want 409 form_policy", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{Pod: fullPod, Card: whole}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("full whole admit = %d %s", rec.Code, rec.Body.String())
	}
	var first LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{Pod: fullPod, Card: whole}, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), feasibility.ReasonFormPolicy) {
		t.Fatalf("second whole admit = %d %s, want 409 form_policy", rec.Code, rec.Body.String())
	}

	// Releasing the lease restores availability for a new full-card lease.
	rec = doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: first.Lease.ID}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("complete = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{Pod: fullPod, Card: whole}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admit after release = %d %s", rec.Code, rec.Body.String())
	}

	timesliceHandler, _ := newStrictAdmissionHandler(t, feasibility.FormPolicyStrict)
	timesliceMux := timesliceHandler.Mux()
	timeslice := formPolicyProtocolCard("timeslice", 4, 8192)
	rec = doJSON(t, timesliceMux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "ts-1", Slices: 1, MemoryMiB: 1024}, Card: timeslice,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("timeslice first admit = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, timesliceMux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "ts-2", Slices: 1, MemoryMiB: 1024}, Card: timeslice,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("timeslice second admit = %d %s", rec.Code, rec.Body.String())
	}

	emptyHandler, _ := newStrictAdmissionHandler(t, feasibility.FormPolicyStrict)
	empty := formPolicyProtocolCard("", 4, 8192)
	rec = doJSON(t, emptyHandler.Mux(), http.MethodPost, "/admit", AdmitRequest{Pod: fullPod, Card: empty}, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), feasibility.ReasonFormPolicy) {
		t.Fatalf("empty form admit = %d %s, want 409 form_policy", rec.Code, rec.Body.String())
	}
	unknownHandler, _ := newStrictAdmissionHandler(t, feasibility.FormPolicyStrict)
	unknown := formPolicyProtocolCard("mig", 4, 8192)
	rec = doJSON(t, unknownHandler.Mux(), http.MethodPost, "/admit", AdmitRequest{Pod: fullPod, Card: unknown}, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown form admit = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// Legacy policy keeps admitting partial whole-card requests.
	legacyHandler, _ := newStrictAdmissionHandler(t, feasibility.FormPolicyLegacy)
	rec = doJSON(t, legacyHandler.Mux(), http.MethodPost, "/admit", AdmitRequest{Pod: partialPod, Card: whole}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy partial whole admit = %d %s", rec.Code, rec.Body.String())
	}

	// A non-empty whole card with remaining counters is rejected by form policy
	// even when gate and aggregate capacity would admit the request.
	usedCard := formPolicyProtocolCard("whole", 4, 8192)
	usedCard.UsedSlices = 1
	usedHandler, _ := newStrictAdmissionHandlerWithGate(t, feasibility.FormPolicyStrict, reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000})
	rec = doJSON(t, usedHandler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod:  protocol.Pod{ID: "remaining", Slices: 3, MemoryMiB: 4096},
		Card: usedCard,
	}, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), feasibility.ReasonFormPolicy) {
		t.Fatalf("non-empty whole admit = %d %s, want 409 form_policy", rec.Code, rec.Body.String())
	}
}

func newStrictAdmissionHandlerWithGate(t *testing.T, policy feasibility.FormPolicy, gate reconcile.Gate) (*Handler, *lease.Store) {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              gate,
		Checker:           feasibility.Checker{FormPolicy: policy},
		AllowRequestCards: true,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, store
}

func TestAdmissionStrictFormPolicyReclaimRestoresAvailability(t *testing.T) {
	handler, store := newStrictAdmissionHandler(t, feasibility.FormPolicyStrict)
	mux := handler.Mux()
	whole := formPolicyProtocolCard("whole", 4, 8192)
	fullPod := protocol.Pod{ID: "full", Slices: 4, MemoryMiB: 8192}
	rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{Pod: fullPod, Card: whole}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admit = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := store.Reclaim(3000, 1000); err != nil {
		t.Fatalf("reclaim: %v", err)
	}
	rec = doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{Pod: fullPod, Card: whole}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admit after reclaim = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAdmissionStrictFormPolicyConcurrentCommit(t *testing.T) {
	whole := formPolicyProtocolCard("whole", 4, 8192)
	bodies := make([][]byte, 2)
	for j := range bodies {
		body, err := json.Marshal(AdmitRequest{
			Pod:  protocol.Pod{ID: "full-" + string(rune('a'+j)), Slices: 4, MemoryMiB: 8192},
			Card: whole,
		})
		if err != nil {
			t.Fatal(err)
		}
		bodies[j] = body
	}
	for i := 0; i < 8; i++ {
		handler, store := newStrictAdmissionHandler(t, feasibility.FormPolicyStrict)
		mux := handler.Mux()
		start := make(chan struct{})
		codes := make(chan int, 2)
		responses := make(chan string, 2)
		var wg sync.WaitGroup
		for j := 0; j < 2; j++ {
			wg.Add(1)
			go func(body []byte) {
				defer wg.Done()
				<-start
				req := httptest.NewRequest(http.MethodPost, "/reserve", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				codes <- rec.Code
				responses <- rec.Body.String()
			}(bodies[j])
		}
		close(start)
		wg.Wait()
		close(codes)
		close(responses)
		ok, conflict := 0, 0
		for code := range codes {
			switch code {
			case http.StatusOK:
				ok++
			case http.StatusConflict:
				conflict++
			default:
				t.Fatalf("iteration %d unexpected status %d", i, code)
			}
		}
		if ok != 1 || conflict != 1 {
			t.Fatalf("iteration %d: ok=%d conflict=%d, want one each", i, ok, conflict)
		}
		foundReason := false
		for response := range responses {
			if strings.Contains(response, feasibility.ReasonFormPolicy) {
				foundReason = true
			}
		}
		if !foundReason {
			t.Fatalf("iteration %d: conflict response missing form_policy", i)
		}
		snap, err := store.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		live := 0
		for _, l := range snap.Leases {
			if l.State == "pending" || l.State == "active" {
				live++
			}
		}
		if live != 1 {
			t.Fatalf("iteration %d: live leases = %d, want 1", i, live)
		}
	}
}
