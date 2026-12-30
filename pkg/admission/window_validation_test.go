package admission

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestAdmissionRejectsMalformedScheduledWindowsWithoutMutation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := handler.Mux()
	card := testCard()
	cases := []struct {
		name string
		body AdmitRequest
		want string
	}{
		{
			name: "scheduled start without end",
			body: AdmitRequest{
				Pod:                  protocol.Pod{ID: "pod-start-only", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
				Card:                 card,
				ScheduledStartMillis: 2000,
			},
			want: "invalid scheduled_start_millis/scheduled_end_millis window",
		},
		{
			name: "scheduled start at now without end",
			body: AdmitRequest{
				Pod:                  protocol.Pod{ID: "pod-start-now-only", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
				Card:                 card,
				ScheduledStartMillis: 1500,
			},
			want: "invalid scheduled_start_millis/scheduled_end_millis window",
		},
		{
			name: "negative scheduled start",
			body: AdmitRequest{
				Pod:                  protocol.Pod{ID: "pod-negative-start", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
				Card:                 card,
				ScheduledStartMillis: -1,
			},
			want: "invalid scheduled_start_millis/scheduled_end_millis window",
		},
		{
			name: "negative scheduled end",
			body: AdmitRequest{
				Pod:                protocol.Pod{ID: "pod-negative-end", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
				Card:               card,
				ScheduledEndMillis: -1,
			},
			want: "invalid scheduled_start_millis/scheduled_end_millis window",
		},
		{
			name: "scheduled end before start",
			body: AdmitRequest{
				Pod:                  protocol.Pod{ID: "pod-end-before-start", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
				Card:                 card,
				ScheduledStartMillis: 3000,
				ScheduledEndMillis:   2000,
			},
			want: "invalid scheduled_start_millis/scheduled_end_millis window",
		},
		{
			name: "scheduled end in the past",
			body: AdmitRequest{
				Pod:                protocol.Pod{ID: "pod-end-past", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
				Card:               card,
				ScheduledEndMillis: 1000,
			},
			want: "invalid scheduled_start_millis/scheduled_end_millis window",
		},
		{
			name: "negative hard end",
			body: AdmitRequest{
				Pod:           protocol.Pod{ID: "pod-negative-hard-end", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
				Card:          card,
				HardEndMillis: -1,
			},
			want: "invalid hard_end_millis",
		},
		{
			name: "hard end in the past",
			body: AdmitRequest{
				Pod:           protocol.Pod{ID: "pod-hard-end-past", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
				Card:          card,
				HardEndMillis: 1000,
			},
			want: "invalid hard_end_millis",
		},
		{
			name: "hard end before scheduled start",
			body: AdmitRequest{
				Pod:                  protocol.Pod{ID: "pod-hard-end-before-start", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
				Card:                 card,
				ScheduledStartMillis: 2000,
				ScheduledEndMillis:   3000,
				HardEndMillis:        1900,
			},
			want: "invalid hard_end_millis",
		},
		{
			name: "hard end before scheduled end",
			body: AdmitRequest{
				Pod:                  protocol.Pod{ID: "pod-hard-end-before-end", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
				Card:                 card,
				ScheduledStartMillis: 2000,
				ScheduledEndMillis:   3000,
				HardEndMillis:        2500,
			},
			want: "invalid hard_end_millis",
		},
	}
	for _, route := range []string{"/reserve", "/admit"} {
		for _, test := range cases {
			t.Run(route+"/"+test.name, func(t *testing.T) {
				rec := doJSON(t, mux, http.MethodPost, route, test.body, "")
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("%s status = %d, want 400; body = %s", route, rec.Code, rec.Body.String())
				}
				var response ErrorResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
					t.Fatalf("decode error response: %v", err)
				}
				if !strings.Contains(response.Error, test.want) {
					t.Fatalf("%s error = %q, want substring %q", route, response.Error, test.want)
				}
				if len(store.Manager().List()) != 0 || store.Revision() != 0 {
					t.Fatalf("rejected %s mutated state: leases=%+v revision=%d", route, store.Manager().List(), store.Revision())
				}
			})
		}
	}
	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatalf("journal after rejected creates: %v", err)
	}
	if len(reopened.Manager().List()) != 0 || reopened.Revision() != 0 {
		t.Fatalf("rejected creates persisted state: leases=%+v revision=%d", reopened.Manager().List(), reopened.Revision())
	}
	rec := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod:                  protocol.Pod{ID: "pod-valid-window", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
		Card:                 card,
		ScheduledStartMillis: 1500,
		ScheduledEndMillis:   2500,
		RequestID:            "valid-window",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("valid window reserve = %d, body = %s", rec.Code, rec.Body.String())
	}
	var valid LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &valid); err != nil {
		t.Fatal(err)
	}
	if valid.Lease.ID == "" || valid.Lease.State != string(model.LeasePending) || store.Revision() != 1 {
		t.Fatalf("valid window lease=%+v revision=%d, want pending lease with revision 1", valid.Lease, store.Revision())
	}
}

type emptyCreateLeaseStore struct {
	*lease.Store
	createCalls int
}

func (s *emptyCreateLeaseStore) LookupCreate(model.Pod, model.Placement, bool, lease.CreateOptions) (model.Lease, bool, error) {
	return model.Lease{}, false, nil
}

func (s *emptyCreateLeaseStore) AdmitWithOptions(model.Pod, model.Placement, model.Card, int64, lease.CreateOptions) (model.Lease, bool, error) {
	s.createCalls++
	return model.Lease{}, false, nil
}

func (s *emptyCreateLeaseStore) ReserveWithOptions(model.Pod, model.Placement, model.Card, int64, lease.CreateOptions) (model.Lease, bool, error) {
	s.createCalls++
	return model.Lease{}, false, nil
}

func TestAdmissionRejectsEmptyLeaseFromStoreWithoutMutation(t *testing.T) {
	base, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	store := &emptyCreateLeaseStore{Store: base}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := handler.Mux()
	card := testCard()
	for _, route := range []string{"/reserve", "/admit"} {
		rec := doJSON(t, mux, http.MethodPost, route, AdmitRequest{
			Pod:  protocol.Pod{ID: "pod-empty-lease", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
			Card: card,
		}, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400; body = %s", route, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "invalid create request") {
			t.Fatalf("%s body = %s, want explicit validation error", route, rec.Body.String())
		}
		if len(base.Manager().List()) != 0 || base.Revision() != 0 {
			t.Fatalf("%s mutated store: leases=%+v revision=%d", route, base.Manager().List(), base.Revision())
		}
	}
	if store.createCalls != 2 {
		t.Fatalf("create calls = %d, want 2", store.createCalls)
	}
}

func TestAdmissionAllowsScheduledWindowReplayAfterWindowPassed(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1500)
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{Disabled: true},
		AllowRequestCards: true,
		Now:               func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	request := AdmitRequest{
		Pod:                  protocol.Pod{ID: "pod-window-replay", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
		Card:                 testCard(),
		ScheduledStartMillis: 1500,
		ScheduledEndMillis:   2500,
		HardEndMillis:        3000,
		RequestID:            "window-replay",
	}
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", request, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve = %d, body = %s", rec.Code, rec.Body.String())
	}
	var first LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	revision := store.Revision()
	now = 3500
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/reserve", request, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("window replay = %d, body = %s", rec.Code, rec.Body.String())
	}
	var replay LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &replay); err != nil {
		t.Fatal(err)
	}
	if !replay.Replayed || replay.Lease.ID != first.Lease.ID || replay.Lease.State != string(model.LeasePending) {
		t.Fatalf("replay response = %+v, want replayed lease %s", replay, first.Lease.ID)
	}
	if store.Revision() != revision {
		t.Fatalf("window replay changed revision to %d, want %d", store.Revision(), revision)
	}
}
