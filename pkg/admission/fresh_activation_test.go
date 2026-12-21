package admission

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type mutableCardSource struct {
	mu    sync.Mutex
	cards []model.Card
	err   error
	calls int
}

func (s *mutableCardSource) Cards(int64) ([]model.Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return append([]model.Card(nil), s.cards...), nil
}

func (s *mutableCardSource) set(cards []model.Card) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards = append([]model.Card(nil), cards...)
}

func (s *mutableCardSource) setError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func activationCard() model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, UsedSlices: 0, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 1000,
	}
}

func newFreshActivationHandler(t *testing.T, gate reconcile.Gate, source CardSource, now *int64) (*Handler, *lease.Store) {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:                  store,
		Gate:                   gate,
		Cards:                  source,
		RequireFreshActivation: true,
		Now:                    func() int64 { return *now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, store
}

func reserveForActivation(t *testing.T, handler *Handler, podID string, requestID string) LeaseResponse {
	t.Helper()
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: podID, Slices: 1, MemoryMiB: 1024},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: requestID,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Lease.State != string(model.LeasePending) {
		t.Fatalf("reserved lease = %+v, want pending", resp.Lease)
	}
	return resp
}

func decodeErrorResponse(t *testing.T, body []byte) ErrorResponse {
	t.Helper()
	var resp ErrorResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func assertLeasePendingUnchanged(t *testing.T, store *lease.Store, leaseID string, revision uint64) {
	t.Helper()
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range snap.Leases {
		if item.ID != leaseID {
			continue
		}
		if item.State != model.LeasePending || item.ActivationMillis != 0 {
			t.Fatalf("lease after rejected activation = %+v, want unchanged pending", item)
		}
		if store.Revision() != revision {
			t.Fatalf("revision after rejected activation = %d, want %d", store.Revision(), revision)
		}
		return
	}
	t.Fatalf("lease %q missing from snapshot", leaseID)
}

func TestFreshActivationDefaultOffPreservesLegacyActivate(t *testing.T) {
	now := int64(1500)
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Now:               func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	card := testCard()
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-legacy", Slices: 1, MemoryMiB: 1024}, Card: card,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	now = 5000 // card sample is now far older than MaxAgeMillis
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{LeaseID: reserved.Lease.ID}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy activate code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var activated LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &activated); err != nil {
		t.Fatal(err)
	}
	if activated.Lease.State != string(model.LeaseActive) {
		t.Fatalf("legacy activate state = %q, want active", activated.Lease.State)
	}
}

func TestFreshActivationRejectsStaleHoldAfterMaxAge(t *testing.T) {
	source := &mutableCardSource{cards: []model.Card{activationCard()}}
	now := int64(1500)
	handler, store := newFreshActivationHandler(t, reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, source, &now)
	reserved := reserveForActivation(t, handler, "pod-stale-hold", "create-stale-hold")
	revision := store.Revision()

	// The hold was created while fresh; activation now happens after the sample
	// exceeds MaxAgeMillis.
	now = 3000
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-stale-hold",
	}, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale activate code = %d, body = %s, want 409", rec.Code, rec.Body.String())
	}
	body := decodeErrorResponse(t, rec.Body.Bytes())
	if body.Code != ErrorCodeActivationRejected || !strings.Contains(body.Error, "gate: "+reconcile.ReasonStale) {
		t.Fatalf("stale activate body = %+v, want activation_rejected with stale gate reason", body)
	}
	assertLeasePendingUnchanged(t, store, reserved.Lease.ID, revision)

	// The same pending lease can activate once the trusted snapshot is fresh
	// again; the rejected attempt did not consume the lease or its request id.
	fresh := activationCard()
	fresh.MeasuredAtMillis = 2900
	source.set([]model.Card{fresh})
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-stale-hold",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("fresh retry activate code = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestFreshActivationRejectsFutureDeclaredShortfallAndInfeasible(t *testing.T) {
	cases := []struct {
		name       string
		gate       reconcile.Gate
		mutate     func(*model.Card)
		wantReason string
	}{
		{
			name:       "future measured timestamp",
			gate:       reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			mutate:     func(card *model.Card) { card.MeasuredAtMillis = 3001 },
			wantReason: "gate: " + reconcile.ReasonStale,
		},
		{
			name:       "declared timestamp stale",
			gate:       reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000},
			mutate:     func(card *model.Card) { card.DeclaredSampledAtMillis = 1400 },
			wantReason: "gate: " + reconcile.ReasonDeclaredStale,
		},
		{
			name:       "declared timestamp missing",
			gate:       reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000},
			mutate:     func(card *model.Card) { card.DeclaredSampledAtMillis = 0 },
			wantReason: "gate: " + reconcile.ReasonDeclaredStale,
		},
		{
			name:       "measured shortfall",
			gate:       reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			mutate:     func(card *model.Card) { card.MeasuredFreeMiB = 512; card.MeasuredUsedMiB = 3584 },
			wantReason: "gate: " + reconcile.ReasonMeasuredShortfall,
		},
		{
			name:       "slice infeasible",
			gate:       reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			mutate:     func(card *model.Card) { card.UsedSlices = 4 },
			wantReason: "feasibility: " + feasibility.ReasonSlices,
		},
		{
			name:       "declared memory infeasible",
			gate:       reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			mutate:     func(card *model.Card) { card.DeclaredFreeMiB = 512 },
			wantReason: "feasibility: " + feasibility.ReasonDeclaredMemory,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			initial := activationCard()
			if tc.gate.DeclaredMaxAgeMillis > 0 {
				initial.DeclaredSampledAtMillis = 1400
			}
			source := &mutableCardSource{cards: []model.Card{initial}}
			now := int64(1500)
			handler, store := newFreshActivationHandler(t, tc.gate, source, &now)
			requestSuffix := strings.ReplaceAll(tc.name, " ", "-")
			reserved := reserveForActivation(t, handler, "pod-"+requestSuffix, "create-"+requestSuffix)
			revision := store.Revision()

			changed := initial
			now = 3000
			changed.MeasuredAtMillis = 2900
			tc.mutate(&changed)
			source.set([]model.Card{changed})

			rec := doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
				LeaseID: reserved.Lease.ID, RequestID: "activate-" + requestSuffix,
			}, "")
			if rec.Code != http.StatusConflict {
				t.Fatalf("activate code = %d, body = %s, want 409", rec.Code, rec.Body.String())
			}
			body := decodeErrorResponse(t, rec.Body.Bytes())
			if body.Code != ErrorCodeActivationRejected || !strings.Contains(body.Error, tc.wantReason) {
				t.Fatalf("activate body = %+v, want activation_rejected with %q", body, tc.wantReason)
			}
			assertLeasePendingUnchanged(t, store, reserved.Lease.ID, revision)
		})
	}
}

func TestFreshActivationPreservesIdempotencyAndRequestIDConflict(t *testing.T) {
	source := &mutableCardSource{cards: []model.Card{activationCard()}}
	now := int64(1500)
	handler, store := newFreshActivationHandler(t, reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, source, &now)
	reserved := reserveForActivation(t, handler, "pod-replay", "create-replay")

	activate := LeaseIDRequest{LeaseID: reserved.Lease.ID, RequestID: "activate-replay"}
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/activate", activate, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("activate code = %d, body = %s", rec.Code, rec.Body.String())
	}
	now = 5000 // stale sample must not break a committed replay
	source.set([]model.Card{activationCard()})
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", activate, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("replay code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var replayed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if !replayed.Replayed || replayed.Lease.State != string(model.LeaseActive) {
		t.Fatalf("replay response = %+v, want active replayed", replayed)
	}

	// A request id already used for another transition must keep the store's
	// conflict semantics instead of turning into an activation rejection.
	source.set([]model.Card{activationCard()})
	now = 1500
	second := reserveForActivation(t, handler, "pod-conflict", "create-conflict")
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/heartbeat", LeaseIDRequest{
		LeaseID: second.Lease.ID, RequestID: "shared-request-id",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat code = %d, body = %s", rec.Code, rec.Body.String())
	}
	revision := store.Revision()
	now = 5000
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: second.Lease.ID, RequestID: "shared-request-id",
	}, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("conflicting request id code = %d, body = %s, want 409", rec.Code, rec.Body.String())
	}
	if body := decodeErrorResponse(t, rec.Body.Bytes()); body.Code == ErrorCodeActivationRejected {
		t.Fatalf("conflicting request id returned activation_rejected: %+v", body)
	}
	assertLeasePendingUnchanged(t, store, second.Lease.ID, revision)
}

func TestFreshActivationCardSourceFailureLeavesPending(t *testing.T) {
	source := &mutableCardSource{cards: []model.Card{activationCard()}}
	now := int64(1500)
	handler, store := newFreshActivationHandler(t, reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, source, &now)
	reserved := reserveForActivation(t, handler, "pod-source-error", "create-source-error")
	revision := store.Revision()
	source.setError(errors.New("snapshot unreadable"))

	rec := doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-source-error",
	}, "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("card source failure code = %d, body = %s, want 503", rec.Code, rec.Body.String())
	}
	if body := decodeErrorResponse(t, rec.Body.Bytes()); body.Code != ErrorCodeActivationCardSource {
		t.Fatalf("card source failure body = %+v, want %s", body, ErrorCodeActivationCardSource)
	}
	assertLeasePendingUnchanged(t, store, reserved.Lease.ID, revision)
}

func TestFreshActivationHandlerAndServerValidation(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{activationCard()}}

	handlerCases := []struct {
		name string
		cfg  Config
		want string
	}{
		{
			name: "strict freshness without max age",
			cfg: Config{
				Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
				Cards: source, RequireFreshness: true,
			},
			want: "RequireFreshness",
		},
		{
			name: "negative declared max age",
			cfg: Config{
				Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: -1},
				Cards: source,
			},
			want: "declared max age",
		},
		{
			name: "fresh activation without card source",
			cfg: Config{
				Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
				AllowRequestCards: true, RequireFreshActivation: true,
			},
			want: "RequireFreshActivation",
		},
	}
	for _, tc := range handlerCases {
		t.Run("handler "+tc.name, func(t *testing.T) {
			if _, err := NewHandler(tc.cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("NewHandler error = %v, want substring %q", err, tc.want)
			}
		})
	}
	if _, err := NewHandler(Config{
		Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
		Cards: source, RequireFreshness: true, AllowNoMaxAge: true,
	}); err != nil {
		t.Fatalf("RequireFreshness with AllowNoMaxAge rejected: %v", err)
	}

	serverCases := []ServerOptions{
		{Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0}, Cards: source, RequireFreshness: true, Interval: 1},
		{Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: -1}, Cards: source, Interval: 1},
		{Store: store, Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, AllowRequestCards: true, RequireFreshActivation: true, Interval: 1},
	}
	for i, opts := range serverCases {
		if err := opts.validate(); err == nil {
			t.Fatalf("ServerOptions case %d accepted invalid freshness/activation options", i)
		}
	}
}

func TestAdmissionStrictFreshnessRejectsZeroDecisionClock(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	strict, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		RequireFreshness:  true,
		Now:               func() int64 { return 0 },
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := doJSON(t, strict.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-zero-clock", Slices: 1, MemoryMiB: 1024}, Card: testCard(),
	}, "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("strict zero clock code = %d, body = %s, want 503", rec.Code, rec.Body.String())
	}

	// Default-off behavior stays unchanged: a zero clock with MaxAgeMillis=0
	// is still accepted by the legacy gate.
	legacy, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 0},
		AllowRequestCards: true,
		Now:               func() int64 { return 0 },
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, legacy.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-legacy-clock", Slices: 1, MemoryMiB: 1024}, Card: testCard(),
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy zero clock code = %d, body = %s, want 200", rec.Code, rec.Body.String())
	}
}

func TestAdmissionDeclaredTimestampProtocolMappingAndLegacyAbsent(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000},
		AllowRequestCards: true,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	card := testCard()
	card.MeasuredAtMillis = 1400
	card.DeclaredSampledAtMillis = 1400
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-declared-ok", Slices: 1, MemoryMiB: 1024}, Card: card,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("fresh declared timestamp admit code = %d, body = %s", rec.Code, rec.Body.String())
	}

	card.DeclaredSampledAtMillis = 0
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-declared-missing", Slices: 1, MemoryMiB: 1024}, Card: card,
	}, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), reconcile.ReasonDeclaredStale) {
		t.Fatalf("missing declared timestamp admit = %d %s, want 409 declared_stale", rec.Code, rec.Body.String())
	}

	card.DeclaredSampledAtMillis = -1
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-declared-negative", Slices: 1, MemoryMiB: 1024}, Card: card,
	}, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("negative declared timestamp admit = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// Absent declared timestamp is the legacy state: accepted when the opt-in
	// declared freshness gate is off.
	legacy, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	legacyCard := testCard()
	legacyCard.MeasuredAtMillis = 1400
	rec = doJSON(t, legacy.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-legacy-declared", Slices: 1, MemoryMiB: 1024}, Card: legacyCard,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy absent declared timestamp admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestAdmissionSnapshotCardSourceDeclaredTimestampOptIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	writeSnapshot(t, path, 1000, map[string]any{
		"id": "card-a", "node": "node-a", "slice_count": 2, "used_slices": 0,
		"memory_mib": 2048, "free_mib": 2048, "used_mib": 0,
		"declared_free_mib": 2048, "declared_sampled_at_millis": 900,
	})
	now := int64(1500)
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1000},
		Cards: SnapshotCardSource{Path: path},
		Now:   func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod:    protocol.Pod{ID: "pod-snapshot-declared", Slices: 1, MemoryMiB: 1024},
		CardID: "card-a", Node: "node-a",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("fresh snapshot declared admit code = %d, body = %s", rec.Code, rec.Body.String())
	}

	// New measured sample is fresh at now=3000, but the declared timestamp is
	// stale, so the opt-in declared gate rejects it.
	writeSnapshot(t, path, 3000, map[string]any{
		"id": "card-a", "node": "node-a", "slice_count": 2, "used_slices": 0,
		"memory_mib": 2048, "free_mib": 2048, "used_mib": 0,
		"declared_free_mib": 2048, "declared_sampled_at_millis": 900,
	})
	now = 3000
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod:    protocol.Pod{ID: "pod-snapshot-declared-stale", Slices: 1, MemoryMiB: 1024},
		CardID: "card-a", Node: "node-a",
	}, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), reconcile.ReasonDeclaredStale) {
		t.Fatalf("stale snapshot declared admit = %d %s, want 409 declared_stale", rec.Code, rec.Body.String())
	}
}

func TestDefaultGateAndFeasibilityDoNotObserveHiddenSliceOccupancy(t *testing.T) {
	// A3/contract limit: there is no measured slice telemetry source. A card
	// that reports zero declared slice usage and adequate measured memory
	// passes the default measured-memory gate and declared-slice feasibility
	// even if an untracked workload holds slices on the device. This fixture
	// documents that limit rather than asserting a capability.
	gate := reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, NowMillis: 1500}
	card := model.Card{
		ID: "card-hidden", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, UsedSlices: 0, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 1000,
	}
	pod := model.Pod{ID: "pod-hidden-slices", Slices: 4, MemoryMiB: 1024}
	if decision := gate.Check(pod, card); !decision.Admit || decision.Reason != reconcile.ReasonOK {
		t.Fatalf("default gate decision = %+v, want admit", decision)
	}
	if fit := (feasibility.Checker{}).Check(pod, card); !fit.Admit || fit.Reason != feasibility.ReasonOK {
		t.Fatalf("default feasibility decision = %+v, want admit", fit)
	}

	source := &mutableCardSource{cards: []model.Card{card}}
	now := int64(1500)
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: source,
		Now:   func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod:    protocol.Pod{ID: "pod-hidden-slices", Slices: 4, MemoryMiB: 1024},
		CardID: "card-hidden", Node: "node-a",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("hidden slice occupancy admit code = %d, body = %s, want 200", rec.Code, rec.Body.String())
	}
}
